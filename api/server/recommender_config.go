package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/api/iterator"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// ── Firestore Collections ─────────────────────────────────────────────────────

const (
	recommenderConfigsCollection  = "recommender_configs"
	recommenderSettingsCollection = "recommender_settings"
	activeSettingDocID            = "active"
	adminAuditLogsCollection      = "admin_audit_logs"
	flutterWeightsCollection      = "flutter_weights_configs"
)

// ── Status Constants ──────────────────────────────────────────────────────────

const (
	ConfigStatusDraft    = "draft"
	ConfigStatusActive   = "active"
	ConfigStatusArchived = "archived"
)

// ── Models ────────────────────────────────────────────────────────────────────

// RecommenderParams holds tunable hyperparameters for the core /recommend and /feed ranking.
type RecommenderParams struct {
	HybridAlpha         float32 `json:"hybrid_alpha"           firestore:"hybrid_alpha"`
	UcbC                float32 `json:"ucb_c"                  firestore:"ucb_c"`
	UcbGamma            float32 `json:"ucb_gamma"              firestore:"ucb_gamma"`
	UcbWarmThreshold    int64   `json:"ucb_warm_threshold"     firestore:"ucb_warm_threshold"`
	StatsRefreshSeconds int     `json:"stats_refresh_seconds"  firestore:"stats_refresh_seconds"`

	// v2 Unified Ranking Engine parameters
	EngineVersion          string  `json:"engine_version,omitempty"           firestore:"engine_version,omitempty"`
	WEmb                   float32 `json:"w_emb,omitempty"                    firestore:"w_emb,omitempty"`
	WAff                   float32 `json:"w_aff,omitempty"                    firestore:"w_aff,omitempty"`
	WPop                   float32 `json:"w_pop,omitempty"                    firestore:"w_pop,omitempty"`
	BetaHistFloor          float32 `json:"beta_hist_floor,omitempty"          firestore:"beta_hist_floor,omitempty"`
	AffCatWeight           float32 `json:"aff_cat_weight,omitempty"           firestore:"aff_cat_weight,omitempty"`
	AffTokenWeight         float32 `json:"aff_token_weight,omitempty"         firestore:"aff_token_weight,omitempty"`
	AffPriceWeight         float32 `json:"aff_price_weight,omitempty"         firestore:"aff_price_weight,omitempty"`
	HalfLifeHours          float64 `json:"half_life_hours,omitempty"          firestore:"half_life_hours,omitempty"`
	FatigueMax             float32 `json:"fatigue_max,omitempty"              firestore:"fatigue_max,omitempty"`
	FatigueK               float32 `json:"fatigue_k,omitempty"                firestore:"fatigue_k,omitempty"`
	ExploreRatio           float32 `json:"explore_ratio,omitempty"            firestore:"explore_ratio,omitempty"`
	MaxConsecutiveCategory int     `json:"max_consecutive_category,omitempty" firestore:"max_consecutive_category,omitempty"`
}

func (p RecommenderParams) normalizedV2() RecommenderParams {
	if p.EngineVersion == "" {
		p.EngineVersion = "v2"
	}
	if p.WEmb <= 0 && p.WAff <= 0 && p.WPop <= 0 {
		p.WEmb = 0.45
		p.WAff = 0.30
		p.WPop = 0.25
	}
	if p.BetaHistFloor <= 0 {
		p.BetaHistFloor = 0.35
	}
	if p.AffCatWeight <= 0 && p.AffTokenWeight <= 0 && p.AffPriceWeight <= 0 {
		p.AffCatWeight = 0.45
		p.AffTokenWeight = 0.35
		p.AffPriceWeight = 0.20
	}
	if p.HalfLifeHours <= 0 {
		p.HalfLifeHours = 72.0
	}
	if p.FatigueMax <= 0 {
		p.FatigueMax = 0.50
	}
	if p.FatigueK <= 0 {
		p.FatigueK = 0.40
	}
	if p.ExploreRatio < 0 || p.ExploreRatio == 0 {
		p.ExploreRatio = 0.20
	}
	if p.MaxConsecutiveCategory <= 0 {
		p.MaxConsecutiveCategory = 2
	}
	return p
}

// FeedParams holds parameters controlling post vs product interleaving in /feed.
type FeedParams struct {
	PostGap int `json:"post_gap" firestore:"post_gap"`
}

// RecommenderConfig is the versioned configuration document stored in recommender_configs/{id}.
type RecommenderConfig struct {
	ID             string            `json:"id"             firestore:"id"`
	Version        string            `json:"version"        firestore:"version"`
	Status         string            `json:"status"         firestore:"status"` // draft, active, archived
	Recommendation RecommenderParams `json:"recommendation" firestore:"recommendation"`
	Feed           FeedParams        `json:"feed"           firestore:"feed"`
	CreatedAt      time.Time         `json:"created_at"     firestore:"created_at"`
	CreatedBy      string            `json:"created_by"     firestore:"created_by"`
	UpdatedAt      time.Time         `json:"updated_at"     firestore:"updated_at"`
	UpdatedBy      string            `json:"updated_by"     firestore:"updated_by"`
	ChangeReason   string            `json:"change_reason"  firestore:"change_reason"`
}

// ActiveSettingDoc represents recommender_settings/active pointing to the current active config.
type ActiveSettingDoc struct {
	ConfigID  string    `json:"config_id"  firestore:"config_id"`
	UpdatedAt time.Time `json:"updated_at" firestore:"updated_at"`
}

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

// ── Validation ────────────────────────────────────────────────────────────────

// Safe operational ranges documented for server-side validation.
const (
	MinHybridAlpha         float32 = 0.01
	MaxHybridAlpha         float32 = 1.00
	MinUcbC                float32 = 0.00
	MaxUcbC                float32 = 10.00
	MinUcbGamma            float32 = 0.00
	MaxUcbGamma            float32 = 10.00
	MinUcbWarmThreshold    int64   = 0
	MaxUcbWarmThreshold    int64   = 100000
	MinStatsRefreshSeconds int     = 10
	MaxStatsRefreshSeconds int     = 86400
	MinPostGap             int     = 1
	MaxPostGap             int     = 50
)

func ValidateRecommenderConfig(cfg *RecommenderConfig) error {
	if cfg == nil {
		return errors.New("config is nil")
	}
	r := cfg.Recommendation
	if r.HybridAlpha < MinHybridAlpha || r.HybridAlpha > MaxHybridAlpha {
		return fmt.Errorf("hybrid_alpha must be between %.2f and %.2f (got %.3f)", MinHybridAlpha, MaxHybridAlpha, r.HybridAlpha)
	}
	if r.UcbC < MinUcbC || r.UcbC > MaxUcbC {
		return fmt.Errorf("ucb_c must be between %.2f and %.2f (got %.3f)", MinUcbC, MaxUcbC, r.UcbC)
	}
	if r.UcbGamma < MinUcbGamma || r.UcbGamma > MaxUcbGamma {
		return fmt.Errorf("ucb_gamma must be between %.2f and %.2f (got %.3f)", MinUcbGamma, MaxUcbGamma, r.UcbGamma)
	}
	if r.UcbWarmThreshold < MinUcbWarmThreshold || r.UcbWarmThreshold > MaxUcbWarmThreshold {
		return fmt.Errorf("ucb_warm_threshold must be between %d and %d (got %d)", MinUcbWarmThreshold, MaxUcbWarmThreshold, r.UcbWarmThreshold)
	}
	if r.StatsRefreshSeconds < MinStatsRefreshSeconds || r.StatsRefreshSeconds > MaxStatsRefreshSeconds {
		return fmt.Errorf("stats_refresh_seconds must be between %d and %d seconds (got %d)", MinStatsRefreshSeconds, MaxStatsRefreshSeconds, r.StatsRefreshSeconds)
	}
	f := cfg.Feed
	if f.PostGap < MinPostGap || f.PostGap > MaxPostGap {
		return fmt.Errorf("post_gap must be between %d and %d (got %d)", MinPostGap, MaxPostGap, f.PostGap)
	}
	if r.EngineVersion != "" && r.EngineVersion != "v1" && r.EngineVersion != "v2" {
		return fmt.Errorf("engine_version must be 'v1' or 'v2' (got %q)", r.EngineVersion)
	}
	if r.ExploreRatio < 0 || r.ExploreRatio > 0.8 {
		return fmt.Errorf("explore_ratio must be between 0.0 and 0.8 (got %.3f)", r.ExploreRatio)
	}
	if r.FatigueMax < 0 || r.FatigueMax > 5.0 {
		return fmt.Errorf("fatigue_max must be between 0.0 and 5.0 (got %.3f)", r.FatigueMax)
	}
	return nil
}

// DefaultRecommenderConfig returns a valid baseline config initialized with fallback values.
func DefaultRecommenderConfig(hybridAlpha float32) RecommenderConfig {
	if hybridAlpha <= 0 || hybridAlpha > 1 {
		hybridAlpha = 0.7
	}
	now := time.Now().UTC()
	return RecommenderConfig{
		ID:      "recommender_v1",
		Version: "recommender_v1",
		Status:  ConfigStatusActive,
		Recommendation: RecommenderParams{
			HybridAlpha:            hybridAlpha,
			UcbC:                   0.5,
			UcbGamma:               0.2,
			UcbWarmThreshold:       50,
			StatsRefreshSeconds:    300,
			EngineVersion:          "v2",
			WEmb:                   0.45,
			WAff:                   0.30,
			WPop:                   0.25,
			BetaHistFloor:          0.35,
			AffCatWeight:           0.45,
			AffTokenWeight:         0.35,
			AffPriceWeight:         0.20,
			HalfLifeHours:          72.0,
			FatigueMax:             0.50,
			FatigueK:               0.40,
			ExploreRatio:           0.20,
			MaxConsecutiveCategory: 2,
		},
		Feed: FeedParams{
			PostGap: 4,
		},
		CreatedAt:    now,
		CreatedBy:    "system",
		UpdatedAt:    now,
		UpdatedBy:    "system",
		ChangeReason: "Initial active configuration baseline",
	}
}

// ── In-Memory Runtime & Server Extensions ─────────────────────────────────────

type recommenderRuntime struct {
	mu            sync.RWMutex
	activeConfig  RecommenderConfig
	activeDocSync string // holds config_id from recommender_settings/active
}

// Default embedded weights bundle (matching assets/weights_config.json) used as fallback for GET /config/weights.
const defaultFlutterWeightsJSON = `{
  "manifest": {
    "version": "heuristic_v1",
    "weights_version": "heuristic_v1",
    "trained_on": "handcrafted_legacy_heuristics",
    "trained_at": "2026-09-18T00:00:00Z",
    "git_sha": "heuristic_v1"
  },
  "values": {
    "view": 0.03,
    "dwell_per_second": 0.12,
    "dwell_seconds_cap": 6.0,
    "like": 1.0,
    "comment": 0.20,
    "share": 1.30,
    "bookmark": 1.60,
    "click_out": 2.20,
    "skip": -0.80,
    "category_saturation_cap": 5,
    "half_life_hours": 72.0,
    "description_token_weight": 0.4,
    "blend_category_weight": 0.40,
    "blend_token_weight": 0.30,
    "blend_product_weight": 0.10,
    "blend_price_weight": 0.20,
    "fatigue_max": 0.50,
    "fatigue_k": 0.40,
    "exploit_baseline": 0.52,
    "exploit_range": 0.18,
    "similarity_name_term_weight": 2.0,
    "similarity_desc_term_weight": 1.0,
    "similarity_top_k": 12,
    "similarity_category_boost": 0.10,
    "similarity_min_score": 0.05,
    "page_size": 10,
    "explore_per_page": 3,
    "sampling_temperature": 0.30,
    "thompson_monte_carlo_k": 200,
    "injection_window_seconds": 60,
    "injection_k": 3,
    "injection_min_score": 0.15,
    "injection_cooldown_slides": 10,
    "emergency_refill_threshold": 2,
    "batch_size": 10,
    "manual_batch_size": 200,
    "search_horizon": 5000,
    "eager_catalog_concurrency": 3,
    "pagination_lookahead": 5,
    "prefetch_ahead": 10,
    "dwell_capture_min_seconds": 0.05,
    "search_substring_weight": 4.0,
    "search_token_weight": 1.5,
    "search_substring_token_weight": 0.6,
    "search_fuzzy_max_weight": 1.2,
    "search_trigram_max_weight": 1.5,
    "search_length_penalty": 0.02,
    "search_min_score": 0.10,
    "search_top_k": 50
  }
}`

// GetActiveRecommenderConfig returns a copy of the active in-memory configuration. Thread-safe.
func (srv *Server) GetActiveRecommenderConfig() RecommenderConfig {
	srv.recRuntime.mu.RLock()
	defer srv.recRuntime.mu.RUnlock()
	return srv.recRuntime.activeConfig
}

// SetActiveRecommenderConfig updates the active in-memory configuration.
func (srv *Server) SetActiveRecommenderConfig(cfg RecommenderConfig) {
	srv.recRuntime.mu.Lock()
	defer srv.recRuntime.mu.Unlock()
	srv.recRuntime.activeConfig = cfg
	srv.recRuntime.activeDocSync = cfg.ID
}

// initRecommenderConfig initializes in-memory config from Firestore, creating baseline if absent.
func (srv *Server) initRecommenderConfig(ctx context.Context) {
	fallbackAlpha := float32(0.7)
	if srv.idx != nil && srv.idx.Alpha > 0 && srv.idx.Alpha <= 1 {
		fallbackAlpha = srv.idx.Alpha
	}
	defaultCfg := DefaultRecommenderConfig(fallbackAlpha)
	srv.SetActiveRecommenderConfig(defaultCfg)

	if srv.fb == nil || srv.fb.Firestore == nil {
		log.Printf("RecommenderConfig: Firestore unavailable, running on baseline defaults")
		return
	}

	// 1. Try to read recommender_settings/active
	activeDocRef := srv.fb.Firestore.Collection(recommenderSettingsCollection).Doc(activeSettingDocID)
	snap, err := activeDocRef.Get(ctx)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			// First run: bootstrap active config in Firestore
			log.Printf("RecommenderConfig: No active config doc found. Bootstrapping %s ...", defaultCfg.ID)
			configRef := srv.fb.Firestore.Collection(recommenderConfigsCollection).Doc(defaultCfg.ID)
			if _, err := configRef.Set(ctx, defaultCfg); err != nil {
				log.Printf("WARNING: Failed to write initial recommender config: %v", err)
				return
			}
			activeDoc := ActiveSettingDoc{
				ConfigID:  defaultCfg.ID,
				UpdatedAt: time.Now().UTC(),
			}
			if _, err := activeDocRef.Set(ctx, activeDoc); err != nil {
				log.Printf("WARNING: Failed to write initial recommender active pointer: %v", err)
				return
			}
			log.Printf("RecommenderConfig: Bootstrapped successfully as %s", defaultCfg.ID)
			return
		}
		log.Printf("WARNING: Error reading active recommender setting: %v (using baseline)", err)
		return
	}

	var activeSetting ActiveSettingDoc
	if err := snap.DataTo(&activeSetting); err != nil || activeSetting.ConfigID == "" {
		log.Printf("WARNING: Malformed active recommender setting doc: %v (using baseline)", err)
		return
	}

	// 2. Fetch the target config
	targetDocRef := srv.fb.Firestore.Collection(recommenderConfigsCollection).Doc(activeSetting.ConfigID)
	targetSnap, err := targetDocRef.Get(ctx)
	if err != nil {
		log.Printf("WARNING: Active config %s not found in recommender_configs: %v (using baseline)", activeSetting.ConfigID, err)
		return
	}

	var loadedCfg RecommenderConfig
	if err := targetSnap.DataTo(&loadedCfg); err != nil {
		log.Printf("WARNING: Failed to parse config %s: %v (using baseline)", activeSetting.ConfigID, err)
		return
	}
	loadedCfg.ID = activeSetting.ConfigID

	if err := ValidateRecommenderConfig(&loadedCfg); err != nil {
		log.Printf("WARNING: Config %s in Firestore is invalid: %v (using baseline)", loadedCfg.ID, err)
		return
	}

	srv.SetActiveRecommenderConfig(loadedCfg)
	log.Printf("RecommenderConfig: Active configuration loaded from Firestore [%s, version=%s]", loadedCfg.ID, loadedCfg.Version)
}

// startRecommenderConfigSyncer polls recommender_settings/active periodically (default 30s)
// to ensure convergence across Cloud Run instances without adding Redis.
func (srv *Server) startRecommenderConfigSyncer(interval time.Duration) {
	if srv.fb == nil || srv.fb.Firestore == nil {
		return
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for range ticker.C {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			activeDocRef := srv.fb.Firestore.Collection(recommenderSettingsCollection).Doc(activeSettingDocID)
			snap, err := activeDocRef.Get(ctx)
			if err != nil {
				cancel()
				continue
			}
			var activeSetting ActiveSettingDoc
			if err := snap.DataTo(&activeSetting); err == nil && activeSetting.ConfigID != "" {
				srv.recRuntime.mu.RLock()
				currentID := srv.recRuntime.activeConfig.ID
				srv.recRuntime.mu.RUnlock()

				if activeSetting.ConfigID != currentID {
					// Config changed on another instance! Reload it
					targetDocRef := srv.fb.Firestore.Collection(recommenderConfigsCollection).Doc(activeSetting.ConfigID)
					targetSnap, err := targetDocRef.Get(ctx)
					if err == nil {
						var loadedCfg RecommenderConfig
						if err := targetSnap.DataTo(&loadedCfg); err == nil {
							loadedCfg.ID = activeSetting.ConfigID
							if err := ValidateRecommenderConfig(&loadedCfg); err == nil {
								srv.SetActiveRecommenderConfig(loadedCfg)
								log.Printf("RecommenderConfig: Synced new active config [%s] from remote Firestore", loadedCfg.ID)
							}
						}
					}
				}
			}
			cancel()
		}
	}()
}

// ── Admin Authorization ───────────────────────────────────────────────────────

// isAdmin checks whether a user has administrative privileges.
func (srv *Server) isAdmin(ctx context.Context, uid, email string) bool {
	// 1. Environment allowlist bootstrap (ADMIN_EMAILS / ADMIN_UIDS)
	adminEmails := os.Getenv("ADMIN_EMAILS")
	if adminEmails != "" && email != "" {
		for _, e := range strings.Split(adminEmails, ",") {
			if strings.EqualFold(strings.TrimSpace(e), email) {
				return true
			}
		}
	}
	adminUIDs := os.Getenv("ADMIN_UIDS")
	if adminUIDs != "" && uid != "" {
		for _, u := range strings.Split(adminUIDs, ",") {
			if strings.TrimSpace(u) == uid {
				return true
			}
		}
	}

	// 2. Firestore check in users/{uid} or admin_users/{uid}
	if srv.fb != nil && srv.fb.Firestore != nil && uid != "" {
		// Check admin_users/{uid} collection
		adminDoc, err := srv.fb.Firestore.Collection("admin_users").Doc(uid).Get(ctx)
		if err == nil && adminDoc.Exists() {
			data := adminDoc.Data()
			if active, ok := data["active"].(bool); !ok || active {
				return true
			}
		}

		// Check users/{uid} role / is_admin
		userDoc, err := srv.fb.Firestore.Collection(usersCollection).Doc(uid).Get(ctx)
		if err == nil && userDoc.Exists() {
			data := userDoc.Data()
			if role, ok := data["role"].(string); ok && strings.EqualFold(role, "admin") {
				return true
			}
			if isAdmin, ok := data["is_admin"].(bool); ok && isAdmin {
				return true
			}
			if isAdmin, ok := data["isAdmin"].(bool); ok && isAdmin {
				return true
			}
		}
	}

	return false
}

// applyCORSHeaders sets headers so the Admin Web Panel (Vite/React) can interact cleanly.
func applyCORSHeaders(w http.ResponseWriter) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Admin-Token, X-User-Id")
}

// requireAdmin middleware verifies authentication and checks explicit admin privileges.
func (srv *Server) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		applyCORSHeaders(w)
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		// Check optional X-Admin-Token for CI/scripts/tools
		if srv.adminToken != "" {
			if tok := r.Header.Get("X-Admin-Token"); tok != "" && tok == srv.adminToken {
				ctx := context.WithValue(r.Context(), uidKey, "admin-token-actor")
				ctx = context.WithValue(ctx, emailKey, "admin-token@bemol.com.br")
				next(w, r.WithContext(ctx))
				return
			}
		}

		authHeader := r.Header.Get("Authorization")
		if !strings.HasPrefix(authHeader, "Bearer ") {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "missing Authorization bearer token"})
			return
		}

		if srv.fb == nil || srv.fb.Auth == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "auth service unavailable"})
			return
		}

		token := strings.TrimSpace(authHeader[len("Bearer "):])
		decoded, err := srv.fb.Auth.VerifyIDToken(r.Context(), token)
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid token"})
			return
		}

		uid := decoded.UID
		email, _ := decoded.Claims["email"].(string)

		// Verify explicit admin permission
		if !srv.isAdmin(r.Context(), uid, email) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden: user is not an administrator"})
			return
		}

		ctx := context.WithValue(r.Context(), uidKey, uid)
		ctx = context.WithValue(ctx, emailKey, email)
		next(w, r.WithContext(ctx))
	}
}

// ── Diff & Audit Helpers ──────────────────────────────────────────────────────

func computeConfigDiff(oldCfg, newCfg RecommenderConfig) map[string]interface{} {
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

// ── Public / Client Endpoints ─────────────────────────────────────────────────

// handleConfigWeights serves the 49 Flutter reranking parameters. Supports CORS.
func (srv *Server) handleConfigWeights(w http.ResponseWriter, r *http.Request) {
	applyCORSHeaders(w)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}

	// Try reading active flutter weights config from Firestore if available
	if srv.fb != nil && srv.fb.Firestore != nil {
		activeDocRef := srv.fb.Firestore.Collection(flutterWeightsCollection).Doc("active")
		if snap, err := activeDocRef.Get(r.Context()); err == nil && snap.Exists() {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			json.NewEncoder(w).Encode(snap.Data())
			return
		}
	}

	// Fallback to embedded production weights bundle
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	w.Write([]byte(defaultFlutterWeightsJSON))
}

// handleConfigRecommender serves the active RecommenderConfig (for observability/debug).
func (srv *Server) handleConfigRecommender(w http.ResponseWriter, r *http.Request) {
	applyCORSHeaders(w)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	cfg := srv.GetActiveRecommenderConfig()
	writeJSON(w, http.StatusOK, cfg)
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
		writeJSON(w, http.StatusOK, []RecommenderConfig{srv.GetActiveRecommenderConfig()})
		return
	}

	iter := srv.fb.Firestore.Collection(recommenderConfigsCollection).Documents(r.Context())
	defer iter.Stop()

	var configs []RecommenderConfig
	for {
		doc, err := iter.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		var c RecommenderConfig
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
	var input RecommenderConfig
	if !decodeJSONBody(w, r, &input) {
		return
	}

	if err := ValidateRecommenderConfig(&input); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "validation failed: " + err.Error()})
		return
	}

	actorUID, _ := uidFromContext(r.Context())
	actorEmail := emailFromContext(r.Context())
	now := time.Now().UTC()

	id := input.ID
	if id == "" {
		id = fmt.Sprintf("recommender_v%d", time.Now().Unix())
	}
	input.ID = id
	if input.Version == "" {
		input.Version = id
	}
	input.Status = ConfigStatusDraft // New creations are ALWAYS drafts
	input.CreatedAt = now
	input.CreatedBy = actorEmail
	input.UpdatedAt = now
	input.UpdatedBy = actorEmail

	if srv.fb != nil && srv.fb.Firestore != nil {
		docRef := srv.fb.Firestore.Collection(recommenderConfigsCollection).Doc(id)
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
		active := srv.GetActiveRecommenderConfig()
		if active.ID == id {
			writeJSON(w, http.StatusOK, active)
			return
		}
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "config not found"})
		return
	}

	doc, err := srv.fb.Firestore.Collection(recommenderConfigsCollection).Doc(id).Get(r.Context())
	if err != nil {
		if status.Code(err) == codes.NotFound {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "config not found"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	var cfg RecommenderConfig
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

	docRef := srv.fb.Firestore.Collection(recommenderConfigsCollection).Doc(id)
	snap, err := docRef.Get(r.Context())
	if err != nil {
		if status.Code(err) == codes.NotFound {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "config not found"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	var existing RecommenderConfig
	if err := snap.DataTo(&existing); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to parse existing config"})
		return
	}

	// Active configs CANNOT be edited directly! Must duplicate to a draft first.
	if existing.Status == ConfigStatusActive {
		writeJSON(w, http.StatusConflict, map[string]string{
			"error": "cannot edit active configuration directly. Create or duplicate as a draft first.",
		})
		return
	}

	var input RecommenderConfig
	if !decodeJSONBody(w, r, &input) {
		return
	}

	if err := ValidateRecommenderConfig(&input); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "validation failed: " + err.Error()})
		return
	}

	actorUID, _ := uidFromContext(r.Context())
	actorEmail := emailFromContext(r.Context())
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

	targetRef := srv.fb.Firestore.Collection(recommenderConfigsCollection).Doc(targetID)
	targetSnap, err := targetRef.Get(r.Context())
	if err != nil {
		if status.Code(err) == codes.NotFound {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "target config not found"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	var targetCfg RecommenderConfig
	if err := targetSnap.DataTo(&targetCfg); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to parse target config"})
		return
	}
	targetCfg.ID = targetID

	if err := ValidateRecommenderConfig(&targetCfg); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "cannot activate invalid config: " + err.Error()})
		return
	}

	actorUID, _ := uidFromContext(r.Context())
	actorEmail := emailFromContext(r.Context())
	now := time.Now().UTC()

	// Find and archive previously active config
	currentActive := srv.GetActiveRecommenderConfig()
	previousID := currentActive.ID

	if previousID != "" && previousID != targetID {
		prevRef := srv.fb.Firestore.Collection(recommenderConfigsCollection).Doc(previousID)
		_, _ = prevRef.Update(r.Context(), []firestore.Update{
			{Path: "status", Value: ConfigStatusArchived},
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
	targetCfg.Status = ConfigStatusActive
	targetCfg.UpdatedAt = now
	targetCfg.UpdatedBy = actorEmail
	targetCfg.ChangeReason = reason

	if _, err := targetRef.Set(r.Context(), targetCfg); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to update config status: " + err.Error()})
		return
	}

	// Update pointer in recommender_settings/active
	activeSetting := ActiveSettingDoc{
		ConfigID:  targetID,
		UpdatedAt: now,
	}
	activeRef := srv.fb.Firestore.Collection(recommenderSettingsCollection).Doc(activeSettingDocID)
	if _, err := activeRef.Set(r.Context(), activeSetting); err != nil {
		log.Printf("WARNING: Failed to update recommender_settings/active pointer: %v", err)
	}

	// Instantly update in-memory runtime cache
	srv.SetActiveRecommenderConfig(targetCfg)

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

	targetRef := srv.fb.Firestore.Collection(recommenderConfigsCollection).Doc(targetID)
	targetSnap, err := targetRef.Get(r.Context())
	if err != nil {
		if status.Code(err) == codes.NotFound {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "rollback target config not found"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	var targetCfg RecommenderConfig
	if err := targetSnap.DataTo(&targetCfg); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to parse rollback target config"})
		return
	}
	targetCfg.ID = targetID

	if err := ValidateRecommenderConfig(&targetCfg); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "cannot rollback to invalid config: " + err.Error()})
		return
	}

	actorUID, _ := uidFromContext(r.Context())
	actorEmail := emailFromContext(r.Context())
	now := time.Now().UTC()

	currentActive := srv.GetActiveRecommenderConfig()
	previousID := currentActive.ID

	if previousID != "" && previousID != targetID {
		prevRef := srv.fb.Firestore.Collection(recommenderConfigsCollection).Doc(previousID)
		_, _ = prevRef.Update(r.Context(), []firestore.Update{
			{Path: "status", Value: ConfigStatusArchived},
			{Path: "updated_at", Value: now},
			{Path: "updated_by", Value: actorEmail},
		})
	}

	reason := req.ChangeReason
	if reason == "" {
		reason = fmt.Sprintf("Rollback to %s by admin %s", targetID, actorEmail)
	}

	targetCfg.Status = ConfigStatusActive
	targetCfg.UpdatedAt = now
	targetCfg.UpdatedBy = actorEmail
	targetCfg.ChangeReason = reason

	if _, err := targetRef.Set(r.Context(), targetCfg); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	activeSetting := ActiveSettingDoc{
		ConfigID:  targetID,
		UpdatedAt: now,
	}
	activeRef := srv.fb.Firestore.Collection(recommenderSettingsCollection).Doc(activeSettingDocID)
	_, _ = activeRef.Set(r.Context(), activeSetting)

	srv.SetActiveRecommenderConfig(targetCfg)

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
		srv.handleConfigWeights(w, r)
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
		actorUID, _ := uidFromContext(r.Context())
		actorEmail := emailFromContext(r.Context())
		now := time.Now().UTC()
		payload["updated_at"] = now
		payload["updated_by"] = actorEmail

		activeRef := srv.fb.Firestore.Collection(flutterWeightsCollection).Doc("active")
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
