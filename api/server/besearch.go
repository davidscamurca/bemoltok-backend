package main

import (
	"net/http"
	"time"

	"github.com/bemol/bmltok-api/internal/besearch"
)

// ── Admin Diagnostics Handlers (kept temporarily until Stage 11) ──────────────

func (srv *Server) handleAdminDiagnosticsIntegrations(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}

	var besearchStatus map[string]interface{}
	if srv.besearch != nil {
		besearchStatus = srv.besearch.StatusSnapshot()
	} else {
		besearchStatus = map[string]interface{}{
			"configured":  false,
			"recent_logs": []besearch.LogEntry{},
		}
	}

	vtexStatus := map[string]interface{}{
		"configured":   srv.vtex != nil,
		"filter_stock": srv.filterVtexStock,
	}
	if srv.vtex != nil {
		vtexStatus["host"] = srv.vtex.Host()
	}

	cachedProfiles := 0
	if srv.profiles != nil {
		srv.profiles.mu.Lock()
		cachedProfiles = len(srv.profiles.profiles)
		srv.profiles.mu.Unlock()
	}
	activeMerchRules := 0
	if srv.merch != nil {
		for _, rule := range srv.merch.ListWithStats() {
			if rule.Active {
				activeMerchRules++
			}
		}
	}
	totalProducts := 0
	if idx := srv.getIndex(); idx != nil {
		totalProducts = len(idx.ProductIDs)
	}

	statsAge := "never"
	srv.statsMu.RLock()
	if !srv.statsUpdatedAt.IsZero() {
		statsAge = time.Since(srv.statsUpdatedAt).Round(time.Second).String()
	}
	srv.statsMu.RUnlock()

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"generated_at": time.Now().UTC().Format(time.RFC3339),
		"besearch":     besearchStatus,
		"vtex":         vtexStatus,
		"runtime": map[string]interface{}{
			"engine_version":     srv.GetActiveRecommenderConfig().Recommendation.EngineVersion,
			"total_products":     totalProducts,
			"cached_profiles":    cachedProfiles,
			"active_merch_rules": activeMerchRules,
			"stats_age":          statsAge,
		},
	})
}

// POST /admin/diagnostics/besearch-probe -> actively tests Entra ID token + APIM /saude
func (srv *Server) handleAdminBesearchProbe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	if srv.besearch == nil {
		writeJSON(w, http.StatusOK, besearch.ProbeResult{
			ProbedAt:     time.Now().UTC(),
			Configured:   false,
			EntraIDError: "Variáveis BESEARCH_* não configuradas no Cloud Run.",
			RecentLogs:   []besearch.LogEntry{},
		})
		return
	}
	result := srv.besearch.Probe(r.Context())
	writeJSON(w, http.StatusOK, result)
}
