package catalog

import "testing"

func TestTokenizeProduct(t *testing.T) {
	tokens := TokenizeProduct("Smart TV LED 50\" Samsung Crystal 4K para Sala", "Samsung")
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
	acc := TokenizeProduct("Fogão Elétrico de Inox sem Tampa", "")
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

func TestEffectiveProductCategoryAndDisplayNames(t *testing.T) {
	if got := EffectiveProductCategory("102", "Modulo Taramps Automotivo"); got != "102_auto" {
		t.Fatalf("got %q, want 102_auto", got)
	}
	if got := EffectiveProductCategory("117", "Ar Condicionado Split 12000 BTUs"); got != "117_clima" {
		t.Fatalf("got %q, want 117_clima", got)
	}
	if got := EffectiveProductCategory("113", "Mangueira de Jardim 20m"); got != "113_jardim" {
		t.Fatalf("got %q, want 113_jardim", got)
	}
	if got := EffectiveProductCategory("134", "Detergente Neutro 500ml"); got != "134_limpeza" {
		t.Fatalf("got %q, want 134_limpeza", got)
	}
	if got := EffectiveProductCategory("114", "Filamento PLA 1kg"); got != "114_3d" {
		t.Fatalf("got %q, want 114_3d", got)
	}
	if got := EffectiveProductCategory("126", "Smartphone Galaxy"); got != "126" {
		t.Fatalf("got %q, want 126", got)
	}
	if got := CategoryDisplayName("126"); got != "Celulares & Telefonia" {
		t.Fatalf("got %q", got)
	}
	if got := CategoryDisplayName("unknown_code"); got != "unknown_code" {
		t.Fatalf("got %q", got)
	}
	order := OnboardingCategoryOrder()
	if len(order) != 24 {
		t.Fatalf("len(OnboardingCategoryOrder())=%d, want 24", len(order))
	}
	// Mutating returned slice must not affect internal constant order.
	order[0] = "MUTATED"
	if OnboardingCategoryOrder()[0] == "MUTATED" {
		t.Fatal("OnboardingCategoryOrder must return a copy")
	}
}
