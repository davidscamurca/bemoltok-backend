package events

import (
	"context"
	"net/http"
	"strconv"

	"cloud.google.com/go/firestore"
	"google.golang.org/api/iterator"

	"github.com/bemol/bmltok-api/internal/catalog"
	"github.com/bemol/bmltok-api/internal/httpx"
)

const (
	defaultTrendsK = 10
	maxTrendsK     = 200
)


// ── Trends (Firestore) ─────────────────────────────────────────────────────

// TrendItem is one product in the trending list.
type TrendItem struct {
	Rank            int     `json:"rank"`
	ProductID       string  `json:"product_id"`
	Name            string  `json:"name"`
	PositiveSignals float64 `json:"positive_signals"`
}

// topTrends returns the k products with the highest positive_signals. This is a
// simple "trending now" proxy; time-decayed windows arrive with Redis later.
func (s *Service) topTrends(ctx context.Context, k int) ([]TrendItem, error) {
	iter := s.fs.Collection(productStatsCollection).
		OrderBy("positive_signals", firestore.Desc).Limit(k).Documents(ctx)
	defer iter.Stop()

	var meta map[string]catalog.ProductMeta
	if idx := s.indexStore.Get(); idx != nil {
		meta = idx.Meta
	}

	var items []TrendItem
	for {
		d, err := iter.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return nil, err
		}
		var row struct {
			PositiveSignals float64 `firestore:"positive_signals"`
		}
		if err := d.DataTo(&row); err != nil {
			continue
		}
		pid := d.Ref.ID
		items = append(items, TrendItem{
			Rank:            len(items) + 1,
			ProductID:       pid,
			Name:            meta[pid].Name,
			PositiveSignals: row.PositiveSignals,
		})
	}
	return items, nil
}

// handleTrends returns the top-k trending products (highest positive signals).
func (s *Service) HandleTrends(w http.ResponseWriter, r *http.Request) {
	if s.fs == nil {
		httpx.WriteJSON(w, 200, map[string]interface{}{"trends": []TrendItem{}})
		return
	}
	k := defaultTrendsK
	if qs := r.URL.Query().Get("k"); qs != "" {
		if v, err := strconv.Atoi(qs); err == nil && v > 0 && v <= maxTrendsK {
			k = v
		}
	}
	items, err := s.topTrends(r.Context(), k)
	if err != nil {
		httpx.WriteJSON(w, 500, map[string]string{"error": "trends query: " + err.Error()})
		return
	}
	httpx.WriteJSON(w, 200, map[string]interface{}{"trends": items})
}

// handleExperiments returns the A/B test variant and params for each active
// experiment the given user belongs to. Variant assignment is deterministic:
//
//	bucket = SHA-256(user_id + ":" + experiment_id)[0:4] / 0xFFFFFFFF
//
