package admin

import (
	"net/http"
	"time"

	"github.com/bemol/bmltok-api/internal/auth"
	"github.com/bemol/bmltok-api/internal/httpx"
	"github.com/bemol/bmltok-api/internal/ranker"
)

// HandleWeightsConfigs handles GET (active weights) and POST (save/activate weights).
func (h *Handler) HandleWeightsConfigs(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		// Return current active weights config without overwriting Admin CORS headers.
		h.cfgStore.WriteConfigWeights(w, r)
	case http.MethodPost:
		// Save/activate new weights config JSON
		if h.fs == nil {
			httpx.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "firestore unavailable"})
			return
		}
		var payload map[string]interface{}
		if !httpx.DecodeJSONBody(w, r, &payload) {
			return
		}
		actorUID, _ := auth.UIDFromContext(r.Context())
		actorEmail := auth.EmailFromContext(r.Context())
		now := time.Now().UTC()
		payload["updated_at"] = now
		payload["updated_by"] = actorEmail

		activeRef := h.fs.Collection(ranker.FlutterWeightsCollection).Doc("active")
		if _, err := activeRef.Set(r.Context(), payload); err != nil {
			httpx.WriteJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}

		h.LogAudit(r.Context(), AuditLog{
			Action:       "update_weights",
			ConfigID:     "active",
			ActorUID:     actorUID,
			ActorEmail:   actorEmail,
			Timestamp:    now,
			ChangeReason: "Updated Flutter weights config via admin API",
		})

		httpx.WriteJSON(w, http.StatusOK, payload)
	default:
		httpx.WriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
	}
}

// HandleWeightsConfigsSub is the preserved stub for /admin/weights/configs/*.
func (h *Handler) HandleWeightsConfigsSub(w http.ResponseWriter, r *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
