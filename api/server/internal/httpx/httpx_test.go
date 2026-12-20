package httpx

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWriteJSON(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteJSON(rec, http.StatusCreated, map[string]string{"ok": "yes"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("status=%d, want 201", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("content-type=%q, want application/json", ct)
	}
	var got map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got["ok"] != "yes" {
		t.Fatalf("body=%v", got)
	}
}

func TestDecodeJSONBody(t *testing.T) {
	var dst map[string]string

	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"a":"b"}`))
	rec := httptest.NewRecorder()
	if !DecodeJSONBody(rec, req, &dst) || dst["a"] != "b" {
		t.Fatalf("valid JSON failed: code=%d dst=%v", rec.Code, dst)
	}

	req = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{invalid`))
	rec = httptest.NewRecorder()
	if DecodeJSONBody(rec, req, &dst) {
		t.Fatal("expected malformed JSON to return false")
	}
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("malformed JSON status=%d, want 400", rec.Code)
	}

	huge := `{"x":"` + strings.Repeat("a", MaxRequestBody+10) + `"}`
	req = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(huge))
	rec = httptest.NewRecorder()
	if DecodeJSONBody(rec, req, &dst) {
		t.Fatal("expected oversized JSON to return false")
	}
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized JSON status=%d, want 413", rec.Code)
	}
}

func TestDecodeOptionalJSONBody(t *testing.T) {
	var dst map[string]string

	// Empty body is allowed.
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	rec := httptest.NewRecorder()
	if !DecodeOptionalJSONBody(rec, req, &dst) {
		t.Fatalf("expected empty body to succeed, got code=%d", rec.Code)
	}

	// Valid JSON succeeds.
	req = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"change_reason":"ok"}`))
	rec = httptest.NewRecorder()
	if !DecodeOptionalJSONBody(rec, req, &dst) || dst["change_reason"] != "ok" {
		t.Fatalf("valid optional JSON failed: code=%d dst=%v", rec.Code, dst)
	}

	// Oversized body (> 1 MiB) -> 413.
	huge := `{"change_reason":"` + strings.Repeat("a", MaxRequestBody+10) + `"}`
	req = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(huge))
	rec = httptest.NewRecorder()
	if DecodeOptionalJSONBody(rec, req, &dst) {
		t.Fatal("expected oversized optional JSON to fail")
	}
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized optional JSON status=%d, want 413", rec.Code)
	}
}

func TestApplyCORSHeaders(t *testing.T) {
	rec := httptest.NewRecorder()
	ApplyCORSHeaders(rec)
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Fatalf("origin=%q, want *", got)
	}
	if got := rec.Header().Get("Access-Control-Allow-Methods"); got == "" {
		t.Fatal("expected Access-Control-Allow-Methods header")
	}
	if got := rec.Header().Get("Access-Control-Allow-Headers"); got == "" {
		t.Fatal("expected Access-Control-Allow-Headers header")
	}
}

func TestApplyAdminCORSHeadersAllowlist(t *testing.T) {
	t.Setenv("ADMIN_ALLOWED_ORIGINS", "")
	t.Setenv("ALLOW_LOCALHOST_CORS", "")

	// 1. Default production HTTPS origin is allowed.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/admin/recommender/configs", nil)
	req.Header.Set("Origin", "https://bemoltok-admin-dev.web.app")
	ApplyAdminCORSHeaders(rec, req, nil, false)
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://bemoltok-admin-dev.web.app" {
		t.Fatalf("prod origin: got %q, want https://bemoltok-admin-dev.web.app", got)
	}
	if got := rec.Header().Get("Vary"); got != "Origin" {
		t.Fatalf("Vary=%q, want Origin", got)
	}

	// 2. Unknown origin is rejected (header omitted, Vary: Origin still set).
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/admin/recommender/configs", nil)
	req.Header.Set("Origin", "https://evil.example.com")
	ApplyAdminCORSHeaders(rec, req, nil, false)
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("unknown origin should be omitted, got %q", got)
	}
	if got := rec.Header().Get("Vary"); got != "Origin" {
		t.Fatalf("Vary=%q, want Origin", got)
	}

	// 3. Localhost is BLOCKED by default (allowLocalhost=false).
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/admin/recommender/configs", nil)
	req.Header.Set("Origin", "http://localhost:5173")
	ApplyAdminCORSHeaders(rec, req, nil, false)
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("localhost should be blocked in prod default, got %q", got)
	}

	// 4. Localhost is allowed ONLY when allowLocalhost=true.
	for _, origin := range []string{"http://localhost:5173", "http://127.0.0.1:5173"} {
		rec = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodGet, "/admin/recommender/configs", nil)
		req.Header.Set("Origin", origin)
		ApplyAdminCORSHeaders(rec, req, nil, true)
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != origin {
			t.Fatalf("localhost origin %q with allowLocalhost=true: got %q", origin, got)
		}
	}

	// 5. Spoofed localhost domain must stay blocked even with allowLocalhost=true.
	for _, bad := range []string{"http://localhost.evil.com", "https://localhost:5173", "http://localhost@evil.com"} {
		rec = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodGet, "/admin/recommender/configs", nil)
		req.Header.Set("Origin", bad)
		ApplyAdminCORSHeaders(rec, req, nil, true)
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Fatalf("spoofed localhost %q must be rejected, got %q", bad, got)
		}
	}
}

func TestSecurityHeadersMiddleware(t *testing.T) {
	h := SecurityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options=%q, want nosniff", got)
	}
	if got := rec.Header().Get("X-Frame-Options"); got != "DENY" {
		t.Fatalf("X-Frame-Options=%q, want DENY", got)
	}
	if got := rec.Header().Get("Referrer-Policy"); got != "no-referrer" {
		t.Fatalf("Referrer-Policy=%q, want no-referrer", got)
	}
}

func TestClientIPProxyAware(t *testing.T) {
	SetTrustedProxyHops(-1)
	t.Cleanup(func() { SetTrustedProxyHops(-1) })
	t.Setenv("TRUSTED_PROXY_HOPS", "")

	// Default (1 hop — direct Cloud Run): single XFF returns that IP.
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "10.0.0.5:1234"
	req.Header.Set("X-Forwarded-For", "203.0.113.5")
	if got := ClientIP(req); got != "203.0.113.5" {
		t.Fatalf("single XFF=%q, want 203.0.113.5", got)
	}

	// Default (1 hop): forged left IP is ignored; rightmost (GFE-appended) IP is selected.
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "10.0.0.5:1234"
	req.Header.Set("X-Forwarded-For", " 1.2.3.4 , 198.51.100.1 , 203.0.113.99 ")
	if got := ClientIP(req); got != "203.0.113.99" {
		t.Fatalf("hops=1 spoofed XFF=%q, want 203.0.113.99", got)
	}

	// 2 hops (behind External LB): picks 2nd from right, ignoring forged left IP.
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "10.0.0.5:1234"
	req.Header.Set("X-Forwarded-For", "1.2.3.4, 203.0.113.42, 34.111.1.1")
	if got := ClientIPWithHops(req, 2); got != "203.0.113.42" {
		t.Fatalf("hops=2 spoofed XFF=%q, want 203.0.113.42", got)
	}

	// 2 hops with fewer than 2 XFF entries falls back to RemoteAddr.
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "192.0.2.9:44321"
	req.Header.Set("X-Forwarded-For", "1.2.3.4")
	if got := ClientIPWithHops(req, 2); got != "192.0.2.9" {
		t.Fatalf("hops=2 short XFF=%q, want RemoteAddr 192.0.2.9", got)
	}

	// 0 hops ignores XFF completely.
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "192.0.2.9:44321"
	req.Header.Set("X-Forwarded-For", "203.0.113.5")
	if got := ClientIPWithHops(req, 0); got != "192.0.2.9" {
		t.Fatalf("hops=0=%q, want RemoteAddr 192.0.2.9", got)
	}

	// Invalid IP in XFF falls back to RemoteAddr.
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "192.0.2.9"
	req.Header.Set("X-Forwarded-For", "not-an-ip")
	if got := ClientIP(req); got != "192.0.2.9" {
		t.Fatalf("invalid XFF=%q, want 192.0.2.9", got)
	}
}

func TestEnvOr(t *testing.T) {
	const k = "HTTPX_TEST_ENV_OR_KEY"
	t.Setenv(k, "")
	if got := EnvOr(k, "fallback"); got != "fallback" {
		t.Fatalf("got %q, want fallback", got)
	}
	t.Setenv(k, "custom")
	if got := EnvOr(k, "fallback"); got != "custom" {
		t.Fatalf("got %q, want custom", got)
	}
}
