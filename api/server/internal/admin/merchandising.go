package admin

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/bemol/bmltok-api/internal/auth"
	"github.com/bemol/bmltok-api/internal/catalog"
	"github.com/bemol/bmltok-api/internal/httpx"
	"github.com/bemol/bmltok-api/internal/merchandising"
	"github.com/bemol/bmltok-api/internal/ranker"
)

// HandleMerchandisingRules handles GET (list) and POST (create) on /admin/merchandising/rules.
func (h *Handler) HandleMerchandisingRules(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		if h.merch == nil {
			httpx.WriteJSON(w, 200, map[string]interface{}{"rules": []merchandising.MerchRuleWithStats{}})
			return
		}
		httpx.WriteJSON(w, 200, map[string]interface{}{"rules": h.merch.ListWithStats()})

	case http.MethodPost:
		var rule merchandising.MerchandisingRule
		if !httpx.DecodeJSONBody(w, r, &rule) {
			return
		}
		if err := merchandising.ValidateRule(&rule); err != nil {
			httpx.WriteJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		now := time.Now().UTC()
		actorUID, _ := auth.UIDFromContext(r.Context())
		actorEmail := auth.EmailFromContext(r.Context())
		if rule.ID == "" {
			rule.ID = fmt.Sprintf("merch_%d", now.UnixNano())
		}
		rule.CreatedAt = now
		rule.CreatedBy = actorEmail
		rule.UpdatedAt = now
		rule.UpdatedBy = actorEmail

		if h.fs != nil {
			if _, err := h.fs.Collection(merchandising.RulesCollection).Doc(rule.ID).Set(r.Context(), rule); err != nil {
				httpx.WriteJSON(w, 500, map[string]string{"error": "failed to save rule: " + err.Error()})
				return
			}
		}
		if h.merch != nil {
			h.merch.UpsertInMemory(rule)
		}
		h.LogAudit(r.Context(), AuditLog{
			Action:       "merch_create",
			ConfigID:     rule.ID,
			ActorUID:     actorUID,
			ActorEmail:   actorEmail,
			Timestamp:    now,
			ChangeReason: rule.ChangeReason,
		})
		httpx.WriteJSON(w, 201, rule)

	default:
		httpx.WriteJSON(w, 405, map[string]string{"error": "method not allowed"})
	}
}

// HandleMerchandisingRulesSub handles PUT and DELETE on /admin/merchandising/rules/{id}.
func (h *Handler) HandleMerchandisingRulesSub(w http.ResponseWriter, r *http.Request) {
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/admin/merchandising/rules/"), "/")
	if id == "" || strings.Contains(id, "/") {
		httpx.WriteJSON(w, 400, map[string]string{"error": "invalid rule id"})
		return
	}
	now := time.Now().UTC()
	actorUID, _ := auth.UIDFromContext(r.Context())
	actorEmail := auth.EmailFromContext(r.Context())

	switch r.Method {
	case http.MethodPut:
		var rule merchandising.MerchandisingRule
		if !httpx.DecodeJSONBody(w, r, &rule) {
			return
		}
		rule.ID = id
		if err := merchandising.ValidateRule(&rule); err != nil {
			httpx.WriteJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		rule.UpdatedAt = now
		rule.UpdatedBy = actorEmail

		if h.fs != nil {
			if _, err := h.fs.Collection(merchandising.RulesCollection).Doc(id).Set(r.Context(), rule); err != nil {
				httpx.WriteJSON(w, 500, map[string]string{"error": "failed to update rule: " + err.Error()})
				return
			}
		}
		if h.merch != nil {
			h.merch.UpsertInMemory(rule)
		}
		h.LogAudit(r.Context(), AuditLog{
			Action:       "merch_update",
			ConfigID:     id,
			ActorUID:     actorUID,
			ActorEmail:   actorEmail,
			Timestamp:    now,
			ChangeReason: rule.ChangeReason,
		})
		httpx.WriteJSON(w, 200, rule)

	case http.MethodDelete:
		if h.fs != nil {
			if _, err := h.fs.Collection(merchandising.RulesCollection).Doc(id).Delete(r.Context()); err != nil && status.Code(err) != codes.NotFound {
				httpx.WriteJSON(w, 500, map[string]string{"error": "failed to delete rule: " + err.Error()})
				return
			}
		}
		if h.merch != nil {
			h.merch.DeleteInMemory(id)
		}
		h.LogAudit(r.Context(), AuditLog{
			Action:     "merch_delete",
			ConfigID:   id,
			ActorUID:   actorUID,
			ActorEmail: actorEmail,
			Timestamp:  now,
		})
		httpx.WriteJSON(w, 200, map[string]string{"status": "deleted", "id": id})

	default:
		httpx.WriteJSON(w, 405, map[string]string{"error": "method not allowed"})
	}
}

type merchPreviewRequest struct {
	ClientID       string                           `json:"client_id"`
	K              int                              `json:"k"`
	Rule           *merchandising.MerchandisingRule `json:"rule,omitempty"`
	Recommendation *ranker.RecommenderParams        `json:"recommendation,omitempty"`
}

type merchPreviewItem struct {
	ProductID     string  `json:"product_id"`
	Name          string  `json:"name"`
	Category      string  `json:"category"`
	RankBaseline  int     `json:"rank_baseline"`
	RankWithRule  int     `json:"rank_with_rule"`
	RankDelta     int     `json:"rank_delta"`
	ScoreBaseline float64 `json:"score_baseline"`
	ScoreWithRule float64 `json:"score_with_rule"`
	Multiplier    float32 `json:"multiplier"`
	Additive      float32 `json:"additive"`
	Blocked       bool    `json:"blocked"`
	SlotType      string  `json:"slot_type,omitempty"`
}

// HandleMerchandisingPreview serves POST /admin/merchandising/preview.
func (h *Handler) HandleMerchandisingPreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpx.WriteJSON(w, 405, map[string]string{"error": "method not allowed"})
		return
	}
	var req merchPreviewRequest
	if !httpx.DecodeJSONBody(w, r, &req) {
		return
	}
	req.ClientID = strings.TrimSpace(req.ClientID)
	if req.K <= 0 || req.K > 50 {
		req.K = 10
	}

	idx := h.getIndex()
	if idx == nil {
		httpx.WriteJSON(w, 503, map[string]string{"error": "index not loaded"})
		return
	}

	emptyMerch := merchandising.CompiledMerch{}
	var simMerch *merchandising.CompiledMerch
	matchedCount := -1

	if req.Rule != nil {
		if err := merchandising.ValidateRule(req.Rule); err != nil {
			httpx.WriteJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		tmp := merchandising.NewEngine(idx)
		ruleCopy := *req.Rule
		if strings.TrimSpace(ruleCopy.ID) == "" {
			ruleCopy.ID = "draft_preview"
		}
		ruleCopy.Active = true
		tmp.CompileRules([]merchandising.MerchandisingRule{ruleCopy}, time.Now().UTC())
		snap := tmp.Snapshot()
		simMerch = &snap
		for _, r := range tmp.ListWithStats() {
			if r.ID == ruleCopy.ID {
				matchedCount = r.MatchedCount
				break
			}
		}
	} else if req.Recommendation == nil && h.merch != nil {
		snap := h.merch.Snapshot()
		simMerch = &snap
	}

	now := time.Now().UTC()
	var baseMerch *merchandising.CompiledMerch
	if req.Recommendation != nil && req.Rule == nil {
		// Parameter simulation: compare current active config vs draft config
		// under the same active merchandising rules.
		baseMerch = nil
		simMerch = nil
	} else {
		// Merchandising simulation: compare organic baseline (no merch) vs
		// full-catalog v2 ranking WITH the draft/active rules.
		baseMerch = &emptyMerch
	}

	// Fetch a wider baseline map (up to 60 items) so rank deltas remain informative
	// for items that climb into the Top K from outside the initial Top K.
	baseLimit := req.K * 3
	if baseLimit < 50 {
		baseLimit = 50
	}
	baselineAll, err := h.ranker.RecommendV2WithOverrides(r.Context(), "", req.ClientID, ranker.RankOptions{
		Limit: baseLimit,
		Now:   now,
	}, nil, baseMerch)
	if err != nil {
		httpx.WriteJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}

	simAll, err := h.ranker.RecommendV2WithOverrides(r.Context(), "", req.ClientID, ranker.RankOptions{
		Limit: req.K,
		Now:   now,
	}, req.Recommendation, simMerch)
	if err != nil {
		httpx.WriteJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}

	baseRank := make(map[string]int, len(baselineAll))
	baseScore := make(map[string]float64, len(baselineAll))
	for i, rec := range baselineAll {
		baseRank[rec.ProductID] = i + 1
		baseScore[rec.ProductID] = rec.Score
	}

	items := make([]merchPreviewItem, 0, len(simAll))
	for i, rec := range simAll {
		pIdx, ok := idx.ProductMap[rec.ProductID]
		mult := float32(1.0)
		add := float32(0.0)
		if simMerch != nil && ok && pIdx < len(simMerch.Mult) {
			mult = simMerch.Mult[pIdx]
			add = simMerch.Add[pIdx]
		}
		rBase := baseRank[rec.ProductID] // 0 means it climbed from outside top baseLimit
		rNew := i + 1
		delta := 0
		if rBase > 0 {
			delta = rBase - rNew
		} else {
			delta = baseLimit - rNew
		}
		items = append(items, merchPreviewItem{
			ProductID:     rec.ProductID,
			Name:          rec.Name,
			Category:      catalog.CategoryDisplayName(rec.Category),
			RankBaseline:  rBase,
			RankWithRule:  rNew,
			RankDelta:     delta,
			ScoreBaseline: baseScore[rec.ProductID],
			ScoreWithRule: rec.Score,
			Multiplier:    mult,
			Additive:      add,
			SlotType:      rec.SlotType,
		})
	}

	baselineTop := make([]ranker.Recommendation, 0, req.K)
	for i := 0; i < len(baselineAll) && i < req.K; i++ {
		r := baselineAll[i].Recommendation
		r.Category = catalog.CategoryDisplayName(r.Category)
		baselineTop = append(baselineTop, r)
	}

	resp := map[string]interface{}{
		"client_id": req.ClientID,
		"baseline":  baselineTop,
		"with_rule": items,
	}
	if matchedCount >= 0 {
		resp["matched_count"] = matchedCount
	}
	httpx.WriteJSON(w, 200, resp)
}
