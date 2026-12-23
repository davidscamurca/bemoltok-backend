package ranker

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/bemol/bmltok-api/internal/auth"
	"github.com/bemol/bmltok-api/internal/httpx"
	"github.com/bemol/bmltok-api/internal/profile"
)

func (e *Engine) HandleRecommend(w http.ResponseWriter, r *http.Request) {
	// Two shapes are supported during the auth rollout:
	//   - Legacy: GET /recommend/{client_id}  (client_id in the path)
	//   - New:    GET /recommend               (client_id resolved from the token)
	clientID := strings.Trim(strings.TrimPrefix(r.URL.Path, "/recommend"), "/")
	if clientID == "" {
		uid, ok := auth.UIDFromContext(r.Context())
		if !ok {
			httpx.WriteJSON(w, 401, map[string]string{"error": "missing client_id or auth token"})
			return
		}
		if e.accounts == nil {
			httpx.WriteJSON(w, 409, map[string]string{"error": "no ID_CLIENTE linked; call POST /me/client-id first"})
			return
		}
		cid, err := e.accounts.ResolveClientID(r.Context(), uid)
		if err != nil {
			if err == profile.ErrNoClientLink {
				httpx.WriteJSON(w, 409, map[string]string{"error": "no ID_CLIENTE linked; call POST /me/client-id first"})
				return
			}
			httpx.WriteJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		clientID = cid
	} else if e.authSvc != nil && e.authSvc.AuthRequired() {
		uid, ok := auth.UIDFromContext(r.Context())
		if !ok {
			httpx.WriteJSON(w, 401, map[string]string{"error": "authentication required"})
			return
		}
		if !e.authSvc.IsAdmin(r.Context(), uid, auth.EmailFromContext(r.Context())) {
			if e.accounts == nil {
				httpx.WriteJSON(w, 403, map[string]string{"error": "forbidden"})
				return
			}
			linkedID, verified, err := e.accounts.ResolveClientLink(r.Context(), uid)
			if err != nil || linkedID != clientID || (!e.allowSelfDeclaredClientID && !verified) {
				httpx.WriteJSON(w, 403, map[string]string{"error": "forbidden"})
				return
			}
		}
	}
	k := DefaultK
	if qs := r.URL.Query().Get("k"); qs != "" {
		if v, err := strconv.Atoi(qs); err == nil && v > 0 && v <= MaxK {
			k = v
		}
	}

	t := time.Now()
	recs, err := e.Recommend(clientID, k)
	latency := float64(time.Since(t).Microseconds()) / 1000.0

	if err != nil {
		httpx.WriteJSON(w, 404, map[string]string{"error": err.Error()})
		return
	}
	httpx.WriteJSON(w, 200, RecommendResponse{
		ClientID:        clientID,
		Recommendations: recs,
		LatencyMs:       latency,
	})
}

func (e *Engine) HandleSimilar(w http.ResponseWriter, r *http.Request) {
	productID := strings.TrimPrefix(r.URL.Path, "/similar/")
	if productID == "" {
		httpx.WriteJSON(w, 400, map[string]string{"error": "missing product_id"})
		return
	}
	k := DefaultK
	if qs := r.URL.Query().Get("k"); qs != "" {
		if v, err := strconv.Atoi(qs); err == nil && v > 0 && v <= MaxK {
			k = v
		}
	}

	t := time.Now()
	fetchK := k
	if e.vtex != nil && e.filterVTEXStock {
		fetchK = k * 5
		if fetchK < 50 {
			fetchK = 50
		}
		if fetchK > 150 {
			fetchK = 150
		}
	}

	sims, err := e.Similar(productID, fetchK)
	if err != nil {
		httpx.WriteJSON(w, 404, map[string]string{"error": err.Error()})
		return
	}

	if e.vtex != nil && e.filterVTEXStock && len(sims) > 0 {
		refIDs := make([]string, len(sims))
		for i, s := range sims {
			refIDs[i] = s.ProductID
		}
		availMap := e.vtex.ResolveAvailabilityBatch(refIDs)
		filtered := make([]Recommendation, 0, k)
		for _, s := range sims {
			avail, ok := availMap[s.ProductID]
			if !ok || !avail.InStock || avail.Price <= 0 || avail.ImageURL == "" {
				continue
			}
			p := avail.Price
			s.Price = &p
			s.Rank = len(filtered) + 1
			filtered = append(filtered, s)
			if len(filtered) >= k {
				break
			}
		}
		sims = filtered
	} else if len(sims) > k {
		sims = sims[:k]
	}

	latency := float64(time.Since(t).Microseconds()) / 1000.0
	httpx.WriteJSON(w, 200, SimilarResponse{
		ProductID: productID,
		Similar:   sims,
		LatencyMs: latency,
	})
}

// handleAdminReload hot-swaps the embedding index without restarting the server.
// After loading, UCB scores are recomputed against the new product list using
// the current in-memory stats.
