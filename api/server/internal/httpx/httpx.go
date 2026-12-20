package httpx

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"strings"
)

// MaxRequestBody is the 1 MiB cap applied to JSON request bodies.
const MaxRequestBody = 1 << 20

// WriteJSON serializes v as JSON with the given HTTP status code.
func WriteJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// DecodeJSONBody caps the request body at MaxRequestBody and decodes it into dst.
// On failure it writes the error response (413 when the body exceeded the cap,
// 400 otherwise) and returns false, so callers just `if !DecodeJSONBody(...) { return }`.
func DecodeJSONBody(w http.ResponseWriter, r *http.Request, dst interface{}) bool {
	r.Body = http.MaxBytesReader(w, r.Body, MaxRequestBody)
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			WriteJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "request body too large"})
		} else {
			WriteJSON(w, 400, map[string]string{"error": "invalid JSON: " + err.Error()})
		}
		return false
	}
	return true
}

// ApplyCORSHeaders sets headers so the Admin Web Panel (Vite/React) can interact cleanly.
func ApplyCORSHeaders(w http.ResponseWriter) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Admin-Token, X-User-Id")
}

// ClientIP extracts the originating IP, honoring X-Forwarded-For set by Cloud Run.
func ClientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		if i := strings.IndexByte(xff, ','); i > 0 {
			return strings.TrimSpace(xff[:i])
		}
		return strings.TrimSpace(xff)
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// EnvOr returns the value of the named environment variable, or def when empty.
func EnvOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
