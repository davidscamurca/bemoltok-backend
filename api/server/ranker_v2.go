package main

import (
	"context"
	"math"
	"math/rand"
	"strings"
	"sync"
	"time"
	"github.com/bemol/bmltok-api/internal/catalog"
	"github.com/bemol/bmltok-api/internal/merchandising"
)

type RankOptions struct {
	Limit      int
	ExcludeIDs map[string]struct{}
	Now        time.Time
}

type RankedProduct struct {
	Recommendation
	SlotType    string `json:"slot_type,omitempty"`
	MerchRuleID string `json:"merch_rule_id,omitempty"`
}

func dotProductSIMD(a, b []float32) float32 {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	if n == 0 {
		return 0
	}
	var s0, s1, s2, s3, s4, s5, s6, s7 float32
	j := 0
	for ; j+7 < n; j += 8 {
		s0 += a[j] * b[j]
		s1 += a[j+1] * b[j+1]
		s2 += a[j+2] * b[j+2]
		s3 += a[j+3] * b[j+3]
		s4 += a[j+4] * b[j+4]
		s5 += a[j+5] * b[j+5]
		s6 += a[j+6] * b[j+6]
		s7 += a[j+7] * b[j+7]
	}
	dot := s0 + s1 + s2 + s3 + s4 + s5 + s6 + s7
	for ; j < n; j++ {
		dot += a[j] * b[j]
	}
	return dot
}

type candScoredV2 struct {
	idx         int
	score       float64
	avail       *catalog.SKUAvailability
	merchRuleID string
}

func (srv *Server) RecommendV2(ctx context.Context, uid, clientID string, opts RankOptions) ([]RankedProduct, error) {
	return srv.recommendV2Internal(ctx, uid, clientID, opts, nil, nil)
}

func (srv *Server) recommendV2Internal(
	ctx context.Context,
	uid, clientID string,
	opts RankOptions,
	cfgOverride *RecommenderParams,
	merchOverride *merchandising.CompiledMerch,
) ([]RankedProduct, error) {
	if opts.Limit <= 0 {
		opts.Limit = defaultK
	}
	if opts.Limit > maxK {
		opts.Limit = maxK
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}

	idx := srv.getIndex()
	if idx == nil || len(idx.ProductIDs) == 0 {
		return nil, nil
	}

	srv.statsMu.RLock()
	ucbScores := srv.ucbScores
	statsSnap := srv.productStats
	srv.statsMu.RUnlock()

	var cfg RecommenderParams
	if cfgOverride != nil {
		cfg = cfgOverride.normalizedV2()
	} else {
		cfg = srv.GetActiveRecommenderConfig().Recommendation.normalizedV2()
	}

	var merchSnap merchandising.CompiledMerch
	if merchOverride != nil {
		merchSnap = *merchOverride
	} else if srv.merch != nil {
		merchSnap = srv.merch.Snapshot()
	}

	var prof *UserAffinityProfile
	if srv.profiles != nil && uid != "" {
		prof = srv.profiles.GetOrLoad(ctx, uid)
	} else {
		prof = newEmptyUserProfile(uid, now)
	}

	ci, hasOffline := idx.ClientMap[clientID]
	dims := idx.Dims
	var offlineEmb []float32
	if hasOffline && dims > 0 && (ci+1)*dims <= len(idx.ClientEmb) {
		offlineEmb = idx.ClientEmb[ci*dims : (ci+1)*dims : (ci+1)*dims]
	} else {
		hasOffline = false
	}

	hasSessionVec := dims > 0 && len(prof.SessionVector) == dims
	var betaHist float32
	switch {
	case !hasOffline:
		betaHist = 0.0
	case hasSessionVec && prof.SessionEventCount > 0:
		b := float32(1.0) - float32(prof.SessionEventCount)/10.0
		if b < cfg.BetaHistFloor {
			b = cfg.BetaHistFloor
		}
		betaHist = b
	case hasSessionVec:
		// Cold-start onboarding centroid present alongside offline vector
		betaHist = 0.5
	default:
		betaHist = 1.0
	}

	skipSet := make(map[string]struct{}, len(prof.ConsumedIDs)+len(opts.ExcludeIDs))
	for _, id := range prof.ConsumedIDs {
		skipSet[id] = struct{}{}
	}
	for id := range opts.ExcludeIDs {
		skipSet[id] = struct{}{}
	}
	if srv.vtex != nil && srv.filterVtexStock {
		for id := range srv.vtex.KnownUnavailableSet() {
			skipSet[id] = struct{}{}
		}
	}

	preferredCatSet := make(map[string]struct{}, len(prof.PreferredCategories))
	for _, c := range prof.PreferredCategories {
		if cc := strings.ToLower(strings.TrimSpace(c)); cc != "" {
			preferredCatSet[cc] = struct{}{}
		}
	}

	nProducts := len(idx.ProductIDs)
	hasUCB := len(ucbScores) == nProducts
	hasMerch := len(merchSnap.Mult) == nProducts && len(merchSnap.Add) == nProducts && len(merchSnap.Blocked) == nProducts

	candK := opts.Limit * 8
	if candK < 160 {
		candK = 160
	}
	if candK > nProducts {
		candK = nProducts
	}

	workers := numWorkers
	if workers < 1 {
		workers = 1
	}
	chunkSize := (nProducts + workers - 1) / workers

	maxPasses := 1
	if srv.vtex != nil && srv.filterVtexStock {
		maxPasses = 3
	}
	candidates := make([]candScoredV2, 0, opts.Limit*2)

	for pass := 0; pass < maxPasses && len(candidates) < opts.Limit; pass++ {
		localHeaps := make([]topK, workers)

		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func(w int) {
				defer wg.Done()
				start := w * chunkSize
				end := start + chunkSize
				if end > nProducts {
					end = nProducts
				}
				h := newTopK(candK)
				for i := start; i < end; i++ {
					if hasMerch && merchSnap.Blocked[i] {
						continue
					}
					pid := idx.ProductIDs[i]
					if _, skip := skipSet[pid]; skip {
						continue
					}

					off := i * dims
					var prodEmb []float32
					if dims > 0 && off+dims <= len(idx.ProductEmb) {
						prodEmb = idx.ProductEmb[off : off+dims : off+dims]
					}

					// Block 1: Embeddings (offline + session)
					var sim float32
					if hasOffline {
						sim += betaHist * dotProductSIMD(offlineEmb, prodEmb)
					}
					if hasSessionVec {
						sim += (1.0 - betaHist) * dotProductSIMD(prof.SessionVector, prodEmb)
					}

					// Block 2: Attribute affinity (category, tokens, price)
					pm := idx.Meta[pid]
					effCat := catalog.EffectiveProductCategory(pm.Category, pm.Name)
					var aff float64
					catAff := prof.CategoryAffinity(effCat, now, cfg.HalfLifeHours)
					tokens := catalog.TokenizeProduct(pm.Name, "")
					tokAff := prof.TokenAffinity(tokens, now, cfg.HalfLifeHours)

					wCat := float64(cfg.AffCatWeight)
					wTok := float64(cfg.AffTokenWeight)
					wPrice := float64(cfg.AffPriceWeight)

					var priceAff float64
					var hasPriceAff bool
					if pm.Price != nil && *pm.Price > 0 {
						priceAff, hasPriceAff = prof.PriceCloseness(*pm.Price)
					}

					if hasPriceAff {
						wSum := wCat + wTok + wPrice
						if wSum > 0 {
							aff = (wCat*catAff + wTok*tokAff + wPrice*priceAff) / wSum
						}
					} else {
						wSum := wCat + wTok
						if wSum > 0 {
							aff = (wCat*catAff + wTok*tokAff) / wSum
						}
					}

					// Block 3: Popularity + UCB1
					var pop float32
					if i < len(idx.ProductPop) {
						pop = idx.ProductPop[i]
					}
					popUcb := float64(cfg.WPop * pop)
					if hasUCB {
						popUcb += float64(cfg.UcbGamma * ucbScores[i])
					}

					// Block 4: Fatigue
					var fatigue float64
					if seen := prof.SeenCount(pid); seen > 0 {
						fatigue = float64(cfg.FatigueMax) * (1.0 - math.Exp(-float64(cfg.FatigueK)*float64(seen)))
					}

					scoreBase := float64(cfg.WEmb)*float64(sim) + float64(cfg.WAff)*aff + popUcb - fatigue
					if len(preferredCatSet) > 0 && catAff > 0.35 {
						if _, isPref := preferredCatSet[strings.ToLower(strings.TrimSpace(pm.Category))]; isPref {
							scoreBase += 0.22 * catAff
						}
					}

					// Block 5: Commercial Merchandising
					scoreFinal := scoreBase
					if hasMerch {
						mult := float64(merchSnap.Mult[i])
						add := float64(merchSnap.Add[i])
						if scoreBase > 0 {
							scoreFinal = scoreBase*mult + add
						} else {
							scoreFinal = scoreBase + add
						}
					}

					h.push(scored{idx: i, score: float32(scoreFinal)})
				}
				localHeaps[w] = h
			}(w)
		}
		wg.Wait()

		merged := newTopK(candK)
		for w := 0; w < workers; w++ {
			for _, s := range localHeaps[w].items {
				merged.push(s)
			}
		}
		top := merged.sorted()
		if len(top) == 0 {
			break
		}

		// Post-processing: VTEX Stock Filter
		var availMap map[string]catalog.SKUAvailability
		if srv.vtex != nil && srv.filterVtexStock {
			refIDs := make([]string, len(top))
			for i, s := range top {
				refIDs[i] = idx.ProductIDs[s.idx]
			}
			availMap = srv.vtex.ResolveAvailabilityBatch(refIDs)
		}

		for _, s := range top {
			pid := idx.ProductIDs[s.idx]
			// Mark every evaluated SKU so subsequent refill passes always pull fresh candidates.
			skipSet[pid] = struct{}{}
			var availPtr *catalog.SKUAvailability
			if availMap != nil {
				avail, ok := availMap[pid]
				if !ok || !avail.InStock || avail.Price <= 0 || avail.ImageURL == "" {
					continue
				}
				avCopy := avail
				availPtr = &avCopy
			}
			candidates = append(candidates, candScoredV2{
				idx:   s.idx,
				score: float64(s.score),
				avail: availPtr,
			})
		}
	}

	return assembleWindowV2(idx, statsSnap, candidates, merchSnap.QuotaRules, opts.Limit, cfg), nil
}

func assembleWindowV2(
	idx *catalog.Index,
	statsSnap map[string]ProductStats,
	candidates []candScoredV2,
	quotaRules []merchandising.QuotaRule,
	limit int,
	cfg RecommenderParams,
) []RankedProduct {
	if len(candidates) == 0 || limit <= 0 {
		return nil
	}
	if limit > len(candidates) {
		limit = len(candidates)
	}

	used := make([]bool, len(candidates))
	chosen := make([]candScoredV2, 0, limit)
	chosenSlot := make([]string, 0, limit)

	maxConsec := cfg.MaxConsecutiveCategory
	if maxConsec <= 0 {
		maxConsec = 2
	}

	canPlace := func(cat string) bool {
		if cat == "" || len(chosen) < maxConsec {
			return true
		}
		for k := 1; k <= maxConsec; k++ {
			c := idx.Meta[idx.ProductIDs[chosen[len(chosen)-k].idx]].Category
			if c != cat {
				return true
			}
		}
		return false
	}

	// Calculate explore slot positions (80/20 by default)
	exploreSlots := make(map[int]bool)
	exploreCount := int(math.Round(float64(limit) * float64(cfg.ExploreRatio)))
	if exploreCount > 0 && limit >= 3 {
		step := float64(limit) / float64(exploreCount)
		for k := 0; k < exploreCount; k++ {
			pos := int(math.Floor((float64(k)+1)*step)) - 1
			if pos >= 0 && pos < limit {
				exploreSlots[pos] = true
			}
		}
	}

	// Precompute softmax sum over top candidates for exploit propensity
	const tau = 0.30
	var maxS float64
	if len(candidates) > 0 {
		maxS = candidates[0].score
	}
	var expSum float64
	for _, c := range candidates {
		expSum += math.Exp((c.score - maxS) / tau)
	}

	rng := rand.New(rand.NewSource(time.Now().UnixNano()))

	for pos := 0; pos < limit && len(chosen) < limit; pos++ {
		pickedIdx := -1
		slotType := "exploit"
		ruleID := ""

		// 1. Check commercial slot_quota rules
		for _, qr := range quotaRules {
			if qr.EveryN > 0 && (pos+1)%qr.EveryN == 0 {
				for ci, c := range candidates {
					if used[ci] {
						continue
					}
					if _, ok := qr.EligibleSet[c.idx]; ok {
						pickedIdx = ci
						slotType = "merch_quota"
						ruleID = qr.RuleID
						break
					}
				}
				if pickedIdx >= 0 {
					break
				}
			}
		}

		// 2. Exploration slot (diverse category from lower-half / non-dominant categories)
		if pickedIdx < 0 && exploreSlots[pos] {
			var lastCat string
			if len(chosen) > 0 {
				lastCat = idx.Meta[idx.ProductIDs[chosen[len(chosen)-1].idx]].Category
			}
			var explorePool []int
			for ci, c := range candidates {
				if used[ci] {
					continue
				}
				cat := idx.Meta[idx.ProductIDs[c.idx]].Category
				if cat != lastCat && canPlace(cat) {
					explorePool = append(explorePool, ci)
				}
			}
			if len(explorePool) > 0 {
				pickedIdx = explorePool[rng.Intn(len(explorePool))]
				slotType = "explore"
			}
		}

		// 3. Exploit slot respecting anti-monotony
		if pickedIdx < 0 {
			for ci, c := range candidates {
				if used[ci] {
					continue
				}
				cat := idx.Meta[idx.ProductIDs[c.idx]].Category
				if canPlace(cat) {
					pickedIdx = ci
					break
				}
			}
		}

		// 4. Fallback if anti-monotony could not be satisfied
		if pickedIdx < 0 {
			for ci := range candidates {
				if !used[ci] {
					pickedIdx = ci
					break
				}
			}
		}

		if pickedIdx < 0 {
			break
		}
		used[pickedIdx] = true
		c := candidates[pickedIdx]
		c.merchRuleID = ruleID
		chosen = append(chosen, c)
		chosenSlot = append(chosenSlot, slotType)
	}

	out := make([]RankedProduct, len(chosen))
	for i, c := range chosen {
		pid := idx.ProductIDs[c.idx]
		pm := idx.Meta[pid]
		price := pm.Price
		if c.avail != nil && c.avail.Price > 0 {
			p := c.avail.Price
			price = &p
		}

		var propensity float64
		if chosenSlot[i] == "explore" {
			propensity = 1.0 / float64(len(candidates))
		} else if expSum > 0 {
			propensity = math.Exp((c.score-maxS)/tau) / expSum
		}
		if propensity <= 0 || math.IsNaN(propensity) {
			propensity = 1.0 / float64(len(candidates))
		}

		ps, hasStat := statsSnap[pid]
		isNew := !hasStat || ps.Impressions < ucbWarmThreshold

		out[i] = RankedProduct{
			Recommendation: Recommendation{
				Rank:       i + 1,
				ProductID:  pid,
				Name:       pm.Name,
				Score:      c.score,
				Price:      price,
				Category:   pm.Category,
				IsNew:      isNew,
				Propensity: propensity,
			},
			SlotType:    chosenSlot[i],
			MerchRuleID: c.merchRuleID,
		}
	}
	return out
}

func (srv *Server) computeCategoryCentroid(categories []string) []float32 {
	idx := srv.getIndex()
	if idx == nil || idx.Dims <= 0 || len(categories) == 0 {
		return nil
	}

	catSet := make(map[string]struct{}, len(categories))
	for _, c := range categories {
		if norm := strings.ToLower(strings.TrimSpace(c)); norm != "" {
			catSet[norm] = struct{}{}
		}
	}
	if len(catSet) == 0 {
		return nil
	}

	centroid := make([]float32, idx.Dims)
	var matched int
	for i, pid := range idx.ProductIDs {
		pm := idx.Meta[pid]
		if _, ok := catSet[strings.ToLower(strings.TrimSpace(pm.Category))]; !ok {
			continue
		}
		w := float32(1.0)
		if i < len(idx.ProductPop) && idx.ProductPop[i] > 0 {
			w += idx.ProductPop[i]
		}
		off := i * idx.Dims
		if off+idx.Dims > len(idx.ProductEmb) {
			continue
		}
		for d := 0; d < idx.Dims; d++ {
			centroid[d] += w * idx.ProductEmb[off+d]
		}
		matched++
	}
	if matched == 0 {
		return nil
	}

	var normSq float64
	for _, v := range centroid {
		normSq += float64(v) * float64(v)
	}
	if normSq <= 1e-12 {
		return nil
	}
	inv := float32(1.0 / math.Sqrt(normSq))
	for d := range centroid {
		centroid[d] *= inv
	}
	return centroid
}
