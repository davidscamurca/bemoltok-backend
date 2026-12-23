package merchandising

import (
	"context"
	"log"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/api/iterator"
)

func (e *Engine) StartSync(ctx context.Context, fs *firestore.Client) {
	if fs == nil {
		return
	}
	// Initial load
	if rules, err := loadMerchRulesFromFirestore(ctx, fs); err == nil {
		e.CompileRules(rules, time.Now().UTC())
	} else {
		log.Printf("merchandising initial load error: %v", err)
	}

	// Real-time Firestore Snapshot Listener
	go func() {
		iter := fs.Collection(RulesCollection).Snapshots(ctx)
		defer iter.Stop()
		for {
			snap, err := iter.Next()
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				log.Printf("merchandising snapshot error: %v", err)
				time.Sleep(5 * time.Second)
				continue
			}
			var rules []MerchandisingRule
			for {
				doc, derr := snap.Documents.Next()
				if derr == iterator.Done {
					break
				}
				if derr != nil {
					log.Printf("merchandising snapshot doc iter error: %v", derr)
					break
				}
				var r MerchandisingRule
				if err := doc.DataTo(&r); err != nil {
					continue
				}
				if r.ID == "" {
					r.ID = doc.Ref.ID
				}
				rules = append(rules, r)
			}
			e.CompileRules(rules, time.Now().UTC())
		}
	}()

	// Periodic window check (StartsAt/EndsAt transitions)
	go func() {
		ticker := time.NewTicker(1 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				e.mu.RLock()
				cur := make([]MerchandisingRule, len(e.rules))
				copy(cur, e.rules)
				e.mu.RUnlock()
				e.CompileRules(cur, time.Now().UTC())
			}
		}
	}()
}

func loadMerchRulesFromFirestore(ctx context.Context, fs *firestore.Client) ([]MerchandisingRule, error) {
	iter := fs.Collection(RulesCollection).Documents(ctx)
	defer iter.Stop()
	var rules []MerchandisingRule
	for {
		doc, err := iter.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return nil, err
		}
		var r MerchandisingRule
		if err := doc.DataTo(&r); err != nil {
			continue
		}
		if r.ID == "" {
			r.ID = doc.Ref.ID
		}
		rules = append(rules, r)
	}
	return rules, nil
}

// ── Admin HTTP Handlers ───────────────────────────────────────────────────────

