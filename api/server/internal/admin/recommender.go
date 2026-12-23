package admin

import (
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/api/iterator"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/bemol/bmltok-api/internal/auth"
	"github.com/bemol/bmltok-api/internal/httpx"
	"github.com/bemol/bmltok-api/internal/ranker"
)

// HandleRecommenderConfigs handles GET (list) and POST (create draft).
func (h *Handler) HandleRecommenderConfigs(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		h.handleListRecommenderConfigs(w, r)
	case http.MethodPost:
		h.handleCreateRecommenderConfigDraft(w, r)
	default:
		httpx.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
	}
}

func (h *Handler) handleListRecommenderConfigs(w http.ResponseWriter, r *http.Request) {
	if h.fs == nil {
		// Degraded/local response
		httpx.WriteJSON(w, http.StatusOK, []ranker.RecommenderConfig{h.cfgStore.GetActive()})
		return
	}

	iter := h.fs.Collection(ranker.ConfigsCollection).Documents(r.Context())
	defer iter.Stop()

	var configs []ranker.RecommenderConfig
	for {
		doc, err := iter.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			httpx.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		var c ranker.RecommenderConfig
		if err := doc.DataTo(&c); err == nil {
			c.ID = doc.Ref.ID
			configs = append(configs, c)
		}
	}

	// Order by CreatedAt desc
	sort.Slice(configs, func(i, j int) bool {
		return configs[i].CreatedAt.After(configs[j].CreatedAt)
	})

	httpx.WriteJSON(w, http.StatusOK, configs)
}

func (h *Handler) handleCreateRecommenderConfigDraft(w http.ResponseWriter, r *http.Request) {
	var input ranker.RecommenderConfig
	if !httpx.DecodeJSONBody(w, r, &input) {
		return
	}

	if err := ranker.ValidateConfig(&input); err != nil {
		httpx.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "validation failed: " + err.Error()})
		return
	}

	actorUID, _ := auth.UIDFromContext(r.Context())
	actorEmail := auth.EmailFromContext(r.Context())
	now := time.Now().UTC()

	id := input.ID
	if id == "" {
		id = fmt.Sprintf("recommender_v%d", time.Now().Unix())
	}
	input.ID = id
	if input.Version == "" {
		input.Version = id
	}
	input.Status = ranker.ConfigStatusDraft // New creations are ALWAYS drafts
	input.CreatedAt = now
	input.CreatedBy = actorEmail
	input.UpdatedAt = now
	input.UpdatedBy = actorEmail

	if h.fs != nil {
		docRef := h.fs.Collection(ranker.ConfigsCollection).Doc(id)
		if _, err := docRef.Set(r.Context(), input); err != nil {
			httpx.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save config: " + err.Error()})
			return
		}
	}

	h.LogAudit(r.Context(), AuditLog{
		Action:       "create_draft",
		ConfigID:     id,
		ActorUID:     actorUID,
		ActorEmail:   actorEmail,
		Timestamp:    now,
		ChangeReason: input.ChangeReason,
	})

	httpx.WriteJSON(w, http.StatusCreated, input)
}

// HandleRecommenderConfigsSub routes /admin/recommender/configs/{id}[/activate|rollback]
func (h *Handler) HandleRecommenderConfigsSub(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/admin/recommender/configs/")
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		httpx.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "missing config id"})
		return
	}
	configID := parts[0]

	if len(parts) == 1 {
		switch r.Method {
		case http.MethodGet:
			h.handleGetRecommenderConfig(w, r, configID)
		case http.MethodPut:
			h.handleUpdateRecommenderConfigDraft(w, r, configID)
		default:
			httpx.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		}
		return
	}

	subAction := parts[1]
	switch subAction {
	case "activate":
		if r.Method != http.MethodPost {
			httpx.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST required for activate"})
			return
		}
		h.handleActivateRecommenderConfig(w, r, configID)
	case "rollback":
		if r.Method != http.MethodPost {
			httpx.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST required for rollback"})
			return
		}
		h.handleRollbackRecommenderConfig(w, r, configID)
	default:
		httpx.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "unknown action"})
	}
}

func (h *Handler) handleGetRecommenderConfig(w http.ResponseWriter, r *http.Request, id string) {
	if h.fs == nil {
		active := h.cfgStore.GetActive()
		if active.ID == id {
			httpx.WriteJSON(w, http.StatusOK, active)
			return
		}
		httpx.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "config not found"})
		return
	}

	doc, err := h.fs.Collection(ranker.ConfigsCollection).Doc(id).Get(r.Context())
	if err != nil {
		if status.Code(err) == codes.NotFound {
			httpx.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "config not found"})
			return
		}
		httpx.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	var cfg ranker.RecommenderConfig
	if err := doc.DataTo(&cfg); err != nil {
		httpx.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to parse config"})
		return
	}
	cfg.ID = doc.Ref.ID
	httpx.WriteJSON(w, http.StatusOK, cfg)
}

func (h *Handler) handleUpdateRecommenderConfigDraft(w http.ResponseWriter, r *http.Request, id string) {
	if h.fs == nil {
		httpx.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "firestore unavailable"})
		return
	}

	docRef := h.fs.Collection(ranker.ConfigsCollection).Doc(id)
	snap, err := docRef.Get(r.Context())
	if err != nil {
		if status.Code(err) == codes.NotFound {
			httpx.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "config not found"})
			return
		}
		httpx.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	var existing ranker.RecommenderConfig
	if err := snap.DataTo(&existing); err != nil {
		httpx.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to parse existing config"})
		return
	}

	// Active configs CANNOT be edited directly! Must duplicate to a draft first.
	if existing.Status == ranker.ConfigStatusActive {
		httpx.WriteJSON(w, http.StatusConflict, map[string]string{
			"error": "cannot edit active configuration directly. Create or duplicate as a draft first.",
		})
		return
	}

	var input ranker.RecommenderConfig
	if !httpx.DecodeJSONBody(w, r, &input) {
		return
	}

	if err := ranker.ValidateConfig(&input); err != nil {
		httpx.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "validation failed: " + err.Error()})
		return
	}

	actorUID, _ := auth.UIDFromContext(r.Context())
	actorEmail := auth.EmailFromContext(r.Context())
	now := time.Now().UTC()

	diff := ComputeConfigDiff(existing, input)

	existing.Recommendation = input.Recommendation
	existing.Feed = input.Feed
	if input.Version != "" {
		existing.Version = input.Version
	}
	if input.ChangeReason != "" {
		existing.ChangeReason = input.ChangeReason
	}
	existing.UpdatedAt = now
	existing.UpdatedBy = actorEmail

	if _, err := docRef.Set(r.Context(), existing); err != nil {
		httpx.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	h.LogAudit(r.Context(), AuditLog{
		Action:       "update_draft",
		ConfigID:     id,
		ActorUID:     actorUID,
		ActorEmail:   actorEmail,
		Timestamp:    now,
		ChangeReason: existing.ChangeReason,
		Diff:         diff,
	})

	httpx.WriteJSON(w, http.StatusOK, existing)
}

type activateRequest struct {
	ChangeReason string `json:"change_reason"`
}

func (h *Handler) handleActivateRecommenderConfig(w http.ResponseWriter, r *http.Request, targetID string) {
	var req activateRequest
	if !httpx.DecodeOptionalJSONBody(w, r, &req) {
		return
	}
	if h.fs == nil {
		httpx.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "firestore unavailable"})
		return
	}

	targetRef := h.fs.Collection(ranker.ConfigsCollection).Doc(targetID)
	targetSnap, err := targetRef.Get(r.Context())
	if err != nil {
		if status.Code(err) == codes.NotFound {
			httpx.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "target config not found"})
			return
		}
		httpx.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	var targetCfg ranker.RecommenderConfig
	if err := targetSnap.DataTo(&targetCfg); err != nil {
		httpx.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to parse target config"})
		return
	}
	targetCfg.ID = targetID

	if err := ranker.ValidateConfig(&targetCfg); err != nil {
		httpx.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "cannot activate invalid config: " + err.Error()})
		return
	}

	actorUID, _ := auth.UIDFromContext(r.Context())
	actorEmail := auth.EmailFromContext(r.Context())
	now := time.Now().UTC()

	// Find and archive previously active config
	currentActive := h.cfgStore.GetActive()
	previousID := currentActive.ID

	if previousID != "" && previousID != targetID {
		prevRef := h.fs.Collection(ranker.ConfigsCollection).Doc(previousID)
		_, _ = prevRef.Update(r.Context(), []firestore.Update{
			{Path: "status", Value: ranker.ConfigStatusArchived},
			{Path: "updated_at", Value: now},
			{Path: "updated_by", Value: actorEmail},
		})
	}

	reason := req.ChangeReason
	if reason == "" {
		reason = targetCfg.ChangeReason
	}
	if reason == "" {
		reason = "Activated by admin " + actorEmail
	}

	// Mark target config active
	targetCfg.Status = ranker.ConfigStatusActive
	targetCfg.UpdatedAt = now
	targetCfg.UpdatedBy = actorEmail
	targetCfg.ChangeReason = reason

	if _, err := targetRef.Set(r.Context(), targetCfg); err != nil {
		httpx.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to update config status: " + err.Error()})
		return
	}

	// Update pointer in recommender_settings/active
	activeSetting := ranker.ActiveSettingDoc{
		ConfigID:  targetID,
		UpdatedAt: now,
	}
	activeRef := h.fs.Collection(ranker.SettingsCollection).Doc(ranker.ActiveSettingDocID)
	if _, err := activeRef.Set(r.Context(), activeSetting); err != nil {
		log.Printf("WARNING: Failed to update recommender_settings/active pointer: %v", err)
	}

	// Instantly update in-memory runtime cache
	h.cfgStore.SetActive(targetCfg)

	diff := ComputeConfigDiff(currentActive, targetCfg)
	h.LogAudit(r.Context(), AuditLog{
		Action:           "activate",
		ConfigID:         targetID,
		PreviousConfigID: previousID,
		ActorUID:         actorUID,
		ActorEmail:       actorEmail,
		Timestamp:        now,
		ChangeReason:     reason,
		Diff:             diff,
	})

	httpx.WriteJSON(w, http.StatusOK, targetCfg)
}

func (h *Handler) handleRollbackRecommenderConfig(w http.ResponseWriter, r *http.Request, targetID string) {
	var req activateRequest
	if !httpx.DecodeOptionalJSONBody(w, r, &req) {
		return
	}
	if h.fs == nil {
		httpx.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "firestore unavailable"})
		return
	}

	targetRef := h.fs.Collection(ranker.ConfigsCollection).Doc(targetID)
	targetSnap, err := targetRef.Get(r.Context())
	if err != nil {
		if status.Code(err) == codes.NotFound {
			httpx.WriteJSON(w, http.StatusNotFound, map[string]string{"error": "rollback target config not found"})
			return
		}
		httpx.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	var targetCfg ranker.RecommenderConfig
	if err := targetSnap.DataTo(&targetCfg); err != nil {
		httpx.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to parse rollback target config"})
		return
	}
	targetCfg.ID = targetID

	if err := ranker.ValidateConfig(&targetCfg); err != nil {
		httpx.WriteJSON(w, http.StatusBadRequest, map[string]string{"error": "cannot rollback to invalid config: " + err.Error()})
		return
	}

	actorUID, _ := auth.UIDFromContext(r.Context())
	actorEmail := auth.EmailFromContext(r.Context())
	now := time.Now().UTC()

	currentActive := h.cfgStore.GetActive()
	previousID := currentActive.ID

	if previousID != "" && previousID != targetID {
		prevRef := h.fs.Collection(ranker.ConfigsCollection).Doc(previousID)
		_, _ = prevRef.Update(r.Context(), []firestore.Update{
			{Path: "status", Value: ranker.ConfigStatusArchived},
			{Path: "updated_at", Value: now},
			{Path: "updated_by", Value: actorEmail},
		})
	}

	reason := req.ChangeReason
	if reason == "" {
		reason = fmt.Sprintf("Rollback to %s by admin %s", targetID, actorEmail)
	}

	targetCfg.Status = ranker.ConfigStatusActive
	targetCfg.UpdatedAt = now
	targetCfg.UpdatedBy = actorEmail
	targetCfg.ChangeReason = reason

	if _, err := targetRef.Set(r.Context(), targetCfg); err != nil {
		httpx.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	activeSetting := ranker.ActiveSettingDoc{
		ConfigID:  targetID,
		UpdatedAt: now,
	}
	activeRef := h.fs.Collection(ranker.SettingsCollection).Doc(ranker.ActiveSettingDocID)
	_, _ = activeRef.Set(r.Context(), activeSetting)

	h.cfgStore.SetActive(targetCfg)

	diff := ComputeConfigDiff(currentActive, targetCfg)
	h.LogAudit(r.Context(), AuditLog{
		Action:           "rollback",
		ConfigID:         targetID,
		PreviousConfigID: previousID,
		ActorUID:         actorUID,
		ActorEmail:       actorEmail,
		Timestamp:        now,
		ChangeReason:     reason,
		Diff:             diff,
	})

	httpx.WriteJSON(w, http.StatusOK, targetCfg)
}
