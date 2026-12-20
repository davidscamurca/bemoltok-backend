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

	"github.com/bemol/bmltok-api/internal/auth"
)

func TestLoadDirectoryAndTryAutoLink(t *testing.T) {
	const secret = "test-hmac-secret"
	emailRaw := "  Alice@Bemol.COM.br "

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("alice@bemol.com.br"))
	wantHash := hex.EncodeToString(mac.Sum(nil))

	if got := auth.HmacEmail(secret, emailRaw); got != wantHash {
		t.Fatalf("HmacEmail=%q, want %q", got, wantHash)
	}

	dirFile := filepath.Join(t.TempDir(), "email_cli.hashed.csv")
	content := "\nmalformed-line\n;missing-hash\nmissing-id;\n" + wantHash + ";12345\n"
	if err := os.WriteFile(dirFile, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	dir, err := loadDirectory(dirFile)
	if err != nil {
		t.Fatalf("loadDirectory: %v", err)
	}
	if len(dir) != 1 || dir[wantHash] != "12345" {
		t.Fatalf("unexpected directory map: %+v", dir)
	}
	if _, err := loadDirectory(filepath.Join(t.TempDir(), "missing.csv")); err == nil {
		t.Fatal("expected error for missing directory file")
	}

	srv := newDegradedContractServer(t, false)
	if _, ok := srv.tryAutoLink(context.Background(), "u1", "a@bemol.com.br"); ok {
		t.Fatal("expected tryAutoLink false when directory empty")
	}
	srv.directory = map[string]string{wantHash: "MISSING_ID"}
	srv.directoryHMACSecret = secret
	if _, ok := srv.tryAutoLink(context.Background(), "u1", emailRaw); ok {
		t.Fatal("expected tryAutoLink false when client id not in index")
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
