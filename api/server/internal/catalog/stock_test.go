package catalog

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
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

	vc := &VTEXClient{
		host:       ts.URL,
		appKey:     "k",
		token:      "t",
		client:     ts.Client(),
		imageCache: make(map[string]string),
		availCache: make(map[string]SKUAvailability),
		availTTL:   200 * time.Millisecond,
		missTTL:    200 * time.Millisecond,
	}

	res := vc.ResolveAvailabilityBatch([]string{"REF_INSTOCK", "REF_OUT_QTY", "REF_UNAVAIL"})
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
	_ = vc.ResolveAvailabilityBatch([]string{"REF_INSTOCK", "REF_OUT_QTY"})
	if atomic.LoadInt32(&hits) != hitsAfterFirst {
		t.Fatalf("expected cache hit with no extra HTTP call, got %d calls", atomic.LoadInt32(&hits))
	}

	// Wait for TTL expiry and verify fresh fetch occurs.
	time.Sleep(250 * time.Millisecond)
	_ = vc.ResolveAvailabilityBatch([]string{"REF_INSTOCK"})
	if atomic.LoadInt32(&hits) <= hitsAfterFirst {
		t.Fatalf("expected fresh HTTP call after TTL expiry")
	}
}

