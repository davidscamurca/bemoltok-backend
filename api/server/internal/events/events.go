package events

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log"
	"net/http"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/api/iterator"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/bemol/bmltok-api/internal/auth"
	"github.com/bemol/bmltok-api/internal/catalog"
	"github.com/bemol/bmltok-api/internal/httpx"
	"github.com/bemol/bmltok-api/internal/profile"
)

// MaxEventsPerBatch is the maximum number of events accepted per POST /events.
const MaxEventsPerBatch = 500

// ProductStats holds UCB1 accumulators for one product, sourced from the
// product_stats Firestore collection and refreshed every statsRefreshRate.
type ProductStats struct {
	Impressions     int64
	PositiveSignals float64
}



type EventInput struct {
	EventID         string   `json:"event_id,omitempty"` // UUID from app; used for idempotency
	ProductID       string   `json:"product_id"`
	Category        string   `json:"category"`
	Kind            string   `json:"kind"`
	Value           float64  `json:"value"`
	At              string   `json:"at"`
	Name            string   `json:"name,omitempty"`
	Price           *float64 `json:"price,omitempty"`
	Rank            *int     `json:"rank,omitempty"`
	Propensity      *float64 `json:"propensity,omitempty"`
	InjectionSource string   `json:"injection_source,omitempty"`
	ExperimentID    string   `json:"experiment_id,omitempty"`
	Variant         string   `json:"variant,omitempty"`
	SessionID       string   `json:"session_id,omitempty"`
	ImpressionID    string   `json:"impression_id,omitempty"`
	WeightsVersion  string   `json:"weights_version,omitempty"`
}

type EventsBatch struct {
	Events []EventInput `json:"events"`
}

// ── Experiment types ──────────────────────────────────────────────────────────

// Service handles event ingestion, product_stats aggregation, trends and experiments.
type Service struct {
	fs         *firestore.Client
	indexStore *catalog.IndexStore
	affinity   *profile.AffinityStore
	auth       *auth.Service
}

// NewService constructs an events Service. fs and affinity may be nil in degraded mode.
func NewService(fs *firestore.Client, indexStore *catalog.IndexStore, affinity *profile.AffinityStore, authSvc *auth.Service) *Service {
	if authSvc == nil {
		authSvc = auth.NewService(nil, nil, nil, auth.Config{})
	}
	return &Service{
		fs:         fs,
		indexStore: indexStore,
		affinity:   affinity,
		auth:       authSvc,
	}
}


// Firestore collections (Phase 3).
const (
	EventsCollection       = "events"        // durable interaction log
	productStatsCollection = "product_stats"  // aggregate counters for UCB1
	experimentsCollection  = "experiments"    // A/B test config
)

// positiveKinds are the interaction kinds that count as a positive signal for
// UCB1 (matches the previous Postgres aggregation).
var positiveKinds = map[string]bool{
	"like": true, "bookmark": true, "share": true, "click_out": true, "comment": true,
	"scroll_back": true, "search_intent": true, "related_open": true,
}

// eventDoc is one interaction persisted to events/{eventId}.
type eventDoc struct {
	UID             string    `firestore:"uid"`
	ProductID       string    `firestore:"product_id"`
	Category        string    `firestore:"category"`
	Kind            string    `firestore:"kind"`
	Value           float64   `firestore:"value"`
	At              string    `firestore:"at"`
	Name            string    `firestore:"name,omitempty"`
	Price           *float64  `firestore:"price,omitempty"`
	Rank            *int      `firestore:"rank,omitempty"`
	Propensity      *float64  `firestore:"propensity,omitempty"`
	InjectionSource string    `firestore:"injection_source,omitempty"`
	ExperimentID    string    `firestore:"experiment_id,omitempty"`
	Variant         string    `firestore:"variant,omitempty"`
	SessionID       string    `firestore:"session_id,omitempty"`
	ImpressionID    string    `firestore:"impression_id,omitempty"`
	WeightsVersion  string    `firestore:"weights_version,omitempty"`
	ClientVersion   string    `firestore:"client_version,omitempty"`
	ReceivedAt      time.Time `firestore:"received_at,serverTimestamp"`
}

// eventID returns the document id used for idempotency: the app-provided
// eventId (UUID) when present, otherwise a deterministic hash of
// (uid, product_id, kind, at) — so retries never double-count.
func EventID(uid string, ev EventInput) string {
	if ev.EventID != "" {
		return ev.EventID
	}
	sum := sha256.Sum256([]byte(uid + "|" + ev.ProductID + "|" + ev.Kind + "|" + ev.At))
	return hex.EncodeToString(sum[:16])
}

// writeEvent stores one event idempotently. Returns created=false (no error)
// when the event already existed, so the caller skips counter increments.
func (s *Service) writeEvent(ctx context.Context, uid string, ev EventInput, clientVersion string) (bool, error) {
	doc := s.fs.Collection(EventsCollection).Doc(EventID(uid, ev))
	_, err := doc.Create(ctx, eventDoc{
		UID:             uid,
		ProductID:       ev.ProductID,
		Category:        ev.Category,
		Kind:            ev.Kind,
		Value:           ev.Value,
		At:              ev.At,
		Name:            ev.Name,
		Price:           ev.Price,
		Rank:            ev.Rank,
		Propensity:      ev.Propensity,
		InjectionSource: ev.InjectionSource,
		ExperimentID:    ev.ExperimentID,
		Variant:         ev.Variant,
		SessionID:       ev.SessionID,
		ImpressionID:    ev.ImpressionID,
		WeightsVersion:  ev.WeightsVersion,
		ClientVersion:   clientVersion,
	})
	if err != nil {
		if status.Code(err) == codes.AlreadyExists {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// incrementProductStats maintains the aggregate counters that feed UCB1, using
// atomic FieldValue increments. 'view' bumps impressions; positive kinds add to
// positive_signals (weighted by the event value).
func (s *Service) incrementProductStats(ctx context.Context, productID, kind string, value float64) error {
	data := map[string]interface{}{"updated_at": time.Now()}
	if kind == "view" {
		data["impressions"] = firestore.Increment(int64(1))
	}
	if positiveKinds[kind] {
		data["positive_signals"] = firestore.Increment(value)
	}
	if len(data) == 1 {
		return nil // nothing countable in this event
	}
	doc := s.fs.Collection(productStatsCollection).Doc(productID)
	_, err := doc.Set(ctx, data, firestore.MergeAll)
	return err
}

// loadProductStats reads the whole product_stats collection into memory. Only
// products with activity have a document, so this stays small early on.
func (s *Service) LoadProductStats(ctx context.Context) (map[string]ProductStats, int64, error) {
	stats := make(map[string]ProductStats)
	var total int64

	iter := s.fs.Collection(productStatsCollection).Documents(ctx)
	defer iter.Stop()
	for {
		d, err := iter.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return nil, 0, err
		}
		var row struct {
			Impressions     int64   `firestore:"impressions"`
			PositiveSignals float64 `firestore:"positive_signals"`
		}
		if err := d.DataTo(&row); err != nil {
			continue
		}
		stats[d.Ref.ID] = ProductStats{
			Impressions:     row.Impressions,
			PositiveSignals: row.PositiveSignals,
		}
		total += row.Impressions
	}
	return stats, total, nil
}

// handleEvents receives a batch of interaction events from the Flutter app and
// persists them to Firestore (events/{eventId}). The identity (uid) comes from
// the verified Firebase token, or the legacy X-User-Id header while
// AUTH_REQUIRED=false — never from the body.
//
// Writes are idempotent (doc id = app eventId or hash of uid+product+kind+at):
// duplicates are skipped and do not double-count the UCB1 counters.
func (s *Service) HandleEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpx.WriteJSON(w, 405, map[string]string{"error": "method not allowed"})
		return
	}
	userID, ok := s.auth.Identify(r)
	if !ok {
		httpx.WriteJSON(w, 401, map[string]string{"error": "missing identity (Bearer token or X-User-Id)"})
		return
	}
	if s.fs == nil {
		httpx.WriteJSON(w, 503, map[string]string{"error": "event store not available"})
		return
	}

	var batch EventsBatch
	if !httpx.DecodeJSONBody(w, r, &batch) {
		return
	}
	if len(batch.Events) > MaxEventsPerBatch {
		httpx.WriteJSON(w, 400, map[string]string{"error": "too many events in batch"})
		return
	}
	if len(batch.Events) == 0 {
		httpx.WriteJSON(w, 200, map[string]int{"inserted": 0})
		return
	}

	clientVersion := r.Header.Get("X-Client-Version")
	ctx := r.Context()

	inserted := 0
	for _, ev := range batch.Events {
		if ev.ProductID == "" || ev.Kind == "" {
			continue
		}
		created, err := s.writeEvent(ctx, userID, ev, clientVersion)
		if err != nil {
			log.Printf("event write error: %v", err)
			continue
		}
		if !created {
			continue // duplicate; already counted
		}
		inserted++
		if err := s.incrementProductStats(ctx, ev.ProductID, ev.Kind, ev.Value); err != nil {
			log.Printf("product_stats increment error (product=%s): %v", ev.ProductID, err)
		}
		s.applyEventToUserProfile(ctx, userID, ev)
	}

	httpx.WriteJSON(w, 200, map[string]int{"inserted": inserted})
}

// handleClickout records a click-out — the strongest conversion signal (user
// tapped to buy / open the product). It is sugar over a single click_out event.

func (s *Service) HandleClickout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpx.WriteJSON(w, 405, map[string]string{"error": "method not allowed"})
		return
	}
	userID, ok := s.auth.Identify(r)
	if !ok {
		httpx.WriteJSON(w, 401, map[string]string{"error": "missing identity (Bearer token or X-User-Id)"})
		return
	}
	if s.fs == nil {
		httpx.WriteJSON(w, 503, map[string]string{"error": "event store not available"})
		return
	}

	var ev EventInput
	if !httpx.DecodeJSONBody(w, r, &ev) {
		return
	}
	if ev.ProductID == "" {
		httpx.WriteJSON(w, 400, map[string]string{"error": "missing product_id"})
		return
	}
	ev.Kind = "click_out"
	if ev.Value == 0 {
		ev.Value = 1.0
	}
	if ev.At == "" {
		ev.At = time.Now().UTC().Format(time.RFC3339)
	}

	ctx := r.Context()
	created, err := s.writeEvent(ctx, userID, ev, r.Header.Get("X-Client-Version"))
	if err != nil {
		httpx.WriteJSON(w, 500, map[string]string{"error": "clickout write: " + err.Error()})
		return
	}
	if created {
		if err := s.incrementProductStats(ctx, ev.ProductID, ev.Kind, ev.Value); err != nil {
			log.Printf("clickout stats increment error: %v", err)
		}
		s.applyEventToUserProfile(ctx, userID, ev)
	}
	httpx.WriteJSON(w, 200, map[string]interface{}{"status": "ok", "recorded": created})
}


func (s *Service) applyEventToUserProfile(ctx context.Context, uid string, ev EventInput) {
	if s.affinity == nil {
		return
	}
	var prodEmb []float32
	var prodName, prodBrand string

	if idx := s.indexStore.Get(); idx != nil {
		if pi, ok := idx.ProductMap[ev.ProductID]; ok && idx.Dims > 0 {
			off := pi * idx.Dims
			if off+idx.Dims <= len(idx.ProductEmb) {
				prodEmb = idx.ProductEmb[off : off+idx.Dims]
			}
		}
		if meta, ok := idx.Meta[ev.ProductID]; ok {
			prodName = meta.Name
			if ev.Category == "" {
				ev.Category = meta.Category
			}
			if ev.Price == nil && meta.Price != nil {
				ev.Price = meta.Price
			}
		}
	}

	s.affinity.ApplyEvent(ctx, uid, profile.InteractionSignal{
		ProductID: ev.ProductID,
		Category:  ev.Category,
		Kind:      ev.Kind,
		Value:     ev.Value,
		At:        ev.At,
		Name:      ev.Name,
		Price:     ev.Price,
	}, prodEmb, prodName, prodBrand, profile.DefaultEventWeights())
}
