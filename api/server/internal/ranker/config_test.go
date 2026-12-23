package ranker

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

)

func TestRecommenderConfigValidation(t *testing.T) {
	valid := DefaultConfig(0.7)
	if err := ValidateConfig(&valid); err != nil {
		t.Fatalf("Default config should be valid, got: %v", err)
	}

	// Test HybridAlpha range
	invalidAlpha := valid
	invalidAlpha.Recommendation.HybridAlpha = 0.0
	if err := ValidateConfig(&invalidAlpha); err == nil {
		t.Errorf("Expected error for hybrid_alpha = 0, got nil")
	}

	invalidAlpha2 := valid
	invalidAlpha2.Recommendation.HybridAlpha = 1.05
	if err := ValidateConfig(&invalidAlpha2); err == nil {
		t.Errorf("Expected error for hybrid_alpha > 1, got nil")
	}

	// Test UcbC range
	invalidC := valid
	invalidC.Recommendation.UcbC = -0.1
	if err := ValidateConfig(&invalidC); err == nil {
		t.Errorf("Expected error for negative ucb_c, got nil")
	}

	// Test UcbGamma range
	invalidGamma := valid
	invalidGamma.Recommendation.UcbGamma = 100.0
	if err := ValidateConfig(&invalidGamma); err == nil {
		t.Errorf("Expected error for excessive ucb_gamma, got nil")
	}

	// Test StatsRefreshSeconds range
	invalidRefresh := valid
	invalidRefresh.Recommendation.StatsRefreshSeconds = 2
	if err := ValidateConfig(&invalidRefresh); err == nil {
		t.Errorf("Expected error for stats_refresh_seconds < 10, got nil")
	}

	// Test PostGap range
	invalidGap := valid
	invalidGap.Feed.PostGap = 0
	if err := ValidateConfig(&invalidGap); err == nil {
		t.Errorf("Expected error for post_gap < 1, got nil")
	}
}

func TestRecommenderConfigInMemoryRuntimeAndFallback(t *testing.T) {
	cs := NewConfigStore(nil, 0.7)

	// Before init, check fallback default
	def := DefaultConfig(0.7)
	cs.SetActive(def)

	active := cs.GetActive()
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
	cs.SetActive(newCfg)

	updated := cs.GetActive()
	if updated.ID != "recommender_v2" || updated.Recommendation.HybridAlpha != 0.8 || updated.Feed.PostGap != 5 {
		t.Errorf("Failed to update in-memory config: %+v", updated)
	}
}

func TestPublicConfigEndpoints(t *testing.T) {
	cs := NewConfigStore(nil, 0.7)
	cs.SetActive(DefaultConfig(0.7))

	// GET /config/weights
	req := httptest.NewRequest("GET", "/config/weights", nil)
	w := httptest.NewRecorder()
	cs.HandleConfigWeights(w, req)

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
	cs.HandleConfigRecommender(wRec, reqRec)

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

