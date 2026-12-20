package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bemol/bmltok-api/internal/auth"
	"github.com/bemol/bmltok-api/internal/ranker"
)

func TestConfigDiffComputation(t *testing.T) {
	c1 := ranker.DefaultConfig(0.7)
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
	srv.configStore().SetActive(ranker.DefaultConfig(0.7))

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

