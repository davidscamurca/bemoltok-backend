package main

import (
	"context"
	"log"
	"math"
	"strings"
	"sync"
	"time"
	"unicode"

	"cloud.google.com/go/firestore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	userProfilesCollection = "user_profiles"
	defaultMaxCachedUsers  = 10000
	maxConsumedRingSize    = 300
	maxSeenCountsSize      = 300
)

type TimedScore struct {
	Score     float64   `json:"score"      firestore:"score"`
	UpdatedAt time.Time `json:"updated_at" firestore:"updated_at"`
}

type PriceStats struct {
	WeightedSum   float64 `json:"weighted_sum"    firestore:"weighted_sum"`
	WeightedSqSum float64 `json:"weighted_sq_sum" firestore:"weighted_sq_sum"`
	WeightSum     float64 `json:"weight_sum"      firestore:"weight_sum"`
}

type EventWeights struct {
	ClickOut           float64
	Bookmark           float64
	Share              float64
	Like               float64
	Comment            float64
	DwellPerSecond     float64
	DwellSecondsCap    float64
	View               float64
	Skip               float64
	Unlike             float64
	ScrollBack         float64
	CarouselSwipe      float64
	CarouselSwipeCap   float64
	SearchIntent       float64
	RelatedOpen        float64
	HalfLifeHours      float64
	SessionDecayLambda float64
}

func DefaultEventWeights() EventWeights {
	return EventWeights{
		ClickOut:           3.00,
		Bookmark:           2.20,
		Share:              1.80,
		Like:               1.50,
		Comment:            1.20,
		DwellPerSecond:     0.15,
		DwellSecondsCap:    6.0,
		View:               0.02,
		Skip:               -0.80,
		Unlike:             -1.50,
		ScrollBack:         1.00,
		CarouselSwipe:      0.60,
		CarouselSwipeCap:   3.0,
		SearchIntent:       1.20,
		RelatedOpen:        0.80,
		HalfLifeHours:      72.0,
		SessionDecayLambda: 0.90,
	}
}

func (w EventWeights) WeightOf(kind string, value float64) float64 {
	if value == 0 && kind != "dwell" && kind != "carousel_swipe" {
		value = 1.0
	}
	switch kind {
	case "click_out":
		return w.ClickOut * value
	case "bookmark":
		return w.Bookmark * value
	case "share":
		return w.Share * value
	case "like":
		return w.Like * value
	case "comment":
		return w.Comment * value
	case "dwell":
		capped := math.Min(math.Max(value, 0), w.DwellSecondsCap)
		return w.DwellPerSecond * capped
	case "view":
		return w.View * value
	case "skip":
		return w.Skip * value
	case "unlike":
		return w.Unlike * value
	case "scroll_back":
		return w.ScrollBack * value
	case "carousel_swipe":
		capVal := w.CarouselSwipeCap
		if capVal <= 0 {
			capVal = 3.0
		}
		capped := math.Min(math.Max(value, 0), capVal)
		return w.CarouselSwipe * capped
	case "search_intent":
		return w.SearchIntent * value
	case "related_open":
		return w.RelatedOpen * value
	default:
		return 0
	}
}

type UserAffinityProfile struct {
	UID                 string                `json:"uid"                            firestore:"uid"`
	SessionVector       []float32             `json:"session_vector"                 firestore:"session_vector"`
	SessionEventCount   int                   `json:"session_event_count"            firestore:"session_event_count"`
	PreferredCategories []string              `json:"preferred_categories,omitempty" firestore:"preferred_categories,omitempty"`
	OnboardingCompleted bool                  `json:"onboarding_completed"           firestore:"onboarding_completed"`
	CategoryScores      map[string]TimedScore `json:"category_scores"                firestore:"category_scores"`
	TokenScores         map[string]TimedScore `json:"token_scores"                   firestore:"token_scores"`
	PriceStats          PriceStats            `json:"price_stats"                    firestore:"price_stats"`
	ConsumedIDs         []string              `json:"consumed_ids"                   firestore:"consumed_ids"`
	SeenCounts          map[string]int        `json:"seen_counts"                    firestore:"seen_counts"`
	UpdatedAt           time.Time             `json:"updated_at"                     firestore:"updated_at"`

	dirty      bool
	lastAccess time.Time
}

func newEmptyUserProfile(uid string, now time.Time) *UserAffinityProfile {
	return &UserAffinityProfile{
		UID:            uid,
		CategoryScores: make(map[string]TimedScore),
		TokenScores:    make(map[string]TimedScore),
		SeenCounts:     make(map[string]int),
		UpdatedAt:      now,
		lastAccess:     now,
	}
}

func (p *UserAffinityProfile) ensureMaps() {
	if p.CategoryScores == nil {
		p.CategoryScores = make(map[string]TimedScore)
	}
	if p.TokenScores == nil {
		p.TokenScores = make(map[string]TimedScore)
	}
	if p.SeenCounts == nil {
		p.SeenCounts = make(map[string]int)
	}
}

func (p *UserAffinityProfile) clone() *UserAffinityProfile {
	cp := *p
	if len(p.SessionVector) > 0 {
		cp.SessionVector = make([]float32, len(p.SessionVector))
		copy(cp.SessionVector, p.SessionVector)
	}
	if len(p.ConsumedIDs) > 0 {
		cp.ConsumedIDs = make([]string, len(p.ConsumedIDs))
		copy(cp.ConsumedIDs, p.ConsumedIDs)
	}
	if len(p.PreferredCategories) > 0 {
		cp.PreferredCategories = make([]string, len(p.PreferredCategories))
		copy(cp.PreferredCategories, p.PreferredCategories)
	}
	cp.CategoryScores = make(map[string]TimedScore, len(p.CategoryScores))
	for k, v := range p.CategoryScores {
		cp.CategoryScores[k] = v
	}
	cp.TokenScores = make(map[string]TimedScore, len(p.TokenScores))
	for k, v := range p.TokenScores {
		cp.TokenScores[k] = v
	}
	cp.SeenCounts = make(map[string]int, len(p.SeenCounts))
	for k, v := range p.SeenCounts {
		cp.SeenCounts[k] = v
	}
	return &cp
}

func timeDecayFactor(updatedAt, now time.Time, halfLifeHours float64) float64 {
	if halfLifeHours <= 0 || updatedAt.IsZero() {
		return 1.0
	}
	hours := now.Sub(updatedAt).Hours()
	if hours <= 0 {
		return 1.0
	}
	return math.Pow(0.5, hours/halfLifeHours)
}

func (p *UserAffinityProfile) CategoryAffinity(cat string, now time.Time, halfLifeHours float64) float64 {
	if p == nil || cat == "" {
		return 0
	}
	ts, ok := p.CategoryScores[cat]
	if !ok {
		return 0
	}
	decayed := ts.Score * timeDecayFactor(ts.UpdatedAt, now, halfLifeHours)
	return math.Tanh(decayed / 3.0)
}

func (p *UserAffinityProfile) TokenAffinity(tokens []string, now time.Time, halfLifeHours float64) float64 {
	if p == nil || len(tokens) == 0 || len(p.TokenScores) == 0 {
		return 0
	}
	var sum float64
	for _, tok := range tokens {
		if ts, ok := p.TokenScores[tok]; ok {
			sum += ts.Score * timeDecayFactor(ts.UpdatedAt, now, halfLifeHours)
		}
	}
	mean := sum / float64(len(tokens))
	return math.Tanh(mean / 1.5)
}

func (p *UserAffinityProfile) PriceCloseness(price float64) (float64, bool) {
	if p == nil || price <= 0 || p.PriceStats.WeightSum <= 0 {
		return 0, false
	}
	mean := p.PriceStats.WeightedSum / p.PriceStats.WeightSum
	if mean <= 0 {
		return 0, false
	}
	variance := (p.PriceStats.WeightedSqSum / p.PriceStats.WeightSum) - (mean * mean)
	if variance < 0 {
		variance = 0
	}
	spread := math.Max(math.Sqrt(variance), mean*0.25)
	dx := (price - mean) / spread
	return math.Exp(-0.5 * dx * dx), true
}

func (p *UserAffinityProfile) IsConsumed(productID string) bool {
	if p == nil || productID == "" {
		return false
	}
	for _, id := range p.ConsumedIDs {
		if id == productID {
			return true
		}
	}
	return false
}

func (p *UserAffinityProfile) SeenCount(productID string) int {
	if p == nil || p.SeenCounts == nil {
		return 0
	}
	return p.SeenCounts[productID]
}

var ptStopwords = map[string]struct{}{
	// Preposições / artigos PT-BR & EN
	"de": {}, "da": {}, "do": {}, "das": {}, "dos": {},
	"para": {}, "pra": {}, "com": {}, "sem": {}, "em": {},
	"no": {}, "na": {}, "nos": {}, "nas": {}, "por": {},
	"ao": {}, "aos": {}, "um": {}, "uma": {}, "uns": {}, "umas": {},
	"ou": {}, "que": {}, "se": {}, "the": {}, "and": {}, "for": {},
	// Sufixos internos SAP / Marketplace / cores / voltagem da Bemol (ruído)
	"bi": {}, "mbi": {}, "ebi": {}, "abi": {}, "asbi": {}, "mp": {},
	"pt": {}, "br": {}, "az": {}, "vm": {}, "cz": {}, "vd": {}, "rs": {},
	"ro": {}, "li": {}, "pr": {}, "bg": {}, "am": {}, "lj": {}, "dl": {},
	"biv": {}, "bivolt": {}, "110v": {}, "127v": {}, "220v": {},
	"preto": {}, "branco": {}, "azul": {}, "cinza": {}, "vermelho": {},
	"rosa": {}, "prata": {}, "inox": {}, "dourado": {}, "bege": {},
	"jg": {}, "cj": {}, "cx": {}, "un": {}, "kit": {}, "cxs": {},
}

// shortTokensAllowed preserves meaningful 2-character retail/brand tokens.
var shortTokensAllowed = map[string]struct{}{
	"tv": {}, "lg": {}, "hp": {}, "hd": {}, "4k": {}, "8k": {}, "5g": {}, "pc": {},
}

// Subcategory split keyword tables for the 5 "umbrella" SAP departments in Bemol's catalog.
var subcategoryRules = map[string][]struct {
	subCat   string
	keywords []string
}{
	"102": {{
		subCat: "102_auto",
		keywords: []string{
			"automot", "p/auto", "p/ auto", "carro", "veicul", "taramps", "stetsom",
			"pioneer", "central mult", "subwoofer", "corneta", "amplif", "modulo",
			"alto-falante", "alto falante", "tweeter", "driver", "cd player", "radio p/auto",
			"som auto", "multimidia",
		},
	}},
	"117": {{
		subCat:   "117_clima",
		keywords: []string{"split", "ar cond", "ar-cond", "climatizador", "cortina de ar", "inverter", "btus", "btu"},
	}},
	"113": {{
		subCat:   "113_jardim",
		keywords: []string{"vaso", "jardim", "grama", "mangueira", "regador", "semente", "adubo", "planta", "substrato", "podador"},
	}},
	"134": {{
		subCat:   "134_limpeza",
		keywords: []string{"detergente", "sabao", "amaciante", "desinfetante", "lava roupa", "lava-roupa", "incenso", "esponja", "agua sanitaria", "alvejante", "limpa "},
	}},
	"114": {{
		subCat:   "114_3d",
		keywords: []string{"filamento", "impressora 3d", "resina 3d", "pla ", "petg"},
	}},
}

func effectiveProductCategory(rawCat, productName string) string {
	cat := strings.TrimSpace(rawCat)
	rules, hasRules := subcategoryRules[cat]
	if !hasRules || productName == "" {
		return cat
	}
	var b strings.Builder
	b.Grow(len(productName))
	for _, r := range productName {
		b.WriteRune(stripAccentsRune(r))
	}
	norm := b.String()
	for _, rule := range rules {
		for _, kw := range rule.keywords {
			if strings.Contains(norm, kw) {
				return rule.subCat
			}
		}
	}
	return cat
}

func stripAccentsRune(r rune) rune {
	switch r {
	case 'á', 'à', 'â', 'ã', 'ä', 'Á', 'À', 'Â', 'Ã', 'Ä':
		return 'a'
	case 'é', 'è', 'ê', 'ë', 'É', 'È', 'Ê', 'Ë':
		return 'e'
	case 'í', 'ì', 'î', 'ï', 'Í', 'Ì', 'Î', 'Ï':
		return 'i'
	case 'ó', 'ò', 'ô', 'õ', 'ö', 'Ó', 'Ò', 'Ô', 'Õ', 'Ö':
		return 'o'
	case 'ú', 'ù', 'û', 'ü', 'Ú', 'Ù', 'Û', 'Ü':
		return 'u'
	case 'ç', 'Ç':
		return 'c'
	case 'ñ', 'Ñ':
		return 'n'
	default:
		return unicode.ToLower(r)
	}
}

func tokenizeProduct(name, brand string) []string {
	combined := strings.TrimSpace(name + " " + brand)
	if combined == "" {
		return nil
	}
	var b strings.Builder
	b.Grow(len(combined))
	for _, r := range combined {
		mapped := stripAccentsRune(r)
		if (mapped >= 'a' && mapped <= 'z') || (mapped >= '0' && mapped <= '9') {
			b.WriteRune(mapped)
		} else {
			b.WriteByte(' ')
		}
	}
	parts := strings.Fields(b.String())
	if len(parts) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(parts))
	out := make([]string, 0, len(parts))
	for _, tok := range parts {
		if len(tok) < 2 {
			continue
		}
		if len(tok) == 2 {
			isNum := tok[0] >= '0' && tok[0] <= '9' && tok[1] >= '0' && tok[1] <= '9'
			if _, ok := shortTokensAllowed[tok]; !ok && !isNum {
				continue
			}
		}
		if _, stop := ptStopwords[tok]; stop {
			continue
		}
		if _, dup := seen[tok]; dup {
			continue
		}
		seen[tok] = struct{}{}
		out = append(out, tok)
	}
	return out
}

type UserProfileStore struct {
	mu         sync.Mutex
	profiles   map[string]*UserAffinityProfile
	maxEntries int
	fs         *firestore.Client
}

func NewUserProfileStore(fs *firestore.Client, maxEntries int) *UserProfileStore {
	if maxEntries <= 0 {
		maxEntries = defaultMaxCachedUsers
	}
	return &UserProfileStore{
		profiles:   make(map[string]*UserAffinityProfile),
		maxEntries: maxEntries,
		fs:         fs,
	}
}

func (s *UserProfileStore) evictIfNeededLocked() {
	if len(s.profiles) < s.maxEntries {
		return
	}
	var oldestUID string
	var oldestTime time.Time
	first := true
	for uid, p := range s.profiles {
		if first || p.lastAccess.Before(oldestTime) {
			oldestUID = uid
			oldestTime = p.lastAccess
			first = false
		}
	}
	if oldestUID != "" {
		delete(s.profiles, oldestUID)
	}
}

func (s *UserProfileStore) GetOrLoad(ctx context.Context, uid string) *UserAffinityProfile {
	now := time.Now().UTC()

	s.mu.Lock()
	if p, ok := s.profiles[uid]; ok {
		p.lastAccess = now
		cp := p.clone()
		s.mu.Unlock()
		return cp
	}
	s.mu.Unlock()

	var loaded *UserAffinityProfile
	if s.fs != nil {
		snap, err := s.fs.Collection(userProfilesCollection).Doc(uid).Get(ctx)
		if err == nil && snap.Exists() {
			var p UserAffinityProfile
			if err := snap.DataTo(&p); err == nil {
				p.UID = uid
				p.ensureMaps()
				p.lastAccess = now
				loaded = &p
			}
		} else if err != nil && status.Code(err) != codes.NotFound {
			log.Printf("user_profile load error (uid=%s): %v", uid, err)
		}
	}
	if loaded == nil {
		loaded = newEmptyUserProfile(uid, now)
	}

	s.mu.Lock()
	if existing, ok := s.profiles[uid]; ok {
		existing.lastAccess = now
		cp := existing.clone()
		s.mu.Unlock()
		return cp
	}
	s.evictIfNeededLocked()
	s.profiles[uid] = loaded
	cp := loaded.clone()
	s.mu.Unlock()
	return cp
}

func (s *UserProfileStore) ApplyEvent(
	ctx context.Context,
	uid string,
	ev EventInput,
	productEmb []float32,
	productName, productBrand string,
	weights EventWeights,
) {
	if uid == "" || ev.ProductID == "" || ev.Kind == "" {
		return
	}
	now := time.Now().UTC()
	if ev.At != "" {
		if parsed, err := time.Parse(time.RFC3339, ev.At); err == nil {
			now = parsed.UTC()
		}
	}

	// Ensure profile is loaded before mutating.
	_ = s.GetOrLoad(ctx, uid)

	s.mu.Lock()
	defer s.mu.Unlock()

	p, ok := s.profiles[uid]
	if !ok {
		s.evictIfNeededLocked()
		p = newEmptyUserProfile(uid, now)
		s.profiles[uid] = p
	}
	p.ensureMaps()
	p.lastAccess = time.Now().UTC()
	p.UpdatedAt = now
	p.dirty = true

	w := weights.WeightOf(ev.Kind, ev.Value)

	// 1. Update SessionVector (L2-normalized)
	if len(productEmb) > 0 && w != 0 {
		if len(p.SessionVector) != len(productEmb) {
			p.SessionVector = make([]float32, len(productEmb))
		}
		lambda := float32(weights.SessionDecayLambda)
		wf := float32(w)
		var normSq float64
		for i := range p.SessionVector {
			val := lambda*p.SessionVector[i] + wf*productEmb[i]
			p.SessionVector[i] = val
			normSq += float64(val) * float64(val)
		}
		if normSq > 1e-12 {
			invNorm := float32(1.0 / math.Sqrt(normSq))
			for i := range p.SessionVector {
				p.SessionVector[i] *= invNorm
			}
		}
		p.SessionEventCount++
	}

	// 2. Update CategoryScores with time decay before adding
	name := ev.Name
	if name == "" {
		name = productName
	}
	effCat := effectiveProductCategory(ev.Category, name)
	if effCat != "" && w != 0 {
		prev := p.CategoryScores[effCat]
		decayed := prev.Score * timeDecayFactor(prev.UpdatedAt, now, weights.HalfLifeHours)
		p.CategoryScores[effCat] = TimedScore{
			Score:     decayed + w,
			UpdatedAt: now,
		}
	}

	// 3. Update TokenScores from product name/brand
	tokens := tokenizeProduct(name, productBrand)
	if len(tokens) > 0 && w != 0 {
		perToken := w / float64(len(tokens))
		for _, tok := range tokens {
			prev := p.TokenScores[tok]
			decayed := prev.Score * timeDecayFactor(prev.UpdatedAt, now, weights.HalfLifeHours)
			p.TokenScores[tok] = TimedScore{
				Score:     decayed + perToken,
				UpdatedAt: now,
			}
		}
	}

	// 4. Update PriceStats on positive signals
	if w > 0 && ev.Price != nil && *ev.Price > 0 {
		pr := *ev.Price
		p.PriceStats.WeightSum += w
		p.PriceStats.WeightedSum += w * pr
		p.PriceStats.WeightedSqSum += w * pr * pr
	}

	// 5. Update ConsumedIDs (ring buffer) or SeenCounts
	switch ev.Kind {
	case "like", "bookmark", "click_out", "share", "skip":
		if !p.IsConsumed(ev.ProductID) {
			p.ConsumedIDs = append(p.ConsumedIDs, ev.ProductID)
			if len(p.ConsumedIDs) > maxConsumedRingSize {
				p.ConsumedIDs = p.ConsumedIDs[len(p.ConsumedIDs)-maxConsumedRingSize:]
			}
		}
	case "view":
		p.SeenCounts[ev.ProductID]++
		if len(p.SeenCounts) > maxSeenCountsSize {
			for k := range p.SeenCounts {
				if k != ev.ProductID {
					delete(p.SeenCounts, k)
					break
				}
			}
		}
	}
}

func (s *UserProfileStore) FlushDirty(ctx context.Context) int {
	if s.fs == nil {
		return 0
	}
	s.mu.Lock()
	var dirtySnapshots []*UserAffinityProfile
	for _, p := range s.profiles {
		if p.dirty {
			dirtySnapshots = append(dirtySnapshots, p.clone())
			p.dirty = false
		}
	}
	s.mu.Unlock()

	flushed := 0
	for _, snap := range dirtySnapshots {
		if _, err := s.fs.Collection(userProfilesCollection).Doc(snap.UID).Set(ctx, snap); err != nil {
			log.Printf("user_profile flush error (uid=%s): %v", snap.UID, err)
			s.mu.Lock()
			if cur, ok := s.profiles[snap.UID]; ok {
				cur.dirty = true
			}
			s.mu.Unlock()
			continue
		}
		flushed++
	}
	return flushed
}

func (s *UserProfileStore) SetInterests(
	ctx context.Context,
	uid string,
	categories []string,
	skipped bool,
	centroid []float32,
	seedWeight float64,
) *UserAffinityProfile {
	if uid == "" {
		return nil
	}
	now := time.Now().UTC()
	_ = s.GetOrLoad(ctx, uid)

	s.mu.Lock()
	p, ok := s.profiles[uid]
	if !ok {
		s.evictIfNeededLocked()
		p = newEmptyUserProfile(uid, now)
		s.profiles[uid] = p
	}
	p.ensureMaps()
	p.OnboardingCompleted = true
	p.UpdatedAt = now
	p.lastAccess = now
	p.dirty = true

	cleanCats := make([]string, 0, len(categories))
	for _, c := range categories {
		trimmed := strings.TrimSpace(c)
		if trimmed != "" {
			cleanCats = append(cleanCats, trimmed)
		}
	}
	p.PreferredCategories = cleanCats

	if !skipped && len(cleanCats) > 0 {
		if seedWeight <= 0 {
			seedWeight = 6.0
		}
		// Explicitly re-selecting interests resets previous category/token biases
		// so the feed pivots noticeably toward the newly chosen categories.
		p.CategoryScores = make(map[string]TimedScore, len(cleanCats))
		p.TokenScores = make(map[string]TimedScore)
		for _, cat := range cleanCats {
			p.CategoryScores[cat] = TimedScore{
				Score:     seedWeight,
				UpdatedAt: now,
			}
		}
		if len(centroid) > 0 {
			vec := make([]float32, len(centroid))
			copy(vec, centroid)
			p.SessionVector = vec
			// Shift vector blend toward the freshly selected interests (drops betaHist to floor).
			if p.SessionEventCount < 8 {
				p.SessionEventCount = 8
			}
		}
	}
	cp := p.clone()
	s.mu.Unlock()
	return cp
}

func (s *UserProfileStore) StartDirtyFlushWorker(ctx context.Context, interval time.Duration) {
	if s.fs == nil || interval <= 0 {
		return
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.FlushDirty(ctx)
			}
		}
	}()
}
