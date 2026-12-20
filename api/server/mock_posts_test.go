package main

import (
	"testing"
	"time"
)

func TestResolvePostMediaURLMockOnly(t *testing.T) {
	srv := &Server{}
	mockURL := "https://bemol.vteximg.com.br/arquivos/ids/12345/prod.jpg"

	got, err := srv.resolvePostMediaURL(PostDoc{IsMock: true}, mockURL)
	if err != nil {
		t.Fatalf("expected mock HTTPS url to resolve without GCS, got err: %v", err)
	}
	if got != mockURL {
		t.Fatalf("got %q, want %q", got, mockURL)
	}
}

func TestSortEligiblePostsOrder(t *testing.T) {
	t1 := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Hour)
	posts := []eligiblePost{
		{doc: PostDoc{ID: "sim1", PublishedAt: &t2}, eligibility: "similar"},
		{doc: PostDoc{ID: "mock1", PublishedAt: &t1}, eligibility: "mock"},
		{doc: PostDoc{ID: "pool1", PublishedAt: &t1}, eligibility: "pool"},
		{doc: PostDoc{ID: "mock2", PublishedAt: &t2}, eligibility: "mock"},
	}
	sortEligiblePosts(posts)

	want := []string{"pool1", "mock2", "mock1", "sim1"}
	for i, id := range want {
		if posts[i].doc.ID != id {
			t.Fatalf("position %d: got %s, want %s", i, posts[i].doc.ID, id)
		}
	}
}

func TestPickMockReviewCaption(t *testing.T) {
	if got := pickMockReviewCaption("121", "Smart TV Samsung 50 4K", 0); got == "" {
		t.Fatal("expected non-empty caption for TV")
	}
	if got := pickMockReviewCaption("117_clima", "Split Inverter 12000", 1); got == "" {
		t.Fatal("expected non-empty caption for climate")
	}
}
