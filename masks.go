package ptah

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
)

// Mask is an input mask (colsMask): its patterns, where 0 is a digit, A a
// letter, and * either, and what goes to the database.
type Mask struct {
	Patterns []string
	// Store is digits, alnum, alnum_upper, upper, lower, trim, decimal, or raw.
	Store string
}

// brazil is the br preset. As in the PHP it is off until PTAH_MASK_PRESETS or
// MaskPreset turns it on: the language of a screen is not a jurisdiction.
var brazil = map[string]Mask{
	"cpf":                {[]string{"000.000.000-00"}, "digits"},
	"cnpj":               {[]string{"**.***.***/****-00"}, "alnum"},
	"documento":          {[]string{"000.000.000-00", "**.***.***/****-00"}, "alnum"},
	"cep":                {[]string{"00000-000"}, "digits"},
	"telefone":           {[]string{"(00) 0000-0000", "(00) 00000-0000"}, "digits"},
	"placa":              {[]string{"AAA-0000", "AAA0A00"}, "upper"},
	"pis":                {[]string{"000.00000.00-0"}, "digits"},
	"inscricao_estadual": {[]string{"000.000.000.000"}, "digits"},
}

var brazilAliases = map[string]string{"phone": "telefone", "zipcode": "cep", "zip": "cep", "postal_code": "cep", "document": "documento", "plate": "placa"}

func (m Mask) sorted() *Mask {
	m.Patterns = slices.DeleteFunc(slices.Clone(m.Patterns), func(p string) bool { return p == "" })
	// The pattern that holds the most comes first; fitting depends on it.
	slices.SortStableFunc(m.Patterns, func(a, b string) int { return cmp.Compare(maskCapacity(b), maskCapacity(a)) })
	return &m
}

// mask is nil for a name nobody defined.
func (p *Ptah) mask(name string) *Mask {
	name = strings.ToLower(strings.TrimSpace(name))
	if m, ok := p.masks[name]; ok {
		return m.sorted()
	}
	if name == "digits" || name == "decimal" {
		return &Mask{Store: name}
	}
	if !slices.Contains(p.presets, "br") {
		return nil
	}
	if real, ok := brazilAliases[name]; ok {
		name = real
	}
	if m, ok := brazil[name]; ok {
		return m.sorted()
	}
	return nil
}

func maskCapacity(pattern string) int {
	return strings.Count(pattern, "0") + strings.Count(pattern, "A") + strings.Count(pattern, "*")
}

func (m *Mask) placeholder() any {
	if len(m.Patterns) == 0 {
		return nil
	}
	return m.Patterns[0]
}

// inputMode is the keyboard of a phone.
func (m *Mask) inputMode() string {
	if len(m.Patterns) == 0 {
		switch m.Store {
		case "digits":
			return "numeric"
		case "decimal":
			return "decimal"
		}
		return "text"
	}
	if slices.ContainsFunc(m.Patterns, func(p string) bool { return strings.ContainsAny(p, "A*") }) {
		return "text"
	}
	return "numeric"
}

func (m *Mask) maxLength() any {
	var longest int64
	for _, p := range m.Patterns {
		longest = max(longest, int64(len([]rune(p))))
	}
	if longest == 0 {
		return nil
	}
	return longest
}

func keep(text string, wanted func(c rune) bool) string {
	return strings.Map(func(c rune) rune {
		if wanted(c) {
			return c
		}
		return -1
	}, text)
}

func isDigit(c rune) bool  { return c >= '0' && c <= '9' }
func isLetter(c rune) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
func isAlnum(c rune) bool  { return isDigit(c) || isLetter(c) }

// stored is the text that goes to the database.
func (m *Mask) stored(value string) string {
	switch m.Store {
	case "digits":
		return keep(value, isDigit)
	case "alnum":
		return keep(value, isAlnum)
	case "alnum_upper":
		return strings.ToUpper(keep(value, isAlnum))
	case "upper":
		return strings.ToUpper(strings.TrimSpace(value))
	case "lower":
		return strings.ToLower(strings.TrimSpace(value))
	case "trim":
		return strings.TrimSpace(value)
	case "decimal":
		return floatText(maskDecimal(value))
	}
	return value
}

// format shows a stored value: 52998224725 is 529.982.247-25.
func (m *Mask) format(value string) string {
	if m == nil || len(m.Patterns) == 0 || value == "" {
		return value
	}
	typed := len(keep(value, isAlnum))
	pattern := m.Patterns[0]
	for _, p := range m.Patterns {
		// The smallest pattern that still holds what was typed.
		if maskCapacity(p) >= typed {
			pattern = p
		}
	}
	rest := []rune(value)
	var out strings.Builder
	for _, token := range pattern {
		fits := map[rune]func(rune) bool{'0': isDigit, 'A': isLetter, '*': isAlnum}[token]
		if fits == nil {
			if len(rest) > 0 {
				out.WriteRune(token)
			}
			continue
		}
		for len(rest) > 0 && !fits(rest[0]) {
			rest = rest[1:]
		}
		if len(rest) == 0 {
			break
		}
		out.WriteRune(rest[0])
		rest = rest[1:]
	}
	return out.String()
}

// decimalText rewrites a typed number with a dot as its decimal separator, the
// last separator being the decimal one: 1.253,08 is 1253.08, and 1,000 is 1000.
func decimalText(clean string) string {
	dot, comma := strings.LastIndexByte(clean, '.'), strings.LastIndexByte(clean, ',')
	switch {
	case comma >= 0 && (comma > dot && dot >= 0 || dot < 0 && len(clean)-comma-1 <= 2):
		return strings.ReplaceAll(strings.ReplaceAll(clean, ".", ""), ",", ".")
	case comma >= 0:
		return strings.ReplaceAll(clean, ",", "")
	}
	return clean
}

func maskDecimal(value string) float64 {
	return phpFloat(decimalText(keep(value, func(c rune) bool { return isDigit(c) || c == '.' || c == ',' || c == '-' })))
}

// toCents reads an amount a person typed, in cents: "2.160,00", "R$ 2160", and
// "1,234.56". It is false when the text is not an amount.
func toCents(raw any, currency string) (int64, bool) {
	switch x := raw.(type) {
	case int64:
		cents := x * 100
		return cents, cents/100 == x
	case float64:
		return centsOf(strconv.FormatFloat(x, 'f', 2, 64), currency)
	case string:
		return centsOf(x, currency)
	}
	return 0, false
}

func centsOf(raw, currency string) (int64, bool) {
	s := strings.NewReplacer("\u00a0", "", " ", "", "R$", "", "r$", "").Replace(raw)
	if currency != "" {
		s = strings.ReplaceAll(s, currency, "")
	}
	s, negative := strings.CutPrefix(strings.TrimSpace(s), "-")
	if keep(s, isDigit) == "" || keep(s, func(c rune) bool { return isDigit(c) || c == '.' || c == ',' }) != s {
		return 0, false
	}
	comma, dot := strings.LastIndexByte(s, ','), strings.LastIndexByte(s, '.')
	split := max(comma, dot)
	if comma < 0 && dot >= 0 {
		// Without a comma, 1.234 is a thousand and 1.23 is not.
		if tail := len(s) - dot - 1; tail != 1 && tail != 2 {
			split = -1
		}
	}
	whole, decimals := s, ""
	if split >= 0 {
		whole, decimals = s[:split], s[split+1:]
		if decimals == "" {
			return 0, false
		}
	}
	whole = keep(whole, isDigit)
	if len(whole) > 15 {
		return 0, false
	}
	units, _ := strconv.ParseInt("0"+whole, 10, 64)
	decimals += "000"
	cents, _ := strconv.ParseInt(decimals[:2], 10, 64)
	cents += units * 100
	if decimals[2] >= '5' {
		cents++
	}
	if negative {
		cents = -cents
	}
	return cents, true
}

func fromCents(cents int64) string {
	sign := ""
	if cents < 0 {
		sign, cents = "-", -cents
	}
	return sign + strconv.FormatInt(cents/100, 10) + "." + strconv.FormatInt(100+cents%100, 10)[1:]
}
