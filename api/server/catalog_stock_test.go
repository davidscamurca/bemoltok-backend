package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bemol/bmltok-api/internal/auth"
	"github.com/bemol/bmltok-api/internal/catalog"
	"github.com/bemol/bmltok-api/internal/profile"
)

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
		indexStore: catalog.NewIndexStore(&catalog.Index{
			ClientMap:  map[string]int{"cli_1": 0},
			ProductMap: map[string]int{"P_OOS": 0, "P_OK": 1},
			ClientEmb:  []float32{1, 0},
			ProductEmb: []float32{1, 0, 0.8, 0},
			ProductPop: []float32{0.9, 0.5},
			ClientIDs:  []string{"cli_1"},
			ProductIDs: []string{"P_OOS", "P_OK"},
			Meta: map[string]catalog.ProductMeta{
				"P_OOS": {Name: "Produto Sem Estoque", Category: "cat1", Price: &price},
				"P_OK":  {Name: "Produto Em Estoque", Category: "cat1", Price: &price},
			},
			Dims:  2,
			Alpha: 0.7,
		}),
		
		vtex: catalog.NewVTEXClient(ts.URL, "k", "t", ts.Client()),
		filterVtexStock: true,
	}
	srv.accounts = profile.NewAccountStore(nil, nil)
	srv.accounts.CacheClientID("uid_1", "cli_1")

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
