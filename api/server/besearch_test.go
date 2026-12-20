package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestBesearchProxyOAuthCacheAndEndpoints(t *testing.T) {
	var tokenCalls int32
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&tokenCalls, 1)
		if err := r.ParseForm(); err != nil {
			t.Fatalf("parse form: %v", err)
		}
		if r.FormValue("grant_type") != "client_credentials" ||
			r.FormValue("client_id") != "cid" ||
			r.FormValue("client_secret") != "csec" ||
			r.FormValue("scope") != "api://besearch/.default" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"access_token": "entra-tok-1",
			"expires_in":   3600,
			"token_type":   "Bearer",
		})
	}))
	defer tokenSrv.Close()

	apimSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer entra-tok-1" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Header.Get("Ocp-Apim-Subscription-Key") != "sub-key-123" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("X-Request-Id", "req-abc-123")
		switch r.URL.Path {
		case "/v1/saude":
			writeJSON(w, http.StatusOK, map[string]interface{}{"status": "ok"})
		case "/v1/buscar-texto":
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"consulta":   r.URL.Query().Get("q"),
				"resultados": []map[string]interface{}{{"sku": "390333", "nome": "Geladeira"}},
				"total":      1,
			})
		case "/v1/buscar":
			file, hdr, err := r.FormFile("arquivo")
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			defer file.Close()
			data, _ := io.ReadAll(file)
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"filename":   hdr.Filename,
				"size":       len(data),
				"resultados": []map[string]interface{}{{"sku": "390333"}},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer apimSrv.Close()

	bc := &besearchClient{
		baseURL:         apimSrv.URL + "/v1",
		tenantID:        "tenant-1",
		scope:           "api://besearch/.default",
		clientID:        "cid",
		clientSecret:    "csec",
		subscriptionKey: "sub-key-123",
		tokenEndpoint:   tokenSrv.URL,
		httpClient:      &http.Client{Timeout: 5 * time.Second},
		rateWindow:      make(map[string][]time.Time),
	}
	srv := &Server{besearch: bc}

	// 1. Health check
	req := httptest.NewRequest(http.MethodGet, "/besearch/v1/saude", nil)
	rr := httptest.NewRecorder()
	srv.handleBesearchProxy(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 on /saude, got %d: %s", rr.Code, rr.Body.String())
	}
	if rr.Header().Get("X-Request-Id") != "req-abc-123" {
		t.Fatalf("expected X-Request-Id forwarded, got %q", rr.Header().Get("X-Request-Id"))
	}

	// 2. Text search (must reuse cached Entra token — tokenCalls still 1)
	req = httptest.NewRequest(http.MethodGet, "/besearch/v1/buscar-texto?q=geladeira&top_k=5", nil)
	rr = httptest.NewRecorder()
	srv.handleBesearchProxy(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 on /buscar-texto, got %d: %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "390333") {
		t.Fatalf("unexpected body: %s", rr.Body.String())
	}

	// 3. Multipart image search
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	fw, err := mw.CreateFormFile("arquivo", "foto.jpg")
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	_, _ = fw.Write([]byte("fake-jpeg-bytes"))
	_ = mw.Close()

	req = httptest.NewRequest(http.MethodPost, "/besearch/v1/buscar?top_k=5", &mpBuf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rr = httptest.NewRecorder()
	srv.handleBesearchProxy(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 on /buscar, got %d: %s", rr.Code, rr.Body.String())
	}
	var imgResp map[string]interface{}
	if err := json.Unmarshal(rr.Body.Bytes(), &imgResp); err != nil {
		t.Fatalf("decode imgResp: %v", err)
	}
	if imgResp["filename"] != "foto.jpg" {
		t.Fatalf("expected filename foto.jpg, got %v", imgResp["filename"])
	}

	if got := atomic.LoadInt32(&tokenCalls); got != 1 {
		t.Fatalf("expected Entra token cached (1 call), got %d calls", got)
	}

	// 4. Disallowed operational route must return 404
	req = httptest.NewRequest(http.MethodPost, "/besearch/v1/reindexar", nil)
	rr = httptest.NewRecorder()
	srv.handleBesearchProxy(rr, req)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on operational route /reindexar, got %d", rr.Code)
	}
}

func TestBesearchCircuitBreaker(t *testing.T) {
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"access_token": "tok",
			"expires_in":   3600,
		})
	}))
	defer tokenSrv.Close()

	var upstreamHits int32
	apimSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&upstreamHits, 1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer apimSrv.Close()

	bc := &besearchClient{
		baseURL:         apimSrv.URL + "/v1",
		tenantID:        "t",
		scope:           "s",
		clientID:        "c",
		clientSecret:    "sec",
		subscriptionKey: "key",
		tokenEndpoint:   tokenSrv.URL,
		httpClient:      &http.Client{Timeout: 2 * time.Second},
		rateWindow:      make(map[string][]time.Time),
	}
	srv := &Server{besearch: bc}

	for i := 0; i < besearchCBThreshold; i++ {
		req := httptest.NewRequest(http.MethodGet, "/besearch/v1/saude", nil)
		rr := httptest.NewRecorder()
		srv.handleBesearchProxy(rr, req)
	}
	hitsBefore := atomic.LoadInt32(&upstreamHits)

	// Next call must fail fast with 503 without hitting upstream
	req := httptest.NewRequest(http.MethodGet, "/besearch/v1/saude", nil)
	rr := httptest.NewRecorder()
	srv.handleBesearchProxy(rr, req)
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when circuit is open, got %d", rr.Code)
	}
	if atomic.LoadInt32(&upstreamHits) != hitsBefore {
		t.Fatalf("circuit breaker should short-circuit upstream calls")
	}
}

func TestBesearchProbeConditionalAccessAndLogs(t *testing.T) {
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error":             "invalid_grant",
			"error_description": "AADSTS53003: Access has been blocked by Conditional Access policies. Trace ID: abc",
		})
	}))
	defer tokenSrv.Close()

	bc := &besearchClient{
		baseURL:         "https://api-qas.bemol.com.br/besearch/v1",
		tenantID:        "tenant-123",
		scope:           "api://scope/.default",
		clientID:        "client-123",
		clientSecret:    "super-secret-value",
		subscriptionKey: "sub-key-secret",
		tokenEndpoint:   tokenSrv.URL,
		httpClient:      &http.Client{Timeout: 2 * time.Second},
		rateWindow:      make(map[string][]time.Time),
	}

	probe := bc.Probe(context.Background())
	if probe.EntraIDOK {
		t.Fatalf("expected EntraIDOK=false on AADSTS53003")
	}
	if probe.EntraIDCode != "AADSTS53003" {
		t.Fatalf("expected EntraIDCode=AADSTS53003, got %q", probe.EntraIDCode)
	}
	if len(probe.RecentLogs) == 0 || probe.RecentLogs[0].ErrorCode != "AADSTS53003" {
		t.Fatalf("expected AADSTS53003 recorded in recent_logs, got %+v", probe.RecentLogs)
	}
	// Ensure no secrets leak in statusSnapshot
	snap := bc.statusSnapshot()
	raw, _ := json.Marshal(snap)
	if strings.Contains(string(raw), "super-secret-value") || strings.Contains(string(raw), "sub-key-secret") {
		t.Fatalf("secret leaked in statusSnapshot: %s", string(raw))
	}
}
