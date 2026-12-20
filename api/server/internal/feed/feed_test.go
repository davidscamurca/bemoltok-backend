package feed

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bemol/bmltok-api/internal/auth"
	"github.com/bemol/bmltok-api/internal/catalog"
	"github.com/bemol/bmltok-api/internal/merchandising"
	"github.com/bemol/bmltok-api/internal/profile"
	"github.com/bemol/bmltok-api/internal/ranker"
	"github.com/bemol/bmltok-api/internal/social"
)

func TestInterleaveFeedRatio(t *testing.T) {
	products := make([]FeedItem, 0, 8)
	for i := 0; i < 8; i++ {
		products = append(products, FeedItem{Type: "product", ProductID: fmt.Sprintf("p%d", i)})
	}
	posts := []eligiblePost{
		{doc: social.PostDoc{ID: "post1", UID: "u1", ProductID: "px"}, eligibility: "pool"},
		{doc: social.PostDoc{ID: "post2", UID: "u2", ProductID: "py"}, eligibility: "pool"},
	}
	mixed := interleaveFeed(products, posts, 4)
	if len(mixed) != 10 {
		t.Fatalf("len=%d", len(mixed))
	}
	postCount := 0
	for _, it := range mixed {
		if it.Type == "post" {
			postCount++
		}
	}
	if postCount != 2 {
		t.Fatalf("posts=%d", postCount)
	}
}

func TestInterleaveFeedNoConsecutiveSameAuthor(t *testing.T) {
	products := make([]FeedItem, 0, 12)
	for i := 0; i < 12; i++ {
		products = append(products, FeedItem{Type: "product", ProductID: "p"})
	}
	posts := []eligiblePost{
		{doc: social.PostDoc{ID: "a1", UID: "same", ProductID: "p1"}},
		{doc: social.PostDoc{ID: "a2", UID: "same", ProductID: "p2"}},
		{doc: social.PostDoc{ID: "a3", UID: "other", ProductID: "p3"}},
	}
	mixed := interleaveFeed(products, posts, 4)
	var prevPostAuthor string
	for _, it := range mixed {
		if it.Type != "post" {
			continue
		}
		if prevPostAuthor != "" && prevPostAuthor == it.AuthorUID {
			t.Fatalf("consecutive same author")
		}
		prevPostAuthor = it.AuthorUID
	}
}

func TestInterleaveFeedRespectsDynamicGap(t *testing.T) {
	products := []FeedItem{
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

func TestSortEligiblePostsOrder(t *testing.T) {
	t1 := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Hour)
	posts := []eligiblePost{
		{doc: social.PostDoc{ID: "sim1", PublishedAt: &t2}, eligibility: "similar"},
		{doc: social.PostDoc{ID: "mock1", PublishedAt: &t1}, eligibility: "mock"},
		{doc: social.PostDoc{ID: "pool1", PublishedAt: &t1}, eligibility: "pool"},
		{doc: social.PostDoc{ID: "mock2", PublishedAt: &t2}, eligibility: "mock"},
	}
	sortEligiblePosts(posts)

	want := []string{"pool1", "mock2", "mock1", "sim1"}
	for i, id := range want {
		if posts[i].doc.ID != id {
			t.Fatalf("position %d: got %s, want %s", i, posts[i].doc.ID, id)
		}
	}
}


func TestHandleFeedFiltersOutOfStockProducts(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode([]map[string]interface{}{
			{
				"productId":        "1",
				"productName":      "Produto Sem Estoque",
				"productReference": "P_OOS",
				"link":             "https://www.bemol.com.br/oos/p",
				"items": []map[string]interface{}{
					{
						"sellers": []map[string]interface{}{
							{"commertialOffer": map[string]interface{}{"IsAvailable": true, "AvailableQuantity": 0, "Price": 100.0}},
						},
					},
				},
			},
			{
				"productId":        "2",
				"productName":      "Produto Em Estoque",
				"productReference": "P_OK",
				"link":             "https://www.bemol.com.br/ok/p",
				"items": []map[string]interface{}{
					{
						"images": []map[string]interface{}{{"imageUrl": "https://bemol.vteximg.com.br/ok.jpg"}},
						"sellers": []map[string]interface{}{
							{"commertialOffer": map[string]interface{}{"IsAvailable": true, "AvailableQuantity": 7, "Price": 349.90}},
						},
					},
				},
			},
		})
	}))
	defer ts.Close()

	price := 100.0
	idxStore := catalog.NewIndexStore(&catalog.Index{
		ClientMap:  map[string]int{"cli_1": 0},
		ProductMap: map[string]int{"P_OOS": 0, "P_OK": 1},
		ClientEmb:  []float32{1, 0},
		ProductEmb: []float32{1, 0, 0.9, 0},
		ProductPop: []float32{0.9, 0.5},
		ClientIDs:  []string{"cli_1"},
		ProductIDs: []string{"P_OOS", "P_OK"},
		Meta: map[string]catalog.ProductMeta{
			"P_OOS": {Name: "Produto Sem Estoque", Price: &price},
			"P_OK":  {Name: "Produto Em Estoque", Price: &price},
		},
		Dims:  2,
		Alpha: 0.7,
	})
	acc := profile.NewAccountStore(nil, nil)
	acc.CacheClientID("uid_1", "cli_1")
	vtex := catalog.NewVTEXClient(ts.URL, "k", "t", ts.Client())
	cfgStore := ranker.NewConfigStore(nil, 0.7)
	rankEng := ranker.NewEngine(idxStore, cfgStore, nil, nil, acc, vtex, nil, true)
	h := NewHandler(rankEng, cfgStore, nil, acc, idxStore, vtex, true)

	req := httptest.NewRequest(http.MethodGet, "/feed?cursor=0&limit=10", nil)
	req = req.WithContext(auth.WithIdentity(req.Context(), "uid_1", ""))
	rr := httptest.NewRecorder()
	h.HandleFeed(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rr.Code, rr.Body.String())
	}

	var resp FeedResponse
	if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
		t.Fatalf("decode FeedResponse: %v", err)
	}
	if len(resp.Items) != 1 {
		t.Fatalf("expected 1 in-stock item, got %d", len(resp.Items))
	}
	if resp.Items[0].ProductID != "P_OK" {
		t.Fatalf("expected P_OK, got %s", resp.Items[0].ProductID)
	}
	if resp.Items[0].Price == nil || *resp.Items[0].Price != 349.90 {
		t.Fatalf("expected fresh VTEX price 349.90, got %v", resp.Items[0].Price)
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

	idxStore := catalog.NewIndexStore(idx)
	acc := profile.NewAccountStore(nil, nil)
	acc.CacheClientID("uid_cold", "")
	aff := profile.NewAffinityStore(nil, 100)
	merch := merchandising.NewEngine(idx)
	cfgStore := ranker.NewConfigStore(nil, 0.7)
	rankEng := ranker.NewEngine(idxStore, cfgStore, merch, aff, acc, nil, nil, false)
	h := NewHandler(rankEng, cfgStore, nil, acc, idxStore, nil, false)

	req := httptest.NewRequest(http.MethodGet, "/feed?version=2&limit=2&exclude=P1", nil)
	req = req.WithContext(auth.WithIdentity(req.Context(), "uid_cold", ""))
	rr := httptest.NewRecorder()
	h.HandleFeed(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 on v2 cold-start feed, got %d: %s", rr.Code, rr.Body.String())
	}
	var resp FeedResponse
	if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
		t.Fatalf("decode FeedResponse: %v", err)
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
