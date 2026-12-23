package catalog

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/bemol/bmltok-api/internal/httpx"
)

// Handler exposes the authenticated /catalog/* HTTP endpoints.
type Handler struct {
	vtex *VTEXClient
}

// NewHandler creates a catalog HTTP Handler backed by vtex (may be nil -> 503).
func NewHandler(vtex *VTEXClient) *Handler {
	return &Handler{vtex: vtex}
}

func (h *Handler) HandleSKU(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpx.WriteJSON(w, 405, map[string]string{"error": "method not allowed"})
		return
	}
	if h.vtex == nil {
		httpx.WriteJSON(w, 503, map[string]string{"error": "catalog not configured"})
		return
	}
	refID := strings.Trim(strings.TrimPrefix(r.URL.Path, "/catalog/sku/"), "/")
	if refID == "" || strings.Contains(refID, "/") {
		httpx.WriteJSON(w, 400, map[string]string{"error": "missing refId"})
		return
	}
	body, status, err := h.vtex.ResolveSKU(refID)
	if err != nil {
		log.Printf("vtex sku %s: %v", refID, err)
		httpx.WriteJSON(w, 502, map[string]string{"error": "vtex unreachable"})
		return
	}
	writeVtexBody(w, status, body)
}

type catalogBatchRequest struct {
	RefIDs []string `json:"ref_ids"`
}

// HandleProductsBatch serves POST /catalog/products/batch
// Resolves multiple SKUs in parallel with a bounded worker pool.
func (h *Handler) HandleProductsBatch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpx.WriteJSON(w, 405, map[string]string{"error": "method not allowed"})
		return
	}
	if h.vtex == nil {
		httpx.WriteJSON(w, 503, map[string]string{"error": "catalog not configured"})
		return
	}

	var req catalogBatchRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		httpx.WriteJSON(w, 400, map[string]string{"error": "invalid json payload"})
		return
	}

	if len(req.RefIDs) > 30 {
		httpx.WriteJSON(w, 400, map[string]string{"error": "max 30 ref_ids allowed"})
		return
	}

	if len(req.RefIDs) == 0 {
		httpx.WriteJSON(w, http.StatusOK, map[string]interface{}{"products": []interface{}{}})
		return
	}

	// Deduplicate IDs preserving order
	seen := make(map[string]bool)
	uniqueIDs := make([]string, 0, len(req.RefIDs))
	for _, id := range req.RefIDs {
		clean := strings.TrimSpace(id)
		if clean != "" && !seen[clean] {
			seen[clean] = true
			uniqueIDs = append(uniqueIDs, clean)
		}
	}

	if len(uniqueIDs) == 0 {
		httpx.WriteJSON(w, http.StatusOK, map[string]interface{}{"products": []interface{}{}})
		return
	}

	type skuResult struct {
		idx  int
		body []byte
		ok   bool
	}

	results := make([]json.RawMessage, len(uniqueIDs))
	resChan := make(chan skuResult, len(uniqueIDs))
	sem := make(chan struct{}, 6) // worker pool limitado a 6 goroutines simultâneas

	var wg sync.WaitGroup
	for i, id := range uniqueIDs {
		wg.Add(1)
		go func(index int, refID string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			body, status, err := h.vtex.ResolveSKU(refID)
			if err == nil && status == http.StatusOK && len(body) > 0 {
				resChan <- skuResult{idx: index, body: body, ok: true}
			} else {
				resChan <- skuResult{idx: index, ok: false}
			}
		}(i, id)
	}

	wg.Wait()
	close(resChan)

	for res := range resChan {
		if res.ok {
			results[res.idx] = res.body
		}
	}

	products := make([]json.RawMessage, 0, len(results))
	for _, prod := range results {
		if len(prod) > 0 {
			products = append(products, prod)
		}
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"products": products,
	})
}


func (h *Handler) HandleSearch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpx.WriteJSON(w, 405, map[string]string{"error": "method not allowed"})
		return
	}
	if h.vtex == nil {
		httpx.WriteJSON(w, 503, map[string]string{"error": "catalog not configured"})
		return
	}
	q := r.URL.Query()
	upstream := url.Values{}
	for key, vals := range q {
		if len(vals) == 0 || strings.TrimSpace(vals[0]) == "" {
			continue
		}
		v := strings.TrimSpace(vals[0])
		// Compat: clientes antigos mandavam `alternateIds:123` (400 na VTEX).
		if key == "fq" && strings.HasPrefix(v, "alternateIds:") &&
			!strings.Contains(v, "alternateIds_") {
			v = "alternateIds_RefId:" + strings.TrimPrefix(v, "alternateIds:")
		}
		upstream.Set(key, v)
	}
	h.vtex.proxyGET(w, "/api/catalog_system/pub/products/search/", upstream)
}

