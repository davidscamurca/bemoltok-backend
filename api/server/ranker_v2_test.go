package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bemol/bmltok-api/internal/auth"
	"github.com/bemol/bmltok-api/internal/catalog"
	"github.com/bemol/bmltok-api/internal/merchandising"
	"github.com/bemol/bmltok-api/internal/profile"
)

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
