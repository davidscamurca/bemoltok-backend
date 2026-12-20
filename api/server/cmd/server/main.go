package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"cloud.google.com/go/firestore"

	"github.com/bemol/bmltok-api/internal/admin"
	"github.com/bemol/bmltok-api/internal/auth"
	"github.com/bemol/bmltok-api/internal/besearch"
	"github.com/bemol/bmltok-api/internal/catalog"
	"github.com/bemol/bmltok-api/internal/events"
	"github.com/bemol/bmltok-api/internal/feed"
	"github.com/bemol/bmltok-api/internal/httpx"
	"github.com/bemol/bmltok-api/internal/media"
	"github.com/bemol/bmltok-api/internal/merchandising"
	"github.com/bemol/bmltok-api/internal/profile"
	"github.com/bemol/bmltok-api/internal/ranker"
	"github.com/bemol/bmltok-api/internal/social"
)

func main() {
	cfg := LoadEnvConfig()
	httpx.SetTrustedProxyHops(cfg.TrustedProxyHops)

	log.Printf("Loading artifacts from %s ...", cfg.ArtifactsDir)
	t0 := time.Now()
	idx, err := catalog.LoadIndex(cfg.ArtifactsDir)
	if err != nil {
		log.Fatalf("Failed to load index: %v", err)
	}
	log.Printf("Loaded in %.1fs", time.Since(t0).Seconds())

	indexStore := catalog.NewIndexStore(idx)
	merchEng := merchandising.NewEngine(idx)

	// Email→ID_CLIENTE directory (hashed artifact). Optional: absence just
	// disables auto-link. Path defaults to <artifacts>/email_cli.hashed.csv.
	var directory map[string]string
	if dir, err := profile.LoadDirectory(cfg.DirectoryFile); err != nil {
		log.Printf("WARNING: email directory not loaded (%v) — auto-link disabled", err)
	} else {
		directory = dir
		log.Printf("Email directory loaded: %d entries from %s", len(dir), cfg.DirectoryFile)
	}

	// Magic-link / OTP sender (SendGrid). Optional: nil disables email auth endpoints.
	mailer := auth.NewMailerFromEnv()
	if mailer != nil {
		log.Printf("Magic-link sender enabled (from=%s)", mailer.From())
	} else {
		log.Printf("Magic-link sender disabled (SENDGRID_API_KEY unset)")
	}

	// VTEX catalog proxy. Optional: nil disables /catalog/* (503).
	vtexCli := catalog.NewVTEXClientFromEnv()
	if vtexCli != nil {
		log.Printf("VTEX catalog proxy enabled (host=%s)", vtexCli.Host())
	} else {
		log.Printf("VTEX catalog proxy disabled (VTEX_APP_KEY/TOKEN unset)")
	}

	// BeSearch APIM proxy (OAuth2 Entra ID + Subscription Key).
	besearchCli := besearch.NewClientFromEnv()
	if besearchCli != nil {
		log.Printf("BeSearch APIM proxy enabled (base=%s)", besearchCli.BaseURL())
	} else {
		log.Printf("BeSearch APIM proxy disabled (BESEARCH_* env vars incomplete)")
	}

	// Firebase (Auth + Firestore). Optional in degraded/local mode: when it
	// cannot be initialized the server still serves recommendations, but /me
	// and token verification are unavailable. If AUTH_REQUIRED=true the absence
	// of Firebase is fatal, since no request could authenticate.
	var (
		fb         *FirebaseClients
		fsClient   *firestore.Client
		authSvc    *auth.Service
		mediaStore *media.Store
	)
	authCfg := auth.Config{
		AuthRequired:        cfg.AuthRequired,
		AllowedEmailDomain:  cfg.AllowedEmailDomain,
		AdminToken:          cfg.AdminToken,
		HMACSecret:          cfg.DirectoryHMACSecret,
		AdminAllowedOrigins: cfg.AdminAllowedOrigins,
		AllowLocalhostCORS:  cfg.AllowLocalhostCORS,
	}
	if fbInit, err := initFirebase(context.Background()); err != nil {
		if cfg.AuthRequired {
			log.Fatalf("Firebase init failed and AUTH_REQUIRED=true: %v", err)
		}
		log.Printf("WARNING: Firebase unavailable (%v) — auth, events and UCB disabled", err)
		authSvc = auth.NewService(nil, nil, mailer, authCfg)
	} else {
		fb = fbInit
		fsClient = fb.Firestore
		authSvc = auth.NewService(fb.Auth, fb.Firestore, mailer, authCfg)
		log.Printf("Firebase initialized (auth_required=%v, allowed_domain=%q)",
			cfg.AuthRequired, cfg.AllowedEmailDomain)

		// UGC posts (photos/video). Optional: disabled if the bucket or the URL
		// signer SA cannot be resolved. Signing uses IAM signBlob (no key file),
		// so the runtime SA needs roles/iam.serviceAccountTokenCreator on itself.
		// UGC_SIGNER_SA must be the runtime SA email (used as the V4 GoogleAccessID).
		if cfg.UGCSignerSA == "" {
			log.Printf("WARNING: UGC posts disabled (set UGC_SIGNER_SA to the runtime SA email)")
		} else if ms, uerr := media.NewStore(context.Background(), cfg.UGCBucket, cfg.UGCSignerSA); uerr != nil {
			log.Printf("WARNING: UGC posts disabled (%v)", uerr)
		} else {
			mediaStore = ms
			log.Printf("UGC posts enabled (bucket=%s, signer=%s)", cfg.UGCBucket, cfg.UGCSignerSA)
		}
	}

	// Recommender remote configuration initialization & Cloud Run background convergence syncer.
	cfgStore := ranker.NewConfigStore(fsClient, idx.Alpha)
	cfgStore.Init(context.Background())
	cfgStore.StartSyncer(30 * time.Second)

	bgCtx, bgCancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer bgCancel()

	accounts := profile.NewAccountStore(fsClient, mediaStore)
	socialSvc := social.NewService(fsClient, mediaStore, accounts, authSvc)
	affinity := profile.NewAffinityStore(fsClient, profile.DefaultMaxCachedUsers)
	eventsSvc := events.NewService(fsClient, indexStore, affinity, authSvc)
	rankerEng := ranker.NewEngine(indexStore, cfgStore, merchEng, affinity, accounts, vtexCli, eventsSvc, cfg.FilterVTEXStock)
	rankerEng.SetAuthPolicy(authSvc, cfg.AllowSelfDeclaredClientID)
	if fb != nil {
		rankerEng.StartStatsRefresh()
	}
	profileHandler := profile.NewHandler(accounts, affinity, indexStore, mediaStore, directory, cfg.DirectoryHMACSecret)
	profileHandler.SetClientIDPolicy(authSvc, cfg.AllowSelfDeclaredClientID)
	feedHandler := feed.NewHandler(rankerEng, cfgStore, socialSvc, accounts, indexStore, vtexCli, cfg.FilterVTEXStock)
	catalogHandler := catalog.NewHandler(vtexCli)
	adminHandler := admin.NewHandler(
		fsClient,
		cfg.ArtifactsDir,
		cfg.AdminToken,
		indexStore,
		vtexCli,
		cfg.FilterVTEXStock,
		besearchCli,
		affinity,
		rankerEng,
		cfgStore,
		merchEng,
	)

	if fb != nil {
		affinity.StartDirtyFlushWorker(bgCtx, 10*time.Second)
		merchEng.StartSync(bgCtx, fb.Firestore)
	}

	mux := buildMux(routeDeps{
		authSvc:            authSvc,
		rankerEng:          rankerEng,
		cfgStore:           cfgStore,
		eventsSvc:          eventsSvc,
		socialSvc:          socialSvc,
		profileHandler:     profileHandler,
		feedHandler:        feedHandler,
		catalogHandler:     catalogHandler,
		besearchCli:        besearchCli,
		adminHandler:       adminHandler,
		firestoreConnected: fb != nil,
	})

	httpSrv := &http.Server{
		Addr:    ":" + cfg.Port,
		Handler: mux,
	}
	go func() {
		<-bgCtx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		n := affinity.FlushDirty(shutdownCtx)
		log.Printf("Graceful shutdown: flushed %d dirty user profiles", n)
		if err := httpSrv.Shutdown(shutdownCtx); err != nil {
			log.Printf("HTTP server shutdown error: %v", err)
		}
	}()

	log.Printf("Server listening on :%s", cfg.Port)
	if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
