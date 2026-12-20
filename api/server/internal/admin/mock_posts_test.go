package admin

import "testing"

func TestPickMockReviewCaption(t *testing.T) {
	if got := pickMockReviewCaption("121", "Smart TV Samsung 50 4K", 0); got == "" {
		t.Fatal("expected non-empty caption for TV")
	}
	if got := pickMockReviewCaption("117_clima", "Split Inverter 12000", 1); got == "" {
		t.Fatal("expected non-empty caption for climate")
	}
}
