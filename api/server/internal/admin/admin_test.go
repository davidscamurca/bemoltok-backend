package admin

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bemol/bmltok-api/internal/auth"
	"github.com/bemol/bmltok-api/internal/besearch"
	"github.com/bemol/bmltok-api/internal/catalog"
	"github.com/bemol/bmltok-api/internal/httpx"
	"github.com/bemol/bmltok-api/internal/merchandising"
	"github.com/bemol/bmltok-api/internal/profile"
	"github.com/bemol/bmltok-api/internal/ranker"
)

func TestConfigDiffComputation(t *testing.T) {
	c1 := ranker.DefaultConfig(0.7)
	c2 := c1
	c2.Recommendation.HybridAlpha = 0.85
	c2.Recommendation.UcbGamma = 0.35
	c2.Feed.PostGap = 6

	diff := ComputeConfigDiff(c1, c2)
	if len(diff) != 3 {
		t.Fatalf("Expected 3 diff fields, got %d: %+v", len(diff), diff)
	}
	if diff["hybrid_alpha"] == nil || diff["ucb_gamma"] == nil || diff["post_gap"] == nil {
		t.Errorf("Missing expected diff keys: %+v", diff)
	}
}

func TestAdminDraftCreationAndValidation(t *testing.T) {
	cfgStore := ranker.NewConfigStore(nil, 0.7)
	cfgStore.SetActive(ranker.DefaultConfig(0.7))
	h := NewHandler(nil, "", "test-token", nil, nil, false, nil, nil, nil, cfgStore, nil)

	// Invalid payload (post_gap = 0)
	invalidJSON := `{"recommendation": {"hybrid_alpha": 0.7, "ucb_c": 0.5, "ucb_gamma": 0.2, "ucb_warm_threshold": 50, "stats_refresh_seconds": 300}, "feed": {"post_gap": 0}}`
	req := httptest.NewRequest("POST", "/admin/recommender/configs", bytes.NewBufferString(invalidJSON))
	ctx := auth.WithIdentity(req.Context(), "admin-1", "admin@bemol.com.br")
	req = req.WithContext(ctx)

	w := httptest.NewRecorder()
	h.HandleRecommenderConfigs(w, req)
	if w.Code != http.StatusBadRequest {
		t.Errorf("Expected 400 for invalid draft config, got %d", w.Code)
	}

	// Valid payload creates draft with status=draft
	validJSON := `{"version": "recommender_v2", "recommendation": {"hybrid_alpha": 0.75, "ucb_c": 0.6, "ucb_gamma": 0.25, "ucb_warm_threshold": 40, "stats_refresh_seconds": 200}, "feed": {"post_gap": 5}, "change_reason": "Testing new balance"}`
	reqValid := httptest.NewRequest("POST", "/admin/recommender/configs", bytes.NewBufferString(validJSON))
	reqValid = reqValid.WithContext(ctx)
	wValid := httptest.NewRecorder()
	h.HandleRecommenderConfigs(wValid, reqValid)

	if wValid.Code != http.StatusCreated {
		t.Fatalf("Expected 201 for valid draft creation, got %d (body: %s)", wValid.Code, wValid.Body.String())
	}

	var created ranker.RecommenderConfig
	if err := json.Unmarshal(wValid.Body.Bytes(), &created); err != nil {
		t.Fatalf("Failed to parse created draft: %v", err)
	}
	if created.Status != ranker.ConfigStatusDraft {
		t.Errorf("Newly created config MUST have status=draft, got %s", created.Status)
	}
	if created.CreatedBy != "admin@bemol.com.br" {
		t.Errorf("Expected CreatedBy to be actor email, got %s", created.CreatedBy)
	}
}

func newTestMerchIndex() *catalog.Index {
	p1 := 2400.0
	p2 := 2600.0
	p3 := 1800.0
	p4 := 250.0
	return &catalog.Index{
		ClientMap:  map[string]int{"cli_1": 0},
		ProductMap: map[string]int{"P_SAMS": 0, "P_LG": 1, "P_SOFA": 2, "P_CAFET": 3},
		ClientEmb:  []float32{1, 0},
		ProductEmb: []float32{0.7, 0, 0.9, 0, 0.3, 0, 0.2, 0},
		ProductPop: []float32{0.6, 0.7, 0.5, 0.4},
		ClientIDs:  []string{"cli_1"},
		ProductIDs: []string{"P_SAMS", "P_LG", "P_SOFA", "P_CAFET"},
		Meta: map[string]catalog.ProductMeta{
			"P_SAMS":  {Name: "Smart TV Samsung 50 Crystal 4K", Category: "tv", Price: &p1},
			"P_LG":    {Name: "Smart TV LG 55 4K", Category: "tv", Price: &p2},
			"P_SOFA":  {Name: "Sofa 3 Lugares Retratil", Category: "moveis", Price: &p3},
			"P_CAFET": {Name: "Cafeteira Mondial 15 Xicaras", Category: "eletroportateis", Price: &p4},
		},
		Dims:  2,
		Alpha: 0.7,
	}
}

func TestMerchandisingAdminHandlersAndPreview(t *testing.T) {
	idx := newTestMerchIndex()
	indexStore := catalog.NewIndexStore(idx)
	cfgStore := ranker.NewConfigStore(nil, idx.Alpha)
	merchEng := merchandising.NewEngine(idx)
	accounts := profile.NewAccountStore(nil, nil)
	rankerEng := ranker.NewEngine(indexStore, cfgStore, merchEng, nil, accounts, nil, nil, false)
	authSvc := auth.NewService(nil, nil, nil, auth.Config{AdminToken: "secret-admin"})
	h := NewHandler(nil, "", "secret-admin", indexStore, nil, false, nil, nil, rankerEng, cfgStore, merchEng)

	// 1. POST /admin/merchandising/rules
	body, _ := json.Marshal(merchandising.MerchandisingRule{
		ID:     "rule_sams",
		Name:   "Promover Samsung",
		Active: true,
		Target: merchandising.MerchTarget{Tokens: []string{"samsung"}},
		Action: merchandising.MerchAction{Mode: "boost", Multiplier: 1.6},
	})
	req := httptest.NewRequest(http.MethodPost, "/admin/merchandising/rules", bytes.NewReader(body))
	req.Header.Set("X-Admin-Token", "secret-admin")
	rr := httptest.NewRecorder()
	authSvc.RequireAdmin(h.HandleMerchandisingRules)(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rr.Code, rr.Body.String())
	}

	// 2. GET /admin/merchandising/rules
	req = httptest.NewRequest(http.MethodGet, "/admin/merchandising/rules", nil)
	req.Header.Set("X-Admin-Token", "secret-admin")
	rr = httptest.NewRecorder()
	authSvc.RequireAdmin(h.HandleMerchandisingRules)(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr.Code)
	}
	var listResp struct {
		Rules []merchandising.MerchRuleWithStats `json:"rules"`
	}
	if err := json.NewDecoder(rr.Body).Decode(&listResp); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(listResp.Rules) != 1 || listResp.Rules[0].MatchedCount != 1 {
		t.Fatalf("expected 1 rule with matched_count=1, got %+v", listResp.Rules)
	}

	// 3. POST /admin/merchandising/preview
	prevBody, _ := json.Marshal(merchPreviewRequest{ClientID: "cli_1", K: 4})
	req = httptest.NewRequest(http.MethodPost, "/admin/merchandising/preview", bytes.NewReader(prevBody))
	req.Header.Set("X-Admin-Token", "secret-admin")
	rr = httptest.NewRecorder()
	authSvc.RequireAdmin(h.HandleMerchandisingPreview)(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 on preview, got %d: %s", rr.Code, rr.Body.String())
	}
	var prevResp struct {
		WithRule []merchPreviewItem `json:"with_rule"`
	}
	if err := json.NewDecoder(rr.Body).Decode(&prevResp); err != nil {
		t.Fatalf("decode preview: %v", err)
	}
	if len(prevResp.WithRule) == 0 || prevResp.WithRule[0].ProductID != "P_SAMS" {
		t.Fatalf("expected P_SAMS promoted to #1 in preview, got %+v", prevResp.WithRule)
	}

	// 4. DELETE /admin/merchandising/rules/rule_sams
	req = httptest.NewRequest(http.MethodDelete, "/admin/merchandising/rules/rule_sams", nil)
	req.Header.Set("X-Admin-Token", "secret-admin")
	rr = httptest.NewRecorder()
	authSvc.RequireAdmin(h.HandleMerchandisingRulesSub)(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 on delete, got %d", rr.Code)
	}
	if len(merchEng.ListWithStats()) != 0 {
		t.Fatalf("expected 0 rules after delete")
	}
}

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

func writeSyntheticArtifacts(t *testing.T, dir string, nProducts int) {
	t.Helper()
	meta := catalog.Meta{NClients: 1, NProducts: nProducts, Dims: 2, HybridAlpha: 0.7}
	mb, _ := json.Marshal(meta)
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), mb, 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dir, "client_ids.json"), []byte(`["C1"]`), 0o600)
	pids := make([]string, nProducts)
	prodEmb := make([]float32, nProducts*2)
	prodPop := make([]float32, nProducts)
	pm := make(map[string]catalog.ProductMeta, nProducts)
	for i := 0; i < nProducts; i++ {
		id := "P" + string(rune('1'+i))
		pids[i] = id
		prodEmb[i*2] = 1
		prodPop[i] = 0.5
		price := 100.0
		pm[id] = catalog.ProductMeta{Name: "Smart TV Samsung " + id, Category: "tv", Price: &price}
	}
	pb, _ := json.Marshal(pids)
	_ = os.WriteFile(filepath.Join(dir, "product_ids.json"), pb, 0o600)
	pmb, _ := json.Marshal(pm)
	_ = os.WriteFile(filepath.Join(dir, "product_meta.json"), pmb, 0o600)
	writeFloat32Bin(t, filepath.Join(dir, "client_embeddings.bin"), []float32{1, 0})
	writeFloat32Bin(t, filepath.Join(dir, "product_embeddings.bin"), prodEmb)
	writeFloat32Bin(t, filepath.Join(dir, "product_popularity.bin"), prodPop)
}

func TestHandleReload(t *testing.T) {
	dir := t.TempDir()
	writeSyntheticArtifacts(t, dir, 2)
	idx, err := catalog.LoadIndex(dir)
	if err != nil {
		t.Fatalf("LoadIndex: %v", err)
	}
	indexStore := catalog.NewIndexStore(idx)
	cfgStore := ranker.NewConfigStore(nil, idx.Alpha)
	merchEng := merchandising.NewEngine(idx)
	merchEng.UpsertInMemory(merchandising.MerchandisingRule{
		ID:     "rule_tv",
		Name:   "Samsung boost",
		Active: true,
		Target: merchandising.MerchTarget{Tokens: []string{"samsung"}},
		Action: merchandising.MerchAction{Mode: "boost", Multiplier: 1.5},
	})
	rankerEng := ranker.NewEngine(indexStore, cfgStore, merchEng, nil, nil, nil, nil, false)

	// 405 on GET
	h := NewHandler(nil, dir, "tok", indexStore, nil, false, nil, nil, rankerEng, cfgStore, merchEng)
	rr := httptest.NewRecorder()
	h.HandleReload(rr, httptest.NewRequest(http.MethodGet, "/admin/reload", nil))
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /admin/reload: got %d, want 405", rr.Code)
	}

	// 503 when adminToken is empty
	hDisabled := NewHandler(nil, dir, "", indexStore, nil, false, nil, nil, rankerEng, cfgStore, merchEng)
	rr = httptest.NewRecorder()
	hDisabled.HandleReload(rr, httptest.NewRequest(http.MethodPost, "/admin/reload", nil))
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("empty token /admin/reload: got %d, want 503", rr.Code)
	}

	// 401 on wrong token
	rr = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/admin/reload", nil)
	req.Header.Set("X-Admin-Token", "wrong")
	h.HandleReload(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token /admin/reload: got %d, want 401", rr.Code)
	}

	// 200 updates IndexStore, UCB, and merchandising index
	writeSyntheticArtifacts(t, dir, 3)
	rr = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/admin/reload", nil)
	req.Header.Set("X-Admin-Token", "tok")
	h.HandleReload(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("valid /admin/reload: got %d, body=%s", rr.Code, rr.Body.String())
	}
	if got := len(indexStore.Get().ProductIDs); got != 3 {
		t.Fatalf("expected indexStore to have 3 products after reload, got %d", got)
	}
	rules := merchEng.ListWithStats()
	if len(rules) != 1 || rules[0].MatchedCount != 3 {
		t.Fatalf("expected merch rule to match 3 products after reload, got %+v", rules)
	}
}

func TestHandlePilotMetricsDegraded(t *testing.T) {
	h := NewHandler(nil, "", "tok", nil, nil, false, nil, nil, nil, nil, nil)

	// POST -> 405
	rr := httptest.NewRecorder()
	h.HandlePilotMetrics(rr, httptest.NewRequest(http.MethodPost, "/admin/metrics/pilot", nil))
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /admin/metrics/pilot: got %d, want 405", rr.Code)
	}

	// GET with fs == nil -> 200 empty metrics
	rr = httptest.NewRecorder()
	h.HandlePilotMetrics(rr, httptest.NewRequest(http.MethodGet, "/admin/metrics/pilot", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /admin/metrics/pilot degraded: got %d, want 200", rr.Code)
	}
	var resp pilotMetricsResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal pilot metrics: %v", err)
	}
	if resp.SampledEvents != 0 || len(resp.TopProducts) != 0 {
		t.Fatalf("unexpected degraded pilot metrics: %+v", resp)
	}
}

func TestActivateAndRollbackRejectOversizedBody(t *testing.T) {
	cfgStore := ranker.NewConfigStore(nil, 0.7)
	h := NewHandler(nil, "", "tok", nil, nil, false, nil, nil, nil, cfgStore, nil)

	huge := `{"change_reason":"` + strings.Repeat("a", httpx.MaxRequestBody+32) + `"}`
	for _, action := range []string{"activate", "rollback"} {
		// > 1 MiB must be rejected with 413 Request Entity Too Large
		req := httptest.NewRequest(http.MethodPost, "/admin/recommender/configs/cfg_1/"+action, strings.NewReader(huge))
		rr := httptest.NewRecorder()
		h.HandleRecommenderConfigsSub(rr, req)
		if rr.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("%s oversized body: got %d, want 413 (body=%s)", action, rr.Code, rr.Body.String())
		}

		// Empty body is valid and proceeds to 503 (firestore unavailable)
		reqEmpty := httptest.NewRequest(http.MethodPost, "/admin/recommender/configs/cfg_1/"+action, nil)
		rrEmpty := httptest.NewRecorder()
		h.HandleRecommenderConfigsSub(rrEmpty, reqEmpty)
		if rrEmpty.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s empty body: got %d, want 503 (body=%s)", action, rrEmpty.Code, rrEmpty.Body.String())
		}
	}
}

func TestAdminDiagnosticsAndReloadNeverLeakSecrets(t *testing.T) {
	const (
		adminTok   = "adm-secret-token-111"
		vtexTok    = "vtex-app-token-222"
		sgKey      = "SG.sendgrid-secret-333"
		hmacSecret = "dir-hmac-secret-444"
		bsSecret   = "besearch-client-secret-555"
		bsSubKey   = "besearch-sub-key-666"
	)

	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	t.Setenv("ADMIN_TOKEN", adminTok)
	t.Setenv("VTEX_APP_KEY", "vtex-key-public")
	t.Setenv("VTEX_APP_TOKEN", vtexTok)
	t.Setenv("SENDGRID_API_KEY", sgKey)
	t.Setenv("DIRECTORY_HMAC_SECRET", hmacSecret)
	t.Setenv("BESEARCH_BASE_URL", "http://127.0.0.1:1/besearch/v1")
	t.Setenv("BESEARCH_TENANT_ID", "tenant-x")
	t.Setenv("BESEARCH_SCOPE", "api://besearch/.default")
	t.Setenv("BESEARCH_CLIENT_ID", "cid-x")
	t.Setenv("BESEARCH_CLIENT_SECRET", bsSecret)
	t.Setenv("BESEARCH_SUBSCRIPTION_KEY", bsSubKey)

	idx := newTestMerchIndex()
	indexStore := catalog.NewIndexStore(idx)
	cfgStore := ranker.NewConfigStore(nil, idx.Alpha)
	vtexCli := catalog.NewVTEXClient("bemol.vtexcommercestable.com.br", "vtex-key-public", vtexTok, nil)
	bsCli := besearch.NewClientFromEnv()
	rankerEng := ranker.NewEngine(indexStore, cfgStore, nil, nil, nil, vtexCli, nil, true)
	h := NewHandler(nil, "/nonexistent-dir", adminTok, indexStore, vtexCli, true, bsCli, profile.NewAffinityStore(nil, 10), rankerEng, cfgStore, merchandising.NewEngine(idx))

	// 1. GET /admin/diagnostics/integrations
	rrDiag := httptest.NewRecorder()
	h.HandleDiagnosticsIntegrations(rrDiag, httptest.NewRequest(http.MethodGet, "/admin/diagnostics/integrations", nil))
	if rrDiag.Code != http.StatusOK {
		t.Fatalf("diagnostics: got %d", rrDiag.Code)
	}

	// 2. POST /admin/reload failure
	rrReload := httptest.NewRecorder()
	reqReload := httptest.NewRequest(http.MethodPost, "/admin/reload", nil)
	reqReload.Header.Set("X-Admin-Token", adminTok)
	h.HandleReload(rrReload, reqReload)
	if rrReload.Code != http.StatusInternalServerError {
		t.Fatalf("reload nonexistent dir: got %d, want 500", rrReload.Code)
	}

	// 3. Simulated VTEX error against local loopback TLS server (no external network) must not leak VTEX_APP_TOKEN
	vtexErrSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer vtexErrSrv.Close()
	vtexErrCli := catalog.NewVTEXClient(strings.TrimPrefix(vtexErrSrv.URL, "https://"), "vtex-key-public", vtexTok, vtexErrSrv.Client())
	_, _, vtexErr := vtexErrCli.ResolveSKU("P1")
	vtexErrStr := ""
	if vtexErr != nil {
		vtexErrStr = vtexErr.Error()
	}

	secrets := []string{adminTok, vtexTok, sgKey, hmacSecret, bsSecret, bsSubKey}
	surfaces := map[string]string{
		"diagnostics": rrDiag.Body.String(),
		"reload":      rrReload.Body.String(),
		"vtex":        vtexErrStr,
		"std_log":     logBuf.String(),
	}
	for name, body := range surfaces {
		for _, sec := range secrets {
			if strings.Contains(body, sec) {
				t.Fatalf("secret %q leaked in %s: %s", sec, name, body)
			}
		}
	}
}
