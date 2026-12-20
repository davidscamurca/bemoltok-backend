package httpx

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
)

// MaxRequestBody is the 1 MiB cap applied to JSON request bodies.
const MaxRequestBody = 1 << 20

// DefaultTrustedProxyHops is the default number of trusted reverse-proxy hops
// appended to X-Forwarded-For. For direct Cloud Run (*.run.app) via Google Front
// End (verified for bemoltok-bff), the real client IP is the rightmost entry (1).
const DefaultTrustedProxyHops = 1

// DefaultAdminAllowedOrigins is the production HTTPS-only CORS allowlist for
// /admin/* routes. Localhost origins are never included by default and require
// ALLOW_LOCALHOST_CORS=true explicitly in development.
var DefaultAdminAllowedOrigins = []string{
	"https://bemoltok-admin-dev.web.app",
	"https://bemoltok-admin-dev.firebaseapp.com",
}

// configuredProxyHops stores an explicit process-wide override when >= 0.
// -1 indicates "not explicitly set; read TRUSTED_PROXY_HOPS env or default".
var configuredProxyHops atomic.Int64

func init() {
	configuredProxyHops.Store(-1)
}

// SetTrustedProxyHops sets the process-wide trusted proxy hop count used by ClientIP.
// Pass a negative value to clear the override and fall back to env/default.
func SetTrustedProxyHops(hops int) {
	if hops < 0 {
		configuredProxyHops.Store(-1)
		return
	}
	configuredProxyHops.Store(int64(hops))
}

// TrustedProxyHops returns the effective number of trusted proxy hops.
func TrustedProxyHops() int {
	if v := configuredProxyHops.Load(); v >= 0 {
		return int(v)
	}
	if raw := strings.TrimSpace(os.Getenv("TRUSTED_PROXY_HOPS")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
			return n
		}
	}
	return DefaultTrustedProxyHops
}

// WriteJSON serializes v as JSON with the given HTTP status code.
func WriteJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// DecodeJSONBody caps the request body at MaxRequestBody and decodes it into dst.
// On failure it writes the error response (413 when the body exceeded the cap,
// 400 otherwise) and returns false, so callers just `if !DecodeJSONBody(...) { return }`.
func DecodeJSONBody(w http.ResponseWriter, r *http.Request, dst interface{}) bool {
	r.Body = http.MaxBytesReader(w, r.Body, MaxRequestBody)
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			WriteJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "request body too large"})
		} else {
			WriteJSON(w, 400, map[string]string{"error": "invalid JSON: " + err.Error()})
		}
		return false
	}
	return true
}

// DecodeOptionalJSONBody enforces the same MaxRequestBody cap as DecodeJSONBody
// (returning 413 on oversized bodies and 400 on malformed JSON), while treating
// an empty request body (io.EOF) as valid.
func DecodeOptionalJSONBody(w http.ResponseWriter, r *http.Request, dst interface{}) bool {
	if r.Body == nil {
		return true
	}
	r.Body = http.MaxBytesReader(w, r.Body, MaxRequestBody)
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return true
		}
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			WriteJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "request body too large"})
		} else {
			WriteJSON(w, 400, map[string]string{"error": "invalid JSON: " + err.Error()})
		}
		return false
	}
	return true
}

// ApplyCORSHeaders sets permissive CORS headers for public read-only config endpoints.
func ApplyCORSHeaders(w http.ResponseWriter) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Admin-Token, X-User-Id")
}

// ParseAllowedOrigins splits a comma-separated allowlist into normalized origins.
func ParseAllowedOrigins(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		o := strings.TrimRight(strings.TrimSpace(part), "/")
		if o != "" {
			out = append(out, o)
		}
	}
	return out
}

// ApplyAdminCORSHeaders applies strict allowlist-based CORS headers for /admin/*
// routes, always emitting Vary: Origin and omitting Access-Control-Allow-Origin
// when the request Origin is not explicitly authorized.
// When allowedOrigins is empty, ADMIN_ALLOWED_ORIGINS (or DefaultAdminAllowedOrigins)
// is used. Localhost origins (http://localhost[:port], http://127.0.0.1[:port])
// are permitted only when allowLocalhost is true.
func ApplyAdminCORSHeaders(w http.ResponseWriter, r *http.Request, allowedOrigins []string, allowLocalhost bool) {
	w.Header().Set("Vary", "Origin")
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Admin-Token, X-User-Id")

	if len(allowedOrigins) == 0 {
		if envRaw := os.Getenv("ADMIN_ALLOWED_ORIGINS"); strings.TrimSpace(envRaw) != "" {
			allowedOrigins = ParseAllowedOrigins(envRaw)
		} else {
			allowedOrigins = DefaultAdminAllowedOrigins
		}
	}
	if !allowLocalhost && os.Getenv("ALLOW_LOCALHOST_CORS") == "true" {
		allowLocalhost = true
	}

	origin := strings.TrimRight(strings.TrimSpace(r.Header.Get("Origin")), "/")
	if origin == "" {
		return
	}
	if isAllowedAdminOrigin(origin, allowedOrigins, allowLocalhost) {
		w.Header().Set("Access-Control-Allow-Origin", origin)
	}
}

func isAllowedAdminOrigin(origin string, allowedOrigins []string, allowLocalhost bool) bool {
	for _, allowed := range allowedOrigins {
		if strings.EqualFold(strings.TrimRight(strings.TrimSpace(allowed), "/"), origin) {
			return true
		}
	}
	if allowLocalhost && isLocalhostOrigin(origin) {
		return true
	}
	return false
}

func isLocalhostOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	if u.Scheme != "http" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host != "localhost" && host != "127.0.0.1" {
		return false
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return false
		}
	}
	return true
}

// SecurityHeaders wraps an http.Handler to attach baseline defensive response headers.
func SecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

// ClientIP extracts the originating client IP honoring the configured
// TRUSTED_PROXY_HOPS count from the right-hand side of X-Forwarded-For,
// preventing left-side header spoofing.
func ClientIP(r *http.Request) string {
	return ClientIPWithHops(r, TrustedProxyHops())
}

// ClientIPWithHops extracts the client IP using an explicit trusted proxy hop count.
// When hops == 0, X-Forwarded-For is ignored and RemoteAddr is returned.
// When hops >= 1, the entry at len(parts)-hops is selected if valid; otherwise
// it falls back to RemoteAddr.
func ClientIPWithHops(r *http.Request, hops int) string {
	if hops >= 1 {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			rawParts := strings.Split(xff, ",")
			parts := make([]string, 0, len(rawParts))
			for _, p := range rawParts {
				trimmed := strings.TrimSpace(p)
				if trimmed != "" {
					parts = append(parts, trimmed)
				}
			}
			if len(parts) >= hops {
				candidate := parts[len(parts)-hops]
				if ip := net.ParseIP(candidate); ip != nil {
					return candidate
				}
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// EnvOr returns the value of the named environment variable, or def when empty.
func EnvOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
