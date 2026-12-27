package ptah

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// The little of PHP the engine must say the same way: (float), is_numeric,
// number_format, Carbon's format, and ucfirst. Cells, totals, and breaks
// depend on it.

var (
	floatPrefix = regexp.MustCompile(`^[+-]?(\d+(\.\d*)?|\.\d+)([eE][+-]?\d+)?`)
	numeric     = regexp.MustCompile(`^[+-]?(\d+(\.\d*)?|\.\d+)([eE][+-]?\d+)?$`)
)

const phpSpace = " \t\n\r\v\f"

// phpFloat is (float) $text: the numeric prefix, or zero.
func phpFloat(text string) float64 {
	f, err := strconv.ParseFloat(floatPrefix.FindString(strings.TrimLeftFunc(text, unicode.IsSpace)), 64)
	if err != nil && !math.IsInf(f, 0) {
		return 0
	}
	return f
}

// floatOf is (float) $value.
func floatOf(v any) float64 {
	switch x := v.(type) {
	case int64:
		return float64(x)
	case float64:
		return x
	case string:
		return phpFloat(x)
	case bool:
		if x {
			return 1
		}
	}
	return 0
}

func isNumericText(text string) bool { return numeric.MatchString(strings.Trim(text, phpSpace)) }

// isNumeric is is_numeric: a number, or numeric text.
func isNumeric(v any) bool {
	switch x := v.(type) {
	case int64, float64:
		return true
	case string:
		return isNumericText(x)
	}
	return false
}

// numberFormat is number_format: it rounds halves away from zero.
func numberFormat(value float64, decimals int, dec, thousands string) string {
	factor := math.Pow10(decimals)
	rounded := math.Round(math.Abs(value)*factor+1e-9) / factor
	whole, frac, _ := strings.Cut(strconv.FormatFloat(rounded, 'f', decimals, 64), ".")

	var out strings.Builder
	if value < 0 && rounded != 0 {
		out.WriteByte('-')
	}
	for i := range len(whole) {
		if i > 0 && (len(whole)-i)%3 == 0 {
			out.WriteString(thousands)
		}
		out.WriteByte(whole[i])
	}
	if decimals > 0 {
		out.WriteString(dec)
		out.WriteString(frac)
	}
	return out.String()
}

// floatText is (string) $float: 12.0 is "12".
func floatText(f float64) string {
	if f == math.Trunc(f) && math.Abs(f) < 1e15 {
		return strconv.FormatInt(int64(f), 10)
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}

func ucfirst(text string) string {
	r, size := utf8.DecodeRuneInString(text)
	if size == 0 {
		return ""
	}
	return strings.ToUpper(string(r)) + text[size:]
}

// parseDateTime reads what Carbon::parse reads from the database: a date, a
// date and time, an RFC 3339 instant, or the Brazilian dd/mm/yyyy. The result
// is in UTC, the default app.timezone.
func parseDateTime(text string) (time.Time, bool) {
	t := strings.TrimSpace(text)
	if t == "" {
		return time.Time{}, false
	}
	iso := strings.Replace(t, " ", "T", 1)
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05Z07", "2006-01-02T15:04:05-0700"} {
		if at, err := time.Parse(layout, iso); err == nil {
			return at.UTC(), true
		}
	}
	for _, layout := range []string{"2006-01-02T15:04:05.999999999", "2006-01-02T15:04"} {
		if at, err := time.Parse(layout, iso); err == nil {
			return at, true
		}
	}
	if len(iso) > 19 {
		if at, err := time.Parse("2006-01-02T15:04:05", iso[:19]); err == nil {
			return at, true
		}
	}
	return parseDate(t)
}

// parseDate reads only the date part, at midnight.
func parseDate(text string) (time.Time, bool) {
	t := strings.TrimSpace(text)
	if len(t) >= 10 {
		if at, err := time.Parse(time.DateOnly, t[:10]); err == nil {
			return at, true
		}
	}
	parts := strings.Split(t, "/")
	if len(parts) != 3 {
		return time.Time{}, false
	}
	var n [3]int
	for i, part := range parts {
		v, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil {
			return time.Time{}, false
		}
		n[i] = v
	}
	at := time.Date(n[2], time.Month(n[1]), n[0], 0, 0, 0, 0, time.UTC)
	// time.Date rolls 31/02 over to March; that is not a date someone typed.
	if at.Day() != n[0] || int(at.Month()) != n[1] {
		return time.Time{}, false
	}
	return at, true
}

// dateFormat is PHP's date format for the characters the screens use. As in
// PHP's format, names are in English; a backslash escapes a character.
func dateFormat(at time.Time, format string) string {
	layouts := map[rune]string{
		'd': "02", 'j': "2", 'm': "01", 'n': "1", 'Y': "2006", 'y': "06", 'H': "15",
		'h': "03", 'g': "3", 'i': "04", 's': "05", 'A': "PM", 'a': "pm",
		'F': "January", 'M': "Jan", 'l': "Monday", 'D': "Mon",
	}
	var out strings.Builder
	escaped := false
	for _, c := range format {
		layout, known := layouts[c]
		switch {
		case escaped:
			out.WriteRune(c)
			escaped = false
		case c == '\\':
			escaped = true
		case c == 'G':
			out.WriteString(strconv.Itoa(at.Hour()))
		case known:
			out.WriteString(at.Format(layout))
		default:
			out.WriteRune(c)
		}
	}
	return out.String()
}

var monthsPT = [...]string{"janeiro", "fevereiro", "março", "abril", "maio", "junho", "julho", "agosto", "setembro", "outubro", "novembro", "dezembro"}

// monthName is Carbon's translatedFormat('F').
func monthName(month time.Month, locale string) string {
	if month < 1 || month > 12 {
		return ""
	}
	if locale == "pt_BR" {
		return monthsPT[month-1]
	}
	return month.String()
}
