package br

import (
	"fmt"
	"regexp"
	"strings"
)

func digits(text string) string {
	return strings.Map(func(c rune) rune {
		if c >= '0' && c <= '9' {
			return c
		}
		return -1
	}, text)
}

// zipText is a CEP that a service sent as a text or as a number, which loses
// its first zero.
func zipText(v any) string {
	text := ""
	switch x := v.(type) {
	case string:
		text = digits(x)
	case float64:
		text = fmt.Sprintf("%08.0f", x)
	}
	return text
}

// checkDigit is the remainder of 11 over the weights; a remainder under 2 is 0.
func checkDigit(text string, weights []int) byte {
	sum := 0
	for i, weight := range weights {
		sum += int(text[i]-'0') * weight
	}
	if rest := sum % 11; rest >= 2 {
		return byte('0' + 11 - rest)
	}
	return '0'
}

var (
	cpfShape  = regexp.MustCompile(`^\d{3}\.?\d{3}\.?\d{3}-?\d{2}$`)
	cnpjShape = regexp.MustCompile(`^[0-9A-Z]{12}[0-9]{2}$`)
	cnpjWeigh = []int{6, 5, 4, 3, 2, 9, 8, 7, 6, 5, 4, 3, 2}
	uuidShape = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	emailLike = regexp.MustCompile(`^[^@\s]+@[^@\s.]+(\.[^@\s.]+)+$`)
	phoneLike = regexp.MustCompile(`^\+?[\d\s().-]+$`)
	areaCodes = " 11 12 13 14 15 16 17 18 19 21 22 24 27 28 31 32 33 34 35 37 38 41 42 43 44 45 46 47 48 49 51 53 54 55 61 62 63 64 65 66 67 68 69 71 73 74 75 77 79 81 82 83 84 85 86 87 88 89 91 92 93 94 95 96 97 98 99 "
)

func isCPF(text string) bool {
	if !cpfShape.MatchString(strings.TrimSpace(text)) {
		return false
	}
	d := digits(text)
	if strings.Count(d, d[:1]) == 11 {
		return false
	}
	return d[9] == checkDigit(d, []int{10, 9, 8, 7, 6, 5, 4, 3, 2}) && d[10] == checkDigit(d, []int{11, 10, 9, 8, 7, 6, 5, 4, 3, 2})
}

// bareCNPJ has only the 14 characters, in upper case.
func bareCNPJ(text string) string {
	return strings.NewReplacer(".", "", "/", "", "-", "", " ", "").Replace(strings.ToUpper(text))
}

// isCNPJ accepts letters, which count as their ASCII code less 48.
func isCNPJ(text string) bool {
	d := bareCNPJ(text)
	if !cnpjShape.MatchString(d) || strings.Count(d, d[:1]) == 14 {
		return false
	}
	return d[12] == checkDigit(d, cnpjWeigh[1:]) && d[13] == checkDigit(d, cnpjWeigh)
}

// isPhone accepts 10 digits, or 11 with a 9 after the area code.
func isPhone(text string) bool {
	d := digits(text)
	if !phoneLike.MatchString(strings.TrimSpace(text)) || len(d) != 10 && len(d) != 11 {
		return false
	}
	return strings.Contains(areaCodes, " "+d[:2]+" ") && (len(d) == 10 && d[2] >= '2' && d[2] <= '5' || len(d) == 11 && d[2] == '9')
}

// pixKey says which kind of key it is, and how the banks write it. The kind is
// empty for a text that is not a key. Eleven digits that are both a CPF and a
// phone are a CPF, unless they have the + of the country.
func pixKey(text string) (kind, key string) {
	text = strings.TrimSpace(text)
	lower := strings.ToLower(text)
	international := strings.HasPrefix(text, "+")
	switch local := strings.TrimPrefix(digits(text), "55"); {
	case uuidShape.MatchString(lower):
		return "random", lower
	case strings.Contains(text, "@"):
		if emailLike.MatchString(text) && len(text) <= 77 {
			return "email", lower
		}
	case !international && isCPF(text):
		return "cpf", digits(text)
	case !international && isCNPJ(text):
		return "cnpj", bareCNPJ(text)
	case international && strings.HasPrefix(digits(text), "55") && isPhone(local):
		return "phone", "+55" + local
	case !international && isPhone(text):
		return "phone", "+55" + digits(text)
	}
	return "", text
}

// showPix is a stored key with its punctuation and its kind.
func showPix(stored string) string {
	kind, key := pixKey(stored)
	switch kind {
	case "cpf":
		return key[:3] + "." + key[3:6] + "." + key[6:9] + "-" + key[9:] + " (CPF)"
	case "cnpj":
		return key[:2] + "." + key[2:5] + "." + key[5:8] + "/" + key[8:12] + "-" + key[12:] + " (CNPJ)"
	case "phone":
		n := key[3:]
		return "(" + n[:2] + ") " + n[2:len(n)-4] + "-" + n[len(n)-4:]
	}
	return stored
}
