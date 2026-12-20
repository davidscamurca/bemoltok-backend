package main

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bemol/bmltok-api/internal/auth"
	"github.com/bemol/bmltok-api/internal/catalog"
	"github.com/bemol/bmltok-api/internal/merchandising"
	"github.com/bemol/bmltok-api/internal/profile"
)

func TestRecommendV2NumericalScenario(t *testing.T) {
	pSams := 2400.0
	pLG := 2600.0
	pSofa := 2200.0

	idx := &catalog.Index{
		ClientMap:  map[string]int{"cli_joao": 0},
		ProductMap: map[string]int{"P_SAMS": 0, "P_LG": 1, "P_SOFA": 2},
		ClientEmb:  []float32{1, 0},
		ProductEmb: []float32{
			0.78, 0, // P_SAMS
			0.82, 0, // P_LG (slightly higher raw emb)
			-0.20, 0, // P_SOFA
		},
		ProductPop: []float32{0.60, 0.65, 0.70},
		ClientIDs:  []string{"cli_joao"},
		ProductIDs: []string{"P_SAMS", "P_LG", "P_SOFA"},
		Meta: map[string]catalog.ProductMeta{
			"P_SAMS": {Name: "Smart TV Samsung 50 4K", Category: "tv", Price: &pSams},
			"P_LG":   {Name: "Smart TV LG 55 4K", Category: "tv", Price: &pLG},
			"P_SOFA": {Name: "Sofa 3 Lugares Retratil", Category: "moveis", Price: &pSofa},
		},
		Dims:  2,
		Alpha: 0.7,
	}

	profiles := profile.NewAffinityStore(nil, 100)
	ctx := context.Background()
	now := time.Now().UTC()
	weights := profile.DefaultEventWeights()

	// Joao liked an LG TV (similar to TVs), skipped a Sofa, and saw P_LG twice without clicking.
	pTV := 2300.0
	profiles.ApplyEvent(ctx, "uid_joao", profile.InteractionSignal{
		ProductID: "P_OTHER_TV", Category: "tv", Kind: "like", Value: 1.0,
		At: now.Format(time.RFC3339), Name: "Smart TV 4K", Price: &pTV,
	}, []float32{1, 0}, "Smart TV 4K", "", weights)
	profiles.ApplyEvent(ctx, "uid_joao", profile.InteractionSignal{
		ProductID: "P_OTHER_SOFA", Category: "moveis", Kind: "skip", Value: 1.0,
		At: now.Format(time.RFC3339), Name: "Sofa",
	}, []float32{-1, 0}, "Sofa", "", weights)
	profiles.ApplyEvent(ctx, "uid_joao", profile.InteractionSignal{
		ProductID: "P_LG", Category: "tv", Kind: "view", Value: 1.0, At: now.Format(time.RFC3339),
	}, nil, "Smart TV LG 55 4K", "", weights)
	profiles.ApplyEvent(ctx, "uid_joao", profile.InteractionSignal{
		ProductID: "P_LG", Category: "tv", Kind: "view", Value: 1.0, At: now.Format(time.RFC3339),
	}, nil, "Smart TV LG 55 4K", "", weights)

	merch := merchandising.NewEngine(idx)
	merch.CompileRules([]merchandising.MerchandisingRule{
		{
			ID:     "semana_samsung",
			Name:   "Semana Samsung",
			Active: true,
			Target: merchandising.MerchTarget{Tokens: []string{"samsung"}},
			Action: merchandising.MerchAction{Mode: "boost", Multiplier: 1.40},
		},
	}, now)

	srv := &Server{
		indexStore: catalog.NewIndexStore(idx),
		profiles: profiles,
		merch:    merch,
	}

	recs, err := srv.RecommendV2(ctx, "uid_joao", "cli_joao", RankOptions{Limit: 3, Now: now})
	if err != nil {
		t.Fatalf("RecommendV2 error: %v", err)
	}
	if len(recs) != 3 {
		t.Fatalf("expected 3 recs, got %d", len(recs))
	}
	// Disable exploration randomness check by verifying exact order: P_SAMS > P_LG > P_SOFA
	if recs[0].ProductID != "P_SAMS" {
		t.Fatalf("expected P_SAMS #1 (promoted + unseen), got %s (order: %s, %s, %s)",
			recs[0].ProductID, recs[0].ProductID, recs[1].ProductID, recs[2].ProductID)
	}
	if recs[2].ProductID != "P_SOFA" {
		t.Fatalf("expected P_SOFA last (skipped category), got %s", recs[2].ProductID)
	}
}

func TestRecommendV2ColdStartAndOnboarding(t *testing.T) {
	p1 := 200.0
	p2 := 1500.0
	idx := &catalog.Index{
		ClientMap:  map[string]int{"cli_old": 0},
		ProductMap: map[string]int{"P1": 0, "P2": 1},
		ClientEmb:  []float32{1, 0},
		ProductEmb: []float32{1, 0, 0, 1},
		ProductPop: []float32{0.3, 0.8},
		ClientIDs:  []string{"cli_old"},
		ProductIDs: []string{"P1", "P2"},
		Meta: map[string]catalog.ProductMeta{
			"P1": {Name: "Fone Bluetooth", Category: "audio", Price: &p1},
			"P2": {Name: "Smartphone X", Category: "smartphones", Price: &p2},
		},
		Dims:  2,
		Alpha: 0.7,
	}

	srv := &Server{
		indexStore: catalog.NewIndexStore(idx),
		profiles: profile.NewAffinityStore(nil, 100),
		merch:    merchandising.NewEngine(idx),
	}
	srv.accounts = profile.NewAccountStore(nil, nil)
	srv.accounts.CacheClientID("uid_cold", "")

	// 1. GET /onboarding/categories
	req := httptest.NewRequest(http.MethodGet, "/onboarding/categories", nil)
	rr := httptest.NewRecorder()
	profile.NewHandler(srv.accountStore(), srv.profiles, srv.indexStore, srv.media, nil, "").HandleOnboardingCategories(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 on /onboarding/categories, got %d", rr.Code)
	}
	var catResp struct {
		Categories []struct {
			ID           string `json:"id"`
			Label        string `json:"label"`
			ProductCount int    `json:"product_count"`
		} `json:"categories"`
	}
	if err := json.NewDecoder(rr.Body).Decode(&catResp); err != nil {
		t.Fatalf("decode categories: %v", err)
	}
	if len(catResp.Categories) != 2 {
		t.Fatalf("expected 2 categories, got %d", len(catResp.Categories))
	}

	// 2. POST /me/interests with "audio"
	body, _ := json.Marshal(map[string]interface{}{"categories": []string{"audio"}, "skipped": false})
	req = httptest.NewRequest(http.MethodPost, "/me/interests", bytes.NewReader(body))
	req = req.WithContext(auth.WithIdentity(req.Context(), "uid_new", ""))
	rr = httptest.NewRecorder()
	profile.NewHandler(srv.accountStore(), srv.profiles, srv.indexStore, srv.media, nil, "").HandleSetInterests(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 on /me/interests, got %d: %s", rr.Code, rr.Body.String())
	}

	prof := srv.profiles.GetOrLoad(context.Background(), "uid_new")
	if !prof.OnboardingCompleted || len(prof.SessionVector) != 2 {
		t.Fatalf("expected onboarding completed and 2d centroid vector, got %+v", prof)
	}
	// Centroid of "audio" (P1 = [1, 0]) -> L2 norm ~ 1.0
	norm := math.Sqrt(float64(prof.SessionVector[0]*prof.SessionVector[0] + prof.SessionVector[1]*prof.SessionVector[1]))
	if math.Abs(norm-1.0) > 1e-5 {
		t.Fatalf("expected L2-normalized centroid, got norm=%f", norm)
	}

	// 3. Cold-start RecommendV2 with empty clientID (never 404/422)
	recs, err := srv.RecommendV2(context.Background(), "uid_new", "", RankOptions{Limit: 2})
	if err != nil {
		t.Fatalf("cold-start RecommendV2 failed: %v", err)
	}
	if len(recs) != 2 || recs[0].ProductID != "P1" {
		t.Fatalf("expected P1 (audio) #1 for user who selected audio, got %+v", recs)
	}

	// 4. POST /me/interests skipped=true for another user
	skipBody, _ := json.Marshal(map[string]interface{}{"skipped": true})
	req = httptest.NewRequest(http.MethodPost, "/me/interests", bytes.NewReader(skipBody))
	req = req.WithContext(auth.WithIdentity(req.Context(), "uid_skip", ""))
	rr = httptest.NewRecorder()
	profile.NewHandler(srv.accountStore(), srv.profiles, srv.indexStore, srv.media, nil, "").HandleSetInterests(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 on skipped /me/interests, got %d", rr.Code)
	}
	if !srv.profiles.GetOrLoad(context.Background(), "uid_skip").OnboardingCompleted {
		t.Fatalf("expected OnboardingCompleted=true after skip")
	}
}

func TestAssembleWindowV2AntiMonotonyAndQuota(t *testing.T) {
	p := 100.0
	idx := &catalog.Index{
		ProductMap: map[string]int{"A1": 0, "A2": 1, "A3": 2, "A4": 3, "B1": 4},
		ProductIDs: []string{"A1", "A2", "A3", "A4", "B1"},
		Meta: map[string]catalog.ProductMeta{
			"A1": {Name: "Item A1", Category: "catA", Price: &p},
			"A2": {Name: "Item A2", Category: "catA", Price: &p},
			"A3": {Name: "Item A3", Category: "catA", Price: &p},
			"A4": {Name: "Item A4", Category: "catA", Price: &p},
			"B1": {Name: "Item B1", Category: "catB", Price: &p},
		},
	}
	cands := []candScoredV2{
		{idx: 0, score: 0.99},
		{idx: 1, score: 0.98},
		{idx: 2, score: 0.97},
		{idx: 3, score: 0.96},
		{idx: 4, score: 0.50},
	}
	cfg := RecommenderParams{ExploreRatio: 0.0, MaxConsecutiveCategory: 2}.normalizedV2()
	// Note: normalizedV2 sets ExploreRatio=0.20 if 0; test explicit anti-monotony with 0 explore
	cfg.ExploreRatio = 0.0

	quotaRules := []merchandising.QuotaRule{
		{RuleID: "q_catB", EveryN: 2, EligibleSet: map[int]struct{}{4: {}}},
	}

	out := assembleWindowV2(idx, nil, cands, quotaRules, 4, cfg)
	if len(out) != 4 {
		t.Fatalf("expected 4 items, got %d", len(out))
	}
	// Slot 2 (pos=1, 1-indexed=2) must be B1 from merch_quota
	if out[1].ProductID != "B1" || out[1].SlotType != "merch_quota" {
		t.Fatalf("expected slot 2 to be B1 merch_quota, got %+v", out[1])
	}
	// Check max 2 consecutive catA
	consec := 0
	for _, r := range out {
		if r.Category == "catA" {
			consec++
			if consec > 2 {
				t.Fatalf("violated anti-monotony: >2 consecutive catA items in %+v", out)
			}
		} else {
			consec = 0
		}
	}
}

func TestHandleFeedV2MicroWindowAndExclude(t *testing.T) {
	p := 199.90
	idx := &catalog.Index{
		ClientMap:  map[string]int{},
		ProductMap: map[string]int{"P1": 0, "P2": 1, "P3": 2},
		ProductEmb: []float32{1, 0, 0.8, 0, 0.5, 0},
		ProductPop: []float32{0.9, 0.7, 0.5},
		ProductIDs: []string{"P1", "P2", "P3"},
		Meta: map[string]catalog.ProductMeta{
			"P1": {Name: "Prod 1", Category: "c1", Price: &p},
			"P2": {Name: "Prod 2", Category: "c2", Price: &p},
			"P3": {Name: "Prod 3", Category: "c3", Price: &p},
		},
		Dims:  2,
		Alpha: 0.7,
	}

	srv := &Server{
		indexStore:   catalog.NewIndexStore(idx),
		
		profiles:      profile.NewAffinityStore(nil, 100),
		merch:         merchandising.NewEngine(idx),
	}
	srv.accounts = profile.NewAccountStore(nil, nil)
	srv.accounts.CacheClientID("uid_cold", "")

	req := httptest.NewRequest(http.MethodGet, "/feed?version=2&limit=2&exclude=P1", nil)
	req = req.WithContext(auth.WithIdentity(req.Context(), "uid_cold", ""))
	rr := httptest.NewRecorder()
	srv.handleFeed(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 on v2 cold-start feed, got %d: %s", rr.Code, rr.Body.String())
	}
	var resp feedResponse
	if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
		t.Fatalf("decode feedResponse: %v", err)
	}
	if len(resp.Items) != 2 {
		t.Fatalf("expected 2 items, got %d", len(resp.Items))
	}
	for _, it := range resp.Items {
		if it.ProductID == "P1" {
			t.Fatalf("excluded P1 should not appear in v2 feed")
		}
		if it.SlotType == "" {
			t.Fatalf("expected slot_type populated on v2 item: %+v", it)
		}
	}
}
