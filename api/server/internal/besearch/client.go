package besearch

import (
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

type LogEntry struct {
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

type ProbeResult struct {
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
	RecentLogs       []LogEntry `json:"recent_logs"`
}

// Client proxies BeSearch /v1 calls from the authenticated BemolTok
// mobile app through Azure APIM using Entra ID client_credentials OAuth2 +
// Ocp-Apim-Subscription-Key, keeping all credentials strictly server-side.
type Client struct {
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
	recentLogs []LogEntry
}

func NewClientFromEnv() *Client {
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
	return &Client{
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

func (b *Client) getAccessToken(ctx context.Context, forceRefresh bool) (string, error) {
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
		cleanErr := b.sanitizeMessage(err.Error())
		b.recordLog(LogEntry{
			Timestamp: time.Now().UTC(),
			Stage:     "entra_id_token",
			Method:    http.MethodPost,
			Path:      "/oauth2/v2.0/token",
			ErrorCode: "network_error",
			Message:   cleanErr,
			LatencyMs: time.Since(tStart).Milliseconds(),
		})
		return "", fmt.Errorf("besearch token fetch: %s", cleanErr)
	}
	defer res.Body.Close()

	body, err := io.ReadAll(io.LimitReader(res.Body, 256<<10))
	if err != nil {
		return "", fmt.Errorf("besearch token read: %s", b.sanitizeMessage(err.Error()))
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
		cleanMsg := b.sanitizeMessage(errMsg)
		b.recordLog(LogEntry{
			Timestamp:  time.Now().UTC(),
			Stage:      "entra_id_token",
			Method:     http.MethodPost,
			Path:       "/oauth2/v2.0/token",
			StatusCode: res.StatusCode,
			ErrorCode:  errCode,
			Message:    cleanMsg,
			LatencyMs:  time.Since(tStart).Milliseconds(),
		})
		return "", errors.New(cleanMsg)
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

func (b *Client) invalidateToken() {
	b.tokenMu.Lock()
	b.accessToken = ""
	b.tokenExpiresAt = time.Time{}
	b.tokenMu.Unlock()
}

func (b *Client) circuitOpen() bool {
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

func (b *Client) recordSuccess() {
	b.cbMu.Lock()
	b.consecutiveErrors = 0
	b.circuitOpenUntil = time.Time{}
	b.cbMu.Unlock()
}

func (b *Client) recordFailure() {
	b.cbMu.Lock()
	b.consecutiveErrors++
	if b.consecutiveErrors >= besearchCBThreshold {
		b.circuitOpenUntil = time.Now().Add(besearchCBCooldown)
		log.Printf("besearch: circuit breaker OPEN for %s (%d consecutive failures)", besearchCBCooldown, b.consecutiveErrors)
	}
	b.cbMu.Unlock()
}

// allowRate applies per-instance in-memory rate limiting for BeSearch proxy calls.
// Multi-instance note (Cloud Run): effective rate scales with active instances
// (currently maxScale=3) and resets on cold starts; migrate to Redis/Memorystore
// or Cloud Armor if max-instances increases beyond pilot scale.
func (b *Client) allowRate(key string, limit int) bool {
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

func (b *Client) redactSecrets(raw string, extra ...string) string {
	out := raw
	if b != nil {
		if b.clientSecret != "" {
			out = strings.ReplaceAll(out, b.clientSecret, "[REDACTED]")
		}
		if b.subscriptionKey != "" {
			out = strings.ReplaceAll(out, b.subscriptionKey, "[REDACTED]")
		}
		b.tokenMu.RLock()
		tok := b.accessToken
		b.tokenMu.RUnlock()
		if tok != "" {
			out = strings.ReplaceAll(out, tok, "[REDACTED]")
		}
	}
	for _, s := range extra {
		if s != "" {
			out = strings.ReplaceAll(out, s, "[REDACTED]")
		}
	}
	return out
}

func (b *Client) sanitizeMessage(raw string, extra ...string) string {
	return sanitizeBesearchMessage(b.redactSecrets(raw, extra...))
}

func sanitizeBesearchMessage(raw string) string {
	msg := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(raw, "\r", " "), "\n", " "))
	if len(msg) > 420 {
		msg = msg[:420] + "..."
	}
	return msg
}

func (b *Client) recordLog(entry LogEntry) {
	b.logMu.Lock()
	defer b.logMu.Unlock()
	b.recentLogs = append(b.recentLogs, entry)
	if len(b.recentLogs) > besearchMaxRecentLogs {
		b.recentLogs = b.recentLogs[len(b.recentLogs)-besearchMaxRecentLogs:]
	}
}

func (b *Client) RecentLogs() []LogEntry {
	b.logMu.RLock()
	defer b.logMu.RUnlock()
	out := make([]LogEntry, len(b.recentLogs))
	// Return newest first for operator readability.
	for i := range b.recentLogs {
		out[len(b.recentLogs)-1-i] = b.recentLogs[i]
	}
	return out
}

func (b *Client) StatusSnapshot() map[string]interface{} {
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
		"recent_logs":        b.RecentLogs(),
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
func (b *Client) Probe(ctx context.Context) ProbeResult {
	res := ProbeResult{
		ProbedAt:   time.Now().UTC(),
		Configured: true,
	}

	t0 := time.Now()
	tok, err := b.getAccessToken(ctx, true)
	res.EntraIDLatencyMs = time.Since(t0).Milliseconds()
	if err != nil {
		res.EntraIDOK = false
		res.EntraIDError = b.sanitizeMessage(err.Error())
		res.EntraIDCode = extractAADSTSErrorCode(res.EntraIDError)
		res.RecentLogs = b.RecentLogs()
		return res
	}
	res.EntraIDOK = true

	t1 := time.Now()
	uCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(uCtx, http.MethodGet, b.baseURL+"/saude", nil)
	if err != nil {
		res.ApimLatencyMs = time.Since(t1).Milliseconds()
		res.ApimError = b.sanitizeMessage(err.Error(), tok)
		res.RecentLogs = b.RecentLogs()
		return res
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Ocp-Apim-Subscription-Key", b.subscriptionKey)
	req.Header.Set("Accept", "application/json")

	upRes, err := b.httpClient.Do(req)
	res.ApimLatencyMs = time.Since(t1).Milliseconds()
	if err != nil {
		res.ApimError = b.sanitizeMessage(err.Error(), tok)
		b.recordLog(LogEntry{
			Timestamp: time.Now().UTC(),
			Stage:     "health_probe",
			Method:    http.MethodGet,
			Path:      "/saude",
			ErrorCode: "network_error",
			Message:   res.ApimError,
			LatencyMs: res.ApimLatencyMs,
		})
		res.RecentLogs = b.RecentLogs()
		return res
	}
	defer upRes.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(upRes.Body, 256<<10))
	redactedBody := b.redactSecrets(string(body), tok)
	res.ApimStatus = upRes.StatusCode
	var parsed interface{}
	if json.Unmarshal([]byte(redactedBody), &parsed) == nil {
		res.ApimBody = parsed
	} else {
		res.ApimBody = sanitizeBesearchMessage(redactedBody)
	}

	if upRes.StatusCode >= 200 && upRes.StatusCode < 300 {
		res.ApimOK = true
		b.recordSuccess()
		b.recordLog(LogEntry{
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
		res.ApimError = fmt.Sprintf("APIM /saude retornou HTTP %d: %s", upRes.StatusCode, sanitizeBesearchMessage(redactedBody))
		b.recordLog(LogEntry{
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

	res.RecentLogs = b.RecentLogs()
	return res
}

// GET /admin/diagnostics/integrations -> live status & recent sanitized error logs

// BaseURL returns the configured BeSearch APIM base URL.
func (b *Client) BaseURL() string {
	if b == nil {
		return ""
	}
	return b.baseURL
}

// NewClientForTest constructs a minimal Client for contract/unit tests.
func NewClientForTest(baseURL string, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: time.Second}
	}
	return &Client{
		baseURL:    baseURL,
		httpClient: httpClient,
	}
}
