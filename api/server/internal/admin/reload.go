package admin

import (
	"crypto/subtle"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/bemol/bmltok-api/internal/catalog"
	"github.com/bemol/bmltok-api/internal/httpx"
)

// HandleReload hot-swaps the embedding index without restarting the server.
// After loading, UCB scores are recomputed against the new product list using
// the current in-memory stats, and merchandising indexes are rebuilt.
func (h *Handler) HandleReload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpx.WriteJSON(w, 405, map[string]string{"error": "method not allowed"})
		return
	}
	// Guard: the endpoint is disabled unless ADMIN_TOKEN is configured, and the
	// caller must present it via X-Admin-Token. Constant-time compare avoids
	// leaking the token via timing.
	if h.adminToken == "" {
		httpx.WriteJSON(w, 503, map[string]string{"error": "admin endpoint disabled"})
		return
	}
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Admin-Token")), []byte(h.adminToken)) != 1 {
		httpx.WriteJSON(w, 401, map[string]string{"error": "unauthorized"})
		return
	}
	log.Printf("Admin reload requested")
	t0 := time.Now()

	newIdx, err := catalog.LoadIndex(h.artifactsDir)
	if err != nil {
		httpx.WriteJSON(w, 500, map[string]string{"error": "reload failed: " + err.Error()})
		return
	}

	h.indexStore.Swap(newIdx)
	if h.ranker != nil {
		h.ranker.RebuildUCB(newIdx)
	}
	if h.merch != nil {
		h.merch.BuildIndexes(newIdx)
	}

	elapsed := time.Since(t0)
	log.Printf("Admin reload complete in %v: %d clients, %d products",
		elapsed, len(newIdx.ClientIDs), len(newIdx.ProductIDs))

	httpx.WriteJSON(w, 200, map[string]string{
		"status":   "ok",
		"elapsed":  elapsed.String(),
		"clients":  strconv.Itoa(len(newIdx.ClientIDs)),
		"products": strconv.Itoa(len(newIdx.ProductIDs)),
	})
}
