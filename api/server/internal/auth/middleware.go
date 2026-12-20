package auth

import (
	"context"
	"crypto/subtle"
	"net/http"
	"os"
	"strings"

	"cloud.google.com/go/firestore"
	fbauth "firebase.google.com/go/v4/auth"

	"github.com/bemol/bmltok-api/internal/httpx"
)

const usersCollection = "users"

// Config configures authentication and admin authorization behavior.
type Config struct {
	AuthRequired        bool
	AllowedEmailDomain  string
	AdminToken          string
	HMACSecret          string
	AdminEmails         []string
	AdminUIDs           []string
	AdminAllowedOrigins []string
	AllowLocalhostCORS  bool
}

// Service provides authentication middleware, admin authorization, OTP and Magic Link handlers.
type Service struct {
	fbAuth *fbauth.Client
	fs     *firestore.Client
	mailer *Mailer
	cfg    Config
}

// NewService constructs an auth Service. fbAuth, fs and mailer may be nil in degraded mode.
func NewService(fbAuth *fbauth.Client, fs *firestore.Client, mailer *Mailer, cfg Config) *Service {
	return &Service{
		fbAuth: fbAuth,
		fs:     fs,
		mailer: mailer,
		cfg:    cfg,
	}
}

// AuthRequired reports whether requests without a Bearer token are rejected.
func (s *Service) AuthRequired() bool {
	return s.cfg.AuthRequired
}

// Middleware verifies a Firebase ID token when present and injects the uid
// (and email) into the request context.
//
// Transition behavior controlled by AuthRequired:
//   - A present-but-invalid Bearer token is ALWAYS rejected (401).
//   - When AuthRequired is true, a missing token is rejected (401).
//   - When AuthRequired is false (current app still in production), a missing
//     token is allowed through; the handler falls back to the legacy identity
//     (X-User-Id header or the path param) via Identify / handler logic.
//
// When AllowedEmailDomain is set, tokens whose email is outside that domain
// are rejected (403) — used to restrict access to @bemol.com.br during rollout.
func (s *Service) Middleware(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		authHeader := r.Header.Get("Authorization")
		if strings.HasPrefix(authHeader, "Bearer ") {
			if s.fbAuth == nil {
				httpx.WriteJSON(w, 503, map[string]string{"error": "auth not configured"})
				return
			}
			token := strings.TrimSpace(authHeader[len("Bearer "):])
			decoded, err := s.fbAuth.VerifyIDToken(r.Context(), token)
			if err != nil {
				httpx.WriteJSON(w, 401, map[string]string{"error": "invalid token"})
				return
			}
			email, _ := decoded.Claims["email"].(string)
			if s.cfg.AllowedEmailDomain != "" && !EmailInDomain(email, s.cfg.AllowedEmailDomain) {
				httpx.WriteJSON(w, 403, map[string]string{"error": "email domain not allowed"})
				return
			}
			ctx := WithIdentity(r.Context(), decoded.UID, email)
			next(w, r.WithContext(ctx))
			return
		}

		if s.cfg.AuthRequired {
			httpx.WriteJSON(w, 401, map[string]string{"error": "missing Authorization bearer token"})
			return
		}
		// Legacy mode: no token. Let the handler resolve the legacy identity.
		next(w, r)
	}
}

// Identify returns the effective identity for a request: the authenticated
// Firebase uid when a token was verified, or the legacy X-User-Id header while
// AuthRequired is false. The second return is false when no identity is present.
func (s *Service) Identify(r *http.Request) (string, bool) {
	if uid, ok := UIDFromContext(r.Context()); ok {
		return uid, true
	}
	if !s.cfg.AuthRequired {
		if legacy := r.Header.Get("X-User-Id"); legacy != "" {
			return legacy, true
		}
	}
	return "", false
}

// IsAdmin checks whether a user has administrative privileges.
func (s *Service) IsAdmin(ctx context.Context, uid, email string) bool {
	// 1. Environment allowlist bootstrap (ADMIN_EMAILS / ADMIN_UIDS)
	if email != "" {
		if len(s.cfg.AdminEmails) > 0 {
			for _, e := range s.cfg.AdminEmails {
				if strings.EqualFold(strings.TrimSpace(e), email) {
					return true
				}
			}
		} else if adminEmails := os.Getenv("ADMIN_EMAILS"); adminEmails != "" {
			for _, e := range strings.Split(adminEmails, ",") {
				if strings.EqualFold(strings.TrimSpace(e), email) {
					return true
				}
			}
		}
	}
	if uid != "" {
		if len(s.cfg.AdminUIDs) > 0 {
			for _, u := range s.cfg.AdminUIDs {
				if strings.TrimSpace(u) == uid {
					return true
				}
			}
		} else if adminUIDs := os.Getenv("ADMIN_UIDS"); adminUIDs != "" {
			for _, u := range strings.Split(adminUIDs, ",") {
				if strings.TrimSpace(u) == uid {
					return true
				}
			}
		}
	}

	// 2. Firestore check in users/{uid} or admin_users/{uid}
	if s.fs != nil && uid != "" {
		// Check admin_users/{uid} collection
		adminDoc, err := s.fs.Collection("admin_users").Doc(uid).Get(ctx)
		if err == nil && adminDoc.Exists() {
			data := adminDoc.Data()
			if active, ok := data["active"].(bool); !ok || active {
				return true
			}
		}

		// Check users/{uid} role / is_admin
		userDoc, err := s.fs.Collection(usersCollection).Doc(uid).Get(ctx)
		if err == nil && userDoc.Exists() {
			data := userDoc.Data()
			if role, ok := data["role"].(string); ok && strings.EqualFold(role, "admin") {
				return true
			}
			if isAdmin, ok := data["is_admin"].(bool); ok && isAdmin {
				return true
			}
			if isAdmin, ok := data["isAdmin"].(bool); ok && isAdmin {
				return true
			}
		}
	}

	return false
}

// RequireAdmin middleware verifies authentication and checks explicit admin privileges.
func (s *Service) RequireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		httpx.ApplyAdminCORSHeaders(w, r, s.cfg.AdminAllowedOrigins, s.cfg.AllowLocalhostCORS)
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		// Check optional X-Admin-Token for CI/scripts/tools using constant-time compare.
		if s.cfg.AdminToken != "" {
			if tok := r.Header.Get("X-Admin-Token"); tok != "" && subtle.ConstantTimeCompare([]byte(tok), []byte(s.cfg.AdminToken)) == 1 {
				ctx := WithIdentity(r.Context(), "admin-token-actor", "admin-token@bemol.com.br")
				next(w, r.WithContext(ctx))
				return
			}
		}

		authHeader := r.Header.Get("Authorization")
		if !strings.HasPrefix(authHeader, "Bearer ") {
			httpx.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "missing Authorization bearer token"})
			return
		}

		if s.fbAuth == nil {
			httpx.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "auth service unavailable"})
			return
		}

		token := strings.TrimSpace(authHeader[len("Bearer "):])
		decoded, err := s.fbAuth.VerifyIDToken(r.Context(), token)
		if err != nil {
			httpx.WriteJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid token"})
			return
		}

		uid := decoded.UID
		email, _ := decoded.Claims["email"].(string)

		// Verify explicit admin permission
		if !s.IsAdmin(r.Context(), uid, email) {
			httpx.WriteJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden: user is not an administrator"})
			return
		}

		ctx := WithIdentity(r.Context(), uid, email)
		next(w, r.WithContext(ctx))
	}
}
