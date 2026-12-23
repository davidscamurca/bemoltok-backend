package ranker

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	ConfigsCollection  = "recommender_configs"
	SettingsCollection = "recommender_settings"
	ActiveSettingDocID            = "active"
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

func (p RecommenderParams) NormalizedV2() RecommenderParams {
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

func ValidateConfig(cfg *RecommenderConfig) error {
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

// DefaultConfig returns a valid baseline config initialized with fallback values.
func DefaultConfig(hybridAlpha float32) RecommenderConfig {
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


// ConfigStore manages the active RecommenderConfig in memory and syncs with Firestore.
type ConfigStore struct {
	mu            sync.RWMutex
	activeConfig  RecommenderConfig
	fs            *firestore.Client
	fallbackAlpha float32
}

// NewConfigStore returns a ConfigStore pre-populated with DefaultConfig(fallbackAlpha).
func NewConfigStore(fs *firestore.Client, fallbackAlpha float32) *ConfigStore {
	if fallbackAlpha <= 0 || fallbackAlpha > 1 {
		fallbackAlpha = 0.7
	}
	return &ConfigStore{
		fs:            fs,
		fallbackAlpha: fallbackAlpha,
		activeConfig:  DefaultConfig(fallbackAlpha),
	}
}

func (cs *ConfigStore) GetActive() RecommenderConfig {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	return cs.activeConfig
}

// SetActiveRecommenderConfig updates the active in-memory configuration.
func (cs *ConfigStore) SetActive(cfg RecommenderConfig) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	cs.activeConfig = cfg
}

// initRecommenderConfig initializes in-memory config from Firestore, creating baseline if absent.
func (cs *ConfigStore) Init(ctx context.Context) {
	fallbackAlpha := cs.fallbackAlpha
	if fallbackAlpha <= 0 || fallbackAlpha > 1 {
		fallbackAlpha = 0.7
	}
	defaultCfg := DefaultConfig(fallbackAlpha)
	cs.SetActive(defaultCfg)

	if cs.fs == nil {
		log.Printf("RecommenderConfig: Firestore unavailable, running on baseline defaults")
		return
	}

	// 1. Try to read recommender_settings/active
	activeDocRef := cs.fs.Collection(SettingsCollection).Doc(ActiveSettingDocID)
	snap, err := activeDocRef.Get(ctx)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			// First run: bootstrap active config in Firestore
			log.Printf("RecommenderConfig: No active config doc found. Bootstrapping %s ...", defaultCfg.ID)
			configRef := cs.fs.Collection(ConfigsCollection).Doc(defaultCfg.ID)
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
	targetDocRef := cs.fs.Collection(ConfigsCollection).Doc(activeSetting.ConfigID)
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

	if err := ValidateConfig(&loadedCfg); err != nil {
		log.Printf("WARNING: Config %s in Firestore is invalid: %v (using baseline)", loadedCfg.ID, err)
		return
	}

	cs.SetActive(loadedCfg)
	log.Printf("RecommenderConfig: Active configuration loaded from Firestore [%s, version=%s]", loadedCfg.ID, loadedCfg.Version)
}

// startRecommenderConfigSyncer polls recommender_settings/active periodically (default 30s)
// to ensure convergence across Cloud Run instances without adding Redis.
func (cs *ConfigStore) StartSyncer(interval time.Duration) {
	if cs.fs == nil {
		return
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for range ticker.C {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			activeDocRef := cs.fs.Collection(SettingsCollection).Doc(ActiveSettingDocID)
			snap, err := activeDocRef.Get(ctx)
			if err != nil {
				cancel()
				continue
			}
			var activeSetting ActiveSettingDoc
			if err := snap.DataTo(&activeSetting); err == nil && activeSetting.ConfigID != "" {
				cs.mu.RLock()
				currentID := cs.activeConfig.ID
				cs.mu.RUnlock()

				if activeSetting.ConfigID != currentID {
					// Config changed on another instance! Reload it
					targetDocRef := cs.fs.Collection(ConfigsCollection).Doc(activeSetting.ConfigID)
					targetSnap, err := targetDocRef.Get(ctx)
					if err == nil {
						var loadedCfg RecommenderConfig
						if err := targetSnap.DataTo(&loadedCfg); err == nil {
							loadedCfg.ID = activeSetting.ConfigID
							if err := ValidateConfig(&loadedCfg); err == nil {
								cs.SetActive(loadedCfg)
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

// applyCORSHeaders sets headers so the Admin Web Panel (Vite/React) can interact cleanly.
