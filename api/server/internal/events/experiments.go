package events

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"net/http"

	"google.golang.org/api/iterator"

	"github.com/bemol/bmltok-api/internal/httpx"
)

type ExperimentResult struct {
	ExperimentID string                 `json:"experiment_id"`
	Variant      string                 `json:"variant"`
	Params       map[string]interface{} `json:"params"`
}

type ExperimentsResponse struct {
	Experiments []ExperimentResult `json:"experiments"`
}

// ── Experiments (Firestore) ────────────────────────────────────────────────

type fsExpVariant struct {
	Variant    string                 `firestore:"variant"`
	BucketFrom float64                `firestore:"bucket_from"`
	BucketTo   float64                `firestore:"bucket_to"`
	Params     map[string]interface{} `firestore:"params"`
}

type fsExperiment struct {
	Active   bool           `firestore:"active"`
	Variants []fsExpVariant `firestore:"variants"`
}

// loadActiveExperiments returns active experiments keyed by experiment id.
func (s *Service) loadActiveExperiments(ctx context.Context) (map[string]fsExperiment, error) {
	out := make(map[string]fsExperiment)
	iter := s.fs.Collection(experimentsCollection).
		Where("active", "==", true).Documents(ctx)
	defer iter.Stop()
	for {
		d, err := iter.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return nil, err
		}
		var exp fsExperiment
		if err := d.DataTo(&exp); err != nil {
			continue
		}
		out[d.Ref.ID] = exp
	}
	return out, nil
}

// If bucket ∈ [bucket_from, bucket_to) → user is in that variant.
func (s *Service) HandleExperiments(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpx.WriteJSON(w, 405, map[string]string{"error": "method not allowed"})
		return
	}
	userID, ok := s.auth.Identify(r)
	if !ok && !s.auth.AuthRequired() {
		// Legacy callers passed the identity as a query param.
		userID = r.URL.Query().Get("user_id")
		ok = userID != ""
	}
	if !ok {
		httpx.WriteJSON(w, 401, map[string]string{"error": "missing identity (Bearer token or user_id)"})
		return
	}
	if s.fs == nil {
		httpx.WriteJSON(w, 200, ExperimentsResponse{Experiments: []ExperimentResult{}})
		return
	}

	experiments, err := s.loadActiveExperiments(r.Context())
	if err != nil {
		httpx.WriteJSON(w, 500, map[string]string{"error": "experiments query: " + err.Error()})
		return
	}

	results := make([]ExperimentResult, 0, len(experiments))
	for expID, exp := range experiments {
		bucket := UserBucket(userID, expID)
		for _, v := range exp.Variants {
			if bucket >= v.BucketFrom && bucket < v.BucketTo {
				results = append(results, ExperimentResult{
					ExperimentID: expID,
					Variant:      v.Variant,
					Params:       v.Params,
				})
				break
			}
		}
	}
	httpx.WriteJSON(w, 200, ExperimentsResponse{Experiments: results})
}

// userBucket deterministically maps (user_id, experiment_id) → [0, 1).
func UserBucket(userID, experimentID string) float64 {
	h := sha256.Sum256([]byte(userID + ":" + experimentID))
	n := binary.BigEndian.Uint32(h[:4])
	return float64(n) / float64(0xFFFFFFFF)
}

// handleAdminReload hot-swaps the embedding index without restarting the server.
// After loading, UCB scores are recomputed against the new product list using
