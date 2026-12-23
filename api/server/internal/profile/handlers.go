package profile

import (
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"

	"github.com/google/uuid"

	"github.com/bemol/bmltok-api/internal/auth"
	"github.com/bemol/bmltok-api/internal/catalog"
	"github.com/bemol/bmltok-api/internal/httpx"
	"github.com/bemol/bmltok-api/internal/media"
)

// Handler exposes /me, /me/profile, /me/avatar-upload-url, /me/client-id,
// /me/interests and /onboarding/categories.
type Handler struct {
	accounts                  *AccountStore
	affinity                  *AffinityStore
	indexStore                *catalog.IndexStore
	media                     *media.Store
	directory                 map[string]string
	hmacSecret                string
	authSvc                   *auth.Service
	allowSelfDeclaredClientID bool
}

// SetClientIDPolicy configures anti-IDOR enforcement on POST /me/client-id.
// When authSvc.AuthRequired() is true, non-admins cannot overwrite an existing
// verified link, and self-declaration is rejected unless allowSelfDeclared is true.
func (h *Handler) SetClientIDPolicy(authSvc *auth.Service, allowSelfDeclared bool) {
	h.authSvc = authSvc
	h.allowSelfDeclaredClientID = allowSelfDeclared
}

// NewHandler constructs a Handler. affinity is initialized in-memory if nil.
func NewHandler(
	accounts *AccountStore,
	affinity *AffinityStore,
	indexStore *catalog.IndexStore,
	mediaStore *media.Store,
	directory map[string]string,
	hmacSecret string,
) *Handler {
	if affinity == nil {
		affinity = NewAffinityStore(nil, DefaultMaxCachedUsers)
	}
	return &Handler{
		accounts:   accounts,
		affinity:   affinity,
		indexStore: indexStore,
		media:      mediaStore,
		directory:  directory,
		hmacSecret: hmacSecret,
	}
}

func (h *Handler) HandleMe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpx.WriteJSON(w, 405, map[string]string{"error": "method not allowed"})
		return
	}
	if h.accounts == nil || h.accounts.Firestore() == nil {
		httpx.WriteJSON(w, 503, map[string]string{"error": "auth not configured"})
		return
	}
	uid, ok := auth.UIDFromContext(r.Context())
	if !ok {
		httpx.WriteJSON(w, 401, map[string]string{"error": "authentication required"})
		return
	}
	profile, err := h.accounts.GetOrCreateUser(r.Context(), uid, auth.EmailFromContext(r.Context()))
	if err != nil {
		httpx.WriteJSON(w, 500, map[string]string{"error": "profile error: " + err.Error()})
		return
	}
	// Automatic ID_CLIENTE linking from the email directory. Only fires when the
	// user has no link yet; on a miss the app keeps the manual-entry flow.
	if profile.BemolClientID == "" {
		if linked, ok := TryAutoLink(r.Context(), h.accounts, h.indexStore, h.directory, h.hmacSecret, uid, profile.Email); ok {
			profile = linked
		}
	}

	var hasHistory bool
	if idx := h.indexStore.Get(); idx != nil && profile.BemolClientID != "" {
		_, hasHistory = idx.ClientMap[profile.BemolClientID]
	}
	profile.HasPurchaseHistory = hasHistory

	h.accounts.HydrateAvatarURL(profile)

	if h.affinity != nil {
		up := h.affinity.GetOrLoad(r.Context(), uid)
		profile.NeedsOnboarding = !up.OnboardingCompleted
	} else {
		profile.NeedsOnboarding = true
	}

	httpx.WriteJSON(w, 200, profile)
}

type onboardingCategoryItem struct {
	ID           string `json:"id"`
	Label        string `json:"label"`
	ProductCount int    `json:"product_count"`
}

func (h *Handler) HandleOnboardingCategories(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpx.WriteJSON(w, 405, map[string]string{"error": "method not allowed"})
		return
	}
	idx := h.indexStore.Get()
	if idx == nil {
		httpx.WriteJSON(w, 200, map[string]interface{}{"categories": []onboardingCategoryItem{}})
		return
	}

	type catAgg struct {
		label string
		count int
		pop   float64
	}
	agg := make(map[string]*catAgg)
	for i, pid := range idx.ProductIDs {
		pm := idx.Meta[pid]
		raw := strings.TrimSpace(pm.Category)
		if raw == "" {
			continue
		}
		key := strings.ToLower(raw)
		entry, ok := agg[key]
		if !ok {
			entry = &catAgg{label: catalog.CategoryDisplayName(raw)}
			agg[key] = entry
		}
		entry.count++
		if i < len(idx.ProductPop) {
			entry.pop += float64(idx.ProductPop[i])
		}
	}

	// Curated Bemol retail categories first (using human-readable names),
	// falling back to any non-numeric categories present in custom/test catalogs.
	seen := make(map[string]struct{})
	list := make([]onboardingCategoryItem, 0, 20)
	for _, code := range catalog.OnboardingCategoryOrder() {
		if a, ok := agg[code]; ok && a.count > 0 {
			seen[code] = struct{}{}
			list = append(list, onboardingCategoryItem{
				ID:           code,
				Label:        a.label,
				ProductCount: a.count,
			})
		}
	}
	if len(list) == 0 {
		for id, a := range agg {
			if _, ok := seen[id]; ok {
				continue
			}
			list = append(list, onboardingCategoryItem{
				ID:           id,
				Label:        a.label,
				ProductCount: a.count,
			})
		}
		sort.Slice(list, func(i, j int) bool {
			if list[i].ProductCount != list[j].ProductCount {
				return list[i].ProductCount > list[j].ProductCount
			}
			return list[i].Label < list[j].Label
		})
	}
	if len(list) > 20 {
		list = list[:20]
	}
	httpx.WriteJSON(w, 200, map[string]interface{}{"categories": list})
}

type setInterestsRequest struct {
	Categories []string `json:"categories"`
	Skipped    bool     `json:"skipped"`
}

func (h *Handler) HandleSetInterests(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpx.WriteJSON(w, 405, map[string]string{"error": "method not allowed"})
		return
	}
	uid, ok := auth.UIDFromContext(r.Context())
	if !ok {
		httpx.WriteJSON(w, 401, map[string]string{"error": "authentication required"})
		return
	}
	var req setInterestsRequest
	if !httpx.DecodeJSONBody(w, r, &req) {
		return
	}
	if h.affinity == nil {
		h.affinity = NewAffinityStore(nil, DefaultMaxCachedUsers)
	}

	var centroid []float32
	if !req.Skipped && len(req.Categories) > 0 {
		centroid = ComputeCategoryCentroid(h.indexStore.Get(), req.Categories)
	}
	updated := h.affinity.SetInterests(r.Context(), uid, req.Categories, req.Skipped, centroid, 6.0)
	_ = h.affinity.FlushDirty(r.Context())

	var prefs []string
	if updated != nil {
		prefs = updated.PreferredCategories
	}
	httpx.WriteJSON(w, 200, map[string]interface{}{
		"status":               "ok",
		"onboarding_completed": true,
		"preferred_categories": prefs,
	})
}

type clientIDRequest struct {
	BemolClientID string `json:"bemol_client_id"`
}

// handleSetClientID links a Bemol ID_CLIENTE to the authenticated user.
// The id is validated against the embedding index: an id without an embedding
// would yield no recommendations, so it is rejected with a helpful error.
// Self-declared links are stored with clientIdVerified=false; the future
// ID_CLIENTE:EMAIL directory will set it to true automatically.
func (h *Handler) HandleSetClientID(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpx.WriteJSON(w, 405, map[string]string{"error": "method not allowed"})
		return
	}
	if h.authSvc != nil && h.authSvc.AuthRequired() {
		uid, ok := auth.UIDFromContext(r.Context())
		if !ok {
			httpx.WriteJSON(w, 401, map[string]string{"error": "authentication required"})
			return
		}
		if !h.authSvc.IsAdmin(r.Context(), uid, auth.EmailFromContext(r.Context())) {
			if h.accounts != nil {
				verified, err := h.accounts.IsClientIDVerified(r.Context(), uid)
				if err != nil {
					httpx.WriteJSON(w, 500, map[string]string{"error": "profile error: " + err.Error()})
					return
				}
				if verified {
					httpx.WriteJSON(w, 403, map[string]string{"error": "verified client_id cannot be overwritten"})
					return
				}
			}
			if !h.allowSelfDeclaredClientID {
				httpx.WriteJSON(w, 403, map[string]string{"error": "self-declared client_id is disabled"})
				return
			}
		}
	}
	if h.accounts == nil || h.accounts.Firestore() == nil {
		httpx.WriteJSON(w, 503, map[string]string{"error": "auth not configured"})
		return
	}
	uid, ok := auth.UIDFromContext(r.Context())
	if !ok {
		httpx.WriteJSON(w, 401, map[string]string{"error": "authentication required"})
		return
	}

	var req clientIDRequest
	if !httpx.DecodeJSONBody(w, r, &req) {
		return
	}
	clientID := strings.TrimSpace(req.BemolClientID)
	if clientID == "" {
		httpx.WriteJSON(w, 400, map[string]string{"error": "missing bemol_client_id"})
		return
	}

	exists := h.indexStore.HasClient(clientID)
	if !exists {
		httpx.WriteJSON(w, 422, map[string]string{"error": "ID_CLIENTE not found in recommendation index"})
		return
	}

	profile, err := h.accounts.SetClientID(r.Context(), uid, clientID, false)
	if err != nil {
		httpx.WriteJSON(w, 500, map[string]string{"error": "link error: " + err.Error()})
		return
	}
	httpx.WriteJSON(w, 200, profile)
}


type updateProfileRequest struct {
	DisplayName  *string `json:"display_name,omitempty"`
	AvatarObject *string `json:"avatar_object,omitempty"`
}

func (h *Handler) HandleUpdateProfile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost && r.Method != http.MethodPatch && r.Method != http.MethodPut {
		httpx.WriteJSON(w, 405, map[string]string{"error": "method not allowed"})
		return
	}
	if h.accounts == nil || h.accounts.Firestore() == nil {
		httpx.WriteJSON(w, 503, map[string]string{"error": "auth not configured"})
		return
	}
	uid, ok := auth.UIDFromContext(r.Context())
	if !ok {
		httpx.WriteJSON(w, 401, map[string]string{"error": "authentication required"})
		return
	}

	var req updateProfileRequest
	if !httpx.DecodeJSONBody(w, r, &req) {
		return
	}

	var cleanName *string
	if req.DisplayName != nil {
		n := strings.TrimSpace(*req.DisplayName)
		if len([]rune(n)) > 60 {
			httpx.WriteJSON(w, 400, map[string]string{"error": "display_name too long (max 60 chars)"})
			return
		}
		cleanName = &n
	}

	var cleanAvatar *string
	if req.AvatarObject != nil {
		obj := strings.TrimSpace(*req.AvatarObject)
		expectedPrefix := fmt.Sprintf("avatars/%s/", uid)
		if obj != "" && !strings.HasPrefix(obj, expectedPrefix) {
			httpx.WriteJSON(w, 403, map[string]string{"error": "invalid avatar_object prefix"})
			return
		}
		cleanAvatar = &obj
	}

	if cleanName == nil && cleanAvatar == nil {
		httpx.WriteJSON(w, 400, map[string]string{"error": "nothing to update"})
		return
	}

	profile, err := h.accounts.UpdateProfile(r.Context(), uid, cleanName, cleanAvatar)
	if err != nil {
		httpx.WriteJSON(w, 500, map[string]string{"error": "could not update profile: " + err.Error()})
		return
	}
	httpx.WriteJSON(w, 200, profile)
}

type avatarUploadURLRequest struct {
	ContentType string `json:"content_type"`
}

func (h *Handler) HandleAvatarUploadURL(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpx.WriteJSON(w, 405, map[string]string{"error": "method not allowed"})
		return
	}
	uid, ok := auth.UIDFromContext(r.Context())
	if !ok {
		httpx.WriteJSON(w, 401, map[string]string{"error": "authentication required"})
		return
	}
	if h.media == nil {
		httpx.WriteJSON(w, 503, map[string]string{"error": "media storage not configured"})
		return
	}

	var req avatarUploadURLRequest
	if !httpx.DecodeJSONBody(w, r, &req) {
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
		httpx.WriteJSON(w, 415, map[string]string{"error": "unsupported content_type (use image/jpeg, image/png, image/webp)"})
		return
	}

	object := fmt.Sprintf("avatars/%s/%s.%s", uid, uuid.NewString(), ext)
	putURL, err := h.media.SignedPutURL(object, ct)
	if err != nil {
		log.Printf("avatar: sign put url failed: %v", err)
		httpx.WriteJSON(w, 500, map[string]string{"error": "could not create avatar upload url"})
		return
	}

	httpx.WriteJSON(w, 200, map[string]interface{}{
		"object":       object,
		"upload_url":   putURL,
		"content_type": ct,
		"headers":      map[string]string{"Content-Type": ct},
	})
}

