package auth

import (
	_ "embed"
	"log"
	"net/http"
	"strings"

	"github.com/bemol/bmltok-api/internal/httpx"
)

// magiclink.html is the branded email body; {{link}} is replaced with the
// Firebase sign-in link at send time. Embedded at build time.
//
//go:embed magiclink.html
var magicLinkHTML string

type sendLinkRequest struct {
	Email string `json:"email"`
}

// HandleSendLink generates a Firebase email sign-in link and emails it via
// SendGrid from a @bemol.com.br sender. Public (pre-login) endpoint: it does
// its own domain validation and rate limiting. Always answers 204 on the happy
// path so it never reveals whether an email is registered.
func (s *Service) HandleSendLink(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpx.WriteJSON(w, 405, map[string]string{"error": "method not allowed"})
		return
	}
	if s.mailer == nil || s.fbAuth == nil {
		httpx.WriteJSON(w, 503, map[string]string{"error": "email sending not configured"})
		return
	}

	// App-key gate: when SEND_LINK_APP_KEY is set, the caller (the app) must
	// present a matching X-App-Key header. When unset, stays open (rollout-safe).
	if !s.mailer.AuthorizeAppKey(r) {
		httpx.WriteJSON(w, 401, map[string]string{"error": "unauthorized"})
		return
	}

	var req sendLinkRequest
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

	ip := httpx.ClientIP(r)
	if !s.mailer.AllowRate(email, ip) {
		httpx.WriteJSON(w, 429, map[string]string{"error": "too many requests; try again shortly"})
		return
	}

	link, err := s.fbAuth.EmailSignInLink(r.Context(), email, s.mailer.acs)
	if err != nil {
		log.Printf("send-link: generate failed: %v", err)
		httpx.WriteJSON(w, 500, map[string]string{"error": "could not generate link"})
		return
	}

	html := strings.ReplaceAll(magicLinkHTML, "{{link}}", link)
	if err := s.mailer.SendHTML(email, s.mailer.subject, html); err != nil {
		log.Printf("send-link: sendgrid failed: %v", err)
		httpx.WriteJSON(w, 502, map[string]string{"error": "could not send email"})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
