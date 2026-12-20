package ranker

import (
	"fmt"
	"runtime"
	"sync"
	"time"

	"github.com/bemol/bmltok-api/internal/auth"
	"github.com/bemol/bmltok-api/internal/catalog"
	"github.com/bemol/bmltok-api/internal/events"
	"github.com/bemol/bmltok-api/internal/merchandising"
	"github.com/bemol/bmltok-api/internal/profile"
)

type Recommendation struct {
	Rank       int      `json:"rank"`
	ProductID  string   `json:"product_id"`
	Name       string   `json:"name"`
	Score      float64  `json:"score"`
	Price      *float64 `json:"price,omitempty"`
	Category   string   `json:"category,omitempty"`
	IsNew      bool     `json:"is_new"`
	Propensity float64  `json:"propensity"`
}

type RecommendResponse struct {
	ClientID        string           `json:"client_id"`
	Recommendations []Recommendation `json:"recommendations"`
	LatencyMs       float64          `json:"latency_ms"`
}

type SimilarResponse struct {
	ProductID string           `json:"product_id"`
	Similar   []Recommendation `json:"similar"`
	LatencyMs float64          `json:"latency_ms"`
}

// HealthResponse is intentionally minimal for a public endpoint: it omits the
// client/product counts and directory size to avoid leaking the base size.

// Engine executes V1 and V2 product ranking and manages UCB1 stats in memory.
type Engine struct {
	indexStore      *catalog.IndexStore
	cfgStore        *ConfigStore
	merch           *merchandising.Engine
	affinity        *profile.AffinityStore
	accounts        *profile.AccountStore
	vtex                      *catalog.VTEXClient
	events                    *events.Service
	authSvc                   *auth.Service
	allowSelfDeclaredClientID bool
	filterVTEXStock           bool
	workers                   int

	statsMu          sync.RWMutex
	productStats     map[string]events.ProductStats
	ucbScores        []float32
	totalImpressions int64
	statsUpdatedAt   time.Time
}

// SetAuthPolicy configures anti-IDOR checks on GET /recommend/{client_id}.
func (e *Engine) SetAuthPolicy(authSvc *auth.Service, allowSelfDeclaredClientID bool) {
	e.authSvc = authSvc
	e.allowSelfDeclaredClientID = allowSelfDeclaredClientID
}

// NewEngine constructs a ranker Engine. Optional collaborators (merch, affinity,
// accounts, vtex, eventsSvc) may be nil in degraded mode or unit tests.
func NewEngine(
	indexStore *catalog.IndexStore,
	cfgStore *ConfigStore,
	merch *merchandising.Engine,
	affinity *profile.AffinityStore,
	accounts *profile.AccountStore,
	vtex *catalog.VTEXClient,
	eventsSvc *events.Service,
	filterVTEXStock bool,
) *Engine {
	if cfgStore == nil {
		alpha := float32(0.7)
		if idx := indexStore.Get(); idx != nil && idx.Alpha > 0 && idx.Alpha <= 1 {
			alpha = idx.Alpha
		}
		cfgStore = NewConfigStore(nil, alpha)
	}
	w := runtime.NumCPU()
	if w < 1 {
		w = 1
	}
	return &Engine{
		indexStore:      indexStore,
		cfgStore:        cfgStore,
		merch:           merch,
		affinity:        affinity,
		accounts:        accounts,
		vtex:            vtex,
		events:          eventsSvc,
		filterVTEXStock: filterVTEXStock,
		workers:         w,
		productStats:    make(map[string]events.ProductStats),
	}
}

func (e *Engine) Recommend(clientID string, k int) ([]Recommendation, error) {
	idx := e.indexStore.Get()

	ci, ok := idx.ClientMap[clientID]
	if !ok {
		return nil, fmt.Errorf("client not found: %s", clientID)
	}

	e.statsMu.RLock()
	ucbScores := e.ucbScores
	statsSnap := e.productStats
	e.statsMu.RUnlock()

	dims := idx.Dims
	query := idx.ClientEmb[ci*dims : (ci+1)*dims : (ci+1)*dims]
	nProducts := len(idx.ProductIDs)
	recCfg := e.cfgStore.GetActive()
	alpha := recCfg.Recommendation.HybridAlpha
	if alpha <= 0 || alpha > 1 {
		alpha = idx.Alpha
	}
	beta := float32(1.0) - alpha
	gamma := recCfg.Recommendation.UcbGamma
	if gamma < 0 {
		gamma = UCBGamma
	}
	prodEmb := idx.ProductEmb
	prodPop := idx.ProductPop

	if k > nProducts {
		k = nProducts
	}

	hasUCB := len(ucbScores) == nProducts

	workers := e.workers
	chunkSize := (nProducts + workers - 1) / workers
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
			h := newTopK(k)
			for i := start; i < end; i++ {
				off := i * dims
				row := prodEmb[off : off+dims : off+dims]

				// Unrolled dot product (8-wide, same as original).
				var s0, s1, s2, s3, s4, s5, s6, s7 float32
				j := 0
				for ; j+7 < dims; j += 8 {
					s0 += query[j] * row[j]
					s1 += query[j+1] * row[j+1]
					s2 += query[j+2] * row[j+2]
					s3 += query[j+3] * row[j+3]
					s4 += query[j+4] * row[j+4]
					s5 += query[j+5] * row[j+5]
					s6 += query[j+6] * row[j+6]
					s7 += query[j+7] * row[j+7]
				}
				dot := s0 + s1 + s2 + s3 + s4 + s5 + s6 + s7
				for ; j < dims; j++ {
					dot += query[j] * row[j]
				}

				score := alpha*dot + beta*prodPop[i]
				if hasUCB {
					score += gamma * ucbScores[i]
				}
				h.push(scored{idx: i, score: score})
			}
			localHeaps[w] = h
		}(w)
	}
	wg.Wait()

	merged := newTopK(k)
	for w := 0; w < workers; w++ {
		for _, s := range localHeaps[w].items {
			merged.push(s)
		}
	}

	top := merged.sorted()

	// Propensity: score[i] / sum(top-K scores).
	// Approximates P(item|policy) for the exposed items only.
	// Guaranteed > 0 because min score after softmax is positive.
	var scoreSum float64
	for _, s := range top {
		if float64(s.score) > 0 {
			scoreSum += float64(s.score)
		}
	}

	recs := make([]Recommendation, len(top))
	for i, s := range top {
		pid := idx.ProductIDs[s.idx]
		pm := idx.Meta[pid]

		var propensity float64
		if scoreSum > 0 {
			propensity = float64(s.score) / scoreSum
		}

		ps, hasStat := statsSnap[pid]
		isNew := !hasStat || ps.Impressions < UCBWarmThreshold

		recs[i] = Recommendation{
			Rank:       i + 1,
			ProductID:  pid,
			Name:       pm.Name,
			Score:      float64(s.score),
			Price:      pm.Price,
			Category:   pm.Category,
			IsNew:      isNew,
			Propensity: propensity,
		}
	}
	return recs, nil
}

// Similar returns the top-k products most similar to productID by embedding
// distance. Does not apply UCB or popularity — pure content similarity.
func (e *Engine) Similar(productID string, k int) ([]Recommendation, error) {
	idx := e.indexStore.Get()

	pi, ok := idx.ProductMap[productID]
	if !ok {
		return nil, fmt.Errorf("product not found: %s", productID)
	}
	dims := idx.Dims
	query := idx.ProductEmb[pi*dims : (pi+1)*dims : (pi+1)*dims]
	prodEmb := idx.ProductEmb
	nProducts := len(idx.ProductIDs)
	kHeap := k + 1

	workers := e.workers
	chunkSize := (nProducts + workers - 1) / workers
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
			h := newTopK(kHeap)
			for i := start; i < end; i++ {
				off := i * dims
				row := prodEmb[off : off+dims : off+dims]

				var s0, s1, s2, s3, s4, s5, s6, s7 float32
				j := 0
				for ; j+7 < dims; j += 8 {
					s0 += query[j] * row[j]
					s1 += query[j+1] * row[j+1]
					s2 += query[j+2] * row[j+2]
					s3 += query[j+3] * row[j+3]
					s4 += query[j+4] * row[j+4]
					s5 += query[j+5] * row[j+5]
					s6 += query[j+6] * row[j+6]
					s7 += query[j+7] * row[j+7]
				}
				dot := s0 + s1 + s2 + s3 + s4 + s5 + s6 + s7
				for ; j < dims; j++ {
					dot += query[j] * row[j]
				}
				h.push(scored{idx: i, score: dot})
			}
			localHeaps[w] = h
		}(w)
	}
	wg.Wait()

	merged := newTopK(kHeap)
	for w := 0; w < workers; w++ {
		for _, s := range localHeaps[w].items {
			merged.push(s)
		}
	}

	e.statsMu.RLock()
	statsSnap := e.productStats
	e.statsMu.RUnlock()

	top := merged.sorted()
	recs := make([]Recommendation, 0, k)
	for _, s := range top {
		if idx.ProductIDs[s.idx] == productID {
			continue
		}
		pid := idx.ProductIDs[s.idx]
		pm := idx.Meta[pid]

		ps, hasStat := statsSnap[pid]
		isNew := !hasStat || ps.Impressions < UCBWarmThreshold

		recs = append(recs, Recommendation{
			Rank:      len(recs) + 1,
			ProductID: pid,
			Name:      pm.Name,
			Score:     float64(s.score),
			Price:     pm.Price,
			Category:  pm.Category,
			IsNew:     isNew,
		})
		if len(recs) >= k {
			break
		}
	}
	return recs, nil
}

// ── HTTP helpers ──────────────────────────────────────────────────────────────

