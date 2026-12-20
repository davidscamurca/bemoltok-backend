package main

import (
	"context"
	"fmt"
	"math"
	"testing"
	"time"
)

func TestTokenizeProduct(t *testing.T) {
	tokens := tokenizeProduct("Smart TV LED 50\" Samsung Crystal 4K para Sala", "Samsung")
	want := map[string]bool{
		"smart": true, "tv": true, "led": true, "50": true,
		"samsung": true, "crystal": true, "4k": true, "sala": true,
	}
	if len(tokens) != len(want) {
		t.Fatalf("expected %d tokens, got %d: %v", len(want), len(tokens), tokens)
	}
	for _, tok := range tokens {
		if !want[tok] {
			t.Fatalf("unexpected token %q in %v", tok, tokens)
		}
	}
	// Accents stripped and stopwords excluded
	acc := tokenizeProduct("Fogão Elétrico de Inox sem Tampa", "")
	for _, tok := range acc {
		if tok == "de" || tok == "sem" {
			t.Fatalf("stopword %q should be excluded", tok)
		}
	}
	foundFogao := false
	for _, tok := range acc {
		if tok == "fogao" {
			foundFogao = true
		}
	}
	if !foundFogao {
		t.Fatalf("expected stripped 'fogao', got %v", acc)
	}
}

func TestUserProfileApplyEventAndScoring(t *testing.T) {
	store := NewUserProfileStore(nil, 100)
	ctx := context.Background()
	weights := DefaultEventWeights()
	now := time.Now().UTC()

	price := 2400.0
	emb := []float32{0.6, 0.8}
	store.ApplyEvent(ctx, "u1", EventInput{
		ProductID: "P1",
		Category:  "tv",
		Kind:      "like",
		Value:     1.0,
		At:        now.Format(time.RFC3339),
		Name:      "Smart TV Samsung 50",
		Price:     &price,
	}, emb, "Smart TV Samsung 50", "Samsung", weights)

	prof := store.GetOrLoad(ctx, "u1")
	if prof.SessionEventCount != 1 {
		t.Fatalf("expected SessionEventCount=1, got %d", prof.SessionEventCount)
	}
	// SessionVector must be L2-normalized (~1.0 norm)
	var normSq float64
	for _, v := range prof.SessionVector {
		normSq += float64(v * v)
	}
	if math.Abs(math.Sqrt(normSq)-1.0) > 1e-5 {
		t.Fatalf("expected L2 norm 1.0, got %f", math.Sqrt(normSq))
	}
	if !prof.IsConsumed("P1") {
		t.Fatalf("expected P1 to be marked consumed after like")
	}

	// CategoryAffinity at 0h vs 72h vs 144h
	aff0 := prof.CategoryAffinity("tv", now, 72.0)
	aff72 := prof.CategoryAffinity("tv", now.Add(72*time.Hour), 72.0)
	aff144 := prof.CategoryAffinity("tv", now.Add(144*time.Hour), 72.0)
	if !(aff0 > aff72 && aff72 > aff144 && aff144 > 0) {
		t.Fatalf("expected monotonic time decay: 0h=%f, 72h=%f, 144h=%f", aff0, aff72, aff144)
	}

	// TokenAffinity
	tokAff := prof.TokenAffinity([]string{"smart", "tv", "samsung"}, now, 72.0)
	if tokAff <= 0 {
		t.Fatalf("expected positive token affinity, got %f", tokAff)
	}

	// PriceCloseness: exact price -> 1.0, far price -> lower
	cExact, ok := prof.PriceCloseness(2400.0)
	if !ok || math.Abs(cExact-1.0) > 1e-6 {
		t.Fatalf("expected closeness 1.0 at exact price, got %f (ok=%v)", cExact, ok)
	}
	cFar, ok := prof.PriceCloseness(6000.0)
	if !ok || cFar >= cExact {
		t.Fatalf("expected lower closeness for 6000.0, got %f", cFar)
	}

	// Skip event: negative direction & consumed
	store.ApplyEvent(ctx, "u1", EventInput{
		ProductID: "P2",
		Category:  "moveis",
		Kind:      "skip",
		Value:     1.0,
		At:        now.Format(time.RFC3339),
	}, []float32{-1, 0}, "Sofa 3 Lugares", "", weights)
	prof = store.GetOrLoad(ctx, "u1")
	if prof.CategoryAffinity("moveis", now, 72.0) >= 0 {
		t.Fatalf("expected negative affinity for skipped category")
	}
	if !prof.IsConsumed("P2") {
		t.Fatalf("expected skipped P2 to be consumed")
	}

	// View event: increments SeenCounts, NOT consumed
	store.ApplyEvent(ctx, "u1", EventInput{
		ProductID: "P3",
		Category:  "tv",
		Kind:      "view",
		Value:     1.0,
		At:        now.Format(time.RFC3339),
	}, nil, "TV LG", "LG", weights)
	store.ApplyEvent(ctx, "u1", EventInput{
		ProductID: "P3",
		Category:  "tv",
		Kind:      "view",
		Value:     1.0,
		At:        now.Format(time.RFC3339),
	}, nil, "TV LG", "LG", weights)
	prof = store.GetOrLoad(ctx, "u1")
	if prof.IsConsumed("P3") {
		t.Fatalf("view should not mark P3 as consumed")
	}
	if prof.SeenCount("P3") != 2 {
		t.Fatalf("expected SeenCount(P3)=2, got %d", prof.SeenCount("P3"))
	}
}

func TestUserProfileRingBufferAndLRU(t *testing.T) {
	store := NewUserProfileStore(nil, 2)
	ctx := context.Background()
	weights := DefaultEventWeights()

	// Consumed ring buffer cap at 300
	for i := 0; i < 320; i++ {
		store.ApplyEvent(ctx, "u_ring", EventInput{
			ProductID: fmt.Sprintf("P_%d", i),
			Category:  "cat",
			Kind:      "like",
			Value:     1.0,
		}, nil, "Prod", "", weights)
	}
	prof := store.GetOrLoad(ctx, "u_ring")
	if len(prof.ConsumedIDs) != maxConsumedRingSize {
		t.Fatalf("expected ConsumedIDs capped at %d, got %d", maxConsumedRingSize, len(prof.ConsumedIDs))
	}
	if prof.IsConsumed("P_0") {
		t.Fatalf("expected oldest P_0 to be evicted from ring buffer")
	}
	if !prof.IsConsumed("P_319") {
		t.Fatalf("expected newest P_319 to remain in ring buffer")
	}

	// LRU cap at 2 users
	_ = store.GetOrLoad(ctx, "u_2")
	time.Sleep(2 * time.Millisecond)
	_ = store.GetOrLoad(ctx, "u_3")

	store.mu.Lock()
	nCached := len(store.profiles)
	_, hasRing := store.profiles["u_ring"]
	store.mu.Unlock()
	if nCached != 2 || hasRing {
		t.Fatalf("expected LRU size 2 without u_ring, got size=%d hasRing=%v", nCached, hasRing)
	}
}

func TestEventWeightsV21Signals(t *testing.T) {
	w := DefaultEventWeights()
	if got := w.WeightOf("scroll_back", 1); math.Abs(got-1.0) > 1e-6 {
		t.Fatalf("scroll_back weight: got %v want 1.0", got)
	}
	if got := w.WeightOf("carousel_swipe", 1); math.Abs(got-0.6) > 1e-6 {
		t.Fatalf("carousel_swipe(1) weight: got %v want 0.6", got)
	}
	if got := w.WeightOf("carousel_swipe", 5); math.Abs(got-1.8) > 1e-6 {
		t.Fatalf("carousel_swipe(5) capped weight: got %v want 1.8", got)
	}
	if got := w.WeightOf("search_intent", 1); math.Abs(got-1.2) > 1e-6 {
		t.Fatalf("search_intent weight: got %v want 1.2", got)
	}
	if got := w.WeightOf("related_open", 1); math.Abs(got-0.8) > 1e-6 {
		t.Fatalf("related_open weight: got %v want 0.8", got)
	}

	store := NewUserProfileStore(nil, 10)
	ctx := context.Background()
	emb := []float32{1, 0, 0, 0}
	for _, kind := range []string{"scroll_back", "carousel_swipe", "search_intent", "related_open"} {
		store.ApplyEvent(ctx, "u_v21", EventInput{
			ProductID: "SKU100",
			Category:  "121",
			Kind:      kind,
			Value:     1.0,
			Name:      "Smart TV Samsung 50",
		}, emb, "Smart TV Samsung 50", "Samsung", w)
	}
	prof := store.GetOrLoad(ctx, "u_v21")
	if prof.SessionEventCount != 4 {
		t.Fatalf("expected 4 session events, got %d", prof.SessionEventCount)
	}
	if len(prof.SessionVector) != 4 || math.Abs(float64(prof.SessionVector[0])-1.0) > 1e-5 {
		t.Fatalf("unexpected SessionVector: %v", prof.SessionVector)
	}
	if prof.IsConsumed("SKU100") {
		t.Fatalf("implicit signals should not mark SKU100 as consumed")
	}
	if prof.CategoryScores["121"].Score <= 3.5 {
		t.Fatalf("expected combined category score > 3.5, got %v", prof.CategoryScores["121"].Score)
	}
}
