package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bemol/bmltok-api/internal/admin"
	"github.com/bemol/bmltok-api/internal/auth"
	"github.com/bemol/bmltok-api/internal/besearch"
	"github.com/bemol/bmltok-api/internal/catalog"
	"github.com/bemol/bmltok-api/internal/events"
	"github.com/bemol/bmltok-api/internal/feed"
	"github.com/bemol/bmltok-api/internal/httpx"
	"github.com/bemol/bmltok-api/internal/merchandising"
	"github.com/bemol/bmltok-api/internal/profile"
	"github.com/bemol/bmltok-api/internal/ranker"
	"github.com/bemol/bmltok-api/internal/social"
)

func writeFloat32Bin(t *testing.T, path string, vals []float32) {
	t.Helper()
	var buf bytes.Buffer
	if err := binary.Write(&buf, binary.LittleEndian, vals); err != nil {
		t.Fatalf("binary write %s: %v", path, err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func writeTestArtifacts(t *testing.T, dir string, legacy bool) {
	t.Helper()
	meta := catalog.Meta{NClients: 2, NProducts: 3, Dims: 4, HybridAlpha: 0.7}
	if legacy {
		meta.HybridAlpha = 0 // forces default 0.7
	}
	metaBytes, _ := json.Marshal(meta)
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), metaBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	if legacy {
		_ = os.WriteFile(filepath.Join(dir, "client_ids.json"), []byte(`[101,102]`), 0o600)
	} else {
		_ = os.WriteFile(filepath.Join(dir, "client_ids.json"), []byte(`["C1","C2"]`), 0o600)
	}
	_ = os.WriteFile(filepath.Join(dir, "product_ids.json"), []byte(`["P1","P2","P3"]`), 0o600)

	// 2 clients x 4 dims
	writeFloat32Bin(t, filepath.Join(dir, "client_embeddings.bin"), []float32{
		1, 0, 0, 0,
		0, 1, 0, 0,
	})
	// 3 products x 4 dims
	writeFloat32Bin(t, filepath.Join(dir, "product_embeddings.bin"), []float32{
		1.0, 0.0, 0.0, 0.0,
		0.6, 0.8, 0.0, 0.0,
		0.2, 0.1, 0.9, 0.0,
	})

	if legacy {
		pm := map[string]string{
			"P1": "Produto Um",
			"P2": "Produto Dois",
			"P3": "Produto Tres",
		}
		b, _ := json.Marshal(pm)
		_ = os.WriteFile(filepath.Join(dir, "product_meta.json"), b, 0o600)
	} else {
		p1, p2, p3 := 100.0, 200.0, 300.0
		pm := map[string]catalog.ProductMeta{
			"P1": {Name: "Produto Um", Category: "126", Price: &p1},
			"P2": {Name: "Produto Dois", Category: "130", Price: &p2},
			"P3": {Name: "Produto Tres", Category: "114", Price: &p3},
		}
		b, _ := json.Marshal(pm)
		_ = os.WriteFile(filepath.Join(dir, "product_meta.json"), b, 0o600)
		writeFloat32Bin(t, filepath.Join(dir, "product_popularity.bin"), []float32{0.1, 0.5, 0.9})
	}
}

func newDegradedContractDeps(t *testing.T, authRequired bool, adminToken string) routeDeps {
	t.Helper()
	dir := t.TempDir()
	writeTestArtifacts(t, dir, false)
	idx, err := catalog.LoadIndex(dir)
	if err != nil {
		t.Fatalf("loadIndex: %v", err)
	}
	indexStore := catalog.NewIndexStore(idx)
	authSvc := auth.NewService(nil, nil, nil, auth.Config{AuthRequired: authRequired, AdminToken: adminToken})
	accounts := profile.NewAccountStore(nil, nil)
	affinity := profile.NewAffinityStore(nil, profile.DefaultMaxCachedUsers)
	merchEng := merchandising.NewEngine(idx)
	cfgStore := ranker.NewConfigStore(nil, idx.Alpha)
	cfgStore.SetActive(ranker.DefaultConfig(idx.Alpha))
	eventsSvc := events.NewService(nil, indexStore, affinity, authSvc)
	socialSvc := social.NewService(nil, nil, accounts, authSvc)
	rankerEng := ranker.NewEngine(indexStore, cfgStore, merchEng, affinity, accounts, nil, eventsSvc, true)
	profileHandler := profile.NewHandler(accounts, affinity, indexStore, nil, nil, "")
	feedHandler := feed.NewHandler(rankerEng, cfgStore, socialSvc, accounts, indexStore, nil, true)
	catalogHandler := catalog.NewHandler(nil)
	adminHandler := admin.NewHandler(nil, dir, adminToken, indexStore, nil, true, nil, affinity, rankerEng, cfgStore, merchEng)

	return routeDeps{
		authSvc:            authSvc,
		rankerEng:          rankerEng,
		cfgStore:           cfgStore,
		eventsSvc:          eventsSvc,
		socialSvc:          socialSvc,
		profileHandler:     profileHandler,
		feedHandler:        feedHandler,
		catalogHandler:     catalogHandler,
		besearchCli:        nil,
		adminHandler:       adminHandler,
		firestoreConnected: false,
	}
}

func TestLoadEnvConfigDefaults(t *testing.T) {
	for _, k := range []string{
		"PORT", "ARTIFACTS_DIR", "AUTH_REQUIRED", "ALLOWED_EMAIL_DOMAIN",
		"ADMIN_TOKEN", "DIRECTORY_FILE", "DIRECTORY_HMAC_SECRET",
		"FILTER_VTEX_STOCK", "UGC_BUCKET", "UGC_SIGNER_SA",
	} {
		t.Setenv(k, "")
	}
	cfg := LoadEnvConfig()
	if cfg.Port != "8080" {
		t.Errorf("Port=%q, want 8080", cfg.Port)
	}
	if cfg.ArtifactsDir != "/data/artifacts" {
		t.Errorf("ArtifactsDir=%q, want /data/artifacts", cfg.ArtifactsDir)
	}
	if cfg.DirectoryFile != "/data/artifacts/email_cli.hashed.csv" {
		t.Errorf("DirectoryFile=%q, want /data/artifacts/email_cli.hashed.csv", cfg.DirectoryFile)
	}
	if cfg.AuthRequired {
		t.Errorf("AuthRequired=true, want false")
	}
	if !cfg.FilterVTEXStock {
		t.Errorf("FilterVTEXStock=false, want true")
	}
	if cfg.UGCBucket != "bemoltok-dev-ugc" {
		t.Errorf("UGCBucket=%q, want bemoltok-dev-ugc", cfg.UGCBucket)
	}

	t.Setenv("ARTIFACTS_DIR", "/custom/dir")
	t.Setenv("FILTER_VTEX_STOCK", "false")
	t.Setenv("AUTH_REQUIRED", "true")
	cfg = LoadEnvConfig()
	if cfg.DirectoryFile != "/custom/dir/email_cli.hashed.csv" {
		t.Errorf("DirectoryFile=%q, want /custom/dir/email_cli.hashed.csv", cfg.DirectoryFile)
	}
	if cfg.FilterVTEXStock {
		t.Errorf("FilterVTEXStock=true, want false")
	}
	if !cfg.AuthRequired {
		t.Errorf("AuthRequired=false, want true")
	}
}

func TestRoutesContractDegradedAndAuth(t *testing.T) {
	deps := newDegradedContractDeps(t, false, "test-admin-secret")
	mux := buildMux(deps)

	// Routes that currently do NOT enforce HTTP method (preserve exact behavior).
	noMethodCheckRoutes := []string{
		"/health",
		"/similar/P1",
		"/trends",
		"/recommend/C1",
		"/recommend",
	}
	for _, path := range noMethodCheckRoutes {
		req := httptest.NewRequest(http.MethodDelete, path, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code == http.StatusMethodNotAllowed {
			t.Errorf("route %s unexpectedly returned 405 for DELETE", path)
		}
	}

	// Degraded mode matrix across all 48 registered routes.
	cases := []struct {
		name     string
		method   string
		path     string
		headers  map[string]string
		body     string
		wantCode int
	}{
		// Public
		{"health", http.MethodGet, "/health", nil, "", 200},
		{"similar", http.MethodGet, "/similar/P1?k=2", nil, "", 200},
		{"trends degraded", http.MethodGet, "/trends", nil, "", 200},
		{"send-link 405", http.MethodGet, "/auth/send-link", nil, "", 405},
		{"send-link 503", http.MethodPost, "/auth/send-link", nil, `{"email":"a@bemol.com.br"}`, 503},
		{"request-code 405", http.MethodGet, "/auth/request-code", nil, "", 405},
		{"request-code 503", http.MethodPost, "/auth/request-code", nil, `{"email":"a@bemol.com.br"}`, 503},
		{"verify-code 405", http.MethodGet, "/auth/verify-code", nil, "", 405},
		{"verify-code 503", http.MethodPost, "/auth/verify-code", nil, `{"email":"a@bemol.com.br","code":"123456"}`, 503},
		{"admin request-code 405", http.MethodGet, "/admin/auth/request-code", nil, "", 405},
		{"admin request-code 503", http.MethodPost, "/admin/auth/request-code", nil, `{"email":"a@bemol.com.br"}`, 503},
		{"admin verify-code 405", http.MethodGet, "/admin/auth/verify-code", nil, "", 405},
		{"admin verify-code 503", http.MethodPost, "/admin/auth/verify-code", nil, `{"email":"a@bemol.com.br","code":"123456"}`, 503},
		{"admin reload 405", http.MethodGet, "/admin/reload", nil, "", 405},
		{"admin reload 401", http.MethodPost, "/admin/reload", map[string]string{"X-Admin-Token": "wrong"}, "", 401},
		{"admin reload 200", http.MethodPost, "/admin/reload", map[string]string{"X-Admin-Token": "test-admin-secret"}, "", 200},

		// Public config
		{"config weights 200", http.MethodGet, "/config/weights", nil, "", 200},
		{"config weights 405", http.MethodPost, "/config/weights", nil, "", 405},
		{"config recommender 200", http.MethodGet, "/config/recommender", nil, "", 200},
		{"config recommender 405", http.MethodPost, "/config/recommender", nil, "", 405},

		// Admin routes (with X-Admin-Token bypass)
		{"admin recommender configs GET 200", http.MethodGet, "/admin/recommender/configs", map[string]string{"X-Admin-Token": "test-admin-secret"}, "", 200},
		{"admin recommender configs POST invalid 400", http.MethodPost, "/admin/recommender/configs", map[string]string{"X-Admin-Token": "test-admin-secret"}, `{}`, 400},
		{"admin recommender configs sub 404", http.MethodGet, "/admin/recommender/configs/abc", map[string]string{"X-Admin-Token": "test-admin-secret"}, "", 404},
		{"admin recommender audit 200", http.MethodGet, "/admin/recommender/audit", map[string]string{"X-Admin-Token": "test-admin-secret"}, "", 200},
		{"admin weights configs GET 200", http.MethodGet, "/admin/weights/configs", map[string]string{"X-Admin-Token": "test-admin-secret"}, "", 200},
		{"admin weights configs POST 503", http.MethodPost, "/admin/weights/configs", map[string]string{"X-Admin-Token": "test-admin-secret"}, `{}`, 503},
		{"admin weights configs sub stub 200", http.MethodGet, "/admin/weights/configs/any", map[string]string{"X-Admin-Token": "test-admin-secret"}, "", 200},
		{"admin merchandising rules GET 200", http.MethodGet, "/admin/merchandising/rules", map[string]string{"X-Admin-Token": "test-admin-secret"}, "", 200},
		{"admin merchandising rules sub PUT invalid 400", http.MethodPut, "/admin/merchandising/rules/r1", map[string]string{"X-Admin-Token": "test-admin-secret"}, `{}`, 400},
		{"admin merchandising preview POST 200", http.MethodPost, "/admin/merchandising/preview", map[string]string{"X-Admin-Token": "test-admin-secret"}, `{"client_id":"C1","limit":2}`, 200},
		{"admin metrics pilot GET 200", http.MethodGet, "/admin/metrics/pilot", map[string]string{"X-Admin-Token": "test-admin-secret"}, "", 200},
		{"admin metrics pilot 405", http.MethodPost, "/admin/metrics/pilot", map[string]string{"X-Admin-Token": "test-admin-secret"}, "", 405},
		{"admin mock-posts GET 503", http.MethodGet, "/admin/mock-posts", map[string]string{"X-Admin-Token": "test-admin-secret"}, "", 503},
		{"admin mock-posts sub POST 503", http.MethodPost, "/admin/mock-posts/seed", map[string]string{"X-Admin-Token": "test-admin-secret"}, `{}`, 503},
		{"admin diagnostics integrations 200", http.MethodGet, "/admin/diagnostics/integrations", map[string]string{"X-Admin-Token": "test-admin-secret"}, "", 200},
		{"admin diagnostics probe 200", http.MethodPost, "/admin/diagnostics/besearch-probe", map[string]string{"X-Admin-Token": "test-admin-secret"}, "", 200},

		// Identity-aware routes (legacy mode authRequired=false)
		{"feed missing token 401", http.MethodGet, "/feed?client_id=C1", nil, "", 401},
		{"recommend legacy 200", http.MethodGet, "/recommend/C1?k=2", nil, "", 200},
		{"recommend no token 401", http.MethodGet, "/recommend", nil, "", 401},
		{"events 405", http.MethodGet, "/events", nil, "", 405},
		{"events 503", http.MethodPost, "/events", map[string]string{"X-User-Id": "u1"}, `{"events":[]}`, 503},
		{"clickout 405", http.MethodGet, "/clickout", nil, "", 405},
		{"clickout 503", http.MethodPost, "/clickout", map[string]string{"X-User-Id": "u1"}, `{"product_id":"P1"}`, 503},
		{"experiments 405", http.MethodPost, "/experiments", nil, "", 405},
		{"experiments legacy query 200", http.MethodGet, "/experiments?user_id=u1", nil, "", 200},
		{"experiments missing id 401", http.MethodGet, "/experiments", nil, "", 401},

		// Auth-only routes
		{"me 405", http.MethodPost, "/me", nil, "", 405},
		{"me 503", http.MethodGet, "/me", nil, "", 503},
		{"me/profile 405", http.MethodGet, "/me/profile", nil, "", 405},
		{"me/profile 503", http.MethodPost, "/me/profile", nil, `{}`, 503},
		{"me/avatar-upload-url 405", http.MethodGet, "/me/avatar-upload-url", nil, "", 405},
		{"me/avatar-upload-url 401", http.MethodPost, "/me/avatar-upload-url", nil, `{}`, 401},
		{"me/client-id 405", http.MethodGet, "/me/client-id", nil, "", 405},
		{"me/client-id 503", http.MethodPost, "/me/client-id", nil, `{}`, 503},
		{"me/interests 405", http.MethodGet, "/me/interests", nil, "", 405},
		{"me/interests 401", http.MethodPost, "/me/interests", nil, `{}`, 401},
		{"onboarding/categories 405", http.MethodPost, "/onboarding/categories", nil, "", 405},
		{"onboarding/categories 200", http.MethodGet, "/onboarding/categories", nil, "", 200},
		{"me/likes 401", http.MethodGet, "/me/likes", nil, "", 401},
		{"me/likes 503", http.MethodGet, "/me/likes", map[string]string{"X-User-Id": "u1"}, "", 503},
		{"me/likes sub 503", http.MethodPut, "/me/likes/P1", map[string]string{"X-User-Id": "u1"}, "", 503},
		{"me/bookmarks 503", http.MethodGet, "/me/bookmarks", map[string]string{"X-User-Id": "u1"}, "", 503},
		{"me/bookmarks sub 503", http.MethodPut, "/me/bookmarks/P1", map[string]string{"X-User-Id": "u1"}, "", 503},
		{"products comments 503", http.MethodGet, "/products/P1/comments", map[string]string{"X-User-Id": "u1"}, "", 503},
		{"posts 503", http.MethodGet, "/posts", nil, "", 503},
		{"posts sub 503", http.MethodGet, "/posts/p1", nil, "", 503},
		{"catalog batch 405", http.MethodGet, "/catalog/products/batch", nil, "", 405},
		{"catalog batch 503", http.MethodPost, "/catalog/products/batch", nil, `{"ref_ids":["P1"]}`, 503},
		{"catalog sku 405", http.MethodPost, "/catalog/sku/P1", nil, "", 405},
		{"catalog sku 503", http.MethodGet, "/catalog/sku/P1", nil, "", 503},
		{"catalog search 405", http.MethodPost, "/catalog/search", nil, "", 405},
		{"catalog search 503", http.MethodGet, "/catalog/search?ft=tv", nil, "", 503},
		{"besearch degraded 503", http.MethodGet, "/besearch/v1/saude", nil, "", 503},
		{"users profile 405", http.MethodPost, "/users/u1", nil, "", 405},
		{"users profile 404", http.MethodGet, "/users/u1", nil, "", 404},
		{"users posts 503", http.MethodGet, "/users/u1/posts", nil, "", 503},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != tc.wantCode {
				t.Fatalf("%s %s: got %d, want %d (body=%s)", tc.method, tc.path, rec.Code, tc.wantCode, rec.Body.String())
			}
		})
	}
}

func TestRoutesContractAdminReloadDisabled(t *testing.T) {
	deps := newDegradedContractDeps(t, false, "")
	mux := buildMux(deps)

	req := httptest.NewRequest(http.MethodPost, "/admin/reload", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("got %d, want 503", rec.Code)
	}
}

func TestRoutesContractCORSPreflight(t *testing.T) {
	deps := newDegradedContractDeps(t, false, "test-admin-secret")
	mux := buildMux(deps)

	corsRoutes := []string{
		"/config/weights",
		"/config/recommender",
		"/admin/auth/request-code",
		"/admin/auth/verify-code",
		"/admin/recommender/configs",
		"/admin/recommender/configs/abc",
		"/admin/recommender/audit",
		"/admin/weights/configs",
		"/admin/weights/configs/any",
		"/admin/merchandising/rules",
		"/admin/merchandising/rules/r1",
		"/admin/merchandising/preview",
		"/admin/metrics/pilot",
		"/admin/mock-posts",
		"/admin/mock-posts/seed",
		"/admin/diagnostics/integrations",
		"/admin/diagnostics/besearch-probe",
	}
	for _, path := range corsRoutes {
		req := httptest.NewRequest(http.MethodOptions, path, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusNoContent {
			t.Errorf("OPTIONS %s: got %d, want 204", path, rec.Code)
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
			t.Errorf("OPTIONS %s: Access-Control-Allow-Origin=%q, want *", path, got)
		}
	}
}

func TestRoutesContractAuthRequiredAndBesearchWhitelist(t *testing.T) {
	deps := newDegradedContractDeps(t, true, "test-admin-secret")
	deps.besearchCli = besearch.NewClientForTest("http://127.0.0.1:1/besearch/v1", &http.Client{Timeout: time.Second})
	mux := buildMux(deps)

	// Missing Authorization header must return 401 on protected routes.
	for _, path := range []string{"/feed", "/recommend", "/events", "/me", "/posts", "/catalog/search", "/besearch/v1/saude", "/users/u1"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("GET %s with authRequired=true: got %d, want 401", path, rec.Code)
		}
	}

	// Bearer token when fb == nil must return 503 auth not configured.
	req := httptest.NewRequest(http.MethodGet, "/me", nil)
	req.Header.Set("Authorization", "Bearer fake-token")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("Bearer with fb==nil: got %d, want 503", rec.Code)
	}

	// Non-whitelisted BeSearch path must return 404 when invoked with identity.
	deps.authSvc = auth.NewService(nil, nil, nil, auth.Config{AuthRequired: false, AdminToken: "test-admin-secret"})
	mux = buildMux(deps)
	req = httptest.NewRequest(http.MethodPost, "/besearch/v1/reindexar", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("POST /besearch/v1/reindexar: got %d, want 404", rec.Code)
	}
}

func TestRoutesContractDecodeJSONBodyAndHealthStatsAge(t *testing.T) {
	// Malformed JSON -> 400
	var dst map[string]string
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("{bad"))
	rec := httptest.NewRecorder()
	if httpx.DecodeJSONBody(rec, req, &dst) {
		t.Fatal("expected malformed JSON to fail")
	}
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("malformed JSON: got %d, want 400", rec.Code)
	}

	// Oversized body (> 1 MiB) -> 413
	huge := `{"x":"` + strings.Repeat("a", httpx.MaxRequestBody+10) + `"}`
	req = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(huge))
	rec = httptest.NewRecorder()
	if httpx.DecodeJSONBody(rec, req, &dst) {
		t.Fatal("expected oversized JSON to fail")
	}
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized JSON: got %d, want 413", rec.Code)
	}

	// Health with non-zero statsUpdatedAt populates stats_age
	deps := newDegradedContractDeps(t, false, "test-admin-secret")
	deps.rankerEng.SetStatsUpdatedAtForTest(time.Now().Add(-5 * time.Second))
	req = httptest.NewRequest(http.MethodGet, "/health", nil)
	rec = httptest.NewRecorder()
	newHealthHandler(deps.rankerEng, deps.firestoreConnected)(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("health: got %d, want 200", rec.Code)
	}
	var hr HealthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &hr); err != nil {
		t.Fatalf("unmarshal health: %v", err)
	}
	if hr.Status != "ok" || hr.StatsAge == "" || hr.FirestoreConnected {
		t.Fatalf("unexpected health response: %+v", hr)
	}

	// Ensure handleAvatarUploadURL returns 503 media storage not configured when uid present and ugc == nil.
	req = httptest.NewRequest(http.MethodPost, "/me/avatar-upload-url", strings.NewReader(`{"content_type":"image/png"}`))
	req = req.WithContext(auth.WithIdentity(req.Context(), "u1", ""))
	rec = httptest.NewRecorder()
	deps.profileHandler.HandleAvatarUploadURL(rec, req)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "media storage not configured") {
		t.Fatalf("avatar-upload-url: got %d body=%s", rec.Code, rec.Body.String())
	}

	if math.IsNaN(events.UserBucket("u1", "exp1")) {
		t.Fatal("UserBucket returned NaN")
	}
}
