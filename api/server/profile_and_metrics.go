package main

import (
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/google/uuid"
	"google.golang.org/api/iterator"

	"github.com/bemol/bmltok-api/internal/auth"
)

// bemolCategoryNames maps Bemol numeric department codes (stored in product_meta.json)
// to human-readable labels displayed in onboarding and diagnostics.
var bemolCategoryNames = map[string]string{
	"126": "Celulares & Telefonia",
	"130": "TVs & Vídeo",
	"117": "Geladeiras & Linha Branca",
	"111": "Eletroportáteis",
	"114": "Informática & Notebooks",
	"131": "Games & Gamer",
	"102": "Áudio & Som",
	"120": "Móveis",
	"109": "Colchões",
	"107": "Cama, Mesa & Banho",
	"127": "Cozinha & Utilidades",
	"110": "Beleza & Cuidados Pessoais",
	"106": "Calçados & Tênis",
	"128": "Moda & Vestuário",
	"125": "Relógios & Acessórios",
	"129": "Bolsas & Mochilas",
	"105": "Brinquedos",
	"101": "Bebês & Infantil",
	"113": "Ferramentas & Jardim",
	"133": "Pet Shop",
	"134": "Mercado & Alimentos",
	"104": "Bicicletas & Esporte",
	"116": "Lazer & Camping",
	"135": "Casa & Construção",
	"119": "Automotivo & Moto",
	"136": "Mobilidade Elétrica",
	"108": "Câmeras & Fotografia",
	"115": "Instrumentos Musicais",
	"122": "Livros",
	"123": "Decoração & Foto",
	"139": "Moda & Óculos",
	"121": "Música & DVDs",
}

// onboardingCategoryOrder defines the curated retail categories offered during
// first-login onboarding, excluding internal services/shipping/discontinued codes.
var onboardingCategoryOrder = []string{
	"126", // Celulares & Telefonia
	"130", // TVs & Vídeo
	"117", // Geladeiras & Linha Branca
	"111", // Eletroportáteis
	"114", // Informática & Notebooks
	"131", // Games & Gamer
	"102", // Áudio & Som
	"120", // Móveis
	"109", // Colchões
	"107", // Cama, Mesa & Banho
	"127", // Cozinha & Utilidades
	"110", // Beleza & Cuidados Pessoais
	"106", // Calçados & Tênis
	"128", // Moda & Vestuário
	"125", // Relógios & Acessórios
	"129", // Bolsas & Mochilas
	"105", // Brinquedos
	"101", // Bebês & Infantil
	"113", // Ferramentas & Jardim
	"133", // Pet Shop
	"134", // Mercado & Alimentos
	"104", // Bicicletas & Esporte
	"135", // Casa & Construção
	"119", // Automotivo & Moto
}

func categoryDisplayName(code string) string {
	key := strings.ToLower(strings.TrimSpace(code))
	if label, ok := bemolCategoryNames[key]; ok {
		return label
	}
	return strings.TrimSpace(code)
}

// ── Profile Edit & Avatar Upload ──────────────────────────────────────────────

type updateProfileRequest struct {
	DisplayName  *string `json:"display_name,omitempty"`
	AvatarObject *string `json:"avatar_object,omitempty"`
}

func (srv *Server) handleUpdateProfile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost && r.Method != http.MethodPatch && r.Method != http.MethodPut {
		writeJSON(w, 405, map[string]string{"error": "method not allowed"})
		return
	}
	if srv.fb == nil {
		writeJSON(w, 503, map[string]string{"error": "auth not configured"})
		return
	}
	uid, ok := auth.UIDFromContext(r.Context())
	if !ok {
		writeJSON(w, 401, map[string]string{"error": "authentication required"})
		return
	}

	var req updateProfileRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}

	var cleanName *string
	if req.DisplayName != nil {
		n := strings.TrimSpace(*req.DisplayName)
		if len([]rune(n)) > 60 {
			writeJSON(w, 400, map[string]string{"error": "display_name too long (max 60 chars)"})
			return
		}
		cleanName = &n
	}

	var cleanAvatar *string
	if req.AvatarObject != nil {
		obj := strings.TrimSpace(*req.AvatarObject)
		expectedPrefix := fmt.Sprintf("avatars/%s/", uid)
		if obj != "" && !strings.HasPrefix(obj, expectedPrefix) {
			writeJSON(w, 403, map[string]string{"error": "invalid avatar_object prefix"})
			return
		}
		cleanAvatar = &obj
	}

	if cleanName == nil && cleanAvatar == nil {
		writeJSON(w, 400, map[string]string{"error": "nothing to update"})
		return
	}

	profile, err := srv.updateUserProfile(r.Context(), uid, cleanName, cleanAvatar)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "could not update profile: " + err.Error()})
		return
	}
	writeJSON(w, 200, profile)
}

type avatarUploadURLRequest struct {
	ContentType string `json:"content_type"`
}

func (srv *Server) handleAvatarUploadURL(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]string{"error": "method not allowed"})
		return
	}
	uid, ok := auth.UIDFromContext(r.Context())
	if !ok {
		writeJSON(w, 401, map[string]string{"error": "authentication required"})
		return
	}
	if srv.media == nil {
		writeJSON(w, 503, map[string]string{"error": "media storage not configured"})
		return
	}

	var req avatarUploadURLRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	ct := strings.ToLower(strings.TrimSpace(req.ContentType))
	extMap := map[string]string{
		"image/jpeg": "jpg",
		"image/jpg":  "jpg",
		"image/png":  "png",
		"image/webp": "webp",
	}
	ext, ok := extMap[ct]
	if !ok {
		writeJSON(w, 415, map[string]string{"error": "unsupported content_type (use image/jpeg, image/png, image/webp)"})
		return
	}

	object := fmt.Sprintf("avatars/%s/%s.%s", uid, uuid.NewString(), ext)
	putURL, err := srv.media.SignedPutURL(object, ct)
	if err != nil {
		log.Printf("avatar: sign put url failed: %v", err)
		writeJSON(w, 500, map[string]string{"error": "could not create avatar upload url"})
		return
	}

	writeJSON(w, 200, map[string]interface{}{
		"object":       object,
		"upload_url":   putURL,
		"content_type": ct,
		"headers":      map[string]string{"Content-Type": ct},
	})
}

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
	iter := srv.fb.Firestore.Collection(eventsCollection).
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

	srv.idxMu.RLock()
	idx := srv.idx
	srv.idxMu.RUnlock()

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
				catLabel = categoryDisplayName(meta.Category)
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
