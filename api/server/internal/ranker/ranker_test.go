package ranker

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bemol/bmltok-api/internal/auth"
	"github.com/bemol/bmltok-api/internal/catalog"
	"github.com/bemol/bmltok-api/internal/events"
	"github.com/bemol/bmltok-api/internal/merchandising"
	"github.com/bemol/bmltok-api/internal/profile"
)

func newRankerTestEngine(t *testing.T) *Engine {
	t.Helper()
	dir := t.TempDir()
	meta := catalog.Meta{NClients: 2, NProducts: 3, Dims: 4, HybridAlpha: 0.7}
	mb, _ := json.Marshal(meta)
	_ = os.WriteFile(filepath.Join(dir, "meta.json"), mb, 0o600)
	_ = os.WriteFile(filepath.Join(dir, "client_ids.json"), []byte(`["C1","C2"]`), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "product_ids.json"), []byte(`["P1","P2","P3"]`), 0o600)
	wf := func(name string, vals []float32) {
		var b bytes.Buffer
		_ = binary.Write(&b, binary.LittleEndian, vals)
		_ = os.WriteFile(filepath.Join(dir, name), b.Bytes(), 0o600)
	}
	wf("client_embeddings.bin", []float32{1, 0, 0, 0, 0, 1, 0, 0})
	wf("product_embeddings.bin", []float32{1, 0, 0, 0, 0.6, 0.8, 0, 0, 0.2, 0.1, 0.9, 0})
	wf("product_popularity.bin", []float32{0.1, 0.5, 0.9})
	p1, p2, p3 := 100.0, 200.0, 300.0
	pm, _ := json.Marshal(map[string]catalog.ProductMeta{
		"P1": {Name: "Produto Um", Category: "126", Price: &p1},
		"P2": {Name: "Produto Dois", Category: "130", Price: &p2},
		"P3": {Name: "Produto Tres", Category: "114", Price: &p3},
	})
	_ = os.WriteFile(filepath.Join(dir, "product_meta.json"), pm, 0o600)
	idx, err := catalog.LoadIndex(dir)
	if err != nil {
		t.Fatalf("LoadIndex: %v", err)
	}
	return NewEngine(
		catalog.NewIndexStore(idx),
		NewConfigStore(nil, idx.Alpha),
		merchandising.NewEngine(idx),
		profile.NewAffinityStore(nil, profile.DefaultMaxCachedUsers),
		profile.NewAccountStore(nil, nil),
		nil,
		nil,
		true,
	)
}

func almostEqual(a, b, tol float64) bool {
	return math.Abs(a-b) <= tol
}

func TestBuildUCBScoresCharacterization(t *testing.T) {
	productIDs := []string{"UNSEEN", "ZERO_IMP", "PARTIAL", "WARM"}
	stats := map[string]events.ProductStats{
		"ZERO_IMP": {Impressions: 0, PositiveSignals: 0},
		"PARTIAL":  {Impressions: 10, PositiveSignals: 3},
		"WARM":     {Impressions: 50, PositiveSignals: 25},
	}
	scores := BuildUCBScores(productIDs, stats, 100, 0.5, 50)
	if len(scores) != len(productIDs) {
		t.Fatalf("len(scores)=%d, want %d", len(scores), len(productIDs))
	}
	if scores[0] != 1.0 || scores[1] != 1.0 {
		t.Fatalf("unseen/zero scores=%v,%v, want 1.0", scores[0], scores[1])
	}
	wantPartial := float32(3.0/10.0) + 0.5*float32(math.Sqrt(math.Log(101.0)/10.0))
	if !almostEqual(float64(scores[2]), float64(wantPartial), 1e-6) {
		t.Fatalf("partial score=%v, want %v", scores[2], wantPartial)
	}
	if scores[3] != 0.0 {
		t.Fatalf("warm score=%v, want 0.0", scores[3])
	}

	// Negative c / non-positive warmThreshold fall back to defaults.
	defaults := BuildUCBScores([]string{"PARTIAL"}, stats, 100, -1, 0)
	wantDefault := float32(3.0/10.0) + float32(UCBC)*float32(math.Sqrt(math.Log(101.0)/10.0))
	if !almostEqual(float64(defaults[0]), float64(wantDefault), 1e-6) {
		t.Fatalf("default fallback score=%v, want %v", defaults[0], wantDefault)
	}
}

func TestRecommendAndSimilarGoldenOutputs(t *testing.T) {
	eng := newRankerTestEngine(t)

	// Without UCB:
	//   C1=[1,0,0,0], alpha=0.7, beta=0.3
	//   P1: 0.7*1.0 + 0.3*0.1 = 0.73
	//   P2: 0.7*0.6 + 0.3*0.5 = 0.57
	//   P3: 0.7*0.2 + 0.3*0.9 = 0.41
	recs, err := eng.Recommend("C1", 3)
	if err != nil {
		t.Fatalf("Recommend: %v", err)
	}
	wantIDs := []string{"P1", "P2", "P3"}
	wantScores := []float64{0.73, 0.57, 0.41}
	sumScores := 0.73 + 0.57 + 0.41
	for i, r := range recs {
		if r.Rank != i+1 || r.ProductID != wantIDs[i] {
			t.Fatalf("rank %d: got (%d,%s), want (%d,%s)", i, r.Rank, r.ProductID, i+1, wantIDs[i])
		}
		if !almostEqual(r.Score, wantScores[i], 1e-6) {
			t.Fatalf("rank %d score: got %f, want %f", i, r.Score, wantScores[i])
		}
		if !almostEqual(r.Propensity, wantScores[i]/sumScores, 1e-6) {
			t.Fatalf("rank %d propensity: got %f, want %f", i, r.Propensity, wantScores[i]/sumScores)
		}
		if !r.IsNew {
			t.Fatalf("rank %d expected IsNew=true", i)
		}
	}

	// With UCB boost: P3 gets unseen boost 1.0 (+gamma*1.0 = +0.20 => 0.61), moving ahead of warm P2 (0.57).
	stats := map[string]events.ProductStats{
		"P1": {Impressions: 60, PositiveSignals: 20},
		"P2": {Impressions: 50, PositiveSignals: 10},
	}
	eng.SetProductStatsForTest(stats, 110, BuildUCBScores(eng.indexStore.Get().ProductIDs, stats, 110, 0.5, 50))
	recsUCB, err := eng.Recommend("C1", 3)
	if err != nil {
		t.Fatalf("Recommend with UCB: %v", err)
	}
	if recsUCB[0].ProductID != "P1" || recsUCB[1].ProductID != "P3" || recsUCB[2].ProductID != "P2" {
		t.Fatalf("unexpected UCB order: %+v", recsUCB)
	}
	if recsUCB[0].IsNew || !recsUCB[1].IsNew || recsUCB[2].IsNew {
		t.Fatalf("unexpected IsNew flags with UCB: %+v", recsUCB)
	}
	if !almostEqual(recsUCB[1].Score, 0.41+float64(UCBGamma)*1.0, 1e-6) {
		t.Fatalf("P3 UCB score=%f, want %f", recsUCB[1].Score, 0.41+float64(UCBGamma))
	}

	// Unknown client returns error.
	if _, err := eng.Recommend("UNKNOWN", 3); err == nil {
		t.Fatal("expected error for unknown client")
	}

	// Similar excludes self (P1) and orders strictly by dot product: P2 (0.6) > P3 (0.2).
	sims, err := eng.Similar("P1", 2)
	if err != nil {
		t.Fatalf("Similar: %v", err)
	}
	if len(sims) != 2 || sims[0].ProductID != "P2" || sims[1].ProductID != "P3" {
		t.Fatalf("unexpected similar items: %+v", sims)
	}
	if !almostEqual(sims[0].Score, 0.6, 1e-6) || !almostEqual(sims[1].Score, 0.2, 1e-6) {
		t.Fatalf("unexpected similar scores: %+v", sims)
	}
	if _, err := eng.Similar("UNKNOWN", 2); err == nil {
		t.Fatal("expected error for unknown product")
	}
}

func TestRecommendAndSimilarHTTPHandlers(t *testing.T) {
	eng := newRankerTestEngine(t)

	// 200 via legacy path
	req := httptest.NewRequest(http.MethodGet, "/recommend/C1?k=2", nil)
	rec := httptest.NewRecorder()
	eng.HandleRecommend(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("legacy /recommend/C1: got %d, want 200", rec.Code)
	}
	var rr RecommendResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &rr); err != nil {
		t.Fatal(err)
	}
	if rr.ClientID != "C1" || len(rr.Recommendations) != 2 || rr.LatencyMs < 0 {
		t.Fatalf("unexpected recommend response: %+v", rr)
	}

	// 200 via token context + cached clientID
	eng.accounts.CacheClientID("uid_linked", "C1")
	req = httptest.NewRequest(http.MethodGet, "/recommend?k=1", nil)
	req = req.WithContext(auth.WithIdentity(req.Context(), "uid_linked", ""))
	rec = httptest.NewRecorder()
	eng.HandleRecommend(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("token /recommend: got %d, want 200", rec.Code)
	}

	// 409 via token context + empty cached clientID (errNoClientLink offline)
	eng.accounts.CacheClientID("uid_unlinked", "")
	req = httptest.NewRequest(http.MethodGet, "/recommend", nil)
	req = req.WithContext(auth.WithIdentity(req.Context(), "uid_unlinked", ""))
	rec = httptest.NewRecorder()
	eng.HandleRecommend(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("unlinked /recommend: got %d, want 409", rec.Code)
	}

	// 401 without client_id or token
	req = httptest.NewRequest(http.MethodGet, "/recommend", nil)
	rec = httptest.NewRecorder()
	eng.HandleRecommend(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("anon /recommend: got %d, want 401", rec.Code)
	}

	// 404 unknown client
	req = httptest.NewRequest(http.MethodGet, "/recommend/NOPE", nil)
	rec = httptest.NewRecorder()
	eng.HandleRecommend(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown /recommend/NOPE: got %d, want 404", rec.Code)
	}

	// /similar/ error cases
	req = httptest.NewRequest(http.MethodGet, "/similar/", nil)
	rec = httptest.NewRecorder()
	eng.HandleSimilar(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing id /similar/: got %d, want 400", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/similar/NOPE", nil)
	rec = httptest.NewRecorder()
	eng.HandleSimilar(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown /similar/NOPE: got %d, want 404", rec.Code)
	}

	// /similar/ with VTEX stock filter (httptest server)
	vtexSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/catalog_system/pub/products/search/" {
			_, _ = w.Write([]byte(`[{"productReference":"P2","link":"https://www.bemol.com.br/p2/p","brand":"Bemol","items":[{"images":[{"imageUrl":"https://cdn.example/p2.jpg"}],"sellers":[{"commertialOffer":{"IsAvailable":true,"Price":150,"ListPrice":199,"AvailableQuantity":5}}]}]}]`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer vtexSrv.Close()

	eng.vtex = catalog.NewVTEXClient(vtexSrv.URL, "k", "t", vtexSrv.Client())
	req = httptest.NewRequest(http.MethodGet, "/similar/P1?k=2", nil)
	rec = httptest.NewRecorder()
	eng.HandleSimilar(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("/similar/P1 with vtex: got %d, want 200", rec.Code)
	}
	var sr SimilarResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &sr); err != nil {
		t.Fatal(err)
	}
	if len(sr.Similar) != 1 || sr.Similar[0].ProductID != "P2" || sr.Similar[0].Price == nil || *sr.Similar[0].Price != 150 {
		t.Fatalf("unexpected vtex-filtered similar: %+v", sr.Similar)
	}
}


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

	srv := NewEngine(catalog.NewIndexStore(idx), nil, merch, profiles, nil, nil, nil, false)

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

	srv := NewEngine(catalog.NewIndexStore(idx), nil, merchandising.NewEngine(idx), profile.NewAffinityStore(nil, 100), nil, nil, nil, false)
	srv.accounts = profile.NewAccountStore(nil, nil)
	srv.accounts.CacheClientID("uid_cold", "")

	// 1. GET /onboarding/categories
	req := httptest.NewRequest(http.MethodGet, "/onboarding/categories", nil)
	rr := httptest.NewRecorder()
	profile.NewHandler(srv.accounts, srv.affinity, srv.indexStore, nil, nil, "").HandleOnboardingCategories(rr, req)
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
	profile.NewHandler(srv.accounts, srv.affinity, srv.indexStore, nil, nil, "").HandleSetInterests(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 on /me/interests, got %d: %s", rr.Code, rr.Body.String())
	}

	prof := srv.affinity.GetOrLoad(context.Background(), "uid_new")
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
	profile.NewHandler(srv.accounts, srv.affinity, srv.indexStore, nil, nil, "").HandleSetInterests(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 on skipped /me/interests, got %d", rr.Code)
	}
	if !srv.affinity.GetOrLoad(context.Background(), "uid_skip").OnboardingCompleted {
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
	cfg := RecommenderParams{ExploreRatio: 0.0, MaxConsecutiveCategory: 2}.NormalizedV2()
	// Note: normalizedV2 sets ExploreRatio=0.20 if 0; test explicit anti-monotony with 0 explore
	cfg.ExploreRatio = 0.0

	quotaRules := []merchandising.QuotaRule{
		{RuleID: "q_catB", EveryN: 2, EligibleSet: map[int]struct{}{4: {}}},
	}

	out := assembleWindowV2(idx, nil, cands, quotaRules, 4, cfg, nil)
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

func TestHandleRecommendAntiIDOR(t *testing.T) {
	idx := &catalog.Index{
		ClientMap:  map[string]int{"C1": 0, "C2": 1},
		ProductMap: map[string]int{"P1": 0, "P2": 1},
		ClientEmb:  []float32{1, 0, 0, 1},
		ProductEmb: []float32{1, 0, 0, 1},
		ProductPop: []float32{0.5, 0.5},
		ClientIDs:  []string{"C1", "C2"},
		ProductIDs: []string{"P1", "P2"},
		Meta: map[string]catalog.ProductMeta{
			"P1": {Name: "Prod 1", Category: "cat1"},
			"P2": {Name: "Prod 2", Category: "cat2"},
		},
		Dims:  2,
		Alpha: 0.7,
	}

	accounts := profile.NewAccountStore(nil, nil)
	accounts.CacheClientLink("u_verified", "C1", true)
	accounts.CacheClientLink("u_unverified", "C1", false)

	authSvc := auth.NewService(nil, nil, nil, auth.Config{
		AuthRequired: true,
		AdminEmails:  []string{"admin@bemol.com.br"},
	})
	eng := NewEngine(catalog.NewIndexStore(idx), nil, nil, nil, accounts, nil, nil, false)
	eng.SetAuthPolicy(authSvc, false)

	// 1. Third-party client_id requested by non-admin -> 403 Forbidden
	req := httptest.NewRequest(http.MethodGet, "/recommend/C2", nil)
	req = req.WithContext(auth.WithIdentity(req.Context(), "u_verified", "user@bemol.com.br"))
	rr := httptest.NewRecorder()
	eng.HandleRecommend(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("third-party client_id: got %d, want 403 (body=%s)", rr.Code, rr.Body.String())
	}

	// 2. Own unverified client_id when ALLOW_SELF_DECLARED_CLIENT_ID=false -> 403 Forbidden
	req = httptest.NewRequest(http.MethodGet, "/recommend/C1", nil)
	req = req.WithContext(auth.WithIdentity(req.Context(), "u_unverified", "unver@bemol.com.br"))
	rr = httptest.NewRecorder()
	eng.HandleRecommend(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("unverified link with self-declared disabled: got %d, want 403 (body=%s)", rr.Code, rr.Body.String())
	}

	// 3. Own verified client_id -> 200 OK
	req = httptest.NewRequest(http.MethodGet, "/recommend/C1", nil)
	req = req.WithContext(auth.WithIdentity(req.Context(), "u_verified", "user@bemol.com.br"))
	rr = httptest.NewRecorder()
	eng.HandleRecommend(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("own verified client_id: got %d, want 200 (body=%s)", rr.Code, rr.Body.String())
	}

	// 4. Admin can query any client_id -> 200 OK
	req = httptest.NewRequest(http.MethodGet, "/recommend/C2", nil)
	req = req.WithContext(auth.WithIdentity(req.Context(), "u_admin", "admin@bemol.com.br"))
	rr = httptest.NewRecorder()
	eng.HandleRecommend(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("admin querying C2: got %d, want 200 (body=%s)", rr.Code, rr.Body.String())
	}
}

