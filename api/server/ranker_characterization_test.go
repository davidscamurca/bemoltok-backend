package main

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/bemol/bmltok-api/internal/auth"
)

func almostEqual(a, b, tol float64) bool {
	return math.Abs(a-b) <= tol
}

func TestLoadIndexNewAndLegacyFormats(t *testing.T) {
	t.Run("new format", func(t *testing.T) {
		dir := t.TempDir()
		writeTestArtifacts(t, dir, false)

		idx, err := loadIndex(dir)
		if err != nil {
			t.Fatalf("loadIndex new: %v", err)
		}
		if idx.Dims != 4 || len(idx.ClientIDs) != 2 || len(idx.ProductIDs) != 3 {
			t.Fatalf("unexpected dimensions: dims=%d clients=%d products=%d", idx.Dims, len(idx.ClientIDs), len(idx.ProductIDs))
		}
		if !almostEqual(float64(idx.Alpha), 0.7, 1e-6) {
			t.Fatalf("alpha=%v, want 0.7", idx.Alpha)
		}
		if idx.Meta["P1"].Category != "126" || idx.Meta["P1"].Price == nil || *idx.Meta["P1"].Price != 100.0 {
			t.Fatalf("unexpected P1 meta: %+v", idx.Meta["P1"])
		}
		if !almostEqual(float64(idx.ProductPop[2]), 0.9, 1e-6) {
			t.Fatalf("pop[2]=%v, want 0.9", idx.ProductPop[2])
		}
	})

	t.Run("legacy format", func(t *testing.T) {
		dir := t.TempDir()
		writeTestArtifacts(t, dir, true)

		idx, err := loadIndex(dir)
		if err != nil {
			t.Fatalf("loadIndex legacy: %v", err)
		}
		if idx.ClientIDs[0] != "101" || idx.ClientIDs[1] != "102" {
			t.Fatalf("legacy clientIDs=%v, want [101 102]", idx.ClientIDs)
		}
		if idx.Meta["P1"].Name != "Produto Um" || idx.Meta["P1"].Category != "" {
			t.Fatalf("unexpected legacy P1 meta: %+v", idx.Meta["P1"])
		}
		if !almostEqual(float64(idx.Alpha), 0.7, 1e-6) {
			t.Fatalf("alpha fallback=%v, want 0.7", idx.Alpha)
		}
		for i, p := range idx.ProductPop {
			if p != 0 {
				t.Fatalf("expected zero popularity when file missing, got pop[%d]=%v", i, p)
			}
		}
	})

	t.Run("missing meta.json", func(t *testing.T) {
		if _, err := loadIndex(t.TempDir()); err == nil {
			t.Fatal("expected error when meta.json is missing")
		}
	})

	t.Run("mismatched embeddings byte length", func(t *testing.T) {
		dir := t.TempDir()
		writeTestArtifacts(t, dir, false)
		if err := os.WriteFile(filepath.Join(dir, "product_embeddings.bin"), []byte{1, 2, 3}, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadIndex(dir); err == nil {
			t.Fatal("expected error for mismatched embedding size")
		}
	})
}

func TestBuildUCBScoresCharacterization(t *testing.T) {
	productIDs := []string{"UNSEEN", "ZERO_IMP", "PARTIAL", "WARM"}
	stats := map[string]ProductStats{
		"ZERO_IMP": {Impressions: 0, PositiveSignals: 0},
		"PARTIAL":  {Impressions: 10, PositiveSignals: 3},
		"WARM":     {Impressions: 50, PositiveSignals: 25},
	}
	scores := buildUCBScores(productIDs, stats, 100, 0.5, 50)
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
	defaults := buildUCBScores([]string{"PARTIAL"}, stats, 100, -1, 0)
	wantDefault := float32(3.0/10.0) + float32(ucbC)*float32(math.Sqrt(math.Log(101.0)/10.0))
	if !almostEqual(float64(defaults[0]), float64(wantDefault), 1e-6) {
		t.Fatalf("default fallback score=%v, want %v", defaults[0], wantDefault)
	}
}

func TestRecommendAndSimilarGoldenOutputs(t *testing.T) {
	srv := newDegradedContractServer(t, false)

	// Without UCB:
	//   C1=[1,0,0,0], alpha=0.7, beta=0.3
	//   P1: 0.7*1.0 + 0.3*0.1 = 0.73
	//   P2: 0.7*0.6 + 0.3*0.5 = 0.57
	//   P3: 0.7*0.2 + 0.3*0.9 = 0.41
	recs, err := srv.Recommend("C1", 3)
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
	srv.productStats = map[string]ProductStats{
		"P1": {Impressions: 60, PositiveSignals: 20},
		"P2": {Impressions: 50, PositiveSignals: 10},
	}
	srv.ucbScores = buildUCBScores(srv.idx.ProductIDs, srv.productStats, 110, 0.5, 50)
	recsUCB, err := srv.Recommend("C1", 3)
	if err != nil {
		t.Fatalf("Recommend with UCB: %v", err)
	}
	if recsUCB[0].ProductID != "P1" || recsUCB[1].ProductID != "P3" || recsUCB[2].ProductID != "P2" {
		t.Fatalf("unexpected UCB order: %+v", recsUCB)
	}
	if recsUCB[0].IsNew || !recsUCB[1].IsNew || recsUCB[2].IsNew {
		t.Fatalf("unexpected IsNew flags with UCB: %+v", recsUCB)
	}
	if !almostEqual(recsUCB[1].Score, 0.41+float64(ucbGamma)*1.0, 1e-6) {
		t.Fatalf("P3 UCB score=%f, want %f", recsUCB[1].Score, 0.41+float64(ucbGamma))
	}

	// Unknown client returns error.
	if _, err := srv.Recommend("UNKNOWN", 3); err == nil {
		t.Fatal("expected error for unknown client")
	}

	// Similar excludes self (P1) and orders strictly by dot product: P2 (0.6) > P3 (0.2).
	sims, err := srv.Similar("P1", 2)
	if err != nil {
		t.Fatalf("Similar: %v", err)
	}
	if len(sims) != 2 || sims[0].ProductID != "P2" || sims[1].ProductID != "P3" {
		t.Fatalf("unexpected similar items: %+v", sims)
	}
	if !almostEqual(sims[0].Score, 0.6, 1e-6) || !almostEqual(sims[1].Score, 0.2, 1e-6) {
		t.Fatalf("unexpected similar scores: %+v", sims)
	}
	if _, err := srv.Similar("UNKNOWN", 2); err == nil {
		t.Fatal("expected error for unknown product")
	}
}

func TestRecommendAndSimilarHTTPHandlers(t *testing.T) {
	srv := newDegradedContractServer(t, false)

	// 200 via legacy path
	req := httptest.NewRequest(http.MethodGet, "/recommend/C1?k=2", nil)
	rec := httptest.NewRecorder()
	srv.handleRecommend(rec, req)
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
	srv.clientIDCache["uid_linked"] = "C1"
	req = httptest.NewRequest(http.MethodGet, "/recommend?k=1", nil)
	req = req.WithContext(auth.WithIdentity(req.Context(), "uid_linked", ""))
	rec = httptest.NewRecorder()
	srv.handleRecommend(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("token /recommend: got %d, want 200", rec.Code)
	}

	// 409 via token context + empty cached clientID (errNoClientLink offline)
	srv.clientIDCache["uid_unlinked"] = ""
	req = httptest.NewRequest(http.MethodGet, "/recommend", nil)
	req = req.WithContext(auth.WithIdentity(req.Context(), "uid_unlinked", ""))
	rec = httptest.NewRecorder()
	srv.handleRecommend(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("unlinked /recommend: got %d, want 409", rec.Code)
	}

	// 401 without client_id or token
	req = httptest.NewRequest(http.MethodGet, "/recommend", nil)
	rec = httptest.NewRecorder()
	srv.handleRecommend(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("anon /recommend: got %d, want 401", rec.Code)
	}

	// 404 unknown client
	req = httptest.NewRequest(http.MethodGet, "/recommend/NOPE", nil)
	rec = httptest.NewRecorder()
	srv.handleRecommend(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown /recommend/NOPE: got %d, want 404", rec.Code)
	}

	// /similar/ error cases
	req = httptest.NewRequest(http.MethodGet, "/similar/", nil)
	rec = httptest.NewRecorder()
	srv.handleSimilar(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing id /similar/: got %d, want 400", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/similar/NOPE", nil)
	rec = httptest.NewRecorder()
	srv.handleSimilar(rec, req)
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

	srv.vtex = &vtexCatalog{
		host:       vtexSrv.URL,
		appKey:     "k",
		token:      "t",
		client:     vtexSrv.Client(),
		imageCache: make(map[string]string),
		availCache: make(map[string]skuAvailability),
	}
	req = httptest.NewRequest(http.MethodGet, "/similar/P1?k=2", nil)
	rec = httptest.NewRecorder()
	srv.handleSimilar(rec, req)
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

func TestUserBucketAndEventIDCharacterization(t *testing.T) {
	b1 := userBucket("user-1", "exp-a")
	b2 := userBucket("user-1", "exp-a")
	if b1 != b2 {
		t.Fatalf("userBucket not deterministic: %v vs %v", b1, b2)
	}
	if b1 < 0 || b1 >= 1 {
		t.Fatalf("userBucket out of [0,1): %v", b1)
	}
	if userBucket("user-1", "exp-a") == userBucket("user-2", "exp-a") {
		t.Fatal("expected distinct buckets for distinct users")
	}

	// Explicit EventID returned verbatim.
	explicit := eventID("u1", EventInput{EventID: "uuid-123", ProductID: "P1", Kind: "view", At: "2026-01-01T00:00:00Z"})
	if explicit != "uuid-123" {
		t.Fatalf("got %q, want uuid-123", explicit)
	}

	// Empty EventID produces deterministic 32-char lowercase hex hash.
	ev := EventInput{ProductID: "P1", Kind: "like", At: "2026-01-01T00:00:00Z"}
	h1 := eventID("u1", ev)
	h2 := eventID("u1", ev)
	if h1 != h2 || len(h1) != 32 {
		t.Fatalf("unexpected deterministic eventID: %q vs %q (len=%d)", h1, h2, len(h1))
	}
	if h1 == eventID("u2", ev) {
		t.Fatal("expected distinct eventID for different uid")
	}
}
