package ptah

import (
	"context"
	"log/slog"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"go.laravel.com/date"
)

// fieldText is a value of the form as text, which is what the rules read.
func fieldText(v any) string {
	if b, ok := v.(bool); ok {
		return strconv.FormatInt(boolInt(b), 10)
	}
	if !isScalar(v) && v != nil {
		return string(encodeJSON(v))
	}
	return strings.TrimSpace(scalarText(v))
}

// validate checks colsRequired and colsValidations; a field keeps its first
// error. A rule nobody knows is ignored. unique reads the database, so it has a
// method of its own.
func (p *Ptah) validate(ctx context.Context, cols []*column, data map[string]any) map[string]any {
	errors := map[string]any{}
	for _, c := range cols {
		text := fieldText(data[c.field])
		if text == "" {
			if c.required {
				errors[c.field] = p.t("validation_required", "label", c.label)
			}
			continue
		}
		if c.options != nil && !slices.ContainsFunc(c.options, func(o option) bool { return o.value == text }) {
			errors[c.field] = p.t("sd_value_not_allowed")
			continue
		}
		for _, rule := range c.rules {
			if message := p.ruleError(ctx, rule, text, c.label, data); message != "" {
				errors[c.field] = message
				break
			}
		}
		if kind := p.typeOf(c); errors[c.field] == nil && kind != nil && kind.Valid != nil {
			if message := kind.Valid(text); message != "" {
				errors[c.field] = strings.ReplaceAll(message, ":label", c.label)
			}
		}
	}
	return errors
}

// ruleError is why text breaks a rule, or "".
func (p *Ptah) ruleError(ctx context.Context, rule, text, label string, data map[string]any) string {
	name, param, _ := strings.Cut(rule, ":")
	name = strings.ToLower(name)
	number, err := strconv.ParseFloat(decimalComma(text), 64)
	isNumber := err == nil
	first, second, isPair := strings.Cut(param, ",")
	first, second = strings.TrimSpace(first), strings.TrimSpace(second)
	limit, _ := strconv.Atoi(param)
	least, _ := strconv.Atoi(first)
	most, _ := strconv.Atoi(second)
	digits := keep(text, isDigit)
	listed := slices.ContainsFunc(strings.Split(param, ","), func(o string) bool { return strings.TrimSpace(o) == text })

	fail := func(when bool, key string, pairs ...string) string {
		if !when {
			return ""
		}
		return p.t(key, append([]string{"label", label, "param", param}, pairs...)...)
	}
	bound, err := strconv.ParseFloat(param, 64)
	bounded := isNumber && err == nil

	switch name {
	case "min":
		return fail(bounded && number < bound, "validation_min")
	case "max":
		return fail(bounded && number > bound, "validation_max")
	case "between":
		if !isNumber {
			number = phpFloat(text)
		}
		low, high := phpFloat(first), phpFloat(second)
		return fail(isPair && (number < low || number > high), "validation_between", "min", floatText(low), "max", floatText(high))
	case "minlength":
		return fail(utf8.RuneCountInString(text) < limit, "validation_minlength")
	case "maxlength":
		_, err := strconv.Atoi(param)
		return fail(err == nil && utf8.RuneCountInString(text) > limit, "validation_maxlength")
	case "digits":
		return fail(digits != text || len(text) != limit, "validation_digits")
	case "digitsbetween":
		return fail(isPair && (len(digits) < least || len(digits) > most), "validation_digits_between", "min", strconv.Itoa(least), "max", strconv.Itoa(most))
	case "regex":
		return fail(!matchesRule(param, text), "validation_regex")
	case "in":
		return fail(!listed, "validation_in")
	case "notin":
		return fail(listed, "validation_not_in")
	case "after", "before":
		at, ok := parseMoment(text)
		reference, known := referenceDay(ctx, param)
		if !ok || !known {
			return fail(true, "validation_date_invalid")
		}
		if name == "after" {
			return fail(!at.After(reference), "validation_after", "ref", param)
		}
		return fail(!at.Before(reference), "validation_before", "ref", param)
	case "confirmed":
		return fail(fieldText(data[param]) != text, "validation_confirmed")
	case "dateformat":
		return fail(!matchesDateFormat(param, text), "validation_date_format", "format", param)
	case "email":
		user, domain, found := strings.Cut(text, "@")
		valid := found && user != "" && strings.Contains(strings.Trim(domain, "."), ".") && strings.Trim(domain, ".") == domain && !strings.Contains(text, " ")
		return fail(!valid, "validation_email")
	case "url":
		return fail(!strings.HasPrefix(text, "http://") && !strings.HasPrefix(text, "https://") || strings.Contains(text, " "), "validation_url")
	case "integer":
		whole := strings.TrimLeft(text, "-")
		return fail(whole == "" || keep(whole, isDigit) != whole, "validation_integer")
	case "numeric":
		return fail(!isNumber, "validation_numeric")
	case "alpha":
		return fail(strings.ContainsFunc(text, func(c rune) bool { return !unicode.IsLetter(c) }), "validation_alpha")
	case "alphanum":
		return fail(strings.ContainsFunc(text, func(c rune) bool { return !unicode.IsLetter(c) && !isDigit(c) }), "validation_alpha_num")
	case "ncm":
		return fail(!ncm.MatchString(text), "validation_ncm")
	case "phone":
		return fail(len(digits) != 10 && len(digits) != 11, "validation_phone")
	case "cpf":
		return fail(!isCPF(digits), "validation_invalid")
	case "cnpj":
		return fail(!isCNPJ(text), "validation_invalid")
	}
	return ""
}

var ncm = regexp.MustCompile(`^(\d{8}|\d{4}\.\d{2}\.\d{2})$`)

// decimalComma reads 1.234,56, as people write in Brazil, or 1234.56.
func decimalComma(text string) string {
	if strings.Contains(text, ",") {
		return strings.ReplaceAll(strings.ReplaceAll(text, ".", ""), ",", ".")
	}
	return text
}

// matchesRule takes a pattern with or without the delimiters of PHP. One that
// does not compile matches nothing.
func matchesRule(pattern, text string) bool {
	flags := ""
	if pattern != "" && strings.Contains("/~@#%|!", pattern[:1]) {
		if end := strings.LastIndex(pattern, pattern[:1]); end > 0 {
			pattern, flags = pattern[1:end], pattern[end+1:]
		}
	}
	re, err := compilePattern(pattern, flags)
	return err == nil && re.MatchString(text)
}

// parseMoment reads the date and time inputs, and 02/12/2026.
func parseMoment(text string) (time.Time, bool) {
	text = strings.Replace(text, " ", "T", 1)
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04", time.DateOnly, "2/1/2006"} {
		if at, err := time.Parse(layout, text); err == nil {
			return at, true
		}
	}
	return time.Time{}, false
}

func referenceDay(ctx context.Context, param string) (time.Time, bool) {
	days := 0
	switch strings.ToLower(strings.TrimSpace(param)) {
	case "today", "now":
	case "tomorrow":
		days = 1
	case "yesterday":
		days = -1
	default:
		return parseMoment(strings.TrimSpace(param))
	}
	y, m, d := date.Now(ctx).UTC().Date()
	return time.Date(y, m, d+days, 0, 0, 0, 0, time.UTC), true
}

// matchesDateFormat reports whether text is a date that exists, written exactly
// in a format of PHP.
func matchesDateFormat(format, text string) bool {
	year, month, day, hour, minute, second := 2000, 1, 1, 0, 0, 0
	take := func(least, most int) int {
		n := 0
		for n < most && n < len(text) && isDigit(rune(text[n])) {
			n++
		}
		if n < least {
			return -1
		}
		value, _ := strconv.Atoi(text[:n])
		text = text[n:]
		return value
	}
	for _, c := range format {
		value := 0
		switch c {
		case 'd':
			value = take(2, 2)
			day = value
		case 'j':
			value = take(1, 2)
			day = value
		case 'm':
			value = take(2, 2)
			month = value
		case 'n':
			value = take(1, 2)
			month = value
		case 'Y':
			value = take(4, 4)
			year = value
		case 'y':
			value = take(2, 2)
			year = 2000 + value
		case 'H':
			value = take(2, 2)
			hour = value
		case 'G':
			value = take(1, 2)
			hour = value
		case 'i':
			value = take(2, 2)
			minute = value
		case 's':
			value = take(2, 2)
			second = value
		default:
			rest, ok := strings.CutPrefix(text, string(c))
			if !ok {
				return false
			}
			text = rest
		}
		if value < 0 {
			return false
		}
	}
	at := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
	return text == "" && at.Day() == day && int(at.Month()) == month && hour < 24 && minute < 60 && second < 60
}

func sameDigits(digits string) bool { return strings.Count(digits, digits[:1]) == len(digits) }

func isCPF(digits string) bool {
	if len(digits) != 11 || sameDigits(digits) {
		return false
	}
	for n := 9; n <= 10; n++ {
		sum := 0
		for i := range n {
			sum += int(digits[i]-'0') * (n + 1 - i)
		}
		if sum*10%11%10 != int(digits[n]-'0') {
			return false
		}
	}
	return true
}

var cnpjShape = regexp.MustCompile(`^[0-9A-Z]{12}[0-9]{2}$`)

// bareCNPJ is a CNPJ without its punctuation, or "" when it does not have the
// shape of one. Since July 2026 the first twelve positions may be letters.
func bareCNPJ(text string) string {
	bare := strings.ToUpper(keep(text, func(c rune) bool { return c < 128 && (unicode.IsLetter(c) || isDigit(c)) }))
	if !cnpjShape.MatchString(bare) {
		return ""
	}
	return bare
}

func isCNPJ(text string) bool {
	digits := bareCNPJ(text)
	if digits == "" || sameDigits(digits) {
		return false
	}
	// A letter counts as its ASCII code less 48, so that "0" to "9" keep their value.
	weights := []int{6, 5, 4, 3, 2, 9, 8, 7, 6, 5, 4, 3, 2}
	for n := 12; n <= 13; n++ {
		sum := 0
		for i, weight := range weights[13-n:] {
			sum += int(digits[i]-'0') * weight
		}
		check := 0
		if rest := sum % 11; rest >= 2 {
			check = 11 - rest
		}
		if check != int(digits[n]-'0') {
			return false
		}
	}
	return true
}

// uniqueErrors applies unique:table,column,ignored. The first part is a table
// or a model; one that does not exist blocks nothing.
func (e *engine) uniqueErrors(ctx context.Context, cols []*column, data map[string]any, editing string, errors map[string]any) error {
	cat := e.scope.catalog
	for _, c := range cols {
		text := fieldText(data[c.field])
		i := slices.IndexFunc(c.rules, func(rule string) bool { return strings.HasPrefix(strings.ToLower(rule), "unique:") })
		if errors[c.field] != nil || text == "" || i < 0 {
			continue
		}
		parts := strings.Split(c.rules[i][len("unique:"):]+",,", ",")
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}
		table, err := cat.tableOf(ctx, parts[0])
		if err != nil {
			return err
		}
		if table == "" {
			slog.WarnContext(ctx, "ptah: a unique rule names no table; it is not applied", "field", c.field, "rule", c.rules[i])
			continue
		}
		column, ignored := firstFilled(parts[1], c.field), firstFilled(parts[2], editing)
		kind, err := cat.columnType(ctx, table, column)
		if err != nil {
			return err
		}
		if kind == "" || !isPlain(column) {
			continue
		}
		where := compareText(quote(column), kind, "=", text)
		if idKind, err := cat.columnType(ctx, table, "id"); err != nil {
			return err
		} else if id, ok := bind(idKind, ignored); ok && idKind != "" && ignored != "" {
			where = allOf(where, compare(`"id"`, idKind, "!=", id))
		}
		taken, err := firstRecord(ctx, frag("select 1 as found from "+quote(table)+" where "+where.sql+" limit 1", where.args...))
		if err != nil {
			return err
		}
		if taken != nil {
			errors[c.field] = e.app.t("validation_unique", "label", c.label)
		}
	}
	return nil
}

// tableOf is a table by its name or by its model: products, Product, or
// App\Models\Product.
func (c *catalog) tableOf(ctx context.Context, target string) (string, error) {
	name := snake(target[strings.LastIndexAny(target, `\/`)+1:])
	for _, table := range []string{target, plural(name), name} {
		if !isPlain(table) {
			continue
		}
		if ok, err := c.hasTable(ctx, table); ok || err != nil {
			return table, err
		}
	}
	return "", nil
}
