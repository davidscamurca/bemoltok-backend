package events

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bemol/bmltok-api/internal/auth"
)

func TestUserBucketAndEventIDCharacterization(t *testing.T) {
	b1 := UserBucket("user-1", "exp-a")
	b2 := UserBucket("user-1", "exp-a")
	if b1 != b2 {
		t.Fatalf("UserBucket not deterministic: %v vs %v", b1, b2)
	}
	if b1 < 0 || b1 >= 1 {
		t.Fatalf("UserBucket out of [0,1): %v", b1)
	}
	if UserBucket("user-1", "exp-a") == UserBucket("user-2", "exp-a") {
		t.Fatal("expected distinct buckets for distinct users")
	}

	explicit := EventID("u1", EventInput{EventID: "uuid-123", ProductID: "P1", Kind: "view", At: "2026-01-01T00:00:00Z"})
	if explicit != "uuid-123" {
		t.Fatalf("got %q, want uuid-123", explicit)
	}

	ev := EventInput{ProductID: "P1", Kind: "like", At: "2026-01-01T00:00:00Z"}
	h1 := EventID("u1", ev)
	h2 := EventID("u1", ev)
	if h1 != h2 || len(h1) != 32 {
		t.Fatalf("unexpected deterministic EventID: %q vs %q (len=%d)", h1, h2, len(h1))
	}
	if h1 == EventID("u2", ev) {
		t.Fatal("expected distinct EventID for different uid")
	}
}

func TestEventsHandlersDegradedAndValidation(t *testing.T) {
	authSvc := auth.NewService(nil, nil, nil, auth.Config{AuthRequired: false})
	svc := NewService(nil, nil, nil, authSvc)

	// POST /events degraded -> 503
	req := httptest.NewRequest(http.MethodPost, "/events", strings.NewReader(`{"events":[]}`))
	req.Header.Set("X-User-Id", "u1")
	rec := httptest.NewRecorder()
	svc.HandleEvents(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("POST /events degraded: got %d, want 503", rec.Code)
	}

	// GET /events -> 405
	rec = httptest.NewRecorder()
	svc.HandleEvents(rec, httptest.NewRequest(http.MethodGet, "/events", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /events: got %d, want 405", rec.Code)
	}

	// POST /clickout degraded -> 503
	req = httptest.NewRequest(http.MethodPost, "/clickout", strings.NewReader(`{"product_id":"P1"}`))
	req.Header.Set("X-User-Id", "u1")
	rec = httptest.NewRecorder()
	svc.HandleClickout(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("POST /clickout degraded: got %d, want 503", rec.Code)
	}

	// GET /trends degraded -> 200 empty trends
	rec = httptest.NewRecorder()
	svc.HandleTrends(rec, httptest.NewRequest(http.MethodGet, "/trends", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"trends":[]`) {
		t.Fatalf("GET /trends degraded: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// GET /experiments legacy ?user_id= degraded -> 200 empty experiments
	rec = httptest.NewRecorder()
	svc.HandleExperiments(rec, httptest.NewRequest(http.MethodGet, "/experiments?user_id=u1", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"experiments":[]`) {
		t.Fatalf("GET /experiments legacy: code=%d body=%s", rec.Code, rec.Body.String())
	}
}
