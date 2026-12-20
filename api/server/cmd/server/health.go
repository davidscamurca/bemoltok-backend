package main

import (
	"net/http"

	"github.com/bemol/bmltok-api/internal/httpx"
	"github.com/bemol/bmltok-api/internal/ranker"
)

// HealthResponse is intentionally minimal for a public endpoint: it omits the
// client/product counts and directory size to avoid leaking the base size.
type HealthResponse struct {
	Status             string `json:"status"`
	StatsAge           string `json:"stats_age,omitempty"`
	FirestoreConnected bool   `json:"firestore_connected"`
}

func newHealthHandler(rankerEng *ranker.Engine, firestoreConnected bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var statsAge string
		if rankerEng != nil {
			statsAge = rankerEng.StatsAge()
		}
		httpx.WriteJSON(w, http.StatusOK, HealthResponse{
			Status:             "ok",
			StatsAge:           statsAge,
			FirestoreConnected: firestoreConnected,
		})
	}
}
