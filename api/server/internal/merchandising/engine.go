package merchandising

import (
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bemol/bmltok-api/internal/catalog"
)

type Engine struct {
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
	quotaRules    []QuotaRule
}

func NewEngine(idx *catalog.Index) *Engine {
	e := &Engine{
		tokenIndex:    make(map[string][]int),
		categoryIndex: make(map[string][]int),
		matchedCounts: make(map[string]int),
	}
	if idx != nil {
		e.BuildIndexes(idx)
	}
	return e
}

func (e *Engine) BuildIndexes(idx *catalog.Index) {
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

func (e *Engine) matchRuleIndicesLocked(r MerchandisingRule) []int {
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

func (e *Engine) CompileRules(rules []MerchandisingRule, now time.Time) {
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
	var quotaRules []QuotaRule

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
			quotaRules = append(quotaRules, QuotaRule{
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

func (e *Engine) Snapshot() CompiledMerch {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return CompiledMerch{
		Mult:       e.mult,
		Add:        e.add,
		Blocked:    e.blocked,
		QuotaRules: e.quotaRules,
	}
}

func (e *Engine) ListWithStats() []MerchRuleWithStats {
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

func (e *Engine) UpsertInMemory(rule MerchandisingRule) {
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

func (e *Engine) DeleteInMemory(id string) bool {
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

