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

func TestClientIP(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("X-Forwarded-For", "203.0.113.5")
	if got := ClientIP(req); got != "203.0.113.5" {
		t.Fatalf("single XFF=%q", got)
	}

	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("X-Forwarded-For", " 198.51.100.1 , 10.0.0.1 ")
	if got := ClientIP(req); got != "198.51.100.1" {
		t.Fatalf("multi XFF=%q", got)
	}

	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "192.0.2.9:44321"
	if got := ClientIP(req); got != "192.0.2.9" {
		t.Fatalf("RemoteAddr with port=%q", got)
	}

	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "192.0.2.9"
	if got := ClientIP(req); got != "192.0.2.9" {
		t.Fatalf("RemoteAddr without port=%q", got)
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
