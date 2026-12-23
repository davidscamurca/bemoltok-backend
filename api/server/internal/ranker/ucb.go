package ranker

import (
	"context"
	"fmt"
	"log"
	"math"
	"time"

	"github.com/bemol/bmltok-api/internal/catalog"
	"github.com/bemol/bmltok-api/internal/events"
)

const (
	// UCBC is the exploration constant for UCB1.
	UCBC = float32(0.5)
	// UCBGamma weights the UCB1 exploration term inside V1 scoring.
	UCBGamma = float32(0.2)
	// UCBWarmThreshold marks products with >= this many impressions as warm.
	UCBWarmThreshold = int64(50)
	// StatsRefreshRate is the fallback refresh interval for product_stats.
	StatsRefreshRate = 5 * time.Minute
)

func BuildUCBScores(productIDs []string, stats map[string]events.ProductStats, total int64, c float32, warmThreshold int64) []float32 {
	if c < 0 {
		c = UCBC
	}
	if warmThreshold <= 0 {
		warmThreshold = UCBWarmThreshold
	}
	scores := make([]float32, len(productIDs))
	logTotal := float32(math.Log(float64(total + 1)))
	for i, pid := range productIDs {
		s, ok := stats[pid]
		if !ok || s.Impressions == 0 {
			scores[i] = 1.0
			continue
		}
		if s.Impressions >= warmThreshold {
			scores[i] = 0.0
			continue
		}
		mean := float32(s.PositiveSignals / float64(s.Impressions))
		explore := c * float32(math.Sqrt(float64(logTotal)/float64(s.Impressions)))
		scores[i] = mean + explore
	}
	return scores
}

// ── Stats refresh ─────────────────────────────────────────────────────────────

// refreshStats loads the product_stats counters from Firestore (maintained
// inline by handleEvents) and rebuilds the in-memory ucbScores slice.
// Safe to call concurrently.
func (e *Engine) RefreshStats() error {
	if e.events == nil {
		return nil
	}

	stats, totalImpressions, err := e.events.LoadProductStats(context.Background())
	if err != nil {
		return fmt.Errorf("loading product_stats: %w", err)
	}

	var productIDs []string
	if idx := e.indexStore.Get(); idx != nil {
		productIDs = idx.ProductIDs
	}

	recCfg := e.cfgStore.GetActive()
	c := recCfg.Recommendation.UcbC
	warm := recCfg.Recommendation.UcbWarmThreshold

	ucb := BuildUCBScores(productIDs, stats, totalImpressions, c, warm)

	e.statsMu.Lock()
	e.productStats = stats
	e.ucbScores = ucb
	e.totalImpressions = totalImpressions
	e.statsUpdatedAt = time.Now()
	e.statsMu.Unlock()

	log.Printf("Stats refreshed: %d products tracked, %d total impressions",
		len(stats), totalImpressions)
	return nil
}

func (e *Engine) StartStatsRefresh() {
	go func() {
		if err := e.RefreshStats(); err != nil {
			log.Printf("Initial stats refresh failed: %v", err)
		}
		for {
			recCfg := e.cfgStore.GetActive()
			intervalSec := recCfg.Recommendation.StatsRefreshSeconds
			if intervalSec < MinStatsRefreshSeconds {
				intervalSec = int(StatsRefreshRate / time.Second)
			}
			time.Sleep(time.Duration(intervalSec) * time.Second)
			if err := e.RefreshStats(); err != nil {
				log.Printf("Stats refresh error: %v", err)
			}
		}
	}()
}

// ── Recommendation ────────────────────────────────────────────────────────────


// RebuildUCB recomputes ucbScores aligned with newIdx using current in-memory stats.
func (e *Engine) RebuildUCB(newIdx *catalog.Index) {
	if e == nil || newIdx == nil {
		return
	}
	e.statsMu.RLock()
	stats := e.productStats
	total := e.totalImpressions
	e.statsMu.RUnlock()

	recCfg := e.cfgStore.GetActive()
	newUCB := BuildUCBScores(newIdx.ProductIDs, stats, total, recCfg.Recommendation.UcbC, recCfg.Recommendation.UcbWarmThreshold)

	e.statsMu.Lock()
	e.ucbScores = newUCB
	e.statsMu.Unlock()
}

// StatsAge returns a rounded duration string since the last stats refresh, or "" if never refreshed.
func (e *Engine) StatsAge() string {
	if e == nil {
		return ""
	}
	e.statsMu.RLock()
	updatedAt := e.statsUpdatedAt
	e.statsMu.RUnlock()
	if updatedAt.IsZero() {
		return ""
	}
	return time.Since(updatedAt).Round(time.Second).String()
}

// SetStatsUpdatedAtForTest sets statsUpdatedAt (for unit/contract tests).
func (e *Engine) SetStatsUpdatedAtForTest(t time.Time) {
	e.statsMu.Lock()
	e.statsUpdatedAt = t
	e.statsMu.Unlock()
}

// SetProductStatsForTest sets in-memory stats and optionally recomputes UCB scores (for tests).
func (e *Engine) SetProductStatsForTest(stats map[string]events.ProductStats, total int64, ucbScores []float32) {
	e.statsMu.Lock()
	e.productStats = stats
	e.totalImpressions = total
	e.ucbScores = ucbScores
	e.statsMu.Unlock()
}
