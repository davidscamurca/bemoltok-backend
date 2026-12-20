package main

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/bemol/bmltok-api/internal/catalog"
	"github.com/bemol/bmltok-api/internal/social"
)

const (
	mockPostTargetCount = 12
	mockPostScanLimit   = 180
)

type mockAuthorPersona struct {
	UID   string
	Label string
}

var mockAuthors = []mockAuthorPersona{
	{UID: "mock_author_1", Label: "Ana Souza (Demo)"},
	{UID: "mock_author_2", Label: "Lucas Lima (Demo)"},
	{UID: "mock_author_3", Label: "Mariana Costa (Demo)"},
	{UID: "mock_author_4", Label: "Rafael Mendes (Demo)"},
}

var mockLikeSeeds = []int{14, 9, 23, 6, 18, 11, 4, 27, 8, 15, 12, 5}

type mockPostSummary struct {
	ID          string     `json:"id"`
	ProductID   string     `json:"product_id"`
	AuthorLabel string     `json:"author_label"`
	Caption     string     `json:"caption"`
	Status      string     `json:"status"`
	LikeCount   int        `json:"like_count"`
	ImageURL    string     `json:"image_url,omitempty"`
	PublishedAt *time.Time `json:"published_at,omitempty"`
}

type mockPostsResponse struct {
	Total     int               `json:"total"`
	Published int               `json:"published"`
	Hidden    int               `json:"hidden"`
	Posts     []mockPostSummary `json:"posts"`
}

func (srv *Server) mockPostsFS() *firestore.Client {
	if srv.fb != nil && srv.fb.Firestore != nil {
		return srv.fb.Firestore
	}
	return nil
}

// GET /admin/mock-posts        -> lists mock posts and counts
// DELETE /admin/mock-posts     -> permanently deletes all is_mock=true posts
func (srv *Server) handleAdminMockPosts(w http.ResponseWriter, r *http.Request) {
	fs := srv.mockPostsFS()
	if fs == nil {
		writeJSON(w, 503, map[string]string{"error": "firestore not configured"})
		return
	}
	ctx := r.Context()

	switch r.Method {
	case http.MethodGet:
		resp, err := srv.loadMockPostsSummary(ctx, fs)
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": "could not list mock posts: " + err.Error()})
			return
		}
		writeJSON(w, 200, resp)

	case http.MethodDelete:
		deleted, err := deleteAllMockPosts(ctx, fs)
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": "could not delete mock posts: " + err.Error()})
			return
		}
		writeJSON(w, 200, map[string]interface{}{
			"status":  "deleted",
			"deleted": deleted,
		})

	default:
		writeJSON(w, 405, map[string]string{"error": "method not allowed"})
	}
}

// POST /admin/mock-posts/seed   -> creates/refreshes 12 demo review posts using real in-stock VTEX items
// POST /admin/mock-posts/toggle -> hides or republishes all is_mock=true posts without deleting them
func (srv *Server) handleAdminMockPostsSub(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]string{"error": "method not allowed"})
		return
	}
	fs := srv.mockPostsFS()
	if fs == nil {
		writeJSON(w, 503, map[string]string{"error": "firestore not configured"})
		return
	}

	action := strings.Trim(strings.TrimPrefix(r.URL.Path, "/admin/mock-posts/"), "/")
	ctx := r.Context()

	switch action {
	case "seed":
		count := mockPostTargetCount
		var req struct {
			Count int `json:"count"`
		}
		if r.ContentLength > 0 && decodeJSONBody(w, r, &req) {
			if req.Count >= 1 && req.Count <= 24 {
				count = req.Count
			}
		}
		created, err := srv.seedMockPosts(ctx, fs, count)
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": "seed failed: " + err.Error()})
			return
		}
		resp, err := srv.loadMockPostsSummary(ctx, fs)
		if err != nil {
			writeJSON(w, 200, map[string]interface{}{"status": "seeded", "created": created})
			return
		}
		writeJSON(w, 201, resp)

	case "toggle":
		var req struct {
			Visible *bool `json:"visible"`
		}
		if r.ContentLength > 0 {
			if !decodeJSONBody(w, r, &req) {
				return
			}
		}
		updated, newStatus, err := toggleMockPostsVisibility(ctx, fs, req.Visible)
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": "toggle failed: " + err.Error()})
			return
		}
		resp, err := srv.loadMockPostsSummary(ctx, fs)
		if err != nil {
			writeJSON(w, 200, map[string]interface{}{
				"status":  newStatus,
				"updated": updated,
			})
			return
		}
		writeJSON(w, 200, resp)

	default:
		writeJSON(w, 404, map[string]string{"error": "unknown mock-posts action"})
	}
}

func (srv *Server) loadMockPostsSummary(ctx context.Context, fs *firestore.Client) (mockPostsResponse, error) {
	docs, err := fs.Collection(social.PostsCollection).Where("is_mock", "==", true).Documents(ctx).GetAll()
	if err != nil {
		return mockPostsResponse{}, err
	}
	resp := mockPostsResponse{
		Posts: make([]mockPostSummary, 0, len(docs)),
	}
	for _, d := range docs {
		var p social.PostDoc
		if err := d.DataTo(&p); err != nil {
			continue
		}
		if p.ID == "" {
			p.ID = d.Ref.ID
		}
		resp.Total++
		if p.Status == social.PostStatusPublished {
			resp.Published++
		} else {
			resp.Hidden++
		}
		imgURL := ""
		if len(p.Media) > 0 {
			imgURL = p.Media[0].Object
		}
		resp.Posts = append(resp.Posts, mockPostSummary{
			ID:          p.ID,
			ProductID:   p.ProductID,
			AuthorLabel: p.AuthorLabel,
			Caption:     p.Caption,
			Status:      p.Status,
			LikeCount:   p.LikeCount,
			ImageURL:    imgURL,
			PublishedAt: p.PublishedAt,
		})
	}
	sort.Slice(resp.Posts, func(i, j int) bool {
		return resp.Posts[i].ID < resp.Posts[j].ID
	})
	return resp, nil
}

func (srv *Server) seedMockPosts(ctx context.Context, fs *firestore.Client, target int) (int, error) {
	if srv.vtex == nil {
		return 0, fmt.Errorf("catálogo VTEX indisponível para selecionar produtos reais com estoque")
	}

	candidates := srv.selectPopularCandidateIDs(mockPostScanLimit)
	if len(candidates) == 0 {
		return 0, fmt.Errorf("nenhum produto encontrado no índice do recomendador")
	}

	availMap := srv.vtex.ResolveAvailabilityBatch(candidates)
	usedCat := make(map[string]int)
	type pickedProduct struct {
		productID string
		name      string
		category  string
		imageURL  string
	}
	picked := make([]pickedProduct, 0, target)

	// Pass 1: maximize category diversity (max 1 per category)
	for pass := 0; pass < 2 && len(picked) < target; pass++ {
		maxPerCat := 1
		if pass == 1 {
			maxPerCat = 3
		}
		for _, id := range candidates {
			if len(picked) >= target {
				break
			}
			avail, ok := availMap[id]
			if !ok || !avail.InStock || avail.Price <= 0 || avail.ImageURL == "" {
				continue
			}
			already := false
			for _, pk := range picked {
				if pk.productID == id {
					already = true
					break
				}
			}
			if already {
				continue
			}
			name := ""
			cat := ""
			if idx := srv.getIndex(); idx != nil {
				if meta, ok := idx.Meta[id]; ok {
					name = meta.Name
					cat = catalog.EffectiveProductCategory(meta.Category, meta.Name)
				}
			}
			if cat != "" && usedCat[cat] >= maxPerCat {
				continue
			}
			usedCat[cat]++
			picked = append(picked, pickedProduct{
				productID: id,
				name:      name,
				category:  cat,
				imageURL:  avail.ImageURL,
			})
		}
	}

	if len(picked) == 0 {
		return 0, fmt.Errorf("nenhum produto em estoque com imagem válida encontrado na VTEX")
	}

	now := time.Now().UTC()
	for i, pk := range picked {
		postID := fmt.Sprintf("mock_%03d", i+1)
		author := mockAuthors[i%len(mockAuthors)]
		pubAt := now.Add(-time.Duration(i*3+1) * time.Hour)
		caption := pickMockReviewCaption(pk.category, pk.name, i)
		likes := mockLikeSeeds[i%len(mockLikeSeeds)]

		doc := social.PostDoc{
			ID:          postID,
			UID:         author.UID,
			ProductID:   pk.productID,
			Type:        social.PostTypePhotos,
			Caption:     caption,
			Media:       []social.PostMedia{{Object: pk.imageURL, ContentType: "image/jpeg"}},
			Status:      social.PostStatusPublished,
			CreatedAt:   pubAt,
			PublishedAt: &pubAt,
			AuthorLabel: author.Label,
			LikeCount:   likes,
			IsMock:      true,
		}
		if _, err := fs.Collection(social.PostsCollection).Doc(postID).Set(ctx, doc); err != nil {
			return i, err
		}
	}
	return len(picked), nil
}

func (srv *Server) selectPopularCandidateIDs(limit int) []string {
	idx := srv.getIndex()
	if idx == nil || len(idx.ProductIDs) == 0 {
		return nil
	}
	type scored struct {
		id  string
		pop float32
	}
	items := make([]scored, 0, len(idx.ProductIDs))
	for i, id := range idx.ProductIDs {
		var pop float32
		if i < len(idx.ProductPop) {
			pop = idx.ProductPop[i]
		}
		items = append(items, scored{id: id, pop: pop})
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].pop > items[j].pop
	})
	if limit > len(items) {
		limit = len(items)
	}
	out := make([]string, 0, limit)
	for i := 0; i < limit; i++ {
		out = append(out, items[i].id)
	}
	return out
}

func toggleMockPostsVisibility(ctx context.Context, fs *firestore.Client, visible *bool) (int, string, error) {
	docs, err := fs.Collection(social.PostsCollection).Where("is_mock", "==", true).Documents(ctx).GetAll()
	if err != nil {
		return 0, "", err
	}
	if len(docs) == 0 {
		return 0, social.PostStatusHidden, nil
	}

	targetStatus := social.PostStatusHidden
	if visible != nil {
		if *visible {
			targetStatus = social.PostStatusPublished
		}
	} else {
		// Auto-flip: if any mock post is currently published, hide all; otherwise show all.
		anyPublished := false
		for _, d := range docs {
			var p social.PostDoc
			if err := d.DataTo(&p); err == nil && p.Status == social.PostStatusPublished {
				anyPublished = true
				break
			}
		}
		if !anyPublished {
			targetStatus = social.PostStatusPublished
		}
	}

	updated := 0
	for _, d := range docs {
		if _, err := d.Ref.Update(ctx, []firestore.Update{
			{Path: "status", Value: targetStatus},
		}); err != nil {
			return updated, targetStatus, err
		}
		updated++
	}
	return updated, targetStatus, nil
}

func deleteAllMockPosts(ctx context.Context, fs *firestore.Client) (int, error) {
	docs, err := fs.Collection(social.PostsCollection).Where("is_mock", "==", true).Documents(ctx).GetAll()
	if err != nil {
		return 0, err
	}
	deleted := 0
	for _, d := range docs {
		postID := d.Ref.ID
		// Clean up likes subcollection.
		if likeDocs, err := d.Ref.Collection(social.PostLikesSubcollection).Documents(ctx).GetAll(); err == nil {
			for _, ld := range likeDocs {
				_, _ = ld.Ref.Delete(ctx)
			}
		}
		// Clean up post_comments tied to this mock post.
		if commentDocs, err := fs.Collection(social.PostCommentsCollection).Where("post_id", "==", postID).Documents(ctx).GetAll(); err == nil {
			for _, cd := range commentDocs {
				_, _ = cd.Ref.Delete(ctx)
			}
		}
		if _, err := d.Ref.Delete(ctx); err != nil {
			return deleted, err
		}
		deleted++
	}
	return deleted, nil
}

func pickMockReviewCaption(category, productName string, idx int) string {
	lower := strings.ToLower(productName)
	switch {
	case strings.Contains(lower, "tv") || strings.Contains(lower, "smart tv"):
		return "[Review Demo] Imagem muito nítida e som surpreendente para a sala. Instalação super rápida!"
	case strings.Contains(lower, "geladeira") || strings.Contains(lower, "refrigerador") || strings.Contains(lower, "freezer"):
		return "[Review Demo] Ótimo espaço interno e bem silenciosa no dia a dia. Recomendo demais!"
	case strings.Contains(lower, "ar-condicionado") || strings.Contains(lower, "split") || strings.HasPrefix(category, "117_clima"):
		return "[Review Demo] Gela muito rápido mesmo no calor de Manaus e o consumo ficou super controlado."
	case strings.Contains(lower, "fritadeira") || strings.Contains(lower, "airfryer") || strings.Contains(lower, "air fryer"):
		return "[Review Demo] Uso praticamente todo dia aqui em casa! Prática, rápida e muito fácil de limpar."
	case strings.Contains(lower, "celular") || strings.Contains(lower, "smartphone") || strings.Contains(lower, "iphone") || strings.Contains(lower, "galaxy"):
		return "[Review Demo] Bateria dura o dia inteiro e a câmera manda muito bem nas fotos. Valeu cada centavo!"
	case strings.Contains(lower, "fone") || strings.Contains(lower, "headset") || strings.Contains(lower, "caixa de som"):
		return "[Review Demo] Som limpo, grave equilibrado e muito confortável para usar por várias horas."
	case strings.Contains(lower, "notebook") || strings.Contains(lower, "tablet"):
		return "[Review Demo] Desempenho ótimo para trabalho e estudo, tela bonita e bem leve de transportar."
	}

	generic := []string{
		"[Review Demo] Produto excelente, acabamento impecável e entrega bem rápida pela Bemol!",
		"[Review Demo] Testei durante a semana e cumpriu tudo que promete. Custo-benefício muito bom!",
		"[Review Demo] Comprei sem expectativa alta e me surpreendi positivamente. Recomendo!",
		"[Review Demo] Bem prático no uso diário e fácil de configurar. Voltaria a comprar.",
	}
	return generic[idx%len(generic)]
}
