package catalog

import (
	"strings"
	"unicode"
)

// bemolCategoryNames maps Bemol numeric department codes (stored in product_meta.json)
// to human-readable labels displayed in onboarding and diagnostics.
var bemolCategoryNames = map[string]string{
	"126": "Celulares & Telefonia",
	"130": "TVs & Vídeo",
	"117": "Geladeiras & Linha Branca",
	"111": "Eletroportáteis",
	"114": "Informática & Notebooks",
	"131": "Games & Gamer",
	"102": "Áudio & Som",
	"120": "Móveis",
	"109": "Colchões",
	"107": "Cama, Mesa & Banho",
	"127": "Cozinha & Utilidades",
	"110": "Beleza & Cuidados Pessoais",
	"106": "Calçados & Tênis",
	"128": "Moda & Vestuário",
	"125": "Relógios & Acessórios",
	"129": "Bolsas & Mochilas",
	"105": "Brinquedos",
	"101": "Bebês & Infantil",
	"113": "Ferramentas & Jardim",
	"133": "Pet Shop",
	"134": "Mercado & Alimentos",
	"104": "Bicicletas & Esporte",
	"116": "Lazer & Camping",
	"135": "Casa & Construção",
	"119": "Automotivo & Moto",
	"136": "Mobilidade Elétrica",
	"108": "Câmeras & Fotografia",
	"115": "Instrumentos Musicais",
	"122": "Livros",
	"123": "Decoração & Foto",
	"139": "Moda & Óculos",
	"121": "Música & DVDs",
}

// onboardingCategoryOrder defines the curated retail categories offered during
// first-login onboarding, excluding internal services/shipping/discontinued codes.
var onboardingCategoryOrder = []string{
	"126", // Celulares & Telefonia
	"130", // TVs & Vídeo
	"117", // Geladeiras & Linha Branca
	"111", // Eletroportáteis
	"114", // Informática & Notebooks
	"131", // Games & Gamer
	"102", // Áudio & Som
	"120", // Móveis
	"109", // Colchões
	"107", // Cama, Mesa & Banho
	"127", // Cozinha & Utilidades
	"110", // Beleza & Cuidados Pessoais
	"106", // Calçados & Tênis
	"128", // Moda & Vestuário
	"125", // Relógios & Acessórios
	"129", // Bolsas & Mochilas
	"105", // Brinquedos
	"101", // Bebês & Infantil
	"113", // Ferramentas & Jardim
	"133", // Pet Shop
	"134", // Mercado & Alimentos
	"104", // Bicicletas & Esporte
	"135", // Casa & Construção
	"119", // Automotivo & Moto
}

// CategoryDisplayName returns the human-readable label for a Bemol department code.
func CategoryDisplayName(code string) string {
	key := strings.ToLower(strings.TrimSpace(code))
	if label, ok := bemolCategoryNames[key]; ok {
		return label
	}
	return strings.TrimSpace(code)
}

// OnboardingCategoryOrder returns a copy of the 24 curated onboarding category codes.
func OnboardingCategoryOrder() []string {
	out := make([]string, len(onboardingCategoryOrder))
	copy(out, onboardingCategoryOrder)
	return out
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

// EffectiveProductCategory splits 5 umbrella SAP departments into finer-grained subcategories.
func EffectiveProductCategory(rawCat, productName string) string {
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

// TokenizeProduct normalizes and tokenizes product name and brand for PT-BR matching,
// excluding stopwords and Bemol SAP internal noise suffixes.
func TokenizeProduct(name, brand string) []string {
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
