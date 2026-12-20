package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/api/iterator"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/bemol/bmltok-api/internal/auth"
	"github.com/bemol/bmltok-api/internal/ranker"
)

const adminAuditLogsCollection = "admin_audit_logs"

// AuditLog tracks every administrative change to configurations.
type AuditLog struct {
	ID               string                 `json:"id"                           firestore:"id"`
	Action           string                 `json:"action"                       firestore:"action"` // create_draft, update_draft, activate, rollback, archive
	ConfigID         string                 `json:"config_id"                    firestore:"config_id"`
	PreviousConfigID string                 `json:"previous_config_id,omitempty" firestore:"previous_config_id,omitempty"`
	ActorUID         string                 `json:"actor_uid"                    firestore:"actor_uid"`
	ActorEmail       string                 `json:"actor_email"                  firestore:"actor_email"`
	Timestamp        time.Time              `json:"timestamp"                    firestore:"timestamp"`
	ChangeReason     string                 `json:"change_reason"                firestore:"change_reason"`
	Diff             map[string]interface{} `json:"diff,omitempty"               firestore:"diff,omitempty"`
}


func computeConfigDiff(oldCfg, newCfg ranker.RecommenderConfig) map[string]interface{} {
	diff := make(map[string]interface{})
	if oldCfg.Recommendation.HybridAlpha != newCfg.Recommendation.HybridAlpha {
		diff["hybrid_alpha"] = map[string]interface{}{"from": oldCfg.Recommendation.HybridAlpha, "to": newCfg.Recommendation.HybridAlpha}
	}
	if oldCfg.Recommendation.UcbC != newCfg.Recommendation.UcbC {
		diff["ucb_c"] = map[string]interface{}{"from": oldCfg.Recommendation.UcbC, "to": newCfg.Recommendation.UcbC}
	}
	if oldCfg.Recommendation.UcbGamma != newCfg.Recommendation.UcbGamma {
		diff["ucb_gamma"] = map[string]interface{}{"from": oldCfg.Recommendation.UcbGamma, "to": newCfg.Recommendation.UcbGamma}
	}
	if oldCfg.Recommendation.UcbWarmThreshold != newCfg.Recommendation.UcbWarmThreshold {
		diff["ucb_warm_threshold"] = map[string]interface{}{"from": oldCfg.Recommendation.UcbWarmThreshold, "to": newCfg.Recommendation.UcbWarmThreshold}
	}
	if oldCfg.Recommendation.StatsRefreshSeconds != newCfg.Recommendation.StatsRefreshSeconds {
		diff["stats_refresh_seconds"] = map[string]interface{}{"from": oldCfg.Recommendation.StatsRefreshSeconds, "to": newCfg.Recommendation.StatsRefreshSeconds}
	}
	if oldCfg.Feed.PostGap != newCfg.Feed.PostGap {
		diff["post_gap"] = map[string]interface{}{"from": oldCfg.Feed.PostGap, "to": newCfg.Feed.PostGap}
	}
	return diff
}

func (srv *Server) logAdminAudit(ctx context.Context, entry AuditLog) {
	if srv.fb == nil || srv.fb.Firestore == nil {
		log.Printf("AUDIT [%s] config=%s actor=%s reason=%q", entry.Action, entry.ConfigID, entry.ActorEmail, entry.ChangeReason)
		return
	}
	if entry.ID == "" {
		entry.ID = fmt.Sprintf("audit_%d", time.Now().UnixNano())
	}
	if entry.Timestamp.IsZero() {
		entry.Timestamp = time.Now().UTC()
	}
	_, err := srv.fb.Firestore.Collection(adminAuditLogsCollection).Doc(entry.ID).Set(ctx, entry)
	if err != nil {
		log.Printf("WARNING: Failed to persist admin audit log: %v", err)
	}
}


// ── Admin Endpoints Handlers ──────────────────────────────────────────────────

// handleAdminRecommenderConfigs handles GET (list) and POST (create draft).
func (srv *Server) handleAdminRecommenderConfigs(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		srv.handleListRecommenderConfigs(w, r)
	case http.MethodPost:
		srv.handleCreateRecommenderConfigDraft(w, r)
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
	}
}

func (srv *Server) handleListRecommenderConfigs(w http.ResponseWriter, r *http.Request) {
	if srv.fb == nil || srv.fb.Firestore == nil {
		// Degraded/local response
		writeJSON(w, http.StatusOK, []ranker.RecommenderConfig{srv.configStore().GetActive()})
		return
	}

	iter := srv.fb.Firestore.Collection(ranker.ConfigsCollection).Documents(r.Context())
	defer iter.Stop()

	var configs []ranker.RecommenderConfig
	for {
		doc, err := iter.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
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

	writeJSON(w, http.StatusOK, configs)
}

func (srv *Server) handleCreateRecommenderConfigDraft(w http.ResponseWriter, r *http.Request) {
	var input ranker.RecommenderConfig
	if !decodeJSONBody(w, r, &input) {
		return
	}

	if err := ranker.ValidateConfig(&input); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "validation failed: " + err.Error()})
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

	if srv.fb != nil && srv.fb.Firestore != nil {
		docRef := srv.fb.Firestore.Collection(ranker.ConfigsCollection).Doc(id)
		if _, err := docRef.Set(r.Context(), input); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save config: " + err.Error()})
			return
		}
	}

	srv.logAdminAudit(r.Context(), AuditLog{
		Action:       "create_draft",
		ConfigID:     id,
		ActorUID:     actorUID,
		ActorEmail:   actorEmail,
		Timestamp:    now,
		ChangeReason: input.ChangeReason,
	})

	writeJSON(w, http.StatusCreated, input)
}

// handleAdminRecommenderConfigsSub routes /admin/recommender/configs/{id}[/activate|rollback]
func (srv *Server) handleAdminRecommenderConfigsSub(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/admin/recommender/configs/")
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing config id"})
		return
	}
	configID := parts[0]

	if len(parts) == 1 {
		switch r.Method {
		case http.MethodGet:
			srv.handleGetRecommenderConfig(w, r, configID)
		case http.MethodPut:
			srv.handleUpdateRecommenderConfigDraft(w, r, configID)
		default:
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		}
		return
	}

	subAction := parts[1]
	switch subAction {
	case "activate":
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST required for activate"})
			return
		}
		srv.handleActivateRecommenderConfig(w, r, configID)
	case "rollback":
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST required for rollback"})
			return
		}
		srv.handleRollbackRecommenderConfig(w, r, configID)
	default:
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "unknown action"})
	}
}

func (srv *Server) handleGetRecommenderConfig(w http.ResponseWriter, r *http.Request, id string) {
	if srv.fb == nil || srv.fb.Firestore == nil {
		active := srv.configStore().GetActive()
		if active.ID == id {
			writeJSON(w, http.StatusOK, active)
			return
		}
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "config not found"})
		return
	}

	doc, err := srv.fb.Firestore.Collection(ranker.ConfigsCollection).Doc(id).Get(r.Context())
	if err != nil {
		if status.Code(err) == codes.NotFound {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "config not found"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	var cfg ranker.RecommenderConfig
	if err := doc.DataTo(&cfg); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to parse config"})
		return
	}
	cfg.ID = doc.Ref.ID
	writeJSON(w, http.StatusOK, cfg)
}

func (srv *Server) handleUpdateRecommenderConfigDraft(w http.ResponseWriter, r *http.Request, id string) {
	if srv.fb == nil || srv.fb.Firestore == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "firestore unavailable"})
		return
	}

	docRef := srv.fb.Firestore.Collection(ranker.ConfigsCollection).Doc(id)
	snap, err := docRef.Get(r.Context())
	if err != nil {
		if status.Code(err) == codes.NotFound {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "config not found"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	var existing ranker.RecommenderConfig
	if err := snap.DataTo(&existing); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to parse existing config"})
		return
	}

	// Active configs CANNOT be edited directly! Must duplicate to a draft first.
	if existing.Status == ranker.ConfigStatusActive {
		writeJSON(w, http.StatusConflict, map[string]string{
			"error": "cannot edit active configuration directly. Create or duplicate as a draft first.",
		})
		return
	}

	var input ranker.RecommenderConfig
	if !decodeJSONBody(w, r, &input) {
		return
	}

	if err := ranker.ValidateConfig(&input); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "validation failed: " + err.Error()})
		return
	}

	actorUID, _ := auth.UIDFromContext(r.Context())
	actorEmail := auth.EmailFromContext(r.Context())
	now := time.Now().UTC()

	diff := computeConfigDiff(existing, input)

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
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	srv.logAdminAudit(r.Context(), AuditLog{
		Action:       "update_draft",
		ConfigID:     id,
		ActorUID:     actorUID,
		ActorEmail:   actorEmail,
		Timestamp:    now,
		ChangeReason: existing.ChangeReason,
		Diff:         diff,
	})

	writeJSON(w, http.StatusOK, existing)
}

type activateRequest struct {
	ChangeReason string `json:"change_reason"`
}

func (srv *Server) handleActivateRecommenderConfig(w http.ResponseWriter, r *http.Request, targetID string) {
	if srv.fb == nil || srv.fb.Firestore == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "firestore unavailable"})
		return
	}

	var req activateRequest
	_ = json.NewDecoder(r.Body).Decode(&req)

	targetRef := srv.fb.Firestore.Collection(ranker.ConfigsCollection).Doc(targetID)
	targetSnap, err := targetRef.Get(r.Context())
	if err != nil {
		if status.Code(err) == codes.NotFound {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "target config not found"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	var targetCfg ranker.RecommenderConfig
	if err := targetSnap.DataTo(&targetCfg); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to parse target config"})
		return
	}
	targetCfg.ID = targetID

	if err := ranker.ValidateConfig(&targetCfg); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "cannot activate invalid config: " + err.Error()})
		return
	}

	actorUID, _ := auth.UIDFromContext(r.Context())
	actorEmail := auth.EmailFromContext(r.Context())
	now := time.Now().UTC()

	// Find and archive previously active config
	currentActive := srv.configStore().GetActive()
	previousID := currentActive.ID

	if previousID != "" && previousID != targetID {
		prevRef := srv.fb.Firestore.Collection(ranker.ConfigsCollection).Doc(previousID)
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
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to update config status: " + err.Error()})
		return
	}

	// Update pointer in recommender_settings/active
	activeSetting := ranker.ActiveSettingDoc{
		ConfigID:  targetID,
		UpdatedAt: now,
	}
	activeRef := srv.fb.Firestore.Collection(ranker.SettingsCollection).Doc(ranker.ActiveSettingDocID)
	if _, err := activeRef.Set(r.Context(), activeSetting); err != nil {
		log.Printf("WARNING: Failed to update recommender_settings/active pointer: %v", err)
	}

	// Instantly update in-memory runtime cache
	srv.configStore().SetActive(targetCfg)

	diff := computeConfigDiff(currentActive, targetCfg)
	srv.logAdminAudit(r.Context(), AuditLog{
		Action:           "activate",
		ConfigID:         targetID,
		PreviousConfigID: previousID,
		ActorUID:         actorUID,
		ActorEmail:       actorEmail,
		Timestamp:        now,
		ChangeReason:     reason,
		Diff:             diff,
	})

	writeJSON(w, http.StatusOK, targetCfg)
}

func (srv *Server) handleRollbackRecommenderConfig(w http.ResponseWriter, r *http.Request, targetID string) {
	if srv.fb == nil || srv.fb.Firestore == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "firestore unavailable"})
		return
	}

	var req activateRequest
	_ = json.NewDecoder(r.Body).Decode(&req)

	targetRef := srv.fb.Firestore.Collection(ranker.ConfigsCollection).Doc(targetID)
	targetSnap, err := targetRef.Get(r.Context())
	if err != nil {
		if status.Code(err) == codes.NotFound {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "rollback target config not found"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	var targetCfg ranker.RecommenderConfig
	if err := targetSnap.DataTo(&targetCfg); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to parse rollback target config"})
		return
	}
	targetCfg.ID = targetID

	if err := ranker.ValidateConfig(&targetCfg); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "cannot rollback to invalid config: " + err.Error()})
		return
	}

	actorUID, _ := auth.UIDFromContext(r.Context())
	actorEmail := auth.EmailFromContext(r.Context())
	now := time.Now().UTC()

	currentActive := srv.configStore().GetActive()
	previousID := currentActive.ID

	if previousID != "" && previousID != targetID {
		prevRef := srv.fb.Firestore.Collection(ranker.ConfigsCollection).Doc(previousID)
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
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	activeSetting := ranker.ActiveSettingDoc{
		ConfigID:  targetID,
		UpdatedAt: now,
	}
	activeRef := srv.fb.Firestore.Collection(ranker.SettingsCollection).Doc(ranker.ActiveSettingDocID)
	_, _ = activeRef.Set(r.Context(), activeSetting)

	srv.configStore().SetActive(targetCfg)

	diff := computeConfigDiff(currentActive, targetCfg)
	srv.logAdminAudit(r.Context(), AuditLog{
		Action:           "rollback",
		ConfigID:         targetID,
		PreviousConfigID: previousID,
		ActorUID:         actorUID,
		ActorEmail:       actorEmail,
		Timestamp:        now,
		ChangeReason:     reason,
		Diff:             diff,
	})

	writeJSON(w, http.StatusOK, targetCfg)
}

func (srv *Server) handleAdminRecommenderAudit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "GET required"})
		return
	}

	limit := 100
	if qs := r.URL.Query().Get("limit"); qs != "" {
		if v, err := strconv.Atoi(qs); err == nil && v > 0 && v <= 500 {
			limit = v
		}
	}

	if srv.fb == nil || srv.fb.Firestore == nil {
		writeJSON(w, http.StatusOK, []AuditLog{})
		return
	}

	iter := srv.fb.Firestore.Collection(adminAuditLogsCollection).
		OrderBy("timestamp", firestore.Desc).
		Limit(limit).
		Documents(r.Context())
	defer iter.Stop()

	var logs []AuditLog
	for {
		doc, err := iter.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		var a AuditLog
		if err := doc.DataTo(&a); err == nil {
			a.ID = doc.Ref.ID
			logs = append(logs, a)
		}
	}

	writeJSON(w, http.StatusOK, logs)
}

// ── Admin Flutter Weights Handlers ────────────────────────────────────────────

func (srv *Server) handleAdminWeightsConfigs(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		// Return current active weights config
		srv.configStore().HandleConfigWeights(w, r)
	case http.MethodPost:
		// Save/activate new weights config JSON
		if srv.fb == nil || srv.fb.Firestore == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "firestore unavailable"})
			return
		}
		var payload map[string]interface{}
		if !decodeJSONBody(w, r, &payload) {
			return
		}
		actorUID, _ := auth.UIDFromContext(r.Context())
		actorEmail := auth.EmailFromContext(r.Context())
		now := time.Now().UTC()
		payload["updated_at"] = now
		payload["updated_by"] = actorEmail

		activeRef := srv.fb.Firestore.Collection(ranker.FlutterWeightsCollection).Doc("active")
		if _, err := activeRef.Set(r.Context(), payload); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}

		srv.logAdminAudit(r.Context(), AuditLog{
			Action:       "update_weights",
			ConfigID:     "active",
			ActorUID:     actorUID,
			ActorEmail:   actorEmail,
			Timestamp:    now,
			ChangeReason: "Updated Flutter weights config via admin API",
		})

		writeJSON(w, http.StatusOK, payload)
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
	}
}

func (srv *Server) handleAdminWeightsConfigsSub(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
