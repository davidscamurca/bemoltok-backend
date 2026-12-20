package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bemol/bmltok-api/internal/auth"
	"github.com/bemol/bmltok-api/internal/social"
)

func TestRecommenderConfigValidation(t *testing.T) {
	valid := DefaultRecommenderConfig(0.7)
	if err := ValidateRecommenderConfig(&valid); err != nil {
		t.Fatalf("Default config should be valid, got: %v", err)
	}

	// Test HybridAlpha range
	invalidAlpha := valid
	invalidAlpha.Recommendation.HybridAlpha = 0.0
	if err := ValidateRecommenderConfig(&invalidAlpha); err == nil {
		t.Errorf("Expected error for hybrid_alpha = 0, got nil")
	}

	invalidAlpha2 := valid
	invalidAlpha2.Recommendation.HybridAlpha = 1.05
	if err := ValidateRecommenderConfig(&invalidAlpha2); err == nil {
		t.Errorf("Expected error for hybrid_alpha > 1, got nil")
	}

	// Test UcbC range
	invalidC := valid
	invalidC.Recommendation.UcbC = -0.1
	if err := ValidateRecommenderConfig(&invalidC); err == nil {
		t.Errorf("Expected error for negative ucb_c, got nil")
	}

	// Test UcbGamma range
	invalidGamma := valid
	invalidGamma.Recommendation.UcbGamma = 100.0
	if err := ValidateRecommenderConfig(&invalidGamma); err == nil {
		t.Errorf("Expected error for excessive ucb_gamma, got nil")
	}

	// Test StatsRefreshSeconds range
	invalidRefresh := valid
	invalidRefresh.Recommendation.StatsRefreshSeconds = 2
	if err := ValidateRecommenderConfig(&invalidRefresh); err == nil {
		t.Errorf("Expected error for stats_refresh_seconds < 10, got nil")
	}

	// Test PostGap range
	invalidGap := valid
	invalidGap.Feed.PostGap = 0
	if err := ValidateRecommenderConfig(&invalidGap); err == nil {
		t.Errorf("Expected error for post_gap < 1, got nil")
	}
}

func TestRecommenderConfigInMemoryRuntimeAndFallback(t *testing.T) {
	srv := &Server{
		adminToken: "test-secret-token",
	}

	// Before init, check fallback default
	def := DefaultRecommenderConfig(0.7)
	srv.SetActiveRecommenderConfig(def)

	active := srv.GetActiveRecommenderConfig()
	if active.Recommendation.HybridAlpha != 0.7 {
		t.Errorf("Expected hybrid_alpha 0.7, got %f", active.Recommendation.HybridAlpha)
	}
	if active.Recommendation.UcbC != 0.5 {
		t.Errorf("Expected ucb_c 0.5, got %f", active.Recommendation.UcbC)
	}
	if active.Feed.PostGap != 4 {
		t.Errorf("Expected post_gap 4, got %d", active.Feed.PostGap)
	}

	// Update active in memory
	newCfg := def
	newCfg.ID = "recommender_v2"
	newCfg.Recommendation.HybridAlpha = 0.8
	newCfg.Feed.PostGap = 5
	srv.SetActiveRecommenderConfig(newCfg)

	updated := srv.GetActiveRecommenderConfig()
	if updated.ID != "recommender_v2" || updated.Recommendation.HybridAlpha != 0.8 || updated.Feed.PostGap != 5 {
		t.Errorf("Failed to update in-memory config: %+v", updated)
	}
}

func TestPublicConfigEndpoints(t *testing.T) {
	srv := &Server{
		adminToken: "test-secret-token",
	}
	srv.SetActiveRecommenderConfig(DefaultRecommenderConfig(0.7))

	// GET /config/weights
	req := httptest.NewRequest("GET", "/config/weights", nil)
	w := httptest.NewRecorder()
	srv.handleConfigWeights(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("Expected 200 from /config/weights, got %d", w.Code)
	}
	var weights map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &weights); err != nil {
		t.Fatalf("Failed to parse /config/weights response: %v", err)
	}
	if weights["manifest"] == nil || weights["values"] == nil {
		t.Fatalf("Missing manifest or values in weights bundle")
	}

	// GET /config/recommender
	reqRec := httptest.NewRequest("GET", "/config/recommender", nil)
	wRec := httptest.NewRecorder()
	srv.handleConfigRecommender(wRec, reqRec)

	if wRec.Code != http.StatusOK {
		t.Fatalf("Expected 200 from /config/recommender, got %d", wRec.Code)
	}
	var recCfg RecommenderConfig
	if err := json.Unmarshal(wRec.Body.Bytes(), &recCfg); err != nil {
		t.Fatalf("Failed to parse /config/recommender response: %v", err)
	}
	if recCfg.Recommendation.UcbC != 0.5 {
		t.Errorf("Expected ucb_c 0.5, got %f", recCfg.Recommendation.UcbC)
	}
}

func TestConfigDiffComputation(t *testing.T) {
	c1 := DefaultRecommenderConfig(0.7)
	c2 := c1
	c2.Recommendation.HybridAlpha = 0.85
	c2.Recommendation.UcbGamma = 0.35
	c2.Feed.PostGap = 6

	diff := computeConfigDiff(c1, c2)
	if len(diff) != 3 {
		t.Fatalf("Expected 3 diff fields, got %d: %+v", len(diff), diff)
	}
	if diff["hybrid_alpha"] == nil || diff["ucb_gamma"] == nil || diff["post_gap"] == nil {
		t.Errorf("Missing expected diff keys: %+v", diff)
	}
}

func TestAdminDraftCreationAndValidation(t *testing.T) {
	srv := &Server{
		adminToken: "test-token",
	}
	srv.SetActiveRecommenderConfig(DefaultRecommenderConfig(0.7))

	// Invalid payload (post_gap = 0)
	invalidJSON := `{"recommendation": {"hybrid_alpha": 0.7, "ucb_c": 0.5, "ucb_gamma": 0.2, "ucb_warm_threshold": 50, "stats_refresh_seconds": 300}, "feed": {"post_gap": 0}}`
	req := httptest.NewRequest("POST", "/admin/recommender/configs", bytes.NewBufferString(invalidJSON))
	ctx := auth.WithIdentity(req.Context(), "admin-1", "admin@bemol.com.br")
	req = req.WithContext(ctx)

	w := httptest.NewRecorder()
	srv.handleAdminRecommenderConfigs(w, req)
	if w.Code != http.StatusBadRequest {
		t.Errorf("Expected 400 for invalid draft config, got %d", w.Code)
	}

	// Valid payload creates draft with status=draft
	validJSON := `{"version": "recommender_v2", "recommendation": {"hybrid_alpha": 0.75, "ucb_c": 0.6, "ucb_gamma": 0.25, "ucb_warm_threshold": 40, "stats_refresh_seconds": 200}, "feed": {"post_gap": 5}, "change_reason": "Testing new balance"}`
	reqValid := httptest.NewRequest("POST", "/admin/recommender/configs", bytes.NewBufferString(validJSON))
	reqValid = reqValid.WithContext(ctx)
	wValid := httptest.NewRecorder()
	srv.handleAdminRecommenderConfigs(wValid, reqValid)

	if wValid.Code != http.StatusCreated {
		t.Fatalf("Expected 201 for valid draft creation, got %d (body: %s)", wValid.Code, wValid.Body.String())
	}

	var created RecommenderConfig
	if err := json.Unmarshal(wValid.Body.Bytes(), &created); err != nil {
		t.Fatalf("Failed to parse created draft: %v", err)
	}
	if created.Status != ConfigStatusDraft {
		t.Errorf("Newly created config MUST have status=draft, got %s", created.Status)
	}
	if created.CreatedBy != "admin@bemol.com.br" {
		t.Errorf("Expected CreatedBy to be actor email, got %s", created.CreatedBy)
	}
}

func TestInterleaveFeedRespectsDynamicGap(t *testing.T) {
	products := []feedItem{
		{Type: "product", ProductID: "p1"},
		{Type: "product", ProductID: "p2"},
		{Type: "product", ProductID: "p3"},
		{Type: "product", ProductID: "p4"},
		{Type: "product", ProductID: "p5"},
		{Type: "product", ProductID: "p6"},
	}
	posts := []eligiblePost{
		{doc: social.PostDoc{ID: "post1", ProductID: "x1"}},
		{doc: social.PostDoc{ID: "post2", ProductID: "x2"}},
	}

	// Gap = 2: 1 post every 2 products
	mixedGap2 := interleaveFeed(products, posts, 2)
	postCount := 0
	for _, item := range mixedGap2 {
		if item.Type == "post" {
			postCount++
		}
	}
	if postCount != 2 {
		t.Errorf("Expected 2 posts interleaved with gap=2, got %d", postCount)
	}

	// Gap = 10: products length is 6, so 0 posts inserted
	mixedGap10 := interleaveFeed(products, posts, 10)
	postCount10 := 0
	for _, item := range mixedGap10 {
		if item.Type == "post" {
			postCount10++
		}
	}
	if postCount10 != 0 {
		t.Errorf("Expected 0 posts interleaved with gap=10 on 6 products, got %d", postCount10)
	}
}
