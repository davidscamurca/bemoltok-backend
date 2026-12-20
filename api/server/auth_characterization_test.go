package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
		if got := emailInDomain(tc.email, tc.domain); got != tc.want {
			t.Errorf("emailInDomain(%q, %q) = %v, want %v", tc.email, tc.domain, got, tc.want)
		}
	}
}

func TestAuthorizeAppKey(t *testing.T) {
	openSvc := &sendLinkService{appKey: ""}
	if !openSvc.authorizeAppKey(httptest.NewRequest(http.MethodPost, "/", nil)) {
		t.Fatal("expected open mode when appKey is empty")
	}

	guardedSvc := &sendLinkService{appKey: "s3cr3t"}
	reqNoHdr := httptest.NewRequest(http.MethodPost, "/", nil)
	if guardedSvc.authorizeAppKey(reqNoHdr) {
		t.Fatal("expected missing X-App-Key to be rejected")
	}
	reqBad := httptest.NewRequest(http.MethodPost, "/", nil)
	reqBad.Header.Set("X-App-Key", "wrong")
	if guardedSvc.authorizeAppKey(reqBad) {
		t.Fatal("expected wrong X-App-Key to be rejected")
	}
	reqOK := httptest.NewRequest(http.MethodPost, "/", nil)
	reqOK.Header.Set("X-App-Key", "s3cr3t")
	if !guardedSvc.authorizeAppKey(reqOK) {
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

	// First send allowed; immediate repeat for same email blocked.
	if !rl.allow("u0@bemol.com.br", "10.0.0.1") {
		t.Fatal("first request should be allowed")
	}
	if rl.allow("u0@bemol.com.br", "10.0.0.1") {
		t.Fatal("repeat for same email within 60s should be blocked")
	}

	// Remaining 9 distinct emails from same IP allowed (total 10).
	for i := 1; i < 10; i++ {
		email := "u" + string(rune('0'+i)) + "@bemol.com.br"
		if !rl.allow(email, "10.0.0.1") {
			t.Fatalf("request %d for IP 10.0.0.1 should be allowed", i+1)
		}
	}

	// 11th request from same IP blocked.
	if rl.allow("u10@bemol.com.br", "10.0.0.1") {
		t.Fatal("11th request from same IP should be blocked")
	}

	// Different IP allowed.
	if !rl.allow("u10@bemol.com.br", "10.0.0.2") {
		t.Fatal("request from different IP should be allowed")
	}
}

func TestClientIP(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("X-Forwarded-For", "203.0.113.5")
	if got := clientIP(req); got != "203.0.113.5" {
		t.Fatalf("single XFF: got %q", got)
	}

	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("X-Forwarded-For", " 198.51.100.1 , 10.0.0.1 ")
	if got := clientIP(req); got != "198.51.100.1" {
		t.Fatalf("multi XFF: got %q", got)
	}

	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "192.0.2.9:44321"
	if got := clientIP(req); got != "192.0.2.9" {
		t.Fatalf("RemoteAddr with port: got %q", got)
	}

	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "192.0.2.9"
	if got := clientIP(req); got != "192.0.2.9" {
		t.Fatalf("RemoteAddr without port: got %q", got)
	}
}

func TestHMACDirectoryAndOTPHelpers(t *testing.T) {
	const secret = "test-hmac-secret"
	emailRaw := "  Alice@Bemol.COM.br "

	// Must match tools/hashdir byte-for-byte: HMAC-SHA256(secret, lower(trim(email))).
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("alice@bemol.com.br"))
	wantHash := hex.EncodeToString(mac.Sum(nil))

	gotHash := hmacEmail(secret, emailRaw)
	if gotHash != wantHash {
		t.Fatalf("hmacEmail=%q, want %q", gotHash, wantHash)
	}

	// loadDirectory parses email_hmac;id_cliente and skips blank/malformed lines.
	dirFile := filepath.Join(t.TempDir(), "email_cli.hashed.csv")
	content := "\nmalformed-line\n;missing-hash\nmissing-id;\n" + gotHash + ";12345\n"
	if err := os.WriteFile(dirFile, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	dir, err := loadDirectory(dirFile)
	if err != nil {
		t.Fatalf("loadDirectory: %v", err)
	}
	if len(dir) != 1 || dir[gotHash] != "12345" {
		t.Fatalf("unexpected directory map: %+v", dir)
	}
	if _, err := loadDirectory(filepath.Join(t.TempDir(), "missing.csv")); err == nil {
		t.Fatal("expected error for missing directory file")
	}

	// hmacCode binds normalized email and code with "otp:" prefix.
	macOTP := hmac.New(sha256.New, []byte(secret))
	macOTP.Write([]byte("otp:alice@bemol.com.br:042199"))
	wantOTP := hex.EncodeToString(macOTP.Sum(nil))
	if got := hmacCode(secret, emailRaw, "042199"); got != wantOTP {
		t.Fatalf("hmacCode=%q, want %q", got, wantOTP)
	}

	// generateOTP returns exactly 6 ASCII digits.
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

	// tryAutoLink guards when directory/secret/email missing or id not in index.
	srv := newDegradedContractServer(t, false)
	if _, ok := srv.tryAutoLink(context.Background(), "u1", "a@bemol.com.br"); ok {
		t.Fatal("expected tryAutoLink false when directory empty")
	}
	srv.directory = map[string]string{gotHash: "MISSING_ID"}
	srv.directoryHMACSecret = secret
	if _, ok := srv.tryAutoLink(context.Background(), "u1", emailRaw); ok {
		t.Fatal("expected tryAutoLink false when client id not in index")
	}
}

func TestAuthMiddlewareAndIdentify(t *testing.T) {
	// authRequired=true rejects missing Authorization header.
	srv := &Server{authRequired: true}
	called := false
	h := srv.authMiddleware(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	})
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusUnauthorized || called {
		t.Fatalf("authRequired=true missing token: code=%d called=%v", rec.Code, called)
	}

	// authRequired=false passes through and identify uses X-User-Id fallback.
	srv.authRequired = false
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("X-User-Id", "legacy-u1")
	var gotID string
	var gotOK bool
	h = srv.authMiddleware(func(w http.ResponseWriter, r *http.Request) {
		gotID, gotOK = srv.identify(r)
		w.WriteHeader(http.StatusOK)
	})
	rec = httptest.NewRecorder()
	h(rec, req)
	if rec.Code != http.StatusOK || !gotOK || gotID != "legacy-u1" {
		t.Fatalf("legacy identify: code=%d id=%q ok=%v", rec.Code, gotID, gotOK)
	}

	// Bearer token with fb == nil returns 503.
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer some-token")
	rec = httptest.NewRecorder()
	h(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("Bearer fb==nil: got %d, want 503", rec.Code)
	}
}

func TestCreatePostSynchronousValidations(t *testing.T) {
	// Non-nil &ugcService{} lets handlePosts reach createPost validations before touching GCS/Firestore.
	srv := &Server{ugc: &ugcService{}}

	longCaption := strings.Repeat("ã", 501)
	cases := []struct {
		name     string
		body     string
		wantCode int
	}{
		{"empty product_id", `{"product_id":" ","type":"photos","items":[{"content_type":"image/jpeg"},{"content_type":"image/jpeg"},{"content_type":"image/jpeg"}]}`, 400},
		{"caption > 500 runes", `{"product_id":"P1","type":"photos","caption":"` + longCaption + `","items":[{"content_type":"image/jpeg"},{"content_type":"image/jpeg"},{"content_type":"image/jpeg"}]}`, 400},
		{"invalid type", `{"product_id":"P1","type":"gif","items":[{"content_type":"image/gif"}]}`, 400},
		{"photos too few (2)", `{"product_id":"P1","type":"photos","items":[{"content_type":"image/jpeg"},{"content_type":"image/jpeg"}]}`, 400},
		{"photos too many (6)", `{"product_id":"P1","type":"photos","items":[{"content_type":"image/jpeg"},{"content_type":"image/jpeg"},{"content_type":"image/jpeg"},{"content_type":"image/jpeg"},{"content_type":"image/jpeg"},{"content_type":"image/jpeg"}]}`, 400},
		{"video 0 items", `{"product_id":"P1","type":"video","items":[]}`, 400},
		{"video 2 items", `{"product_id":"P1","type":"video","items":[{"content_type":"video/mp4"},{"content_type":"video/mp4"}]}`, 400},
		{"unsupported photo mime", `{"product_id":"P1","type":"photos","items":[{"content_type":"image/bmp"},{"content_type":"image/jpeg"},{"content_type":"image/jpeg"}]}`, 415},
		{"unsupported video mime", `{"product_id":"P1","type":"video","items":[{"content_type":"video/avi"}]}`, 415},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/posts", strings.NewReader(tc.body))
			req = req.WithContext(context.WithValue(req.Context(), uidKey, "u1"))
			rec := httptest.NewRecorder()
			srv.handlePosts(rec, req)
			if rec.Code != tc.wantCode {
				t.Fatalf("%s: got %d, want %d (body=%s)", tc.name, rec.Code, tc.wantCode, rec.Body.String())
			}
		})
	}

	// handlePosts auth & method guards.
	req := httptest.NewRequest(http.MethodGet, "/posts", nil)
	rec := httptest.NewRecorder()
	srv.handlePosts(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /posts without uid: got %d, want 401", rec.Code)
	}
	req = httptest.NewRequest(http.MethodDelete, "/posts", nil)
	req = req.WithContext(context.WithValue(req.Context(), uidKey, "u1"))
	rec = httptest.NewRecorder()
	srv.handlePosts(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("DELETE /posts: got %d, want 405", rec.Code)
	}

	// handlePostsSub guards.
	req = httptest.NewRequest(http.MethodGet, "/posts/", nil)
	req = req.WithContext(context.WithValue(req.Context(), uidKey, "u1"))
	rec = httptest.NewRecorder()
	srv.handlePostsSub(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET /posts/: got %d, want 404", rec.Code)
	}
	req = httptest.NewRequest(http.MethodGet, "/posts/p1/complete", nil)
	req = req.WithContext(context.WithValue(req.Context(), uidKey, "u1"))
	rec = httptest.NewRecorder()
	srv.handlePostsSub(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /posts/p1/complete: got %d, want 405", rec.Code)
	}
}

func TestEnvOrHelper(t *testing.T) {
	const k = "BMLTOK_TEST_ENV_OR_KEY"
	t.Setenv(k, "")
	if got := envOr(k, "fallback"); got != "fallback" {
		t.Fatalf("got %q, want fallback", got)
	}
	t.Setenv(k, "custom")
	if got := envOr(k, "fallback"); got != "custom" {
		t.Fatalf("got %q, want custom", got)
	}
}
