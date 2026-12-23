package auth

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"os"
	"sync"
	"time"

	fbauth "firebase.google.com/go/v4/auth"

	"github.com/bemol/bmltok-api/internal/httpx"
)

// MailerConfig configures the SendGrid email sender, app-key gate and Magic Link ActionCodeSettings.
type MailerConfig struct {
	APIKey   string
	From     string
	FromName string
	Subject  string
	AppKey   string
	ACS      *fbauth.ActionCodeSettings
}

// Mailer holds SendGrid credentials, the Magic Link ActionCodeSettings, and a
// single shared rate limiter used by Magic Link, OTP app, and OTP admin flows.
type Mailer struct {
	apiKey   string
	from     string
	fromName string
	subject  string
	appKey   string // when set, callers must send a matching X-App-Key header
	acs      *fbauth.ActionCodeSettings
	limiter  *rateLimiter
	client   *http.Client
}

// NewMailer constructs a Mailer from cfg. Returns nil if cfg.APIKey is empty.
func NewMailer(cfg MailerConfig) *Mailer {
	if cfg.APIKey == "" {
		return nil
	}
	return &Mailer{
		apiKey:   cfg.APIKey,
		from:     cfg.From,
		fromName: cfg.FromName,
		subject:  cfg.Subject,
		appKey:   cfg.AppKey,
		acs:      cfg.ACS,
		limiter: &rateLimiter{
			perEmail:      make(map[string]time.Time),
			perIP:         make(map[string][]time.Time),
			emailInterval: 60 * time.Second,
			ipMax:         10,
			ipWindow:      time.Hour,
		},
		client: &http.Client{Timeout: 10 * time.Second},
	}
}

// NewMailerFromEnv constructs a Mailer using the existing environment variables.
// Returns nil when SENDGRID_API_KEY is unset.
func NewMailerFromEnv() *Mailer {
	apiKey := os.Getenv("SENDGRID_API_KEY")
	if apiKey == "" {
		return nil
	}
	// ActionCodeSettings must stay identical to the app's lib/core/env.dart.
	acs := &fbauth.ActionCodeSettings{
		URL:                   httpx.EnvOr("AUTH_CONTINUE_URL", "https://bemoltok-dev.firebaseapp.com/finishSignIn"),
		HandleCodeInApp:       true,
		IOSBundleID:           httpx.EnvOr("AUTH_IOS_BUNDLE", "com.davidcamurca.bemoltok"),
		AndroidPackageName:    httpx.EnvOr("AUTH_ANDROID_PACKAGE", "com.example.bemoltok"),
		AndroidInstallApp:     true,
		AndroidMinimumVersion: "1",
	}
	return NewMailer(MailerConfig{
		APIKey:   apiKey,
		From:     httpx.EnvOr("SENDGRID_FROM", "inteligenciadenegocios@bemol.com.br"),
		FromName: httpx.EnvOr("SENDGRID_FROM_NAME", "BemolTok"),
		Subject:  httpx.EnvOr("SENDGRID_SUBJECT", "Seu acesso ao BemolTok"),
		AppKey:   os.Getenv("SEND_LINK_APP_KEY"),
		ACS:      acs,
	})
}

// From returns the configured sender email address.
func (m *Mailer) From() string {
	return m.from
}

// AuthorizeAppKey returns true when the request carries the correct X-App-Key,
// or when no app key is configured (open mode). Constant-time compare avoids
// timing leaks. Shared by /auth/send-link and the OTP endpoints.
func (m *Mailer) AuthorizeAppKey(r *http.Request) bool {
	if m.appKey == "" {
		return true
	}
	return subtle.ConstantTimeCompare([]byte(r.Header.Get("X-App-Key")), []byte(m.appKey)) == 1
}

// AllowRate checks and records a send attempt against the shared per-email and per-IP limiter.
func (m *Mailer) AllowRate(email, ip string) bool {
	return m.limiter.allow(email, ip)
}

// SendHTML posts an HTML email to the SendGrid v3 API. Uses the stdlib HTTP
// client to avoid pulling in the SendGrid SDK. Shared by magic link and OTP.
func (m *Mailer) SendHTML(toEmail, subject, html string) error {
	body := map[string]interface{}{
		"personalizations": []map[string]interface{}{
			{"to": []map[string]string{{"email": toEmail}}},
		},
		"from":    map[string]string{"email": m.from, "name": m.fromName},
		"subject": subject,
		"content": []map[string]string{
			{"type": "text/html", "value": html},
		},
	}
	buf, err := json.Marshal(body)
	if err != nil {
		return err
	}
	httpReq, err := http.NewRequest(http.MethodPost, "https://api.sendgrid.com/v3/mail/send", bytes.NewReader(buf))
	if err != nil {
		return err
	}
	httpReq.Header.Set("Authorization", "Bearer "+m.apiKey)
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := m.client.Do(httpReq)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return &sendgridError{status: resp.StatusCode}
	}
	return nil
}

type sendgridError struct{ status int }

func (e *sendgridError) Error() string {
	return "sendgrid responded with status " + http.StatusText(e.status)
}

// rateLimiter throttles by email (min interval between sends) and by IP
// (max sends per rolling window).
//
// Multi-instance note (Cloud Run): state is held in-memory per instance, so
// effective limits multiply by active instance count (currently maxScale=3 for
// bemoltok-bff) and reset on cold starts. This is acceptable for the current
// corporate pilot scale; evolve to Redis/Memorystore, Firestore TTL counters,
// or Cloud Armor if max-instances grows beyond pilot scale or traffic becomes
// public outside the corporate domain.
type rateLimiter struct {
	mu            sync.Mutex
	perEmail      map[string]time.Time
	perIP         map[string][]time.Time
	emailInterval time.Duration
	ipMax         int
	ipWindow      time.Duration
}

func (rl *rateLimiter) allow(email, ip string) bool {
	now := time.Now()
	rl.mu.Lock()
	defer rl.mu.Unlock()

	if last, ok := rl.perEmail[email]; ok && now.Sub(last) < rl.emailInterval {
		return false
	}

	// Prune timestamps outside the window for this IP, then enforce the cap.
	cutoff := now.Add(-rl.ipWindow)
	kept := rl.perIP[ip][:0]
	for _, t := range rl.perIP[ip] {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= rl.ipMax {
		rl.perIP[ip] = kept
		return false
	}

	rl.perEmail[email] = now
	rl.perIP[ip] = append(kept, now)
	return true
}
