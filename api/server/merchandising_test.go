package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bemol/bmltok-api/internal/catalog"
)

func newTestMerchIndex() *catalog.Index {
	p1 := 2400.0
	p2 := 2600.0
	p3 := 1800.0
	p4 := 250.0
	return &catalog.Index{
		ClientMap:  map[string]int{"cli_1": 0},
		ProductMap: map[string]int{"P_SAMS": 0, "P_LG": 1, "P_SOFA": 2, "P_CAFET": 3},
		ClientEmb:  []float32{1, 0},
		ProductEmb: []float32{0.7, 0, 0.9, 0, 0.3, 0, 0.2, 0},
		ProductPop: []float32{0.6, 0.7, 0.5, 0.4},
		ClientIDs:  []string{"cli_1"},
		ProductIDs: []string{"P_SAMS", "P_LG", "P_SOFA", "P_CAFET"},
		Meta: map[string]catalog.ProductMeta{
			"P_SAMS":  {Name: "Smart TV Samsung 50 Crystal 4K", Category: "tv", Price: &p1},
			"P_LG":    {Name: "Smart TV LG 55 4K", Category: "tv", Price: &p2},
			"P_SOFA":  {Name: "Sofa 3 Lugares Retratil", Category: "moveis", Price: &p3},
			"P_CAFET": {Name: "Cafeteira Mondial 15 Xicaras", Category: "eletroportateis", Price: &p4},
		},
		Dims:  2,
		Alpha: 0.7,
	}
}

func TestValidateMerchandisingRule(t *testing.T) {
	valid := MerchandisingRule{
		Name:   "Semana Samsung",
		Active: true,
		Target: MerchTarget{Tokens: []string{"samsung"}},
		Action: MerchAction{Mode: "boost", Multiplier: 1.4},
	}
	if err := ValidateMerchandisingRule(&valid); err != nil {
		t.Fatalf("expected valid rule, got %v", err)
	}

	badMode := valid
	badMode.Action.Mode = "unknown"
	if err := ValidateMerchandisingRule(&badMode); err == nil {
		t.Fatalf("expected error for invalid mode")
	}

	badMult := valid
	badMult.Action.Multiplier = 3.5
	if err := ValidateMerchandisingRule(&badMult); err == nil {
		t.Fatalf("expected error for multiplier > 2.0")
	}

	badTarget := valid
	badTarget.Target = MerchTarget{}
	if err := ValidateMerchandisingRule(&badTarget); err == nil {
		t.Fatalf("expected error for empty target")
	}

	now := time.Now()
	past := now.Add(-1 * time.Hour)
	badDates := valid
	badDates.StartsAt = &now
	badDates.EndsAt = &past
	if err := ValidateMerchandisingRule(&badDates); err == nil {
		t.Fatalf("expected error when ends_at <= starts_at")
	}
}

func TestMerchandisingCompileAndConflicts(t *testing.T) {
	idx := newTestMerchIndex()
	eng := NewMerchandisingEngine(idx)
	now := time.Now().UTC()

	pastStart := now.Add(-48 * time.Hour)
	pastEnd := now.Add(-24 * time.Hour)
	pMin := 2000.0
	pMax := 2500.0

	rules := []MerchandisingRule{
		{
			ID:     "r_samsung",
			Name:   "Semana Samsung",
			Active: true,
			Target: MerchTarget{Tokens: []string{"samsung"}, PriceMin: &pMin, PriceMax: &pMax},
			Action: MerchAction{Mode: "boost", Multiplier: 1.45},
		},
		{
			ID:     "r_tv_cat",
			Name:   "TVs +20%",
			Active: true,
			Target: MerchTarget{Categories: []string{"tv"}},
			Action: MerchAction{Mode: "boost", Multiplier: 1.20},
		},
		{
			ID:     "r_block_sofa",
			Name:   "Ocultar Sofa",
			Active: true,
			Target: MerchTarget{ProductIDs: []string{"P_SOFA"}},
			Action: MerchAction{Mode: "block", Multiplier: 0},
		},
		{
			ID:       "r_expired",
			Name:     "Expirada",
			Active:   true,
			StartsAt: &pastStart,
			EndsAt:   &pastEnd,
			Target:   MerchTarget{Categories: []string{"eletroportateis"}},
			Action:   MerchAction{Mode: "boost", Multiplier: 1.9},
		},
		{
			ID:     "r_quota",
			Name:   "Slot Cafeteira",
			Active: true,
			Target: MerchTarget{Categories: []string{"eletroportateis"}},
			Action: MerchAction{Mode: "slot_quota", Multiplier: 1.0, QuotaEveryN: 4},
		},
	}

	eng.CompileRules(rules, now)
	snap := eng.Snapshot()

	// P_SAMS matches both r_samsung (1.45) and r_tv_cat (1.20) -> max = 1.45
	if snap.Mult[0] != 1.45 {
		t.Fatalf("expected P_SAMS multiplier 1.45, got %f", snap.Mult[0])
	}
	// P_LG matches r_tv_cat -> 1.20
	if snap.Mult[1] != 1.20 {
		t.Fatalf("expected P_LG multiplier 1.20, got %f", snap.Mult[1])
	}
	// P_SOFA is blocked
	if !snap.Blocked[2] || snap.Mult[2] != 0 {
		t.Fatalf("expected P_SOFA blocked, got blocked=%v mult=%f", snap.Blocked[2], snap.Mult[2])
	}
	// P_CAFET: r_expired is ignored, multiplier remains 1.0, quota rule active
	if snap.Mult[3] != 1.0 {
		t.Fatalf("expected P_CAFET mult 1.0 (expired rule ignored), got %f", snap.Mult[3])
	}
	if len(snap.QuotaRules) != 1 || snap.QuotaRules[0].EveryN != 4 {
		t.Fatalf("expected 1 quota rule with EveryN=4, got %+v", snap.QuotaRules)
	}
}

func TestMerchandisingAdminHandlersAndPreview(t *testing.T) {
	idx := newTestMerchIndex()
	srv := &Server{
		indexStore: catalog.NewIndexStore(idx),
		adminToken: "secret-admin",
		merch:      NewMerchandisingEngine(idx),
	}

	// 1. POST /admin/merchandising/rules
	body, _ := json.Marshal(MerchandisingRule{
		ID:     "rule_sams",
		Name:   "Promover Samsung",
		Active: true,
		Target: MerchTarget{Tokens: []string{"samsung"}},
		Action: MerchAction{Mode: "boost", Multiplier: 1.6},
	})
	req := httptest.NewRequest(http.MethodPost, "/admin/merchandising/rules", bytes.NewReader(body))
	req.Header.Set("X-Admin-Token", "secret-admin")
	rr := httptest.NewRecorder()
	srv.authService().RequireAdmin(srv.handleAdminMerchandisingRules)(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rr.Code, rr.Body.String())
	}

	// 2. GET /admin/merchandising/rules
	req = httptest.NewRequest(http.MethodGet, "/admin/merchandising/rules", nil)
	req.Header.Set("X-Admin-Token", "secret-admin")
	rr = httptest.NewRecorder()
	srv.authService().RequireAdmin(srv.handleAdminMerchandisingRules)(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr.Code)
	}
	var listResp struct {
		Rules []MerchRuleWithStats `json:"rules"`
	}
	if err := json.NewDecoder(rr.Body).Decode(&listResp); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(listResp.Rules) != 1 || listResp.Rules[0].MatchedCount != 1 {
		t.Fatalf("expected 1 rule with matched_count=1, got %+v", listResp.Rules)
	}

	// 3. POST /admin/merchandising/preview
	prevBody, _ := json.Marshal(merchPreviewRequest{ClientID: "cli_1", K: 4})
	req = httptest.NewRequest(http.MethodPost, "/admin/merchandising/preview", bytes.NewReader(prevBody))
	req.Header.Set("X-Admin-Token", "secret-admin")
	rr = httptest.NewRecorder()
	srv.authService().RequireAdmin(srv.handleAdminMerchandisingPreview)(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 on preview, got %d: %s", rr.Code, rr.Body.String())
	}
	var prevResp struct {
		WithRule []merchPreviewItem `json:"with_rule"`
	}
	if err := json.NewDecoder(rr.Body).Decode(&prevResp); err != nil {
		t.Fatalf("decode preview: %v", err)
	}
	if len(prevResp.WithRule) == 0 || prevResp.WithRule[0].ProductID != "P_SAMS" {
		t.Fatalf("expected P_SAMS promoted to #1 in preview, got %+v", prevResp.WithRule)
	}

	// 4. DELETE /admin/merchandising/rules/rule_sams
	req = httptest.NewRequest(http.MethodDelete, "/admin/merchandising/rules/rule_sams", nil)
	req.Header.Set("X-Admin-Token", "secret-admin")
	rr = httptest.NewRecorder()
	srv.authService().RequireAdmin(srv.handleAdminMerchandisingRulesSub)(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 on delete, got %d", rr.Code)
	}
	if len(srv.merch.ListWithStats()) != 0 {
		t.Fatalf("expected 0 rules after delete")
	}
}
