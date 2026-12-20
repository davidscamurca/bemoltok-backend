package main

import (
	"log"
	"net/http"
	"sort"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/api/iterator"

	"github.com/bemol/bmltok-api/internal/catalog"
	"github.com/bemol/bmltok-api/internal/events"
)

// ── Admin Pilot Quantitative Metrics ──────────────────────────────────────────

type pilotTopProduct struct {
	ProductID       string  `json:"product_id"`
	Name            string  `json:"name"`
	Category        string  `json:"category"`
	Impressions     int64   `json:"impressions"`
	Likes           int64   `json:"likes"`
	Clickouts       int64   `json:"clickouts"`
	PositiveSignals float64 `json:"positive_signals"`
	CTR             float64 `json:"ctr"`
}

type pilotMetricsResponse struct {
	SampledEvents     int               `json:"sampled_events"`
	UniqueUsers       int               `json:"unique_users"`
	UniqueCategories  int               `json:"unique_categories"`
	Impressions       int64             `json:"impressions"`
	Likes             int64             `json:"likes"`
	Bookmarks         int64             `json:"bookmarks"`
	Clickouts         int64             `json:"clickouts"`
	Skips             int64             `json:"skips"`
	Dwells            int64             `json:"dwells"`
	ClickoutCTR       float64           `json:"clickout_ctr"`
	EngagementRate    float64           `json:"engagement_rate"`
	SkipRate          float64           `json:"skip_rate"`
	TopProducts       []pilotTopProduct `json:"top_products"`
	GeneratedAt       time.Time         `json:"generated_at"`
}

func (srv *Server) handleAdminPilotMetrics(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}

	resp := pilotMetricsResponse{
		TopProducts: []pilotTopProduct{},
		GeneratedAt: time.Now().UTC(),
	}

	if srv.fb == nil || srv.fb.Firestore == nil {
		writeJSON(w, http.StatusOK, resp)
		return
	}

	const maxScan = 2000
	iter := srv.fb.Firestore.Collection(events.EventsCollection).
		OrderBy("received_at", firestore.Desc).
		Limit(maxScan).
		Documents(r.Context())
	defer iter.Stop()

	users := make(map[string]struct{})
	categories := make(map[string]struct{})
	type prodAgg struct {
		impressions int64
		likes       int64
		clickouts   int64
		positive    float64
	}
	perProd := make(map[string]*prodAgg)

	for {
		doc, err := iter.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			log.Printf("admin metrics: scan events: %v", err)
			break
		}
		data := doc.Data()
		resp.SampledEvents++

		uid, _ := data["uid"].(string)
		if uid != "" {
			users[uid] = struct{}{}
		}
		pid, _ := data["product_id"].(string)
		cat, _ := data["category"].(string)
		if cat != "" {
			categories[cat] = struct{}{}
		}
		kind, _ := data["kind"].(string)

		var pa *prodAgg
		if pid != "" {
			pa = perProd[pid]
			if pa == nil {
				pa = &prodAgg{}
				perProd[pid] = pa
			}
		}

		switch kind {
		case "view", "impression":
			resp.Impressions++
			if pa != nil {
				pa.impressions++
			}
		case "like":
			resp.Likes++
			if pa != nil {
				pa.likes++
				pa.positive += 1.0
			}
		case "bookmark", "save":
			resp.Bookmarks++
			if pa != nil {
				pa.positive += 1.5
			}
		case "click_out", "clickout":
			resp.Clickouts++
			if pa != nil {
				pa.clickouts++
				pa.positive += 3.0
			}
		case "quick_skip", "skip", "fast_skip":
			resp.Skips++
		case "dwell":
			resp.Dwells++
			if pa != nil {
				pa.positive += 0.5
			}
		}
	}

	resp.UniqueUsers = len(users)
	resp.UniqueCategories = len(categories)

	denom := resp.Impressions
	if denom == 0 {
		// Fall back to total dwell+skip+clickout+like as rough exposure base if views weren't logged yet
		denom = resp.Dwells + resp.Skips + resp.Likes + resp.Clickouts
	}
	if denom > 0 {
		resp.ClickoutCTR = float64(resp.Clickouts) / float64(denom)
		resp.EngagementRate = float64(resp.Likes+resp.Bookmarks+resp.Clickouts) / float64(denom)
		resp.SkipRate = float64(resp.Skips) / float64(denom)
	}

	idx := srv.getIndex()

	tops := make([]pilotTopProduct, 0, len(perProd))
	for pid, pa := range perProd {
		if pa.positive <= 0 && pa.impressions == 0 {
			continue
		}
		name := pid
		catLabel := ""
		if idx != nil {
			if meta, ok := idx.Meta[pid]; ok {
				if meta.Name != "" {
					name = meta.Name
				}
				catLabel = catalog.CategoryDisplayName(meta.Category)
			}
		}
		ctr := 0.0
		if pa.impressions > 0 {
			ctr = float64(pa.clickouts) / float64(pa.impressions)
		}
		tops = append(tops, pilotTopProduct{
			ProductID:       pid,
			Name:            name,
			Category:        catLabel,
			Impressions:     pa.impressions,
			Likes:           pa.likes,
			Clickouts:       pa.clickouts,
			PositiveSignals: pa.positive,
			CTR:             ctr,
		})
	}

	sort.Slice(tops, func(i, j int) bool {
		if tops[i].PositiveSignals != tops[j].PositiveSignals {
			return tops[i].PositiveSignals > tops[j].PositiveSignals
		}
		return tops[i].Impressions > tops[j].Impressions
	})
	if len(tops) > 10 {
		tops = tops[:10]
	}
	resp.TopProducts = tops

	writeJSON(w, http.StatusOK, resp)
}
