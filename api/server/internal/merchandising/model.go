package merchandising

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	RulesCollection = "merchandising_rules"
	maxMerchMultiplierCap        = float32(2.0)
)

type MerchTarget struct {
	Tokens     []string `json:"tokens,omitempty"      firestore:"tokens,omitempty"`
	Categories []string `json:"categories,omitempty"  firestore:"categories,omitempty"`
	ProductIDs []string `json:"product_ids,omitempty" firestore:"product_ids,omitempty"`
	PriceMin   *float64 `json:"price_min,omitempty"   firestore:"price_min,omitempty"`
	PriceMax   *float64 `json:"price_max,omitempty"   firestore:"price_max,omitempty"`
}

type MerchAction struct {
	Mode        string  `json:"mode"                    firestore:"mode"` // "boost" | "slot_quota" | "pin" | "block"
	Multiplier  float32 `json:"multiplier"              firestore:"multiplier"`
	Additive    float32 `json:"additive"                firestore:"additive"`
	QuotaEveryN int     `json:"quota_every_n,omitempty" firestore:"quota_every_n,omitempty"`
}

type MerchandisingRule struct {
	ID           string      `json:"id"                      firestore:"id"`
	Name         string      `json:"name"                    firestore:"name"`
	Active       bool        `json:"active"                  firestore:"active"`
	Priority     int         `json:"priority"                firestore:"priority"`
	StartsAt     *time.Time  `json:"starts_at,omitempty"     firestore:"starts_at,omitempty"`
	EndsAt       *time.Time  `json:"ends_at,omitempty"       firestore:"ends_at,omitempty"`
	Target       MerchTarget `json:"target"                  firestore:"target"`
	Action       MerchAction `json:"action"                  firestore:"action"`
	CreatedAt    time.Time   `json:"created_at,omitempty"    firestore:"created_at,omitempty"`
	CreatedBy    string      `json:"created_by,omitempty"    firestore:"created_by,omitempty"`
	UpdatedAt    time.Time   `json:"updated_at,omitempty"    firestore:"updated_at,omitempty"`
	UpdatedBy    string      `json:"updated_by,omitempty"    firestore:"updated_by,omitempty"`
	ChangeReason string      `json:"change_reason,omitempty" firestore:"change_reason,omitempty"`
}

type MerchRuleWithStats struct {
	MerchandisingRule
	MatchedCount int `json:"matched_count"`
}

type QuotaRule struct {
	RuleID      string
	EveryN      int
	EligibleSet map[int]struct{}
}

type CompiledMerch struct {
	Mult       []float32
	Add        []float32
	Blocked    []bool
	QuotaRules []QuotaRule
}

func ValidateRule(r *MerchandisingRule) error {
	if r == nil {
		return errors.New("rule is nil")
	}
	if strings.TrimSpace(r.Name) == "" {
		return errors.New("name is required")
	}
	switch r.Action.Mode {
	case "boost", "slot_quota", "pin", "block":
	default:
		return fmt.Errorf("invalid action mode %q (allowed: boost, slot_quota, pin, block)", r.Action.Mode)
	}
	if r.Action.Multiplier < 0.0 || r.Action.Multiplier > maxMerchMultiplierCap {
		return fmt.Errorf("multiplier must be between 0.0 and %.1f", maxMerchMultiplierCap)
	}
	if r.Action.Additive < -1.0 || r.Action.Additive > 1.0 {
		return errors.New("additive must be between -1.0 and 1.0")
	}
	if r.Action.QuotaEveryN < 0 || r.Action.QuotaEveryN > 50 {
		return errors.New("quota_every_n must be between 0 and 50")
	}
	if r.Action.Mode == "slot_quota" && r.Action.QuotaEveryN < 1 {
		return errors.New("quota_every_n must be >= 1 for slot_quota mode")
	}
	hasTarget := len(r.Target.Tokens) > 0 ||
		len(r.Target.Categories) > 0 ||
		len(r.Target.ProductIDs) > 0 ||
		r.Target.PriceMin != nil ||
		r.Target.PriceMax != nil
	if !hasTarget {
		return errors.New("at least one target selector is required")
	}
	if r.Target.PriceMin != nil && r.Target.PriceMax != nil && *r.Target.PriceMax < *r.Target.PriceMin {
		return errors.New("price_max must be >= price_min")
	}
	if r.StartsAt != nil && r.EndsAt != nil && !r.EndsAt.After(*r.StartsAt) {
		return errors.New("ends_at must be after starts_at")
	}
	return nil
}

