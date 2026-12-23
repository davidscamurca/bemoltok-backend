package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"fmt"
	"log"
	"math/big"
	"net/http"
	"strings"
	"time"

	"cloud.google.com/go/firestore"
	fbauth "firebase.google.com/go/v4/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/bemol/bmltok-api/internal/httpx"
)

// otp.html is the branded email body; {{code}} is replaced with the 6-digit
// code at send time. Embedded at build time.
//
//go:embed otp.html
var otpHTML string

const (
	otpCollection  = "auth_codes"
	otpTTL         = 10 * time.Minute
	otpMaxAttempts = 5
	otpSubject     = "Seu código de acesso ao BemolTok"
)

// otpDoc is one pending code in auth_codes/{emailHMAC}. The code itself is never
// stored: only HMAC-SHA256(secret, "otp:"+email+":"+code). Locked-down Firestore
// plus a server-side HMAC means a DB dump never reveals the 6-digit code.
type otpDoc struct {
	CodeHash  string    `firestore:"code_hash"`
	ExpiresAt time.Time `firestore:"expires_at"`
	Attempts  int       `firestore:"attempts"`
	Used      bool      `firestore:"used"`
	CreatedAt time.Time `firestore:"created_at,serverTimestamp"`
}

// otpEnabled reports whether the email-OTP flow can run: it needs Firebase
// (custom token + user lookup), SendGrid (to email the code) and the HMAC secret
// (to key the doc and hash codes).
func (s *Service) otpEnabled() bool {
	return s.fbAuth != nil && s.fs != nil && s.mailer != nil && s.cfg.HMACSecret != ""
}

// hmacCode binds the stored hash to the email so a code is only valid for the
// email it was issued to. Uses the same server secret as the email directory.
func hmacCode(secret, email, code string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("otp:" + strings.ToLower(strings.TrimSpace(email)) + ":" + code))
	return hex.EncodeToString(mac.Sum(nil))
}

// generateOTP returns a uniformly random 6-digit code (with leading zeros).
func generateOTP() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

type requestCodeRequest struct {
	Email string `json:"email"`
}

// HandleRequestCode generates a 6-digit code, stores its HMAC (with TTL) in
// Firestore and emails it via SendGrid. Public (pre-login): does its own domain
// validation, X-App-Key gate and rate limiting, and always answers 204 so it
// never reveals whether an email is registered.
func (s *Service) HandleRequestCode(w http.ResponseWriter, r *http.Request) {
	s.requestCodeCore(w, r, false)
}

// HandleAdminRequestCode handles OTP code generation for the Admin Web panel.
func (s *Service) HandleAdminRequestCode(w http.ResponseWriter, r *http.Request) {
	httpx.ApplyAdminCORSHeaders(w, r, s.cfg.AdminAllowedOrigins, s.cfg.AllowLocalhostCORS)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	s.requestCodeCore(w, r, true)
}

func (s *Service) requestCodeCore(w http.ResponseWriter, r *http.Request, adminFlow bool) {
	if r.Method != http.MethodPost {
		httpx.WriteJSON(w, 405, map[string]string{"error": "method not allowed"})
		return
	}
	if !s.otpEnabled() {
		httpx.WriteJSON(w, 503, map[string]string{"error": "otp not configured"})
		return
	}
	if !adminFlow && !s.mailer.AuthorizeAppKey(r) {
		httpx.WriteJSON(w, 401, map[string]string{"error": "unauthorized"})
		return
	}

	var req requestCodeRequest
	if !httpx.DecodeJSONBody(w, r, &req) {
		return
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if email == "" || !strings.Contains(email, "@") {
		httpx.WriteJSON(w, 400, map[string]string{"error": "invalid email"})
		return
	}
	if s.cfg.AllowedEmailDomain != "" && !EmailInDomain(email, s.cfg.AllowedEmailDomain) {
		httpx.WriteJSON(w, 403, map[string]string{"error": "email domain not allowed"})
		return
	}
	if adminFlow && !s.IsAdmin(r.Context(), "", email) {
		httpx.WriteJSON(w, 403, map[string]string{"error": "email is not an authorized administrator"})
		return
	}
	if !s.mailer.AllowRate(email, httpx.ClientIP(r)) {
		httpx.WriteJSON(w, 429, map[string]string{"error": "too many requests; try again shortly"})
		return
	}

	code, err := generateOTP()
	if err != nil {
		log.Printf("otp: generate failed: %v", err)
		httpx.WriteJSON(w, 500, map[string]string{"error": "could not generate code"})
		return
	}

	docID := HmacEmail(s.cfg.HMACSecret, email)
	_, err = s.fs.Collection(otpCollection).Doc(docID).Set(r.Context(), otpDoc{
		CodeHash:  hmacCode(s.cfg.HMACSecret, email, code),
		ExpiresAt: time.Now().UTC().Add(otpTTL),
		Attempts:  0,
		Used:      false,
	})
	if err != nil {
		log.Printf("otp: store failed: %v", err)
		httpx.WriteJSON(w, 500, map[string]string{"error": "could not store code"})
		return
	}

	html := strings.ReplaceAll(otpHTML, "{{code}}", code)
	if err := s.mailer.SendHTML(email, otpSubject, html); err != nil {
		log.Printf("otp: sendgrid failed: %v", err)
		httpx.WriteJSON(w, 502, map[string]string{"error": "could not send email"})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type verifyCodeRequest struct {
	Email string `json:"email"`
	Code  string `json:"code"`
}

type verifyCodeResponse struct {
	CustomToken string `json:"custom_token"`
}

// HandleVerifyCode validates a code and, on success, mints a Firebase custom
// token for the email's (get-or-created) user. The app exchanges it via
// signInWithCustomToken to obtain the same ID Token used by every other route.
func (s *Service) HandleVerifyCode(w http.ResponseWriter, r *http.Request) {
	s.verifyCodeCore(w, r, false)
}

// HandleAdminVerifyCode validates an OTP code for the Admin Web panel.
func (s *Service) HandleAdminVerifyCode(w http.ResponseWriter, r *http.Request) {
	httpx.ApplyAdminCORSHeaders(w, r, s.cfg.AdminAllowedOrigins, s.cfg.AllowLocalhostCORS)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	s.verifyCodeCore(w, r, true)
}

func (s *Service) verifyCodeCore(w http.ResponseWriter, r *http.Request, adminFlow bool) {
	if r.Method != http.MethodPost {
		httpx.WriteJSON(w, 405, map[string]string{"error": "method not allowed"})
		return
	}
	if !s.otpEnabled() {
		httpx.WriteJSON(w, 503, map[string]string{"error": "otp not configured"})
		return
	}
	if !adminFlow && !s.mailer.AuthorizeAppKey(r) {
		httpx.WriteJSON(w, 401, map[string]string{"error": "unauthorized"})
		return
	}

	var req verifyCodeRequest
	if !httpx.DecodeJSONBody(w, r, &req) {
		return
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	code := strings.TrimSpace(req.Code)
	if email == "" || !strings.Contains(email, "@") || code == "" {
		httpx.WriteJSON(w, 400, map[string]string{"error": "invalid email or code"})
		return
	}
	if s.cfg.AllowedEmailDomain != "" && !EmailInDomain(email, s.cfg.AllowedEmailDomain) {
		httpx.WriteJSON(w, 403, map[string]string{"error": "email domain not allowed"})
		return
	}
	if adminFlow && !s.IsAdmin(r.Context(), "", email) {
		httpx.WriteJSON(w, 403, map[string]string{"error": "email is not an authorized administrator"})
		return
	}

	ctx := r.Context()
	docRef := s.fs.Collection(otpCollection).Doc(HmacEmail(s.cfg.HMACSecret, email))
	snap, err := docRef.Get(ctx)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			httpx.WriteJSON(w, 401, map[string]string{"error": "invalid or expired code"})
			return
		}
		log.Printf("otp: read failed: %v", err)
		httpx.WriteJSON(w, 500, map[string]string{"error": "could not verify code"})
		return
	}
	var d otpDoc
	if err := snap.DataTo(&d); err != nil {
		httpx.WriteJSON(w, 500, map[string]string{"error": "could not verify code"})
		return
	}
	if d.Used || time.Now().UTC().After(d.ExpiresAt) {
		httpx.WriteJSON(w, 401, map[string]string{"error": "invalid or expired code"})
		return
	}
	if d.Attempts >= otpMaxAttempts {
		httpx.WriteJSON(w, 401, map[string]string{"error": "too many attempts; request a new code"})
		return
	}
	if subtle.ConstantTimeCompare([]byte(hmacCode(s.cfg.HMACSecret, email, code)), []byte(d.CodeHash)) != 1 {
		_, _ = docRef.Update(ctx, []firestore.Update{{Path: "attempts", Value: firestore.Increment(1)}})
		httpx.WriteJSON(w, 401, map[string]string{"error": "invalid or expired code"})
		return
	}

	// Correct code: burn it (single use) before minting the token.
	if _, err := docRef.Update(ctx, []firestore.Update{{Path: "used", Value: true}}); err != nil {
		log.Printf("otp: mark-used failed: %v", err)
	}

	uid, err := s.getOrCreateAuthUser(ctx, email)
	if err != nil {
		log.Printf("otp: user resolve failed: %v", err)
		httpx.WriteJSON(w, 500, map[string]string{"error": "could not resolve user"})
		return
	}
	token, err := s.fbAuth.CustomToken(ctx, uid)
	if err != nil {
		log.Printf("otp: custom token failed: %v", err)
		httpx.WriteJSON(w, 500, map[string]string{"error": "could not mint token"})
		return
	}
	httpx.WriteJSON(w, 200, verifyCodeResponse{CustomToken: token})
}

// getOrCreateAuthUser returns the Firebase uid for an email, creating the user
// (email marked verified) on first sign-in. Keeping the email on the user record
// ensures the resulting ID Token carries the email claim that Middleware
// uses for the domain check and that auto-link relies on.
func (s *Service) getOrCreateAuthUser(ctx context.Context, email string) (string, error) {
	u, err := s.fbAuth.GetUserByEmail(ctx, email)
	if err == nil {
		return u.UID, nil
	}
	if !fbauth.IsUserNotFound(err) {
		return "", err
	}
	created, err := s.fbAuth.CreateUser(ctx, (&fbauth.UserToCreate{}).Email(email).EmailVerified(true))
	if err != nil {
		return "", err
	}
	return created.UID, nil
}
