package admin

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/api/iterator"

	"github.com/bemol/bmltok-api/internal/besearch"
	"github.com/bemol/bmltok-api/internal/catalog"
	"github.com/bemol/bmltok-api/internal/httpx"
	"github.com/bemol/bmltok-api/internal/merchandising"
	"github.com/bemol/bmltok-api/internal/profile"
	"github.com/bemol/bmltok-api/internal/ranker"
)

const AuditLogsCollection = "admin_audit_logs"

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

// Handler consolidates all administrative HTTP endpoints.
type Handler struct {
	fs              *firestore.Client
	artifactsDir    string
	adminToken      string
	indexStore      *catalog.IndexStore
	vtex            *catalog.VTEXClient
	filterVTEXStock bool
	besearch        *besearch.Client
	affinity        *profile.AffinityStore
	ranker          *ranker.Engine
	cfgStore        *ranker.ConfigStore
	merch           *merchandising.Engine
}

// NewHandler constructs an admin Handler with all required domain dependencies.
func NewHandler(
	fs *firestore.Client,
	artifactsDir, adminToken string,
	indexStore *catalog.IndexStore,
	vtex *catalog.VTEXClient,
	filterVTEXStock bool,
	besearchCli *besearch.Client,
	affinity *profile.AffinityStore,
	rankerEng *ranker.Engine,
	cfgStore *ranker.ConfigStore,
	merchEng *merchandising.Engine,
) *Handler {
	return &Handler{
		fs:              fs,
		artifactsDir:    artifactsDir,
		adminToken:      adminToken,
		indexStore:      indexStore,
		vtex:            vtex,
		filterVTEXStock: filterVTEXStock,
		besearch:        besearchCli,
		affinity:        affinity,
		ranker:          rankerEng,
		cfgStore:        cfgStore,
		merch:           merchEng,
	}
}

func (h *Handler) getIndex() *catalog.Index {
	if h.indexStore == nil {
		return nil
	}
	return h.indexStore.Get()
}

// ComputeConfigDiff returns the changed parameters between two recommender configs.
func ComputeConfigDiff(oldCfg, newCfg ranker.RecommenderConfig) map[string]interface{} {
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

// LogAudit persists an admin audit log entry to Firestore, or logs it in degraded mode.
func (h *Handler) LogAudit(ctx context.Context, entry AuditLog) {
	if h.fs == nil {
		log.Printf("AUDIT [%s] config=%s actor=%s reason=%q", entry.Action, entry.ConfigID, entry.ActorEmail, entry.ChangeReason)
		return
	}
	if entry.ID == "" {
		entry.ID = fmt.Sprintf("audit_%d", time.Now().UnixNano())
	}
	if entry.Timestamp.IsZero() {
		entry.Timestamp = time.Now().UTC()
	}
	_, err := h.fs.Collection(AuditLogsCollection).Doc(entry.ID).Set(ctx, entry)
	if err != nil {
		log.Printf("WARNING: Failed to persist admin audit log: %v", err)
	}
}

// HandleRecommenderAudit serves GET /admin/recommender/audit.
func (h *Handler) HandleRecommenderAudit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpx.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "GET required"})
		return
	}

	limit := 100
	if qs := r.URL.Query().Get("limit"); qs != "" {
		if v, err := strconv.Atoi(qs); err == nil && v > 0 && v <= 500 {
			limit = v
		}
	}

	if h.fs == nil {
		httpx.WriteJSON(w, http.StatusOK, []AuditLog{})
		return
	}

	iter := h.fs.Collection(AuditLogsCollection).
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
			httpx.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		var a AuditLog
		if err := doc.DataTo(&a); err == nil {
			a.ID = doc.Ref.ID
			logs = append(logs, a)
		}
	}

	httpx.WriteJSON(w, http.StatusOK, logs)
}
