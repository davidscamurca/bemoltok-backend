package admin

import (
	"net/http"
	"time"

	"github.com/bemol/bmltok-api/internal/besearch"
	"github.com/bemol/bmltok-api/internal/httpx"
)

// HandleDiagnosticsIntegrations serves GET /admin/diagnostics/integrations.
func (h *Handler) HandleDiagnosticsIntegrations(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpx.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}

	var besearchStatus map[string]interface{}
	if h.besearch != nil {
		besearchStatus = h.besearch.StatusSnapshot()
	} else {
		besearchStatus = map[string]interface{}{
			"configured":  false,
			"recent_logs": []besearch.LogEntry{},
		}
	}

	vtexStatus := map[string]interface{}{
		"configured":   h.vtex != nil,
		"filter_stock": h.filterVTEXStock,
	}
	if h.vtex != nil {
		vtexStatus["host"] = h.vtex.Host()
	}

	cachedProfiles := 0
	if h.affinity != nil {
		cachedProfiles = h.affinity.CachedCount()
	}
	activeMerchRules := 0
	if h.merch != nil {
		for _, rule := range h.merch.ListWithStats() {
			if rule.Active {
				activeMerchRules++
			}
		}
	}
	totalProducts := 0
	if idx := h.getIndex(); idx != nil {
		totalProducts = len(idx.ProductIDs)
	}

	statsAge := ""
	if h.ranker != nil {
		statsAge = h.ranker.StatsAge()
	}
	if statsAge == "" {
		statsAge = "never"
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]interface{}{
		"generated_at": time.Now().UTC().Format(time.RFC3339),
		"besearch":     besearchStatus,
		"vtex":         vtexStatus,
		"runtime": map[string]interface{}{
			"engine_version":     h.cfgStore.GetActive().Recommendation.EngineVersion,
			"total_products":     totalProducts,
			"cached_profiles":    cachedProfiles,
			"active_merch_rules": activeMerchRules,
			"stats_age":          statsAge,
		},
	})
}

// HandleBesearchProbe serves POST /admin/diagnostics/besearch-probe.
// Actively tests Entra ID token + APIM /saude.
func (h *Handler) HandleBesearchProbe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpx.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	if h.besearch == nil {
		httpx.WriteJSON(w, http.StatusOK, besearch.ProbeResult{
			ProbedAt:     time.Now().UTC(),
			Configured:   false,
			EntraIDError: "Variáveis BESEARCH_* não configuradas no Cloud Run.",
			RecentLogs:   []besearch.LogEntry{},
		})
		return
	}
	result := h.besearch.Probe(r.Context())
	httpx.WriteJSON(w, http.StatusOK, result)
}
