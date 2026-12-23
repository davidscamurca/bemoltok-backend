package feed

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bemol/bmltok-api/internal/auth"
	"github.com/bemol/bmltok-api/internal/catalog"
	"github.com/bemol/bmltok-api/internal/httpx"
	"github.com/bemol/bmltok-api/internal/profile"
	"github.com/bemol/bmltok-api/internal/ranker"
	"github.com/bemol/bmltok-api/internal/social"
)

// Handler serves GET /feed in both V1 (cursor) and V2 (micro-window + exclude) modes.
type Handler struct {
	ranker          *ranker.Engine
	cfgStore        *ranker.ConfigStore
	social          *social.Service
	accounts        *profile.AccountStore
	indexStore      *catalog.IndexStore
	vtex            *catalog.VTEXClient
	filterVTEXStock bool
}

// NewHandler constructs a feed Handler.
func NewHandler(
	rankerEng *ranker.Engine,
	cfgStore *ranker.ConfigStore,
	socialSvc *social.Service,
	accounts *profile.AccountStore,
	indexStore *catalog.IndexStore,
	vtex *catalog.VTEXClient,
	filterVTEXStock bool,
) *Handler {
	return &Handler{
		ranker:          rankerEng,
		cfgStore:        cfgStore,
		social:          socialSvc,
		accounts:        accounts,
		indexStore:      indexStore,
		vtex:            vtex,
		filterVTEXStock: filterVTEXStock,
	}
}


const (
	feedDefaultLimit   = 40
	feedDefaultPostGap = 4 // 1 post per N products
	feedPoolSimilarK   = 5
	feedMaxPostsScan   = 200
)

type FeedProductSnapshot struct {
	Name      string   `json:"name"`
	ImageURL  string   `json:"image_url,omitempty"`
	Price     *float64 `json:"price,omitempty"`
	ListPrice *float64 `json:"list_price,omitempty"`
	DetailURL string   `json:"detail_url,omitempty"`
}

type FeedItem struct {
	Type string `json:"type"` // "product" | "post"

	ProductID   string   `json:"product_id,omitempty"`
	Rank        int      `json:"rank,omitempty"`
	Score       float64  `json:"score,omitempty"`
	Name        string   `json:"name,omitempty"`
	Price       *float64 `json:"price,omitempty"`
	Category    string   `json:"category,omitempty"`
	IsNew       bool     `json:"is_new,omitempty"`
	Propensity  float64  `json:"propensity,omitempty"`
	SlotType    string   `json:"slot_type,omitempty"`
	MerchRuleID string   `json:"merch_rule_id,omitempty"`

	PostID      string     `json:"post_id,omitempty"`
	AuthorUID   string     `json:"author_uid,omitempty"`
	AuthorLabel string     `json:"author_label,omitempty"`
	Caption     string     `json:"caption,omitempty"`
	PostType    string     `json:"post_type,omitempty"`
	MediaURLs   []string   `json:"media_urls,omitempty"`
	PublishedAt *time.Time `json:"published_at,omitempty"`
	Eligibility string     `json:"eligibility,omitempty"`

	ProductSnapshot FeedProductSnapshot `json:"product_snapshot,omitempty"`
}

type FeedResponse struct {
	ClientID   string     `json:"client_id"`
	Cursor     int        `json:"cursor"`
	NextCursor int        `json:"next_cursor"`
	HasMore    bool       `json:"has_more"`
	Items      []FeedItem `json:"items"`
}

type eligiblePost struct {
	doc         social.PostDoc
	mediaURLs   []string
	eligibility string
	authorLabel string
	snapshot    FeedProductSnapshot
}

// GET /feed?cursor=0&limit=40
func (h *Handler) HandleFeed(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpx.WriteJSON(w, 405, map[string]string{"error": "method not allowed"})
		return
	}
	uid, ok := auth.UIDFromContext(r.Context())
	if !ok {
		httpx.WriteJSON(w, 401, map[string]string{"error": "authentication required"})
		return
	}

	versionParam := strings.TrimSpace(r.URL.Query().Get("version"))
	engineVer := h.cfgStore.GetActive().Recommendation.EngineVersion
	useV2 := versionParam == "2" || (versionParam != "1" && engineVer == "v2")

	if useV2 {
		h.handleFeedV2(w, r, uid)
		return
	}

	clientID, err := h.accounts.ResolveClientID(r.Context(), uid)
	if err != nil {
		if err == profile.ErrNoClientLink {
			httpx.WriteJSON(w, 409, map[string]string{"error": "no ID_CLIENTE linked; call POST /me/client-id first"})
			return
		}
		httpx.WriteJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}

	cursor := 0
	if v := strings.TrimSpace(r.URL.Query().Get("cursor")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			cursor = n
		}
	}
	limit := feedDefaultLimit
	if v := strings.TrimSpace(r.URL.Query().Get("limit")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= ranker.MaxK {
			limit = n
		}
	}

	productK := cursor + limit + feedMaxPostsScan
	if productK > ranker.MaxK {
		productK = ranker.MaxK
	}
	recs, err := h.ranker.Recommend(clientID, productK)
	if err != nil {
		httpx.WriteJSON(w, 404, map[string]string{"error": err.Error()})
		return
	}

	poolSet := make(map[string]struct{}, len(recs))
	for _, rec := range recs {
		poolSet[rec.ProductID] = struct{}{}
	}
	similarSet := h.similarToPool(poolSet, feedPoolSimilarK)

	eligible, err := h.loadEligiblePosts(r.Context(), poolSet, similarSet)
	if err != nil {
		log.Printf("feed: load posts: %v", err)
		httpx.WriteJSON(w, 500, map[string]string{"error": "could not build feed"})
		return
	}

	products := make([]FeedItem, 0, len(recs))
	var availMap map[string]catalog.SKUAvailability
	if h.vtex != nil && h.filterVTEXStock {
		refIDs := make([]string, 0, len(recs))
		for _, rec := range recs {
			refIDs = append(refIDs, rec.ProductID)
		}
		availMap = h.vtex.ResolveAvailabilityBatch(refIDs)
	}

	for _, rec := range recs {
		var snap FeedProductSnapshot
		pricePtr := rec.Price
		if availMap != nil {
			avail, ok := availMap[rec.ProductID]
			if !ok || !avail.InStock || avail.Price <= 0 || avail.ImageURL == "" {
				continue
			}
			snap = h.productSnapshotWithAvail(rec.ProductID, rec.Name, rec.Price, &avail)
			p := avail.Price
			pricePtr = &p
		} else {
			snap = h.productSnapshot(rec.ProductID, rec.Name, rec.Price)
		}
		if !productSnapshotUsable(snap) {
			continue
		}
		products = append(products, FeedItem{
			Type:            "product",
			ProductID:       rec.ProductID,
			Rank:            rec.Rank,
			Score:           rec.Score,
			Name:            rec.Name,
			Price:           pricePtr,
			Category:        rec.Category,
			IsNew:           rec.IsNew,
			Propensity:      rec.Propensity,
			ProductSnapshot: snap,
		})
	}

	gap := h.cfgStore.GetActive().Feed.PostGap
	if gap < 1 {
		gap = feedDefaultPostGap
	}
	mixed := interleaveFeed(products, eligible, gap)
	total := len(mixed)
	if cursor >= total {
		httpx.WriteJSON(w, 200, FeedResponse{
			ClientID: clientID, Cursor: cursor, NextCursor: cursor,
			HasMore: false, Items: []FeedItem{},
		})
		return
	}
	end := cursor + limit
	if end > total {
		end = total
	}
	httpx.WriteJSON(w, 200, FeedResponse{
		ClientID: clientID, Cursor: cursor, NextCursor: end,
		HasMore: end < total, Items: mixed[cursor:end],
	})
}

func (h *Handler) handleFeedV2(w http.ResponseWriter, r *http.Request, uid string) {
	clientID, err := h.accounts.ResolveClientID(r.Context(), uid)
	if err != nil {
		// In v2, missing ID_CLIENTE is gracefully handled via cold-start profile.
		clientID = ""
	}

	limit := ranker.DefaultK
	if v := strings.TrimSpace(r.URL.Query().Get("limit")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= ranker.MaxK {
			limit = n
		}
	}

	excludeSet := make(map[string]struct{})
	if rawEx := strings.TrimSpace(r.URL.Query().Get("exclude")); rawEx != "" {
		for _, part := range strings.Split(rawEx, ",") {
			if id := strings.TrimSpace(part); id != "" {
				excludeSet[id] = struct{}{}
			}
		}
	}

	ranked, err := h.ranker.RecommendV2(r.Context(), uid, clientID, ranker.RankOptions{
		Limit:      limit,
		ExcludeIDs: excludeSet,
		Now:        time.Now().UTC(),
	})
	if err != nil {
		httpx.WriteJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}

	poolSet := make(map[string]struct{}, len(ranked))
	refIDs := make([]string, 0, len(ranked))
	for _, rec := range ranked {
		poolSet[rec.ProductID] = struct{}{}
		refIDs = append(refIDs, rec.ProductID)
	}
	similarSet := h.similarToPool(poolSet, feedPoolSimilarK)

	eligible, err := h.loadEligiblePosts(r.Context(), poolSet, similarSet)
	if err != nil {
		log.Printf("feed v2: load posts: %v", err)
		eligible = nil
	}

	var availMap map[string]catalog.SKUAvailability
	if h.vtex != nil && h.filterVTEXStock && len(refIDs) > 0 {
		availMap = h.vtex.ResolveAvailabilityBatch(refIDs)
	}

	products := make([]FeedItem, 0, len(ranked))
	for _, rec := range ranked {
		var snap FeedProductSnapshot
		pricePtr := rec.Price
		if availMap != nil {
			avail, ok := availMap[rec.ProductID]
			if !ok || !avail.InStock || avail.Price <= 0 || avail.ImageURL == "" {
				continue
			}
			snap = h.productSnapshotWithAvail(rec.ProductID, rec.Name, rec.Price, &avail)
			p := avail.Price
			pricePtr = &p
		} else {
			snap = h.productSnapshot(rec.ProductID, rec.Name, rec.Price)
		}
		if !productSnapshotUsable(snap) {
			continue
		}
		products = append(products, FeedItem{
			Type:            "product",
			ProductID:       rec.ProductID,
			Rank:            rec.Rank,
			Score:           rec.Score,
			Name:            rec.Name,
			Price:           pricePtr,
			Category:        rec.Category,
			IsNew:           rec.IsNew,
			Propensity:      rec.Propensity,
			SlotType:        rec.SlotType,
			MerchRuleID:     rec.MerchRuleID,
			ProductSnapshot: snap,
		})
	}

	gap := h.cfgStore.GetActive().Feed.PostGap
	if gap < 1 {
		gap = feedDefaultPostGap
	}
	mixed := interleaveFeed(products, eligible, gap)
	if len(mixed) > limit {
		mixed = mixed[:limit]
	}

	httpx.WriteJSON(w, 200, FeedResponse{
		ClientID:   clientID,
		Cursor:     0,
		NextCursor: len(mixed),
		HasMore:    len(mixed) > 0,
		Items:      mixed,
	})
}

func (h *Handler) similarToPool(pool map[string]struct{}, k int) map[string]struct{} {
	out := make(map[string]struct{})
	n := 0
	for pid := range pool {
		if n >= 8 {
			break
		}
		sims, err := h.ranker.Similar(pid, k)
		if err != nil {
			continue
		}
		for _, s := range sims {
			if _, inPool := pool[s.ProductID]; inPool {
				continue
			}
			out[s.ProductID] = struct{}{}
		}
		n++
	}
	return out
}

func (h *Handler) productSnapshot(productID, name string, price *float64) FeedProductSnapshot {
	return h.productSnapshotWithAvail(productID, name, price, nil)
}

func (h *Handler) productSnapshotWithAvail(productID, name string, price *float64, avail *catalog.SKUAvailability) FeedProductSnapshot {
	var meta catalog.ProductMeta
	var ok bool
	if idx := h.indexStore.Get(); idx != nil {
		meta, ok = idx.Meta[productID]
	}
	displayName := name
	var p *float64
	if ok && meta.Name != "" {
		displayName = meta.Name
	}
	if ok && meta.Price != nil && *meta.Price > 0 {
		p = meta.Price
	}
	if price != nil && *price > 0 {
		p = price
	}
	detail := fmt.Sprintf("https://www.bemol.com.br/%s/p", strings.Trim(productID, "/"))
	snap := FeedProductSnapshot{
		Name: displayName, Price: p, DetailURL: detail,
	}
	if avail != nil {
		if avail.Price > 0 {
			ap := avail.Price
			snap.Price = &ap
		}
		if avail.ListPrice > 0 {
			lp := avail.ListPrice
			snap.ListPrice = &lp
		}
		if avail.ImageURL != "" {
			snap.ImageURL = avail.ImageURL
		}
		if avail.DetailURL != "" {
			snap.DetailURL = "https://www.bemol.com.br" + avail.DetailURL
			if strings.HasPrefix(avail.DetailURL, "http") {
				snap.DetailURL = avail.DetailURL
			}
		}
		return snap
	}
	if h.vtex != nil {
		if img := h.vtex.SKUImageURL(productID); img != "" {
			snap.ImageURL = img
		}
	}
	return snap
}

func productSnapshotUsable(s FeedProductSnapshot) bool {
	return s.Name != "" && s.Price != nil && *s.Price > 0
}

func (h *Handler) loadEligiblePosts(ctx context.Context, pool, similar map[string]struct{}) ([]eligiblePost, error) {
	socSvc := h.social
	if !socSvc.UGCEnabled() {
		return nil, nil
	}
	posts, err := socSvc.ListPublishedPosts(ctx, feedMaxPostsScan)
	if err != nil {
		return nil, err
	}
	authorLabels := h.loadAuthorLabelsFromPosts(ctx, posts)
	var postAvail map[string]catalog.SKUAvailability
	if h.vtex != nil && h.filterVTEXStock {
		var postRefIDs []string
		for _, p := range posts {
			if _, ok := pool[p.ProductID]; ok || p.IsMock {
				postRefIDs = append(postRefIDs, p.ProductID)
			} else if _, ok := similar[p.ProductID]; ok {
				postRefIDs = append(postRefIDs, p.ProductID)
			}
		}
		if len(postRefIDs) > 0 {
			postAvail = h.vtex.ResolveAvailabilityBatch(postRefIDs)
		}
	}

	out := make([]eligiblePost, 0)
	for _, p := range posts {
		eligibility := ""
		if _, ok := pool[p.ProductID]; ok {
			eligibility = "pool"
		} else if _, ok := similar[p.ProductID]; ok {
			eligibility = "similar"
		} else if p.IsMock {
			eligibility = "mock"
		} else {
			continue
		}
		var snap FeedProductSnapshot
		if postAvail != nil {
			avail, ok := postAvail[p.ProductID]
			if !ok || !avail.InStock || avail.Price <= 0 {
				continue
			}
			snap = h.productSnapshotWithAvail(p.ProductID, "", nil, &avail)
		} else {
			snap = h.productSnapshot(p.ProductID, "", nil)
		}
		if !productSnapshotUsable(snap) {
			continue
		}
		urls := socSvc.SignedMediaURLs(p)
		if len(urls) == 0 {
			continue
		}
		label := p.AuthorLabel
		if label == "" {
			label = authorLabels[p.UID]
		}
		if label == "" {
			label = "Utilizador"
		}
		out = append(out, eligiblePost{
			doc: p, mediaURLs: urls, eligibility: eligibility,
			authorLabel: label, snapshot: snap,
		})
	}
	sortEligiblePosts(out)
	return out, nil
}

func sortEligiblePosts(out []eligiblePost) {
	prio := func(e string) int {
		switch e {
		case "pool":
			return 0
		case "mock":
			return 1
		default:
			return 2
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if pi, pj := prio(out[i].eligibility), prio(out[j].eligibility); pi != pj {
			return pi < pj
		}
		ti, tj := out[i].doc.PublishedAt, out[j].doc.PublishedAt
		if ti == nil && tj == nil {
			return out[i].doc.CreatedAt.After(out[j].doc.CreatedAt)
		}
		if ti == nil {
			return false
		}
		if tj == nil {
			return true
		}
		return ti.After(*tj)
	})
}

func (h *Handler) loadAuthorLabelsFromPosts(ctx context.Context, posts []social.PostDoc) map[string]string {
	out := make(map[string]string)
	acc := h.accounts
	seen := make(map[string]struct{})
	for _, p := range posts {
		if p.UID == "" || p.AuthorLabel != "" {
			continue
		}
		seen[p.UID] = struct{}{}
	}
	for uid := range seen {
		u, found, err := acc.GetUserDoc(ctx, uid)
		if err != nil || !found || u == nil || u.Email == "" {
			continue
		}
		out[uid] = profile.AuthorDisplayLabel(u.Email)
	}
	return out
}

