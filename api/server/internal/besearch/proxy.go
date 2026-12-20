package besearch

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/bemol/bmltok-api/internal/auth"
	"github.com/bemol/bmltok-api/internal/httpx"
)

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

func (b *Client) HandleProxy(w http.ResponseWriter, r *http.Request) {
	if b == nil {
		httpx.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{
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
		httpx.WriteJSON(w, http.StatusNotFound, map[string]string{
			"erro":     "nao_encontrado",
			"mensagem": "Rota do BeSearch não permitida ou inexistente.",
		})
		return
	}

	uid, _ := auth.UIDFromContext(r.Context())
	if uid == "" {
		uid = httpx.ClientIP(r)
	}
	if !b.allowRate(rateBucket+":"+uid, rateLimit) {
		w.Header().Set("Retry-After", "60")
		httpx.WriteJSON(w, http.StatusTooManyRequests, map[string]string{
			"erro":     "limite_excedido",
			"mensagem": "Muitas buscas seguidas. Tente novamente em instantes.",
		})
		return
	}

	if b.circuitOpen() {
		httpx.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{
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
				httpx.WriteJSON(w, http.StatusRequestEntityTooLarge, map[string]string{
					"erro":     "arquivo_grande",
					"mensagem": "Arquivo excede o limite permitido.",
				})
				return
			}
			httpx.WriteJSON(w, http.StatusBadRequest, map[string]string{
				"erro":     "parametro_invalido",
				"mensagem": "Falha ao ler corpo da requisição.",
			})
			return
		}
	}

	upstreamURL := b.baseURL + subPath
	if r.URL.RawQuery != "" {
		upstreamURL += "?" + r.URL.RawQuery
	}

	doUpstream := func(forceRefresh bool) (*http.Response, []byte, error) {
		tok, err := b.getAccessToken(r.Context(), forceRefresh)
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
		upReq.Header.Set("Ocp-Apim-Subscription-Key", b.subscriptionKey)
		upReq.Header.Set("Accept", "application/json")
		if ct := r.Header.Get("Content-Type"); ct != "" {
			upReq.Header.Set("Content-Type", ct)
		}
		if reqID := strings.TrimSpace(r.Header.Get("X-Request-Id")); reqID != "" {
			upReq.Header.Set("X-Request-Id", reqID)
		}

		res, err := b.httpClient.Do(upReq)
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
		b.invalidateToken()
		res, respBytes, err = doUpstream(true)
	}
	if err != nil {
		b.recordFailure()
		cleanErr := b.sanitizeMessage(err.Error())
		log.Printf("besearch proxy %s %s: %s", r.Method, subPath, cleanErr)
		// Avoid duplicating entra_id_token logs already recorded in getAccessToken.
		if !strings.Contains(err.Error(), "besearch token ") {
			b.recordLog(LogEntry{
				Timestamp: time.Now().UTC(),
				Stage:     "apim_proxy",
				Method:    r.Method,
				Path:      subPath,
				ErrorCode: "upstream_error",
				Message:   cleanErr,
			})
		}
		httpx.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{
			"erro":     "indisponivel",
			"mensagem": "Não foi possível conectar ao BeSearch no momento.",
		})
		return
	}

	if res.StatusCode >= 400 {
		redactedResp := b.redactSecrets(string(respBytes))
		respBytes = []byte(redactedResp)
		b.recordLog(LogEntry{
			Timestamp:  time.Now().UTC(),
			Stage:      "apim_proxy",
			Method:     r.Method,
			Path:       subPath,
			StatusCode: res.StatusCode,
			ErrorCode:  fmt.Sprintf("HTTP_%d", res.StatusCode),
			Message:    sanitizeBesearchMessage(redactedResp),
		})
	}

	if res.StatusCode >= 500 {
		b.recordFailure()
	} else {
		b.recordSuccess()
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

