package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCatalogProductsBatchValidation(t *testing.T) {
	srv := &Server{
		vtex: &vtexCatalog{
			host:   "example.com",
			appKey: "key",
			token:  "token",
			client: http.DefaultClient,
		},
	}

	// 1. Method Not Allowed
	req := httptest.NewRequest(http.MethodGet, "/catalog/products/batch", nil)
	rr := httptest.NewRecorder()
	srv.handleCatalogProductsBatch(rr, req)
	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", rr.Code)
	}

	// 2. Empty payload
	payload, _ := json.Marshal(map[string]interface{}{"ref_ids": []string{}})
	req = httptest.NewRequest(http.MethodPost, "/catalog/products/batch", bytes.NewReader(payload))
	rr = httptest.NewRecorder()
	srv.handleCatalogProductsBatch(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr.Code)
	}
	var res map[string][]interface{}
	json.NewDecoder(rr.Body).Decode(&res)
	if len(res["products"]) != 0 {
		t.Fatalf("expected 0 products, got %d", len(res["products"]))
	}

	// 3. More than 30 IDs
	tooMany := make([]string, 31)
	for i := 0; i < 31; i++ {
		tooMany[i] = "item"
	}
	payload, _ = json.Marshal(map[string]interface{}{"ref_ids": tooMany})
	req = httptest.NewRequest(http.MethodPost, "/catalog/products/batch", bytes.NewReader(payload))
	rr = httptest.NewRecorder()
	srv.handleCatalogProductsBatch(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for >30 ids, got %d", rr.Code)
	}
}
