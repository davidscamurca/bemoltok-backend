package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bemol/bmltok-api/internal/auth"
)

func TestResolveAvailabilityBatchAndCache(t *testing.T) {
	var hits int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode([]map[string]interface{}{
			{
				"productId":        "1001",
				"productName":      "Smart TV Samsung 50",
				"productReference": "REF_INSTOCK",
				"brand":            "Samsung",
				"link":             "https://www.bemol.com.br/smart-tv-samsung-50/p",
				"items": []map[string]interface{}{
					{
						"itemId": "SKU1",
						"images": []map[string]interface{}{
							{"imageUrl": "https://bemol.vteximg.com.br/tv.jpg"},
						},
						"sellers": []map[string]interface{}{
							{
								"commertialOffer": map[string]interface{}{
									"IsAvailable":       true,
									"AvailableQuantity": 5,
									"Price":             2399.90,
									"ListPrice":         2799.90,
								},
							},
						},
					},
				},
			},
			{
				"productId":        "1002",
				"productName":      "Cafeteira Esgotada",
				"productReference": "REF_OUT_QTY",
				"brand":            "Mondial",
				"link":             "https://www.bemol.com.br/cafeteira/p",
				"items": []map[string]interface{}{
					{
						"itemId": "SKU2",
						"sellers": []map[string]interface{}{
							{
								"commertialOffer": map[string]interface{}{
									"IsAvailable":       true,
									"AvailableQuantity": 0,
									"Price":             199.90,
								},
							},
						},
					},
				},
			},
			{
				"productId":        "1003",
				"productName":      "Produto Indisponivel",
				"productReference": "REF_UNAVAIL",
				"brand":            "LG",
				"link":             "https://www.bemol.com.br/lg/p",
				"items": []map[string]interface{}{
					{
						"itemId": "SKU3",
						"sellers": []map[string]interface{}{
							{
								"commertialOffer": map[string]interface{}{
									"IsAvailable":       false,
									"AvailableQuantity": 10,
									"Price":             500.00,
								},
							},
						},
					},
				},
			},
		})
	}))
	defer ts.Close()

	vc := &vtexCatalog{
		host:       ts.URL,
		appKey:     "k",
		token:      "t",
		client:     ts.Client(),
		imageCache: make(map[string]string),
		availCache: make(map[string]skuAvailability),
		availTTL:   200 * time.Millisecond,
		missTTL:    200 * time.Millisecond,
	}

	res := vc.resolveAvailabilityBatch([]string{"REF_INSTOCK", "REF_OUT_QTY", "REF_UNAVAIL"})
	if !res["REF_INSTOCK"].InStock {
		t.Fatalf("expected REF_INSTOCK to be InStock")
	}
	if res["REF_INSTOCK"].Price != 2399.90 || res["REF_INSTOCK"].Brand != "Samsung" {
		t.Fatalf("unexpected metadata for REF_INSTOCK: %+v", res["REF_INSTOCK"])
	}
	if res["REF_INSTOCK"].ImageURL != "https://bemol.vteximg.com.br/tv.jpg" {
		t.Fatalf("unexpected image for REF_INSTOCK: %s", res["REF_INSTOCK"].ImageURL)
	}
	if res["REF_OUT_QTY"].InStock {
		t.Fatalf("expected REF_OUT_QTY (AvailableQuantity=0) to be out of stock")
	}
	if res["REF_UNAVAIL"].InStock {
		t.Fatalf("expected REF_UNAVAIL (IsAvailable=false) to be out of stock")
	}

	hitsAfterFirst := atomic.LoadInt32(&hits)
	if hitsAfterFirst != 1 {
		t.Fatalf("expected 1 VTEX HTTP call (all 3 found in first fq=alternateIds_RefId call), got %d", hitsAfterFirst)
	}

	// Cache hit within TTL: should not trigger any new HTTP call.
	_ = vc.resolveAvailabilityBatch([]string{"REF_INSTOCK", "REF_OUT_QTY"})
	if atomic.LoadInt32(&hits) != hitsAfterFirst {
		t.Fatalf("expected cache hit with no extra HTTP call, got %d calls", atomic.LoadInt32(&hits))
	}

	// Wait for TTL expiry and verify fresh fetch occurs.
	time.Sleep(250 * time.Millisecond)
	_ = vc.resolveAvailabilityBatch([]string{"REF_INSTOCK"})
	if atomic.LoadInt32(&hits) <= hitsAfterFirst {
		t.Fatalf("expected fresh HTTP call after TTL expiry")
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
	srv := &Server{
		idx: &Index{
			ClientMap:  map[string]int{"cli_1": 0},
			ProductMap: map[string]int{"P_OOS": 0, "P_OK": 1},
			ClientEmb:  []float32{1, 0},
			ProductEmb: []float32{1, 0, 0.8, 0},
			ProductPop: []float32{0.9, 0.5},
			ClientIDs:  []string{"cli_1"},
			ProductIDs: []string{"P_OOS", "P_OK"},
			Meta: map[string]ProductMeta{
				"P_OOS": {Name: "Produto Sem Estoque", Category: "cat1", Price: &price},
				"P_OK":  {Name: "Produto Em Estoque", Category: "cat1", Price: &price},
			},
			Dims:  2,
			Alpha: 0.7,
		},
		clientIDCache: map[string]string{"uid_1": "cli_1"},
		vtex: &vtexCatalog{
			host:       ts.URL,
			appKey:     "k",
			token:      "t",
			client:     ts.Client(),
			imageCache: make(map[string]string),
			availCache: make(map[string]skuAvailability),
			availTTL:   15 * time.Minute,
			missTTL:    5 * time.Minute,
		},
		filterVtexStock: true,
	}

	req := httptest.NewRequest(http.MethodGet, "/feed?cursor=0&limit=10", nil)
	req = req.WithContext(auth.WithIdentity(req.Context(), "uid_1", ""))
	rr := httptest.NewRecorder()
	srv.handleFeed(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rr.Code, rr.Body.String())
	}

	var resp feedResponse
	if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
		t.Fatalf("decode feedResponse: %v", err)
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
