package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/api/iterator"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/bemol/bmltok-api/internal/auth"
	"github.com/bemol/bmltok-api/internal/catalog"
)

const (
	merchandisingRulesCollection = "merchandising_rules"
	maxMerchMultiplierCap        = float32(2.0)
)

type MerchTarget struct {
	Tokens     []string `json:"tokens,omitempty"      firestore:"tokens,omitempty"`
	Categories []string `json:"categories,omitempty"  firestore:"categories,omitempty"`
	ProductIDs []string `json:"product_ids,omitempty" firestore:"product_ids,omitempty"`
	PriceMin   *float64 `json:"price_min,omitempty"   firestore:"price_min,omitempty"`
	PriceMax   *float64 `json:"price_max,omitempty"   firestore:"price_max,omitempty"`
}

type MerchAction struct {
	Mode        string  `json:"mode"                    firestore:"mode"` // "boost" | "slot_quota" | "pin" | "block"
	Multiplier  float32 `json:"multiplier"              firestore:"multiplier"`
	Additive    float32 `json:"additive"                firestore:"additive"`
	QuotaEveryN int     `json:"quota_every_n,omitempty" firestore:"quota_every_n,omitempty"`
}

type MerchandisingRule struct {
	ID           string      `json:"id"                      firestore:"id"`
	Name         string      `json:"name"                    firestore:"name"`
	Active       bool        `json:"active"                  firestore:"active"`
	Priority     int         `json:"priority"                firestore:"priority"`
	StartsAt     *time.Time  `json:"starts_at,omitempty"     firestore:"starts_at,omitempty"`
	EndsAt       *time.Time  `json:"ends_at,omitempty"       firestore:"ends_at,omitempty"`
	Target       MerchTarget `json:"target"                  firestore:"target"`
	Action       MerchAction `json:"action"                  firestore:"action"`
	CreatedAt    time.Time   `json:"created_at,omitempty"    firestore:"created_at,omitempty"`
	CreatedBy    string      `json:"created_by,omitempty"    firestore:"created_by,omitempty"`
	UpdatedAt    time.Time   `json:"updated_at,omitempty"    firestore:"updated_at,omitempty"`
	UpdatedBy    string      `json:"updated_by,omitempty"    firestore:"updated_by,omitempty"`
	ChangeReason string      `json:"change_reason,omitempty" firestore:"change_reason,omitempty"`
}

type MerchRuleWithStats struct {
	MerchandisingRule
	MatchedCount int `json:"matched_count"`
}

type compiledQuotaRule struct {
	RuleID      string
	EveryN      int
	EligibleSet map[int]struct{}
}

type CompiledMerch struct {
	Mult       []float32
	Add        []float32
	Blocked    []bool
	QuotaRules []compiledQuotaRule
}

func ValidateMerchandisingRule(r *MerchandisingRule) error {
	if r == nil {
		return errors.New("rule is nil")
	}
	if strings.TrimSpace(r.Name) == "" {
		return errors.New("name is required")
	}
	switch r.Action.Mode {
	case "boost", "slot_quota", "pin", "block":
	default:
		return fmt.Errorf("invalid action mode %q (allowed: boost, slot_quota, pin, block)", r.Action.Mode)
	}
	if r.Action.Multiplier < 0.0 || r.Action.Multiplier > maxMerchMultiplierCap {
		return fmt.Errorf("multiplier must be between 0.0 and %.1f", maxMerchMultiplierCap)
	}
	if r.Action.Additive < -1.0 || r.Action.Additive > 1.0 {
		return errors.New("additive must be between -1.0 and 1.0")
	}
	if r.Action.QuotaEveryN < 0 || r.Action.QuotaEveryN > 50 {
		return errors.New("quota_every_n must be between 0 and 50")
	}
	if r.Action.Mode == "slot_quota" && r.Action.QuotaEveryN < 1 {
		return errors.New("quota_every_n must be >= 1 for slot_quota mode")
	}
	hasTarget := len(r.Target.Tokens) > 0 ||
		len(r.Target.Categories) > 0 ||
		len(r.Target.ProductIDs) > 0 ||
		r.Target.PriceMin != nil ||
		r.Target.PriceMax != nil
	if !hasTarget {
		return errors.New("at least one target selector is required")
	}
	if r.Target.PriceMin != nil && r.Target.PriceMax != nil && *r.Target.PriceMax < *r.Target.PriceMin {
		return errors.New("price_max must be >= price_min")
	}
	if r.StartsAt != nil && r.EndsAt != nil && !r.EndsAt.After(*r.StartsAt) {
		return errors.New("ends_at must be after starts_at")
	}
	return nil
}

type MerchandisingEngine struct {
	mu            sync.RWMutex
	nProducts     int
	productIDs    []string
	productMap    map[string]int
	meta          map[string]catalog.ProductMeta
	tokenIndex    map[string][]int
	categoryIndex map[string][]int

	rules         []MerchandisingRule
	matchedCounts map[string]int
	mult          []float32
	add           []float32
	blocked       []bool
	quotaRules    []compiledQuotaRule
}

func NewMerchandisingEngine(idx *catalog.Index) *MerchandisingEngine {
	e := &MerchandisingEngine{
		tokenIndex:    make(map[string][]int),
		categoryIndex: make(map[string][]int),
		matchedCounts: make(map[string]int),
	}
	if idx != nil {
		e.BuildIndexes(idx)
	}
	return e
}

func (e *MerchandisingEngine) BuildIndexes(idx *catalog.Index) {
	if idx == nil {
		return
	}
	tokIdx := make(map[string][]int)
	catIdx := make(map[string][]int)
	n := len(idx.ProductIDs)

	for i, pid := range idx.ProductIDs {
		pm := idx.Meta[pid]
		for _, tok := range catalog.TokenizeProduct(pm.Name, "") {
			tokIdx[tok] = append(tokIdx[tok], i)
		}
		if cat := strings.ToLower(strings.TrimSpace(pm.Category)); cat != "" {
			catIdx[cat] = append(catIdx[cat], i)
		}
	}

	e.mu.Lock()
	e.nProducts = n
	e.productIDs = idx.ProductIDs
	e.productMap = idx.ProductMap
	e.meta = idx.Meta
	e.tokenIndex = tokIdx
	e.categoryIndex = catIdx
	existing := make([]MerchandisingRule, len(e.rules))
	copy(existing, e.rules)
	e.mu.Unlock()

	e.CompileRules(existing, time.Now().UTC())
}

func (e *MerchandisingEngine) matchRuleIndicesLocked(r MerchandisingRule) []int {
	if e.nProducts == 0 {
		return nil
	}
	var sets []map[int]struct{}

	if len(r.Target.Tokens) > 0 {
		s := make(map[int]struct{})
		for _, rawTok := range r.Target.Tokens {
			for _, tok := range catalog.TokenizeProduct(rawTok, "") {
				for _, idx := range e.tokenIndex[tok] {
					s[idx] = struct{}{}
				}
			}
		}
		sets = append(sets, s)
	}

	if len(r.Target.Categories) > 0 {
		s := make(map[int]struct{})
		for _, rawCat := range r.Target.Categories {
			cat := strings.ToLower(strings.TrimSpace(rawCat))
			for _, idx := range e.categoryIndex[cat] {
				s[idx] = struct{}{}
			}
		}
		sets = append(sets, s)
	}

	if len(r.Target.ProductIDs) > 0 {
		s := make(map[int]struct{})
		for _, rawID := range r.Target.ProductIDs {
			pid := strings.TrimSpace(rawID)
			if idx, ok := e.productMap[pid]; ok {
				s[idx] = struct{}{}
			}
		}
		sets = append(sets, s)
	}

	var candidates []int
	if len(sets) == 0 {
		candidates = make([]int, e.nProducts)
		for i := 0; i < e.nProducts; i++ {
			candidates[i] = i
		}
	} else {
		base := sets[0]
		for idx := range base {
			inAll := true
			for j := 1; j < len(sets); j++ {
				if _, ok := sets[j][idx]; !ok {
					inAll = false
					break
				}
			}
			if inAll {
				candidates = append(candidates, idx)
			}
		}
	}

	if r.Target.PriceMin == nil && r.Target.PriceMax == nil {
		return candidates
	}

	filtered := make([]int, 0, len(candidates))
	for _, idx := range candidates {
		pid := e.productIDs[idx]
		pm := e.meta[pid]
		if pm.Price == nil {
			continue
		}
		p := *pm.Price
		if r.Target.PriceMin != nil && p < *r.Target.PriceMin {
			continue
		}
		if r.Target.PriceMax != nil && p > *r.Target.PriceMax {
			continue
		}
		filtered = append(filtered, idx)
	}
	return filtered
}

func isRuleWithinWindow(r MerchandisingRule, now time.Time) bool {
	if !r.Active {
		return false
	}
	if r.StartsAt != nil && now.Before(*r.StartsAt) {
		return false
	}
	if r.EndsAt != nil && !now.Before(*r.EndsAt) {
		return false
	}
	return true
}

func (e *MerchandisingEngine) CompileRules(rules []MerchandisingRule, now time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()

	e.rules = make([]MerchandisingRule, len(rules))
	copy(e.rules, rules)

	n := e.nProducts
	mult := make([]float32, n)
	for i := range mult {
		mult[i] = 1.0
	}
	add := make([]float32, n)
	blocked := make([]bool, n)
	matchedCounts := make(map[string]int, len(rules))
	var quotaRules []compiledQuotaRule

	sorted := make([]MerchandisingRule, len(rules))
	copy(sorted, rules)
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].Priority > sorted[j].Priority
	})

	for _, r := range sorted {
		indices := e.matchRuleIndicesLocked(r)
		matchedCounts[r.ID] = len(indices)

		if !isRuleWithinWindow(r, now) {
			continue
		}

		if r.Action.Mode == "slot_quota" && r.Action.QuotaEveryN >= 1 {
			elig := make(map[int]struct{}, len(indices))
			for _, idx := range indices {
				elig[idx] = struct{}{}
			}
			quotaRules = append(quotaRules, compiledQuotaRule{
				RuleID:      r.ID,
				EveryN:      r.Action.QuotaEveryN,
				EligibleSet: elig,
			})
		}

		for _, idx := range indices {
			if r.Action.Mode == "block" || r.Action.Multiplier == 0 {
				blocked[idx] = true
				mult[idx] = 0
				continue
			}
			if blocked[idx] {
				continue
			}

			m := r.Action.Multiplier
			if m > maxMerchMultiplierCap {
				m = maxMerchMultiplierCap
			}
			if m > 1.0 {
				if m > mult[idx] {
					mult[idx] = m
				}
			} else if m > 0 && m < 1.0 {
				if mult[idx] == 1.0 || m < mult[idx] {
					mult[idx] = m
				}
			}

			if r.Action.Additive != 0 {
				sumAdd := add[idx] + r.Action.Additive
				if sumAdd > 1.0 {
					sumAdd = 1.0
				} else if sumAdd < -1.0 {
					sumAdd = -1.0
				}
				add[idx] = sumAdd
			}
		}
	}

	e.mult = mult
	e.add = add
	e.blocked = blocked
	e.matchedCounts = matchedCounts
	e.quotaRules = quotaRules
}

func (e *MerchandisingEngine) Snapshot() CompiledMerch {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return CompiledMerch{
		Mult:       e.mult,
		Add:        e.add,
		Blocked:    e.blocked,
		QuotaRules: e.quotaRules,
	}
}

func (e *MerchandisingEngine) ListWithStats() []MerchRuleWithStats {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]MerchRuleWithStats, 0, len(e.rules))
	for _, r := range e.rules {
		out = append(out, MerchRuleWithStats{
			MerchandisingRule: r,
			MatchedCount:      e.matchedCounts[r.ID],
		})
	}
	return out
}

func (e *MerchandisingEngine) UpsertInMemory(rule MerchandisingRule) {
	e.mu.RLock()
	cur := make([]MerchandisingRule, len(e.rules))
	copy(cur, e.rules)
	e.mu.RUnlock()

	found := false
	for i := range cur {
		if cur[i].ID == rule.ID {
			cur[i] = rule
			found = true
			break
		}
	}
	if !found {
		cur = append(cur, rule)
	}
	e.CompileRules(cur, time.Now().UTC())
}

func (e *MerchandisingEngine) DeleteInMemory(id string) bool {
	e.mu.RLock()
	cur := make([]MerchandisingRule, 0, len(e.rules))
	found := false
	for _, r := range e.rules {
		if r.ID == id {
			found = true
			continue
		}
		cur = append(cur, r)
	}
	e.mu.RUnlock()
	if found {
		e.CompileRules(cur, time.Now().UTC())
	}
	return found
}

func (e *MerchandisingEngine) StartSync(ctx context.Context, fs *firestore.Client) {
	if fs == nil {
		return
	}
	// Initial load
	if rules, err := loadMerchRulesFromFirestore(ctx, fs); err == nil {
		e.CompileRules(rules, time.Now().UTC())
	} else {
		log.Printf("merchandising initial load error: %v", err)
	}

	// Real-time Firestore Snapshot Listener
	go func() {
		iter := fs.Collection(merchandisingRulesCollection).Snapshots(ctx)
		defer iter.Stop()
		for {
			snap, err := iter.Next()
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				log.Printf("merchandising snapshot error: %v", err)
				time.Sleep(5 * time.Second)
				continue
			}
			var rules []MerchandisingRule
			for {
				doc, derr := snap.Documents.Next()
				if derr == iterator.Done {
					break
				}
				if derr != nil {
					log.Printf("merchandising snapshot doc iter error: %v", derr)
					break
				}
				var r MerchandisingRule
				if err := doc.DataTo(&r); err != nil {
					continue
				}
				if r.ID == "" {
					r.ID = doc.Ref.ID
				}
				rules = append(rules, r)
			}
			e.CompileRules(rules, time.Now().UTC())
		}
	}()

	// Periodic window check (StartsAt/EndsAt transitions)
	go func() {
		ticker := time.NewTicker(1 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				e.mu.RLock()
				cur := make([]MerchandisingRule, len(e.rules))
				copy(cur, e.rules)
				e.mu.RUnlock()
				e.CompileRules(cur, time.Now().UTC())
			}
		}
	}()
}

func loadMerchRulesFromFirestore(ctx context.Context, fs *firestore.Client) ([]MerchandisingRule, error) {
	iter := fs.Collection(merchandisingRulesCollection).Documents(ctx)
	defer iter.Stop()
	var rules []MerchandisingRule
	for {
		doc, err := iter.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return nil, err
		}
		var r MerchandisingRule
		if err := doc.DataTo(&r); err != nil {
			continue
		}
		if r.ID == "" {
			r.ID = doc.Ref.ID
		}
		rules = append(rules, r)
	}
	return rules, nil
}

// ── Admin HTTP Handlers ───────────────────────────────────────────────────────

func (srv *Server) handleAdminMerchandisingRules(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		if srv.merch == nil {
			writeJSON(w, 200, map[string]interface{}{"rules": []MerchRuleWithStats{}})
			return
		}
		writeJSON(w, 200, map[string]interface{}{"rules": srv.merch.ListWithStats()})

	case http.MethodPost:
		var rule MerchandisingRule
		if !decodeJSONBody(w, r, &rule) {
			return
		}
		if err := ValidateMerchandisingRule(&rule); err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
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

		if srv.fb != nil && srv.fb.Firestore != nil {
			if _, err := srv.fb.Firestore.Collection(merchandisingRulesCollection).Doc(rule.ID).Set(r.Context(), rule); err != nil {
				writeJSON(w, 500, map[string]string{"error": "failed to save rule: " + err.Error()})
				return
			}
		}
		if srv.merch != nil {
			srv.merch.UpsertInMemory(rule)
		}
		srv.logAdminAudit(r.Context(), AuditLog{
			Action:       "merch_create",
			ConfigID:     rule.ID,
			ActorUID:     actorUID,
			ActorEmail:   actorEmail,
			Timestamp:    now,
			ChangeReason: rule.ChangeReason,
		})
		writeJSON(w, 201, rule)

	default:
		writeJSON(w, 405, map[string]string{"error": "method not allowed"})
	}
}

func (srv *Server) handleAdminMerchandisingRulesSub(w http.ResponseWriter, r *http.Request) {
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/admin/merchandising/rules/"), "/")
	if id == "" || strings.Contains(id, "/") {
		writeJSON(w, 400, map[string]string{"error": "invalid rule id"})
		return
	}
	now := time.Now().UTC()
	actorUID, _ := auth.UIDFromContext(r.Context())
	actorEmail := auth.EmailFromContext(r.Context())

	switch r.Method {
	case http.MethodPut:
		var rule MerchandisingRule
		if !decodeJSONBody(w, r, &rule) {
			return
		}
		rule.ID = id
		if err := ValidateMerchandisingRule(&rule); err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		rule.UpdatedAt = now
		rule.UpdatedBy = actorEmail

		if srv.fb != nil && srv.fb.Firestore != nil {
			if _, err := srv.fb.Firestore.Collection(merchandisingRulesCollection).Doc(id).Set(r.Context(), rule); err != nil {
				writeJSON(w, 500, map[string]string{"error": "failed to update rule: " + err.Error()})
				return
			}
		}
		if srv.merch != nil {
			srv.merch.UpsertInMemory(rule)
		}
		srv.logAdminAudit(r.Context(), AuditLog{
			Action:       "merch_update",
			ConfigID:     id,
			ActorUID:     actorUID,
			ActorEmail:   actorEmail,
			Timestamp:    now,
			ChangeReason: rule.ChangeReason,
		})
		writeJSON(w, 200, rule)

	case http.MethodDelete:
		if srv.fb != nil && srv.fb.Firestore != nil {
			if _, err := srv.fb.Firestore.Collection(merchandisingRulesCollection).Doc(id).Delete(r.Context()); err != nil && status.Code(err) != codes.NotFound {
				writeJSON(w, 500, map[string]string{"error": "failed to delete rule: " + err.Error()})
				return
			}
		}
		if srv.merch != nil {
			srv.merch.DeleteInMemory(id)
		}
		srv.logAdminAudit(r.Context(), AuditLog{
			Action:     "merch_delete",
			ConfigID:   id,
			ActorUID:   actorUID,
			ActorEmail: actorEmail,
			Timestamp:  now,
		})
		writeJSON(w, 200, map[string]string{"status": "deleted", "id": id})

	default:
		writeJSON(w, 405, map[string]string{"error": "method not allowed"})
	}
}

type merchPreviewRequest struct {
	ClientID       string                `json:"client_id"`
	K              int                   `json:"k"`
	Rule           *MerchandisingRule `json:"rule,omitempty"`
	Recommendation *RecommenderParams `json:"recommendation,omitempty"`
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

func (srv *Server) handleAdminMerchandisingPreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]string{"error": "method not allowed"})
		return
	}
	var req merchPreviewRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	req.ClientID = strings.TrimSpace(req.ClientID)
	if req.K <= 0 || req.K > 50 {
		req.K = 10
	}

	idx := srv.getIndex()
	if idx == nil {
		writeJSON(w, 503, map[string]string{"error": "index not loaded"})
		return
	}

	emptyMerch := CompiledMerch{}
	var simMerch *CompiledMerch
	matchedCount := -1

	if req.Rule != nil {
		if err := ValidateMerchandisingRule(req.Rule); err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		tmp := NewMerchandisingEngine(idx)
		ruleCopy := *req.Rule
		if strings.TrimSpace(ruleCopy.ID) == "" {
			ruleCopy.ID = "draft_preview"
		}
		ruleCopy.Active = true
		tmp.CompileRules([]MerchandisingRule{ruleCopy}, time.Now().UTC())
		snap := tmp.Snapshot()
		simMerch = &snap
		tmp.mu.RLock()
		matchedCount = tmp.matchedCounts[ruleCopy.ID]
		tmp.mu.RUnlock()
	} else if req.Recommendation == nil && srv.merch != nil {
		snap := srv.merch.Snapshot()
		simMerch = &snap
	}

	now := time.Now().UTC()
	var baseMerch *CompiledMerch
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
	baselineAll, err := srv.recommendV2Internal(r.Context(), "", req.ClientID, RankOptions{
		Limit: baseLimit,
		Now:   now,
	}, nil, baseMerch)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}

	simAll, err := srv.recommendV2Internal(r.Context(), "", req.ClientID, RankOptions{
		Limit: req.K,
		Now:   now,
	}, req.Recommendation, simMerch)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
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

	baselineTop := make([]Recommendation, 0, req.K)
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
	writeJSON(w, 200, resp)
}
