package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/bemol/bmltok-api/internal/auth"
	"github.com/bemol/bmltok-api/internal/httpx"
)

const (
	besearchMaxImageBytes   = 10 << 20 // 10 MiB (APIM / BeSearch limit)
	besearchMaxEventBytes   = 256 << 10
	besearchTokenMargin     = 2 * time.Minute
	besearchCBThreshold     = 5
	besearchCBCooldown      = 30 * time.Second
	besearchTextRatePerMin  = 60
	besearchImageRatePerMin = 15
	besearchMaxRecentLogs   = 50
)

type besearchLogEntry struct {
	Timestamp  time.Time `json:"timestamp"`
	Stage      string    `json:"stage"` // "entra_id_token" | "apim_proxy" | "health_probe"
	Method     string    `json:"method,omitempty"`
	Path       string    `json:"path,omitempty"`
	StatusCode int       `json:"status_code,omitempty"`
	ErrorCode  string    `json:"error_code,omitempty"`
	Message    string    `json:"message"`
	LatencyMs  int64     `json:"latency_ms,omitempty"`
	OK         bool      `json:"ok"`
}

type besearchProbeResult struct {
	ProbedAt         time.Time   `json:"probed_at"`
	Configured       bool        `json:"configured"`
	EntraIDOK        bool        `json:"entra_id_ok"`
	EntraIDCode      string      `json:"entra_id_code,omitempty"`
	EntraIDError     string      `json:"entra_id_error,omitempty"`
	EntraIDLatencyMs int64       `json:"entra_id_latency_ms"`
	ApimOK           bool        `json:"apim_ok"`
	ApimStatus       int         `json:"apim_status,omitempty"`
	ApimError        string      `json:"apim_error,omitempty"`
	ApimBody         interface{} `json:"apim_body,omitempty"`
	ApimLatencyMs    int64       `json:"apim_latency_ms"`
	RecentLogs       []besearchLogEntry `json:"recent_logs"`
}

// besearchClient proxies BeSearch /v1 calls from the authenticated BemolTok
// mobile app through Azure APIM using Entra ID client_credentials OAuth2 +
// Ocp-Apim-Subscription-Key, keeping all credentials strictly server-side.
type besearchClient struct {
	baseURL         string // normalized, ends with /v1
	tenantID        string
	scope           string
	clientID        string
	clientSecret    string
	subscriptionKey string
	tokenEndpoint   string // overridable in tests

	httpClient *http.Client

	tokenMu        sync.RWMutex
	refreshMu      sync.Mutex
	accessToken    string
	tokenExpiresAt time.Time

	cbMu               sync.Mutex
	consecutiveErrors  int
	circuitOpenUntil   time.Time

	rlMu       sync.Mutex
	rateWindow map[string][]time.Time

	logMu      sync.RWMutex
	recentLogs []besearchLogEntry
}

func newBesearchClientFromEnv() *besearchClient {
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("BESEARCH_BASE_URL")), "/")
	tenant := strings.TrimSpace(os.Getenv("BESEARCH_TENANT_ID"))
	scope := strings.TrimSpace(os.Getenv("BESEARCH_SCOPE"))
	clientID := strings.TrimSpace(os.Getenv("BESEARCH_CLIENT_ID"))
	clientSecret := strings.TrimSpace(os.Getenv("BESEARCH_CLIENT_SECRET"))
	subKey := strings.TrimSpace(os.Getenv("BESEARCH_SUBSCRIPTION_KEY"))

	if base == "" || tenant == "" || scope == "" || clientID == "" || clientSecret == "" || subKey == "" {
		return nil
	}
	if !strings.HasSuffix(base, "/v1") {
		base += "/v1"
	}
	return &besearchClient{
		baseURL:         base,
		tenantID:        tenant,
		scope:           scope,
		clientID:        clientID,
		clientSecret:    clientSecret,
		subscriptionKey: subKey,
		tokenEndpoint:   fmt.Sprintf("https://login.microsoftonline.com/%s/oauth2/v2.0/token", url.PathEscape(tenant)),
		httpClient:      &http.Client{Timeout: 12 * time.Second},
		rateWindow:      make(map[string][]time.Time),
	}
}

type entraTokenResponse struct {
	AccessToken string `json:"access_token"`
	ExpiresIn   int    `json:"expires_in"`
	TokenType   string `json:"token_type"`
	Error       string `json:"error"`
	ErrorDesc   string `json:"error_description"`
}

func (b *besearchClient) getAccessToken(ctx context.Context, forceRefresh bool) (string, error) {
	now := time.Now()
	if !forceRefresh {
		b.tokenMu.RLock()
		tok := b.accessToken
		exp := b.tokenExpiresAt
		b.tokenMu.RUnlock()
		if tok != "" && now.Before(exp) {
			return tok, nil
		}
	}

	b.refreshMu.Lock()
	defer b.refreshMu.Unlock()

	// Re-check after acquiring refresh lock in case another goroutine just refreshed.
	if !forceRefresh {
		b.tokenMu.RLock()
		tok := b.accessToken
		exp := b.tokenExpiresAt
		b.tokenMu.RUnlock()
		if tok != "" && time.Now().Before(exp) {
			return tok, nil
		}
	}

	form := url.Values{}
	form.Set("grant_type", "client_credentials")
	form.Set("client_id", b.clientID)
	form.Set("client_secret", b.clientSecret)
	form.Set("scope", b.scope)

	tCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(tCtx, http.MethodPost, b.tokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("besearch token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	tStart := time.Now()
	res, err := b.httpClient.Do(req)
	if err != nil {
		b.recordLog(besearchLogEntry{
			Timestamp: time.Now().UTC(),
			Stage:     "entra_id_token",
			Method:    http.MethodPost,
			Path:      "/oauth2/v2.0/token",
			ErrorCode: "network_error",
			Message:   sanitizeBesearchMessage(err.Error()),
			LatencyMs: time.Since(tStart).Milliseconds(),
		})
		return "", fmt.Errorf("besearch token fetch: %w", err)
	}
	defer res.Body.Close()

	body, err := io.ReadAll(io.LimitReader(res.Body, 256<<10))
	if err != nil {
		return "", fmt.Errorf("besearch token read: %w", err)
	}
	if res.StatusCode != http.StatusOK {
		var errResp entraTokenResponse
		_ = json.Unmarshal(body, &errResp)
		errMsg := fmt.Sprintf("besearch token HTTP %d", res.StatusCode)
		errCode := fmt.Sprintf("HTTP_%d", res.StatusCode)
		if errResp.Error != "" {
			errMsg = fmt.Sprintf("besearch token HTTP %d (%s: %s)", res.StatusCode, errResp.Error, errResp.ErrorDesc)
			if aad := extractAADSTSErrorCode(errResp.ErrorDesc); aad != "" {
				errCode = aad
			} else {
				errCode = errResp.Error
			}
		}
		b.recordLog(besearchLogEntry{
			Timestamp:  time.Now().UTC(),
			Stage:      "entra_id_token",
			Method:     http.MethodPost,
			Path:       "/oauth2/v2.0/token",
			StatusCode: res.StatusCode,
			ErrorCode:  errCode,
			Message:    sanitizeBesearchMessage(errMsg),
			LatencyMs:  time.Since(tStart).Milliseconds(),
		})
		return "", errors.New(errMsg)
	}

	var parsed entraTokenResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", fmt.Errorf("besearch token decode: %w", err)
	}
	if parsed.AccessToken == "" {
		return "", errors.New("besearch token response missing access_token")
	}

	ttl := time.Duration(parsed.ExpiresIn) * time.Second
	if ttl <= besearchTokenMargin {
		ttl = 5 * time.Minute
	} else {
		ttl -= besearchTokenMargin
	}

	b.tokenMu.Lock()
	b.accessToken = parsed.AccessToken
	b.tokenExpiresAt = time.Now().Add(ttl)
	b.tokenMu.Unlock()

	return parsed.AccessToken, nil
}

func (b *besearchClient) invalidateToken() {
	b.tokenMu.Lock()
	b.accessToken = ""
	b.tokenExpiresAt = time.Time{}
	b.tokenMu.Unlock()
}

func (b *besearchClient) circuitOpen() bool {
	b.cbMu.Lock()
	defer b.cbMu.Unlock()
	if b.circuitOpenUntil.IsZero() {
		return false
	}
	if time.Now().After(b.circuitOpenUntil) {
		b.circuitOpenUntil = time.Time{}
		b.consecutiveErrors = 0
		return false
	}
	return true
}

func (b *besearchClient) recordSuccess() {
	b.cbMu.Lock()
	b.consecutiveErrors = 0
	b.circuitOpenUntil = time.Time{}
	b.cbMu.Unlock()
}

func (b *besearchClient) recordFailure() {
	b.cbMu.Lock()
	b.consecutiveErrors++
	if b.consecutiveErrors >= besearchCBThreshold {
		b.circuitOpenUntil = time.Now().Add(besearchCBCooldown)
		log.Printf("besearch: circuit breaker OPEN for %s (%d consecutive failures)", besearchCBCooldown, b.consecutiveErrors)
	}
	b.cbMu.Unlock()
}

func (b *besearchClient) allowRate(key string, limit int) bool {
	now := time.Now()
	cutoff := now.Add(-time.Minute)

	b.rlMu.Lock()
	defer b.rlMu.Unlock()

	if b.rateWindow == nil {
		b.rateWindow = make(map[string][]time.Time)
	}
	entries := b.rateWindow[key]
	kept := entries[:0]
	for _, ts := range entries {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= limit {
		b.rateWindow[key] = kept
		return false
	}
	kept = append(kept, now)
	b.rateWindow[key] = kept
	return true
}

func besearchRoutePolicy(method, subPath string) (timeout time.Duration, maxBody int64, rateBucket string, rateLimit int, allowed bool) {
	switch {
	case method == http.MethodGet && subPath == "/saude":
		return 3 * time.Second, 0, "text", besearchTextRatePerMin, true
	case method == http.MethodGet && subPath == "/buscar-texto":
		return 4 * time.Second, 0, "text", besearchTextRatePerMin, true
	case method == http.MethodGet && subPath == "/sugestoes":
		return 2 * time.Second, 0, "text", besearchTextRatePerMin, true
	case method == http.MethodGet && subPath == "/categorias":
		return 4 * time.Second, 0, "text", besearchTextRatePerMin, true
	case method == http.MethodGet && strings.HasPrefix(subPath, "/produtos/") && !strings.Contains(strings.TrimPrefix(subPath, "/produtos/"), "/"):
		return 4 * time.Second, 0, "text", besearchTextRatePerMin, true
	case method == http.MethodPost && subPath == "/buscar":
		return 10 * time.Second, besearchMaxImageBytes, "image", besearchImageRatePerMin, true
	case method == http.MethodPost && strings.HasPrefix(subPath, "/buscar/") && strings.HasSuffix(subPath, "/objeto"):
		return 6 * time.Second, 1 << 20, "image", besearchImageRatePerMin, true
	case method == http.MethodPost && subPath == "/eventos":
		return 4 * time.Second, besearchMaxEventBytes, "text", besearchTextRatePerMin, true
	default:
		return 0, 0, "", 0, false
	}
}

func (srv *Server) handleBesearchProxy(w http.ResponseWriter, r *http.Request) {
	if srv.besearch == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"erro":     "indisponivel",
			"mensagem": "BeSearch não está configurado no servidor.",
		})
		return
	}

	subPath := strings.TrimPrefix(r.URL.Path, "/besearch/v1")
	if subPath == "" || !strings.HasPrefix(subPath, "/") {
		subPath = "/" + subPath
	}

	timeout, maxBody, rateBucket, rateLimit, allowed := besearchRoutePolicy(r.Method, subPath)
	if !allowed {
		writeJSON(w, http.StatusNotFound, map[string]string{
			"erro":     "nao_encontrado",
			"mensagem": "Rota do BeSearch não permitida ou inexistente.",
		})
		return
	}

	uid, _ := auth.UIDFromContext(r.Context())
	if uid == "" {
		uid = httpx.ClientIP(r)
	}
	if !srv.besearch.allowRate(rateBucket+":"+uid, rateLimit) {
		w.Header().Set("Retry-After", "60")
		writeJSON(w, http.StatusTooManyRequests, map[string]string{
			"erro":     "limite_excedido",
			"mensagem": "Muitas buscas seguidas. Tente novamente em instantes.",
		})
		return
	}

	if srv.besearch.circuitOpen() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"erro":     "indisponivel",
			"mensagem": "Busca inteligente temporariamente indisponível.",
		})
		return
	}

	var reqBody []byte
	if maxBody > 0 && r.Body != nil {
		limited := http.MaxBytesReader(w, r.Body, maxBody)
		var err error
		reqBody, err = io.ReadAll(limited)
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{
					"erro":     "arquivo_grande",
					"mensagem": "Arquivo excede o limite permitido.",
				})
				return
			}
			writeJSON(w, http.StatusBadRequest, map[string]string{
				"erro":     "parametro_invalido",
				"mensagem": "Falha ao ler corpo da requisição.",
			})
			return
		}
	}

	upstreamURL := srv.besearch.baseURL + subPath
	if r.URL.RawQuery != "" {
		upstreamURL += "?" + r.URL.RawQuery
	}

	doUpstream := func(forceRefresh bool) (*http.Response, []byte, error) {
		tok, err := srv.besearch.getAccessToken(r.Context(), forceRefresh)
		if err != nil {
			return nil, nil, err
		}
		uCtx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()

		var bodyReader io.Reader
		if len(reqBody) > 0 {
			bodyReader = bytes.NewReader(reqBody)
		}
		upReq, err := http.NewRequestWithContext(uCtx, r.Method, upstreamURL, bodyReader)
		if err != nil {
			return nil, nil, err
		}
		upReq.Header.Set("Authorization", "Bearer "+tok)
		upReq.Header.Set("Ocp-Apim-Subscription-Key", srv.besearch.subscriptionKey)
		upReq.Header.Set("Accept", "application/json")
		if ct := r.Header.Get("Content-Type"); ct != "" {
			upReq.Header.Set("Content-Type", ct)
		}
		if reqID := strings.TrimSpace(r.Header.Get("X-Request-Id")); reqID != "" {
			upReq.Header.Set("X-Request-Id", reqID)
		}

		res, err := srv.besearch.httpClient.Do(upReq)
		if err != nil {
			return nil, nil, err
		}
		defer res.Body.Close()

		respBytes, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
		if err != nil {
			return res, nil, err
		}
		return res, respBytes, nil
	}

	res, respBytes, err := doUpstream(false)
	if err == nil && res.StatusCode == http.StatusUnauthorized {
		srv.besearch.invalidateToken()
		res, respBytes, err = doUpstream(true)
	}
	if err != nil {
		srv.besearch.recordFailure()
		log.Printf("besearch proxy %s %s: %v", r.Method, subPath, err)
		// Avoid duplicating entra_id_token logs already recorded in getAccessToken.
		if !strings.Contains(err.Error(), "besearch token ") {
			srv.besearch.recordLog(besearchLogEntry{
				Timestamp: time.Now().UTC(),
				Stage:     "apim_proxy",
				Method:    r.Method,
				Path:      subPath,
				ErrorCode: "upstream_error",
				Message:   sanitizeBesearchMessage(err.Error()),
			})
		}
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"erro":     "indisponivel",
			"mensagem": "Não foi possível conectar ao BeSearch no momento.",
		})
		return
	}

	if res.StatusCode >= 400 {
		srv.besearch.recordLog(besearchLogEntry{
			Timestamp:  time.Now().UTC(),
			Stage:      "apim_proxy",
			Method:     r.Method,
			Path:       subPath,
			StatusCode: res.StatusCode,
			ErrorCode:  fmt.Sprintf("HTTP_%d", res.StatusCode),
			Message:    sanitizeBesearchMessage(string(respBytes)),
		})
	}

	if res.StatusCode >= 500 {
		srv.besearch.recordFailure()
	} else {
		srv.besearch.recordSuccess()
	}

	if reqID := res.Header.Get("X-Request-Id"); reqID != "" {
		w.Header().Set("X-Request-Id", reqID)
	}
	if retryAfter := res.Header.Get("Retry-After"); retryAfter != "" {
		w.Header().Set("Retry-After", retryAfter)
	}
	ct := res.Header.Get("Content-Type")
	if ct == "" {
		ct = "application/json; charset=utf-8"
	}
	w.Header().Set("Content-Type", ct)
	w.WriteHeader(res.StatusCode)
	_, _ = w.Write(respBytes)
}

func extractAADSTSErrorCode(desc string) string {
	idx := strings.Index(desc, "AADSTS")
	if idx < 0 {
		return ""
	}
	end := idx + len("AADSTS")
	for end < len(desc) && desc[end] >= '0' && desc[end] <= '9' {
		end++
	}
	if end == idx+len("AADSTS") {
		return ""
	}
	return desc[idx:end]
}

func sanitizeBesearchMessage(raw string) string {
	msg := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(raw, "\r", " "), "\n", " "))
	if len(msg) > 420 {
		msg = msg[:420] + "..."
	}
	return msg
}

func (b *besearchClient) recordLog(entry besearchLogEntry) {
	b.logMu.Lock()
	defer b.logMu.Unlock()
	b.recentLogs = append(b.recentLogs, entry)
	if len(b.recentLogs) > besearchMaxRecentLogs {
		b.recentLogs = b.recentLogs[len(b.recentLogs)-besearchMaxRecentLogs:]
	}
}

func (b *besearchClient) getRecentLogs() []besearchLogEntry {
	b.logMu.RLock()
	defer b.logMu.RUnlock()
	out := make([]besearchLogEntry, len(b.recentLogs))
	// Return newest first for operator readability.
	for i := range b.recentLogs {
		out[len(b.recentLogs)-1-i] = b.recentLogs[i]
	}
	return out
}

func (b *besearchClient) statusSnapshot() map[string]interface{} {
	b.tokenMu.RLock()
	hasToken := b.accessToken != "" && time.Now().Before(b.tokenExpiresAt)
	tokenExp := b.tokenExpiresAt
	b.tokenMu.RUnlock()

	b.cbMu.Lock()
	cbOpen := !b.circuitOpenUntil.IsZero() && time.Now().Before(b.circuitOpenUntil)
	cbUntil := b.circuitOpenUntil
	consecErrs := b.consecutiveErrors
	b.cbMu.Unlock()

	snap := map[string]interface{}{
		"configured":         true,
		"base_url":           b.baseURL,
		"tenant_id":          b.tenantID,
		"client_id":          b.clientID,
		"has_cached_token":   hasToken,
		"circuit_open":       cbOpen,
		"consecutive_errors": consecErrs,
		"recent_logs":        b.getRecentLogs(),
	}
	if hasToken && !tokenExp.IsZero() {
		snap["token_expires_at"] = tokenExp.UTC().Format(time.RFC3339)
	}
	if cbOpen && !cbUntil.IsZero() {
		snap["circuit_open_until"] = cbUntil.UTC().Format(time.RFC3339)
	}
	return snap
}

// Probe performs an active two-step check (1: Entra ID token, 2: APIM /saude)
// without returning any secrets or bearer tokens.
func (b *besearchClient) Probe(ctx context.Context) besearchProbeResult {
	res := besearchProbeResult{
		ProbedAt:   time.Now().UTC(),
		Configured: true,
	}

	t0 := time.Now()
	tok, err := b.getAccessToken(ctx, true)
	res.EntraIDLatencyMs = time.Since(t0).Milliseconds()
	if err != nil {
		res.EntraIDOK = false
		res.EntraIDError = sanitizeBesearchMessage(err.Error())
		res.EntraIDCode = extractAADSTSErrorCode(res.EntraIDError)
		res.RecentLogs = b.getRecentLogs()
		return res
	}
	res.EntraIDOK = true

	t1 := time.Now()
	uCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(uCtx, http.MethodGet, b.baseURL+"/saude", nil)
	if err != nil {
		res.ApimLatencyMs = time.Since(t1).Milliseconds()
		res.ApimError = sanitizeBesearchMessage(err.Error())
		res.RecentLogs = b.getRecentLogs()
		return res
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Ocp-Apim-Subscription-Key", b.subscriptionKey)
	req.Header.Set("Accept", "application/json")

	upRes, err := b.httpClient.Do(req)
	res.ApimLatencyMs = time.Since(t1).Milliseconds()
	if err != nil {
		res.ApimError = sanitizeBesearchMessage(err.Error())
		b.recordLog(besearchLogEntry{
			Timestamp: time.Now().UTC(),
			Stage:     "health_probe",
			Method:    http.MethodGet,
			Path:      "/saude",
			ErrorCode: "network_error",
			Message:   res.ApimError,
			LatencyMs: res.ApimLatencyMs,
		})
		res.RecentLogs = b.getRecentLogs()
		return res
	}
	defer upRes.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(upRes.Body, 256<<10))
	res.ApimStatus = upRes.StatusCode
	var parsed interface{}
	if json.Unmarshal(body, &parsed) == nil {
		res.ApimBody = parsed
	} else {
		res.ApimBody = sanitizeBesearchMessage(string(body))
	}

	if upRes.StatusCode >= 200 && upRes.StatusCode < 300 {
		res.ApimOK = true
		b.recordSuccess()
		b.recordLog(besearchLogEntry{
			Timestamp:  time.Now().UTC(),
			Stage:      "health_probe",
			Method:     http.MethodGet,
			Path:       "/saude",
			StatusCode: upRes.StatusCode,
			Message:    "Entra ID token emitido e APIM /saude 200 OK.",
			LatencyMs:  res.EntraIDLatencyMs + res.ApimLatencyMs,
			OK:         true,
		})
	} else {
		res.ApimError = fmt.Sprintf("APIM /saude retornou HTTP %d: %s", upRes.StatusCode, sanitizeBesearchMessage(string(body)))
		b.recordLog(besearchLogEntry{
			Timestamp:  time.Now().UTC(),
			Stage:      "health_probe",
			Method:     http.MethodGet,
			Path:       "/saude",
			StatusCode: upRes.StatusCode,
			ErrorCode:  fmt.Sprintf("HTTP_%d", upRes.StatusCode),
			Message:    res.ApimError,
			LatencyMs:  res.ApimLatencyMs,
		})
	}

	res.RecentLogs = b.getRecentLogs()
	return res
}

// GET /admin/diagnostics/integrations -> live status & recent sanitized error logs
func (srv *Server) handleAdminDiagnosticsIntegrations(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}

	var besearchStatus map[string]interface{}
	if srv.besearch != nil {
		besearchStatus = srv.besearch.statusSnapshot()
	} else {
		besearchStatus = map[string]interface{}{
			"configured":  false,
			"recent_logs": []besearchLogEntry{},
		}
	}

	vtexStatus := map[string]interface{}{
		"configured":   srv.vtex != nil,
		"filter_stock": srv.filterVtexStock,
	}
	if srv.vtex != nil {
		vtexStatus["host"] = srv.vtex.host
	}

	cachedProfiles := 0
	if srv.profiles != nil {
		srv.profiles.mu.Lock()
		cachedProfiles = len(srv.profiles.profiles)
		srv.profiles.mu.Unlock()
	}
	activeMerchRules := 0
	if srv.merch != nil {
		for _, rule := range srv.merch.ListWithStats() {
			if rule.Active {
				activeMerchRules++
			}
		}
	}
	totalProducts := 0
	srv.idxMu.RLock()
	if srv.idx != nil {
		totalProducts = len(srv.idx.ProductIDs)
	}
	srv.idxMu.RUnlock()

	statsAge := "never"
	srv.statsMu.RLock()
	if !srv.statsUpdatedAt.IsZero() {
		statsAge = time.Since(srv.statsUpdatedAt).Round(time.Second).String()
	}
	srv.statsMu.RUnlock()

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"generated_at": time.Now().UTC().Format(time.RFC3339),
		"besearch":     besearchStatus,
		"vtex":         vtexStatus,
		"runtime": map[string]interface{}{
			"engine_version":     srv.GetActiveRecommenderConfig().Recommendation.EngineVersion,
			"total_products":     totalProducts,
			"cached_profiles":    cachedProfiles,
			"active_merch_rules": activeMerchRules,
			"stats_age":          statsAge,
		},
	})
}

// POST /admin/diagnostics/besearch-probe -> actively tests Entra ID token + APIM /saude
func (srv *Server) handleAdminBesearchProbe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	if srv.besearch == nil {
		writeJSON(w, http.StatusOK, besearchProbeResult{
			ProbedAt:     time.Now().UTC(),
			Configured:   false,
			EntraIDError: "Variáveis BESEARCH_* não configuradas no Cloud Run.",
			RecentLogs:   []besearchLogEntry{},
		})
		return
	}
	result := srv.besearch.Probe(r.Context())
	writeJSON(w, http.StatusOK, result)
}
