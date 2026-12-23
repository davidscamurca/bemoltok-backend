package profile

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/bemol/bmltok-api/internal/auth"
	"github.com/bemol/bmltok-api/internal/catalog"
)

func TestAuthorDisplayLabel(t *testing.T) {
	if got := AuthorDisplayLabel("joao@bemol.com.br"); got != "joao" {
		t.Fatalf("got %q, want joao", got)
	}
	if got := AuthorDisplayLabel(""); got != "Utilizador" {
		t.Fatalf("got %q, want Utilizador", got)
	}
}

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
	dir, err := LoadDirectory(dirFile)
	if err != nil {
		t.Fatalf("LoadDirectory: %v", err)
	}
	if len(dir) != 1 || dir[wantHash] != "12345" {
		t.Fatalf("unexpected directory map: %+v", dir)
	}
	if _, err := LoadDirectory(filepath.Join(t.TempDir(), "missing.csv")); err == nil {
		t.Fatal("expected error for missing directory file")
	}

	idxStore := catalog.NewIndexStore(&catalog.Index{
		ClientMap: map[string]int{"C1": 0},
	})
	accounts := NewAccountStore(nil, nil)

	if _, ok := TryAutoLink(context.Background(), accounts, idxStore, nil, secret, "u1", "a@bemol.com.br"); ok {
		t.Fatal("expected TryAutoLink false when directory empty")
	}
	if _, ok := TryAutoLink(context.Background(), accounts, idxStore, map[string]string{wantHash: "MISSING_ID"}, secret, "u1", emailRaw); ok {
		t.Fatal("expected TryAutoLink false when client id not in index")
	}
}

func TestComputeCategoryCentroidAndOnboardingHandlers(t *testing.T) {
	idx := &catalog.Index{
		ProductIDs: []string{"P1", "P2", "P3"},
		ProductMap: map[string]int{"P1": 0, "P2": 1, "P3": 2},
		ProductEmb: []float32{
			1, 0, 0,
			0, 1, 0,
			0, 0, 1,
		},
		ProductPop: []float32{0.8, 0.5, 0.2},
		Meta: map[string]catalog.ProductMeta{
			"P1": {Name: "Smartphone", Category: "126"},
			"P2": {Name: "Smart TV", Category: "130"},
			"P3": {Name: "Sofa", Category: "120"},
		},
		Dims: 3,
	}

	centroid := ComputeCategoryCentroid(idx, []string{"126", "130"})
	if len(centroid) != 3 {
		t.Fatalf("len(centroid)=%d, want 3", len(centroid))
	}
	var normSq float64
	for _, v := range centroid {
		normSq += float64(v * v)
	}
	if math.Abs(math.Sqrt(normSq)-1.0) > 1e-5 {
		t.Fatalf("centroid not L2-normalized: %v", normSq)
	}

	aff := NewAffinityStore(nil, 100)
	h := NewHandler(NewAccountStore(nil, nil), aff, catalog.NewIndexStore(idx), nil, nil, "")

	// GET /onboarding/categories
	req := httptest.NewRequest(http.MethodGet, "/onboarding/categories", nil)
	rec := httptest.NewRecorder()
	h.HandleOnboardingCategories(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("HandleOnboardingCategories: got %d", rec.Code)
	}
	var catResp struct {
		Categories []struct {
			ID    string `json:"id"`
			Label string `json:"label"`
		} `json:"categories"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &catResp); err != nil {
		t.Fatal(err)
	}
	if len(catResp.Categories) != 3 {
		t.Fatalf("expected 3 categories, got %+v", catResp.Categories)
	}

	// POST /me/interests
	body, _ := json.Marshal(map[string]interface{}{"categories": []string{"126"}, "skipped": false})
	req = httptest.NewRequest(http.MethodPost, "/me/interests", bytes.NewReader(body))
	req = req.WithContext(auth.WithIdentity(req.Context(), "uid_onb", "u@bemol.com.br"))
	rec = httptest.NewRecorder()
	h.HandleSetInterests(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("HandleSetInterests: got %d body=%s", rec.Code, rec.Body.String())
	}
	prof := aff.GetOrLoad(context.Background(), "uid_onb")
	if !prof.OnboardingCompleted || len(prof.PreferredCategories) != 1 || prof.PreferredCategories[0] != "126" {
		t.Fatalf("unexpected affinity profile after onboarding: %+v", prof)
	}
}

func TestHandleSetClientIDAntiIDOR(t *testing.T) {
	idxStore := catalog.NewIndexStore(&catalog.Index{
		ClientMap: map[string]int{"C1": 0, "C2": 1},
	})

	// 1. Non-admin self-declaration blocked (403) when ALLOW_SELF_DECLARED_CLIENT_ID=false.
	accounts := NewAccountStore(nil, nil)
	authSvc := auth.NewService(nil, nil, nil, auth.Config{
		AuthRequired: true,
		AdminEmails:  []string{"admin@bemol.com.br"},
	})
	h := NewHandler(accounts, nil, idxStore, nil, nil, "")
	h.SetClientIDPolicy(authSvc, false)

	req := httptest.NewRequest(http.MethodPost, "/me/client-id", bytes.NewBufferString(`{"bemol_client_id":"C2"}`))
	req = req.WithContext(auth.WithIdentity(req.Context(), "u_regular", "user@bemol.com.br"))
	rec := httptest.NewRecorder()
	h.HandleSetClientID(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("self-declared disabled: got %d, want 403 (body=%s)", rec.Code, rec.Body.String())
	}

	// 2. Even with ALLOW_SELF_DECLARED_CLIENT_ID=true, overwriting a verified link is forbidden (403).
	accounts.CacheClientLink("u_verified", "C1", true)
	hAllow := NewHandler(accounts, nil, idxStore, nil, nil, "")
	hAllow.SetClientIDPolicy(authSvc, true)

	req = httptest.NewRequest(http.MethodPost, "/me/client-id", bytes.NewBufferString(`{"bemol_client_id":"C2"}`))
	req = req.WithContext(auth.WithIdentity(req.Context(), "u_verified", "verified@bemol.com.br"))
	rec = httptest.NewRecorder()
	hAllow.HandleSetClientID(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("overwrite verified link: got %d, want 403 (body=%s)", rec.Code, rec.Body.String())
	}

	// 3. Admin bypasses non-admin restriction (reaches 503 when Firestore is nil, not 403).
	req = httptest.NewRequest(http.MethodPost, "/me/client-id", bytes.NewBufferString(`{"bemol_client_id":"C2"}`))
	req = req.WithContext(auth.WithIdentity(req.Context(), "u_admin", "admin@bemol.com.br"))
	rec = httptest.NewRecorder()
	h.HandleSetClientID(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("admin should pass anti-IDOR gate to 503 (fs==nil), got %d (body=%s)", rec.Code, rec.Body.String())
	}
}
