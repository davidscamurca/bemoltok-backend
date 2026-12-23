package main

import (
	"net/http"

	"github.com/bemol/bmltok-api/internal/admin"
	"github.com/bemol/bmltok-api/internal/auth"
	"github.com/bemol/bmltok-api/internal/besearch"
	"github.com/bemol/bmltok-api/internal/catalog"
	"github.com/bemol/bmltok-api/internal/events"
	"github.com/bemol/bmltok-api/internal/feed"
	"github.com/bemol/bmltok-api/internal/httpx"
	"github.com/bemol/bmltok-api/internal/profile"
	"github.com/bemol/bmltok-api/internal/ranker"
	"github.com/bemol/bmltok-api/internal/social"
)

type routeDeps struct {
	authSvc            *auth.Service
	rankerEng          *ranker.Engine
	cfgStore           *ranker.ConfigStore
	eventsSvc          *events.Service
	socialSvc          *social.Service
	profileHandler     *profile.Handler
	feedHandler        *feed.Handler
	catalogHandler     *catalog.Handler
	besearchCli        *besearch.Client
	adminHandler       *admin.Handler
	firestoreConnected bool
}

func buildMux(deps routeDeps) http.Handler {
	authSvc := deps.authSvc
	mux := http.NewServeMux()

	// Public.
	mux.HandleFunc("/health", newHealthHandler(deps.rankerEng, deps.firestoreConnected))
	mux.HandleFunc("/similar/", deps.rankerEng.HandleSimilar)
	mux.HandleFunc("/trends", deps.eventsSvc.HandleTrends)
	mux.HandleFunc("/auth/send-link", authSvc.HandleSendLink)
	mux.HandleFunc("/auth/request-code", authSvc.HandleRequestCode)
	mux.HandleFunc("/auth/verify-code", authSvc.HandleVerifyCode)
	mux.HandleFunc("/admin/auth/request-code", authSvc.HandleAdminRequestCode)
	mux.HandleFunc("/admin/auth/verify-code", authSvc.HandleAdminVerifyCode)
	mux.HandleFunc("/admin/reload", deps.adminHandler.HandleReload)

	// Public / Client configuration endpoints.
	mux.HandleFunc("/config/weights", deps.cfgStore.HandleConfigWeights)
	mux.HandleFunc("/config/recommender", deps.cfgStore.HandleConfigRecommender)

	// Admin remote config & audit endpoints (protected by RequireAdmin).
	mux.HandleFunc("/admin/recommender/configs", authSvc.RequireAdmin(deps.adminHandler.HandleRecommenderConfigs))
	mux.HandleFunc("/admin/recommender/configs/", authSvc.RequireAdmin(deps.adminHandler.HandleRecommenderConfigsSub))
	mux.HandleFunc("/admin/recommender/audit", authSvc.RequireAdmin(deps.adminHandler.HandleRecommenderAudit))
	mux.HandleFunc("/admin/weights/configs", authSvc.RequireAdmin(deps.adminHandler.HandleWeightsConfigs))
	mux.HandleFunc("/admin/weights/configs/", authSvc.RequireAdmin(deps.adminHandler.HandleWeightsConfigsSub))
	mux.HandleFunc("/admin/merchandising/rules", authSvc.RequireAdmin(deps.adminHandler.HandleMerchandisingRules))
	mux.HandleFunc("/admin/merchandising/rules/", authSvc.RequireAdmin(deps.adminHandler.HandleMerchandisingRulesSub))
	mux.HandleFunc("/admin/merchandising/preview", authSvc.RequireAdmin(deps.adminHandler.HandleMerchandisingPreview))
	mux.HandleFunc("/admin/metrics/pilot", authSvc.RequireAdmin(deps.adminHandler.HandlePilotMetrics))
	mux.HandleFunc("/admin/mock-posts", authSvc.RequireAdmin(deps.adminHandler.HandleMockPosts))
	mux.HandleFunc("/admin/mock-posts/", authSvc.RequireAdmin(deps.adminHandler.HandleMockPostsSub))
	mux.HandleFunc("/admin/diagnostics/integrations", authSvc.RequireAdmin(deps.adminHandler.HandleDiagnosticsIntegrations))
	mux.HandleFunc("/admin/diagnostics/besearch-probe", authSvc.RequireAdmin(deps.adminHandler.HandleBesearchProbe))

	// Identity-aware routes. authSvc.Middleware verifies a Bearer token when present
	// and, while authRequired=false, lets legacy (X-User-Id / path) requests pass.
	mux.HandleFunc("/feed", authSvc.Middleware(deps.feedHandler.HandleFeed))
	mux.HandleFunc("/recommend/", authSvc.Middleware(deps.rankerEng.HandleRecommend)) // legacy /recommend/{id}
	mux.HandleFunc("/recommend", authSvc.Middleware(deps.rankerEng.HandleRecommend))  // new token flow
	mux.HandleFunc("/events", authSvc.Middleware(deps.eventsSvc.HandleEvents))
	mux.HandleFunc("/clickout", authSvc.Middleware(deps.eventsSvc.HandleClickout))
	mux.HandleFunc("/experiments", authSvc.Middleware(deps.eventsSvc.HandleExperiments))

	// Auth-only.
	mux.HandleFunc("/me", authSvc.Middleware(deps.profileHandler.HandleMe))
	mux.HandleFunc("/me/profile", authSvc.Middleware(deps.profileHandler.HandleUpdateProfile))
	mux.HandleFunc("/me/avatar-upload-url", authSvc.Middleware(deps.profileHandler.HandleAvatarUploadURL))
	mux.HandleFunc("/me/client-id", authSvc.Middleware(deps.profileHandler.HandleSetClientID))
	mux.HandleFunc("/me/interests", authSvc.Middleware(deps.profileHandler.HandleSetInterests))
	mux.HandleFunc("/onboarding/categories", authSvc.Middleware(deps.profileHandler.HandleOnboardingCategories))
	mux.HandleFunc("/me/likes", authSvc.Middleware(deps.socialSvc.HandleMeLikes))
	mux.HandleFunc("/me/likes/", authSvc.Middleware(deps.socialSvc.HandleMeLikes))
	mux.HandleFunc("/me/bookmarks", authSvc.Middleware(deps.socialSvc.HandleMeBookmarks))
	mux.HandleFunc("/me/bookmarks/", authSvc.Middleware(deps.socialSvc.HandleMeBookmarks))
	mux.HandleFunc("/products/", authSvc.Middleware(deps.socialSvc.HandleProductComments))

	// UGC posts (auth-only). /posts: POST creates + GET lists own; the subpath
	// handles POST /posts/{id}/complete.
	mux.HandleFunc("/posts", authSvc.Middleware(deps.socialSvc.HandlePosts))
	mux.HandleFunc("/posts/", authSvc.Middleware(deps.socialSvc.HandlePostsSub))

	// VTEX catalog proxy (auth-only). Keys stay on the BFF; the app uses Bearer.
	mux.HandleFunc("/catalog/products/batch", authSvc.Middleware(deps.catalogHandler.HandleProductsBatch))
	mux.HandleFunc("/catalog/sku/", authSvc.Middleware(deps.catalogHandler.HandleSKU))
	mux.HandleFunc("/catalog/search", authSvc.Middleware(deps.catalogHandler.HandleSearch))

	// BeSearch APIM proxy (auth-only). Entra ID + APIM keys stay on the BFF.
	mux.HandleFunc("/besearch/v1/", authSvc.Middleware(deps.besearchCli.HandleProxy))

	// Public user profiles (auth-only).
	mux.HandleFunc("/users/", authSvc.Middleware(deps.socialSvc.HandleUsersSub))

	return httpx.SecurityHeaders(mux)
}
