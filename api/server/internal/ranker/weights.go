package ranker

import (
	"encoding/json"
	"net/http"

	"github.com/bemol/bmltok-api/internal/httpx"
)

// FlutterWeightsCollection holds the remote 49-parameter Flutter reranking bundle.
const FlutterWeightsCollection = "flutter_weights_configs"

const defaultFlutterWeightsJSON = `{
  "manifest": {
    "version": "heuristic_v1",
    "weights_version": "heuristic_v1",
    "trained_on": "handcrafted_legacy_heuristics",
    "trained_at": "2026-09-18T00:00:00Z",
    "git_sha": "heuristic_v1"
  },
  "values": {
    "view": 0.03,
    "dwell_per_second": 0.12,
    "dwell_seconds_cap": 6.0,
    "like": 1.0,
    "comment": 0.20,
    "share": 1.30,
    "bookmark": 1.60,
    "click_out": 2.20,
    "skip": -0.80,
    "category_saturation_cap": 5,
    "half_life_hours": 72.0,
    "description_token_weight": 0.4,
    "blend_category_weight": 0.40,
    "blend_token_weight": 0.30,
    "blend_product_weight": 0.10,
    "blend_price_weight": 0.20,
    "fatigue_max": 0.50,
    "fatigue_k": 0.40,
    "exploit_baseline": 0.52,
    "exploit_range": 0.18,
    "similarity_name_term_weight": 2.0,
    "similarity_desc_term_weight": 1.0,
    "similarity_top_k": 12,
    "similarity_category_boost": 0.10,
    "similarity_min_score": 0.05,
    "page_size": 10,
    "explore_per_page": 3,
    "sampling_temperature": 0.30,
    "thompson_monte_carlo_k": 200,
    "injection_window_seconds": 60,
    "injection_k": 3,
    "injection_min_score": 0.15,
    "injection_cooldown_slides": 10,
    "emergency_refill_threshold": 2,
    "batch_size": 10,
    "manual_batch_size": 200,
    "search_horizon": 5000,
    "eager_catalog_concurrency": 3,
    "pagination_lookahead": 5,
    "prefetch_ahead": 10,
    "dwell_capture_min_seconds": 0.05,
    "search_substring_weight": 4.0,
    "search_token_weight": 1.5,
    "search_substring_token_weight": 0.6,
    "search_fuzzy_max_weight": 1.2,
    "search_trigram_max_weight": 1.5,
    "search_length_penalty": 0.02,
    "search_min_score": 0.10,
    "search_top_k": 50
  }
}`

// GetActiveRecommenderConfig returns a copy of the active in-memory configuration. Thread-safe.

func (cs *ConfigStore) HandleConfigWeights(w http.ResponseWriter, r *http.Request) {
	httpx.ApplyCORSHeaders(w)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodGet {
		httpx.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	cs.WriteConfigWeights(w, r)
}

// WriteConfigWeights writes the active Flutter weights JSON payload without
// altering CORS headers (used by both public /config/weights and admin routes).
func (cs *ConfigStore) WriteConfigWeights(w http.ResponseWriter, r *http.Request) {
	// Try reading active flutter weights config from Firestore if available
	if cs.fs != nil {
		activeDocRef := cs.fs.Collection(FlutterWeightsCollection).Doc("active")
		if snap, err := activeDocRef.Get(r.Context()); err == nil && snap.Exists() {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			json.NewEncoder(w).Encode(snap.Data())
			return
		}
	}

	// Fallback to embedded production weights bundle
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	w.Write([]byte(defaultFlutterWeightsJSON))
}

// handleConfigRecommender serves the active RecommenderConfig (for observability/debug).
func (cs *ConfigStore) HandleConfigRecommender(w http.ResponseWriter, r *http.Request) {
	httpx.ApplyCORSHeaders(w)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodGet {
		httpx.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	cfg := cs.GetActive()
	httpx.WriteJSON(w, http.StatusOK, cfg)
}

// ── Admin Endpoints Handlers ──────────────────────────────────────────────────

// handleAdminRecommenderConfigs handles GET (list) and POST (create draft).
