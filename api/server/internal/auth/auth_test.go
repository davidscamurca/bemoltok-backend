package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestEmailInDomain(t *testing.T) {
	cases := []struct {
		email  string
		domain string
		want   bool
	}{
		{"user@bemol.com.br", "bemol.com.br", true},
		{"USER@BEMOL.COM.BR", "bemol.com.br", true},
		{"user@sub.bemol.com.br", "bemol.com.br", false},
		{"user@other.com", "bemol.com.br", false},
		{"no-at-sign", "bemol.com.br", false},
		{"", "bemol.com.br", false},
	}
	for _, tc := range cases {
		if got := EmailInDomain(tc.email, tc.domain); got != tc.want {
			t.Errorf("EmailInDomain(%q, %q) = %v, want %v", tc.email, tc.domain, got, tc.want)
		}
	}
}

func TestAuthorizeAppKey(t *testing.T) {
	openSvc := &Mailer{appKey: ""}
	if !openSvc.AuthorizeAppKey(httptest.NewRequest(http.MethodPost, "/", nil)) {
		t.Fatal("expected open mode when appKey is empty")
	}

	guardedSvc := &Mailer{appKey: "s3cr3t"}
	reqNoHdr := httptest.NewRequest(http.MethodPost, "/", nil)
	if guardedSvc.AuthorizeAppKey(reqNoHdr) {
		t.Fatal("expected missing X-App-Key to be rejected")
	}
	reqBad := httptest.NewRequest(http.MethodPost, "/", nil)
	reqBad.Header.Set("X-App-Key", "wrong")
	if guardedSvc.AuthorizeAppKey(reqBad) {
		t.Fatal("expected wrong X-App-Key to be rejected")
	}
	reqOK := httptest.NewRequest(http.MethodPost, "/", nil)
	reqOK.Header.Set("X-App-Key", "s3cr3t")
	if !guardedSvc.AuthorizeAppKey(reqOK) {
		t.Fatal("expected matching X-App-Key to pass")
	}
}

func TestRateLimiterAllow(t *testing.T) {
	rl := &rateLimiter{
		perEmail:      make(map[string]time.Time),
		perIP:         make(map[string][]time.Time),
		emailInterval: 60 * time.Second,
		ipMax:         10,
		ipWindow:      time.Hour,
	}

	if !rl.allow("u0@bemol.com.br", "10.0.0.1") {
		t.Fatal("first request should be allowed")
	}
	if rl.allow("u0@bemol.com.br", "10.0.0.1") {
		t.Fatal("repeat for same email within 60s should be blocked")
	}

	for i := 1; i < 10; i++ {
		email := "u" + string(rune('0'+i)) + "@bemol.com.br"
		if !rl.allow(email, "10.0.0.1") {
			t.Fatalf("request %d for IP 10.0.0.1 should be allowed", i+1)
		}
	}

	if rl.allow("u10@bemol.com.br", "10.0.0.1") {
		t.Fatal("11th request from same IP should be blocked")
	}
	if !rl.allow("u10@bemol.com.br", "10.0.0.2") {
		t.Fatal("request from different IP should be allowed")
	}
}

func TestHmacEmailAndOTPHelpers(t *testing.T) {
	const secret = "test-hmac-secret"
	emailRaw := "  Alice@Bemol.COM.br "

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("alice@bemol.com.br"))
	wantHash := hex.EncodeToString(mac.Sum(nil))

	if gotHash := HmacEmail(secret, emailRaw); gotHash != wantHash {
		t.Fatalf("HmacEmail=%q, want %q", gotHash, wantHash)
	}

	macOTP := hmac.New(sha256.New, []byte(secret))
	macOTP.Write([]byte("otp:alice@bemol.com.br:042199"))
	wantOTP := hex.EncodeToString(macOTP.Sum(nil))
	if got := hmacCode(secret, emailRaw, "042199"); got != wantOTP {
		t.Fatalf("hmacCode=%q, want %q", got, wantOTP)
	}

	code, err := generateOTP()
	if err != nil {
		t.Fatalf("generateOTP: %v", err)
	}
	if len(code) != 6 {
		t.Fatalf("otp length=%d, want 6 (%q)", len(code), code)
	}
	for _, r := range code {
		if r < '0' || r > '9' {
			t.Fatalf("otp contains non-digit: %q", code)
		}
	}
}

func TestMiddlewareAndIdentify(t *testing.T) {
	svc := NewService(nil, nil, nil, Config{AuthRequired: true})
	called := false
	h := svc.Middleware(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	})
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusUnauthorized || called {
		t.Fatalf("authRequired=true missing token: code=%d called=%v", rec.Code, called)
	}

	svc = NewService(nil, nil, nil, Config{AuthRequired: false})
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("X-User-Id", "legacy-u1")
	var gotID string
	var gotOK bool
	h = svc.Middleware(func(w http.ResponseWriter, r *http.Request) {
		gotID, gotOK = svc.Identify(r)
		w.WriteHeader(http.StatusOK)
	})
	rec = httptest.NewRecorder()
	h(rec, req)
	if rec.Code != http.StatusOK || !gotOK || gotID != "legacy-u1" {
		t.Fatalf("legacy identify: code=%d id=%q ok=%v", rec.Code, gotID, gotOK)
	}

	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer some-token")
	rec = httptest.NewRecorder()
	h(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("Bearer fb==nil: got %d, want 503", rec.Code)
	}

	// WithIdentity roundtrip.
	ctx := WithIdentity(context.Background(), "u-42", "u42@bemol.com.br")
	if uid, ok := UIDFromContext(ctx); !ok || uid != "u-42" {
		t.Fatalf("UIDFromContext=%q,%v", uid, ok)
	}
	if email := EmailFromContext(ctx); email != "u42@bemol.com.br" {
		t.Fatalf("EmailFromContext=%q", email)
	}
}

func TestAdminAuthorizationMiddleware(t *testing.T) {
	os.Setenv("ADMIN_EMAILS", "admin@bemol.com.br,superuser@bemol.com.br")
	os.Setenv("ADMIN_UIDS", "admin-uid-123")
	defer os.Unsetenv("ADMIN_EMAILS")
	defer os.Unsetenv("ADMIN_UIDS")

	svc := NewService(nil, nil, nil, Config{AdminToken: "valid-admin-secret"})

	handlerCalled := false
	dummyHandler := func(w http.ResponseWriter, r *http.Request) {
		handlerCalled = true
		w.WriteHeader(http.StatusOK)
	}
	protected := svc.RequireAdmin(dummyHandler)

	// 1. Missing auth -> 401
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/admin/recommender/configs", nil)
	protected(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("Expected 401 for unauthenticated request, got %d", w.Code)
	}

	// 2. Token header for automation/CI (X-Admin-Token)
	handlerCalled = false
	w = httptest.NewRecorder()
	r = httptest.NewRequest("GET", "/admin/recommender/configs", nil)
	r.Header.Set("X-Admin-Token", "valid-admin-secret")
	protected(w, r)
	if w.Code != http.StatusOK || !handlerCalled {
		t.Errorf("Expected 200 for valid X-Admin-Token, got %d", w.Code)
	}

	// 3. Invalid X-Admin-Token -> 401
	handlerCalled = false
	w = httptest.NewRecorder()
	r = httptest.NewRequest("GET", "/admin/recommender/configs", nil)
	r.Header.Set("X-Admin-Token", "wrong-secret")
	protected(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("Expected 401 for invalid X-Admin-Token, got %d", w.Code)
	}

	// 3b. Empty X-Admin-Token -> 401
	w = httptest.NewRecorder()
	r = httptest.NewRequest("GET", "/admin/recommender/configs", nil)
	r.Header.Set("X-Admin-Token", "")
	protected(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("Expected 401 for empty X-Admin-Token, got %d", w.Code)
	}

	// 4. Test IsAdmin check for allowlisted emails and non-admins
	ctx := context.Background()
	if !svc.IsAdmin(ctx, "any-uid", "admin@bemol.com.br") {
		t.Errorf("Expected admin@bemol.com.br to be recognized as admin")
	}
	if !svc.IsAdmin(ctx, "admin-uid-123", "random@bemol.com.br") {
		t.Errorf("Expected admin-uid-123 to be recognized as admin")
	}
	if svc.IsAdmin(ctx, "regular-uid", "regular.user@bemol.com.br") {
		t.Errorf("Regular user without admin role should NOT be admin")
	}

	// 5. CORS OPTIONS request should return 204 with allowlisted origin and Vary: Origin
	w = httptest.NewRecorder()
	r = httptest.NewRequest("OPTIONS", "/admin/recommender/configs", nil)
	r.Header.Set("Origin", "https://bemoltok-admin-dev.web.app")
	protected(w, r)
	if w.Code != http.StatusNoContent {
		t.Errorf("Expected 204 for OPTIONS preflight, got %d", w.Code)
	}
	if got := w.Header().Get("Access-Control-Allow-Origin"); got != "https://bemoltok-admin-dev.web.app" {
		t.Errorf("Expected allowlisted origin, got %q", got)
	}
	if got := w.Header().Get("Vary"); got != "Origin" {
		t.Errorf("Expected Vary: Origin, got %q", got)
	}

	// 6. CORS OPTIONS with disallowed origin (including localhost in prod default) omits ACAO
	w = httptest.NewRecorder()
	r = httptest.NewRequest("OPTIONS", "/admin/recommender/configs", nil)
	r.Header.Set("Origin", "http://localhost:5173")
	protected(w, r)
	if w.Code != http.StatusNoContent {
		t.Errorf("Expected 204 for OPTIONS preflight, got %d", w.Code)
	}
	if got := w.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("Expected localhost origin omitted in prod default, got %q", got)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSendGridErrorNeverLeaksAPIKey(t *testing.T) {
	const apiKey = "SG.super-secret-sendgrid-key-999"
	m := NewMailer(MailerConfig{APIKey: apiKey, From: "no-reply@bemol.com.br"})
	m.client = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusUnauthorized,
				Body:       io.NopCloser(strings.NewReader(`{"errors":[{"message":"invalid key ` + apiKey + `"}]}`)),
				Header:     make(http.Header),
			}, nil
		}),
	}
	err := m.SendHTML("u@bemol.com.br", "subj", "<p>hello</p>")
	if err == nil {
		t.Fatal("expected error on 401 from SendGrid")
	}
	if strings.Contains(err.Error(), apiKey) {
		t.Fatalf("SENDGRID_API_KEY leaked in error: %v", err)
	}
}
