package main

import (
	"context"
	"crypto/subtle"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/bemol/bmltok-api/internal/auth"
	"github.com/bemol/bmltok-api/internal/besearch"
	"github.com/bemol/bmltok-api/internal/catalog"
	"github.com/bemol/bmltok-api/internal/httpx"
	"github.com/bemol/bmltok-api/internal/media"
	"github.com/bemol/bmltok-api/internal/merchandising"
	"github.com/bemol/bmltok-api/internal/profile"
	"cloud.google.com/go/firestore"
	"github.com/bemol/bmltok-api/internal/social"
	"github.com/bemol/bmltok-api/internal/events"
	"github.com/bemol/bmltok-api/internal/ranker"
	"github.com/bemol/bmltok-api/internal/feed"
)

// ── Constants ─────────────────────────────────────────────────────────────────

const (
	ucbC             = float32(0.5)
	ucbGamma         = float32(0.2) // weight of UCB boost in final score
	ucbWarmThreshold = int64(50)    // products with >= 50 impressions are "warm"
	statsRefreshRate = 5 * time.Minute
	defaultK         = 10
	maxK             = 200

	maxRequestBody    = httpx.MaxRequestBody // 1 MiB cap on any request body
)

// ── Types ─────────────────────────────────────────────────────────────────────

// Recommendation is one item in the ranked feed returned to the Flutter app.
type Recommendation struct {
	Rank       int      `json:"rank"`
	ProductID  string   `json:"product_id"`
	Name       string   `json:"name"`
	Score      float64  `json:"score"`
	Price      *float64 `json:"price,omitempty"`
	Category   string   `json:"category,omitempty"`
	IsNew      bool     `json:"is_new"`
	Propensity float64  `json:"propensity"`
}

type RecommendResponse struct {
	ClientID        string           `json:"client_id"`
	Recommendations []Recommendation `json:"recommendations"`
	LatencyMs       float64          `json:"latency_ms"`
}

type SimilarResponse struct {
	ProductID string           `json:"product_id"`
	Similar   []Recommendation `json:"similar"`
	LatencyMs float64          `json:"latency_ms"`
}

// HealthResponse is intentionally minimal for a public endpoint: it omits the
// client/product counts and directory size to avoid leaking the base size.
type HealthResponse struct {
	Status             string `json:"status"`
	StatsAge           string `json:"stats_age,omitempty"`
	FirestoreConnected bool   `json:"firestore_connected"`
}

// ── Event ingestion types ─────────────────────────────────────────────────────

// ── Server ────────────────────────────────────────────────────────────────────

type Server struct {
	// Hot-swappable index encapsulated in IndexStore.
	indexStore *catalog.IndexStore

	artifactsDir string

	// Auth / identity (Phase 2).
	fb   *FirebaseClients
	auth *auth.Service

	// adminToken guards /admin/reload. When empty the endpoint is disabled
	// (returns 503) so it is never publicly callable by accident.
	adminToken string

	// accounts encapsulates users/{uid}, avatar URL hydration and clientID cache.
	accounts *profile.AccountStore
	// profileHandler serves /me*, /onboarding/categories.
	profileHandler *profile.Handler

	// media signs GCS V4 URLs for both avatars and UGC posts.
	media *media.Store

	// social powers likes, bookmarks, comments, UGC posts and public profiles.
	social *social.Service
	// events powers /events, /clickout, /trends, /experiments and product_stats loading.
	events *events.Service

	// vtex proxies catalog SKU/search so AppKey/AppToken stay server-side.
	// nil when VTEX_APP_KEY / VTEX_APP_TOKEN are unset (catalog routes → 503).
	vtex            *catalog.VTEXClient
	filterVtexStock bool

	// besearch proxies /besearch/v1/* to Bemol's BeSearch APIM using Entra ID
	// client_credentials OAuth2 + Ocp-Apim-Subscription-Key (all server-side).
	besearch *besearch.Client

	// Remote recommender configuration runtime and cache
	recConfig *ranker.ConfigStore
	// Ranking engine (V1 + V2 + UCB1 stats)
	ranker *ranker.Engine

	// v2 real-time user affinity profiles (RAM LRU + Firestore write-behind)
	profiles *profile.AffinityStore

	// v2 merchandising rules engine (inverted index + pre-compiled vectors)
	merch *merchandising.Engine
}

func (srv *Server) configStore() *ranker.ConfigStore {
	if srv.recConfig != nil {
		return srv.recConfig
	}
	var fsClient *firestore.Client
	if srv.fb != nil {
		fsClient = srv.fb.Firestore
	}
	alpha := float32(0.7)
	if idx := srv.getIndex(); idx != nil && idx.Alpha > 0 && idx.Alpha <= 1 {
		alpha = idx.Alpha
	}
	srv.recConfig = ranker.NewConfigStore(fsClient, alpha)
	return srv.recConfig
}

func (srv *Server) rankerEngine() *ranker.Engine {
	if srv.ranker != nil {
		return srv.ranker
	}
	return ranker.NewEngine(
		srv.indexStore,
		srv.configStore(),
		srv.merch,
		srv.profiles,
		srv.accountStore(),
		srv.vtex,
		srv.eventsService(),
		srv.filterVtexStock,
	)
}

func (srv *Server) eventsService() *events.Service {
	if srv.events != nil {
		return srv.events
	}
	var fsClient *firestore.Client
	if srv.fb != nil {
		fsClient = srv.fb.Firestore
	}
	return events.NewService(fsClient, srv.indexStore, srv.profiles, srv.authService())
}

func (srv *Server) socialService() *social.Service {
	if srv.social != nil {
		return srv.social
	}
	return social.NewService(nil, srv.media, srv.accountStore(), srv.authService())
}

func (srv *Server) accountStore() *profile.AccountStore {
	if srv.accounts != nil {
		return srv.accounts
	}
	return profile.NewAccountStore(nil, srv.media)
}

func (srv *Server) getIndex() *catalog.Index {
	if srv.indexStore == nil {
		return nil
	}
	return srv.indexStore.Get()
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	httpx.WriteJSON(w, status, v)
}

// decodeJSONBody caps the request body at maxRequestBody and decodes it into dst.
// On failure it writes the error response (413 when the body exceeded the cap,
// 400 otherwise) and returns false, so callers just `if !decodeJSONBody(...) { return }`.
func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst interface{}) bool {
	return httpx.DecodeJSONBody(w, r, dst)
}

// ── Handlers ──────────────────────────────────────────────────────────────────

func (srv *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, HealthResponse{
		Status:             "ok",
		StatsAge:           srv.rankerEngine().StatsAge(),
		FirestoreConnected: srv.fb != nil,
	})
}

func (srv *Server) authService() *auth.Service {
	if srv.auth != nil {
		return srv.auth
	}
	return auth.NewService(nil, nil, nil, auth.Config{AdminToken: srv.adminToken})
}

// handleAdminReload hot-swaps the embedding index without restarting the server.
// After loading, UCB scores are recomputed against the new product list using
// the current in-memory stats.
func (srv *Server) handleAdminReload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 405, map[string]string{"error": "method not allowed"})
		return
	}
	// Guard: the endpoint is disabled unless ADMIN_TOKEN is configured, and the
	// caller must present it via X-Admin-Token. Constant-time compare avoids
	// leaking the token via timing.
	if srv.adminToken == "" {
		writeJSON(w, 503, map[string]string{"error": "admin endpoint disabled"})
		return
	}
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Admin-Token")), []byte(srv.adminToken)) != 1 {
		writeJSON(w, 401, map[string]string{"error": "unauthorized"})
		return
	}
	log.Printf("Admin reload requested")
	t0 := time.Now()

	newIdx, err := catalog.LoadIndex(srv.artifactsDir)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "reload failed: " + err.Error()})
		return
	}

	srv.indexStore.Swap(newIdx)
	srv.rankerEngine().RebuildUCB(newIdx)

	if srv.merch != nil {
		srv.merch.BuildIndexes(newIdx)
	}

	elapsed := time.Since(t0)
	log.Printf("Admin reload complete in %v: %d clients, %d products",
		elapsed, len(newIdx.ClientIDs), len(newIdx.ProductIDs))

	writeJSON(w, 200, map[string]string{
		"status":   "ok",
		"elapsed":  elapsed.String(),
		"clients":  strconv.Itoa(len(newIdx.ClientIDs)),
		"products": strconv.Itoa(len(newIdx.ProductIDs)),
	})
}

// ── Main ──────────────────────────────────────────────────────────────────────

func main() {
	artifactsDir := os.Getenv("ARTIFACTS_DIR")
	if artifactsDir == "" {
		artifactsDir = "/data/artifacts"
	}
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	log.Printf("Loading artifacts from %s ...", artifactsDir)
	t0 := time.Now()
	idx, err := catalog.LoadIndex(artifactsDir)
	if err != nil {
		log.Fatalf("Failed to load index: %v", err)
	}
	log.Printf("Loaded in %.1fs", time.Since(t0).Seconds())

	authRequired := os.Getenv("AUTH_REQUIRED") == "true"
	allowedEmailDomain := os.Getenv("ALLOWED_EMAIL_DOMAIN")
	adminToken := os.Getenv("ADMIN_TOKEN")
	dirHMACSecret := os.Getenv("DIRECTORY_HMAC_SECRET")

	srv := &Server{
		indexStore:          catalog.NewIndexStore(idx),
		artifactsDir:        artifactsDir,
		adminToken:      adminToken,
		filterVtexStock: os.Getenv("FILTER_VTEX_STOCK") != "false",
	}
	srv.merch = merchandising.NewEngine(idx)

	// Email→ID_CLIENTE directory (hashed artifact). Optional: absence just
	// disables auto-link. Path defaults to <artifacts>/email_cli.hashed.csv.
	dirPath := os.Getenv("DIRECTORY_FILE")
	if dirPath == "" {
		dirPath = artifactsDir + "/email_cli.hashed.csv"
	}
	var directory map[string]string
	if dir, err := profile.LoadDirectory(dirPath); err != nil {
		log.Printf("WARNING: email directory not loaded (%v) — auto-link disabled", err)
	} else {
		directory = dir
		log.Printf("Email directory loaded: %d entries from %s", len(dir), dirPath)
	}

	// Magic-link / OTP sender (SendGrid). Optional: nil disables email auth endpoints.
	mailer := auth.NewMailerFromEnv()
	if mailer != nil {
		log.Printf("Magic-link sender enabled (from=%s)", mailer.From())
	} else {
		log.Printf("Magic-link sender disabled (SENDGRID_API_KEY unset)")
	}

	// VTEX catalog proxy. Optional: nil disables /catalog/* (503).
	if srv.vtex = catalog.NewVTEXClientFromEnv(); srv.vtex != nil {
		log.Printf("VTEX catalog proxy enabled (host=%s)", srv.vtex.Host())
	} else {
		log.Printf("VTEX catalog proxy disabled (VTEX_APP_KEY/TOKEN unset)")
	}

	// BeSearch APIM proxy (OAuth2 Entra ID + Subscription Key).
	if srv.besearch = besearch.NewClientFromEnv(); srv.besearch != nil {
		log.Printf("BeSearch APIM proxy enabled (base=%s)", srv.besearch.BaseURL())
	} else {
		log.Printf("BeSearch APIM proxy disabled (BESEARCH_* env vars incomplete)")
	}

	// Firebase (Auth + Firestore). Optional in degraded/local mode: when it
	// cannot be initialized the server still serves recommendations, but /me
	// and token verification are unavailable. If AUTH_REQUIRED=true the absence
	// of Firebase is fatal, since no request could authenticate.
	if fb, err := initFirebase(context.Background()); err != nil {
		if authRequired {
			log.Fatalf("Firebase init failed and AUTH_REQUIRED=true: %v", err)
		}
		log.Printf("WARNING: Firebase unavailable (%v) — auth, events and UCB disabled", err)
		srv.auth = auth.NewService(nil, nil, mailer, auth.Config{
			AuthRequired:       authRequired,
			AllowedEmailDomain: allowedEmailDomain,
			AdminToken:         adminToken,
			HMACSecret:         dirHMACSecret,
		})
	} else {
		srv.fb = fb
		srv.auth = auth.NewService(fb.Auth, fb.Firestore, mailer, auth.Config{
			AuthRequired:       authRequired,
			AllowedEmailDomain: allowedEmailDomain,
			AdminToken:         adminToken,
			HMACSecret:         dirHMACSecret,
		})
		log.Printf("Firebase initialized (auth_required=%v, allowed_domain=%q)",
			authRequired, allowedEmailDomain)
		// UCB1 stats are sourced from Firestore (product_stats), maintained
		// inline by handleEvents/handleClickout.
		// Stats refresh starts after ranker Engine is wired below.

		// UGC posts (photos/video). Optional: disabled if the bucket or the URL
		// signer SA cannot be resolved. Signing uses IAM signBlob (no key file),
		// so the runtime SA needs roles/iam.serviceAccountTokenCreator on itself.
		// UGC_SIGNER_SA must be the runtime SA email (used as the V4 GoogleAccessID).
		bucket := httpx.EnvOr("UGC_BUCKET", "bemoltok-dev-ugc")
		signerSA := os.Getenv("UGC_SIGNER_SA")
		if signerSA == "" {
			log.Printf("WARNING: UGC posts disabled (set UGC_SIGNER_SA to the runtime SA email)")
		} else if mediaStore, uerr := media.NewStore(context.Background(), bucket, signerSA); uerr != nil {
			log.Printf("WARNING: UGC posts disabled (%v)", uerr)
		} else {
			srv.media = mediaStore
			log.Printf("UGC posts enabled (bucket=%s, signer=%s)", bucket, signerSA)
		}
	}

	// Recommender remote configuration initialization & Cloud Run background convergence syncer.
	var recFS *firestore.Client
	if srv.fb != nil {
		recFS = srv.fb.Firestore
	}
	srv.recConfig = ranker.NewConfigStore(recFS, idx.Alpha)
	srv.recConfig.Init(context.Background())
	srv.recConfig.StartSyncer(30 * time.Second)

	bgCtx, bgCancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer bgCancel()
	var fsClient *firestore.Client
	if srv.fb != nil {
		fsClient = srv.fb.Firestore
	}
	srv.accounts = profile.NewAccountStore(fsClient, srv.media)
	srv.social = social.NewService(fsClient, srv.media, srv.accounts, srv.authService())
	srv.profiles = profile.NewAffinityStore(fsClient, profile.DefaultMaxCachedUsers)
	srv.events = events.NewService(fsClient, srv.indexStore, srv.profiles, srv.authService())
	srv.ranker = ranker.NewEngine(srv.indexStore, srv.recConfig, srv.merch, srv.profiles, srv.accounts, srv.vtex, srv.events, srv.filterVtexStock)
	if srv.fb != nil {
		srv.ranker.StartStatsRefresh()
	}
	srv.profileHandler = profile.NewHandler(srv.accounts, srv.profiles, srv.indexStore, srv.media, directory, dirHMACSecret)
	if srv.fb != nil {
		srv.profiles.StartDirtyFlushWorker(bgCtx, 10*time.Second)
		if srv.merch != nil {
			srv.merch.StartSync(bgCtx, srv.fb.Firestore)
		}
	}

	mux := srv.routes()

	httpSrv := &http.Server{
		Addr:    ":" + port,
		Handler: mux,
	}
	go func() {
		<-bgCtx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if srv.profiles != nil {
			n := srv.profiles.FlushDirty(shutdownCtx)
			log.Printf("Graceful shutdown: flushed %d dirty user profiles", n)
		}
		if err := httpSrv.Shutdown(shutdownCtx); err != nil {
			log.Printf("HTTP server shutdown error: %v", err)
		}
	}()

	log.Printf("Server listening on :%s", port)
	if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}

func (srv *Server) routes() *http.ServeMux {
	authSvc := srv.authService()
	mux := http.NewServeMux()
	// Public.
	mux.HandleFunc("/health", srv.handleHealth)
	rankerEng := srv.rankerEngine()
	cfgStore := srv.configStore()
	mux.HandleFunc("/similar/", rankerEng.HandleSimilar)
	evSvc := srv.eventsService()
	mux.HandleFunc("/trends", evSvc.HandleTrends)
	mux.HandleFunc("/auth/send-link", authSvc.HandleSendLink)
	mux.HandleFunc("/auth/request-code", authSvc.HandleRequestCode)
	mux.HandleFunc("/auth/verify-code", authSvc.HandleVerifyCode)
	mux.HandleFunc("/admin/auth/request-code", authSvc.HandleAdminRequestCode)
	mux.HandleFunc("/admin/auth/verify-code", authSvc.HandleAdminVerifyCode)
	mux.HandleFunc("/admin/reload", srv.handleAdminReload)

	// Public / Client configuration endpoints.
	mux.HandleFunc("/config/weights", cfgStore.HandleConfigWeights)
	mux.HandleFunc("/config/recommender", cfgStore.HandleConfigRecommender)

	// Admin remote config & audit endpoints (protected by RequireAdmin).
	mux.HandleFunc("/admin/recommender/configs", authSvc.RequireAdmin(srv.handleAdminRecommenderConfigs))
	mux.HandleFunc("/admin/recommender/configs/", authSvc.RequireAdmin(srv.handleAdminRecommenderConfigsSub))
	mux.HandleFunc("/admin/recommender/audit", authSvc.RequireAdmin(srv.handleAdminRecommenderAudit))
	mux.HandleFunc("/admin/weights/configs", authSvc.RequireAdmin(srv.handleAdminWeightsConfigs))
	mux.HandleFunc("/admin/weights/configs/", authSvc.RequireAdmin(srv.handleAdminWeightsConfigsSub))
	mux.HandleFunc("/admin/merchandising/rules", authSvc.RequireAdmin(srv.handleAdminMerchandisingRules))
	mux.HandleFunc("/admin/merchandising/rules/", authSvc.RequireAdmin(srv.handleAdminMerchandisingRulesSub))
	mux.HandleFunc("/admin/merchandising/preview", authSvc.RequireAdmin(srv.handleAdminMerchandisingPreview))
	mux.HandleFunc("/admin/metrics/pilot", authSvc.RequireAdmin(srv.handleAdminPilotMetrics))
	mux.HandleFunc("/admin/mock-posts", authSvc.RequireAdmin(srv.handleAdminMockPosts))
	mux.HandleFunc("/admin/mock-posts/", authSvc.RequireAdmin(srv.handleAdminMockPostsSub))
	mux.HandleFunc("/admin/diagnostics/integrations", authSvc.RequireAdmin(srv.handleAdminDiagnosticsIntegrations))
	mux.HandleFunc("/admin/diagnostics/besearch-probe", authSvc.RequireAdmin(srv.handleAdminBesearchProbe))

	// Identity-aware routes. authSvc.Middleware verifies a Bearer token when present
	// and, while authRequired=false, lets legacy (X-User-Id / path) requests pass.
	feedHandler := feed.NewHandler(rankerEng, cfgStore, srv.socialService(), srv.accountStore(), srv.indexStore, srv.vtex, srv.filterVtexStock)
	mux.HandleFunc("/feed", authSvc.Middleware(feedHandler.HandleFeed))
	mux.HandleFunc("/recommend/", authSvc.Middleware(rankerEng.HandleRecommend)) // legacy /recommend/{id}
	mux.HandleFunc("/recommend", authSvc.Middleware(rankerEng.HandleRecommend))  // new token flow
	mux.HandleFunc("/events", authSvc.Middleware(evSvc.HandleEvents))
	mux.HandleFunc("/clickout", authSvc.Middleware(evSvc.HandleClickout))
	mux.HandleFunc("/experiments", authSvc.Middleware(evSvc.HandleExperiments))

	// Auth-only.
	profHandler := srv.profileHandler
	if profHandler == nil {
		profHandler = profile.NewHandler(srv.accountStore(), srv.profiles, srv.indexStore, srv.media, nil, "")
	}
	mux.HandleFunc("/me", authSvc.Middleware(profHandler.HandleMe))
	mux.HandleFunc("/me/profile", authSvc.Middleware(profHandler.HandleUpdateProfile))
	mux.HandleFunc("/me/avatar-upload-url", authSvc.Middleware(profHandler.HandleAvatarUploadURL))
	mux.HandleFunc("/me/client-id", authSvc.Middleware(profHandler.HandleSetClientID))
	mux.HandleFunc("/me/interests", authSvc.Middleware(profHandler.HandleSetInterests))
	mux.HandleFunc("/onboarding/categories", authSvc.Middleware(profHandler.HandleOnboardingCategories))
	socSvc := srv.socialService()
	mux.HandleFunc("/me/likes", authSvc.Middleware(socSvc.HandleMeLikes))
	mux.HandleFunc("/me/likes/", authSvc.Middleware(socSvc.HandleMeLikes))
	mux.HandleFunc("/me/bookmarks", authSvc.Middleware(socSvc.HandleMeBookmarks))
	mux.HandleFunc("/me/bookmarks/", authSvc.Middleware(socSvc.HandleMeBookmarks))
	mux.HandleFunc("/products/", authSvc.Middleware(socSvc.HandleProductComments))

	// UGC posts (auth-only). /posts: POST creates + GET lists own; the subpath
	// handles POST /posts/{id}/complete.
	mux.HandleFunc("/posts", authSvc.Middleware(socSvc.HandlePosts))
	mux.HandleFunc("/posts/", authSvc.Middleware(socSvc.HandlePostsSub))

	// VTEX catalog proxy (auth-only). Keys stay on the BFF; the app uses Bearer.
	catHandler := catalog.NewHandler(srv.vtex)
	mux.HandleFunc("/catalog/products/batch", authSvc.Middleware(catHandler.HandleProductsBatch))
	mux.HandleFunc("/catalog/sku/", authSvc.Middleware(catHandler.HandleSKU))
	mux.HandleFunc("/catalog/search", authSvc.Middleware(catHandler.HandleSearch))

	// BeSearch APIM proxy (auth-only). Entra ID + APIM keys stay on the BFF.
	mux.HandleFunc("/besearch/v1/", authSvc.Middleware(srv.besearch.HandleProxy))

	// Public user profiles (auth-only).
	mux.HandleFunc("/users/", authSvc.Middleware(socSvc.HandleUsersSub))

	return mux
}

