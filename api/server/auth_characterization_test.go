package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bemol/bmltok-api/internal/auth"
)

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
			req = req.WithContext(auth.WithIdentity(req.Context(), "u1", ""))
			rec := httptest.NewRecorder()
			srv.handlePosts(rec, req)
			if rec.Code != tc.wantCode {
				t.Fatalf("%s: got %d, want %d (body=%s)", tc.name, rec.Code, tc.wantCode, rec.Body.String())
			}
		})
	}

	req := httptest.NewRequest(http.MethodGet, "/posts", nil)
	rec := httptest.NewRecorder()
	srv.handlePosts(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /posts without uid: got %d, want 401", rec.Code)
	}
	req = httptest.NewRequest(http.MethodDelete, "/posts", nil)
	req = req.WithContext(auth.WithIdentity(req.Context(), "u1", ""))
	rec = httptest.NewRecorder()
	srv.handlePosts(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("DELETE /posts: got %d, want 405", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/posts/", nil)
	req = req.WithContext(auth.WithIdentity(req.Context(), "u1", ""))
	rec = httptest.NewRecorder()
	srv.handlePostsSub(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET /posts/: got %d, want 404", rec.Code)
	}
	req = httptest.NewRequest(http.MethodGet, "/posts/p1/complete", nil)
	req = req.WithContext(auth.WithIdentity(req.Context(), "u1", ""))
	rec = httptest.NewRecorder()
	srv.handlePostsSub(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /posts/p1/complete: got %d, want 405", rec.Code)
	}
}
