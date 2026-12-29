package ptah

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A colsTipo "repeater" column: a list of lines, each with the same few
// fields, kept as JSON in one column.
//
// colsRepeater names the fields, one per line (or separated by ;):
//
//	product=Product,required
//	qty=Quantity,number
//	unit=Unit,select(Box=box|Can=can)

var repeaterTypes = []string{"text", "number", "date", "boolean", "select"}

// repeaterMax is the most lines, without colsRepeaterMax.
const repeaterMax = 100

type repeaterField struct {
	name, label, kind string
	required          bool
	options           []option
}

var (
	repeaterName   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,62}$`)
	repeaterNumber = regexp.MustCompile(`^-?\d+(\.\d+)?$`)
	repeaterDate   = regexp.MustCompile(`(?s)^(\d{4}-\d{2}-\d{2})(?:[T ].*)?$`)
	repeaterBreak  = regexp.MustCompile(`[;\r\n]+`)
	repeaterSelect = regexp.MustCompile(`^select\((.*)\)$`)
)

// parseRepeater reads the fields of a definition. A field that is wrong stays
// out, and problem says what is wrong with the first one.
func parseRepeater(definition any) (fields []repeaterField, problem string) {
	text, _ := definition.(string)
	for _, line := range repeaterBreak.Split(text, -1) {
		if strings.TrimSpace(line) == "" {
			continue
		}
		parts := repeaterParts(line)
		name, label, _ := strings.Cut(parts[0], "=")
		name, label = strings.TrimSpace(name), strings.TrimSpace(label)
		wrong := ""
		blame := func(text string) {
			if wrong == "" {
				wrong = text
			}
		}
		if !repeaterName.MatchString(name) {
			blame(`"` + name + `" is not a valid name`)
		} else if slices.ContainsFunc(fields, func(f repeaterField) bool { return f.name == name }) {
			blame(`"` + name + `" is repeated`)
		}
		field := repeaterField{name: name, label: firstFilled(label, ucfirst(strings.ReplaceAll(name, "_", " "))), kind: "text"}
		for _, part := range parts[1:] {
			chosen := repeaterSelect.FindStringSubmatch(part)
			switch {
			case part == "required":
				field.required = true
			case slices.Contains(repeaterTypes, part):
				field.kind = part
			case chosen != nil:
				field.kind, field.options = "select", repeaterOptions(chosen[1])
			default:
				blame(`"` + part + `" of "` + name + `" is not known`)
			}
		}
		if field.kind == "select" && len(field.options) == 0 {
			blame(`"` + name + `" needs its options, such as select(Box=box|Can=can)`)
		}
		if wrong == "" {
			fields = append(fields, field)
		} else if problem == "" {
			problem = wrong
		}
	}
	return fields, problem
}

// repeaterParts splits at the commas; one inside select(...) does not count.
func repeaterParts(line string) []string {
	var parts []string
	start := 0
	for i := range len(line) {
		if line[i] != ',' {
			continue
		}
		if next := strings.IndexAny(line[i+1:], "()"); next >= 0 && line[i+1+next] == ')' {
			continue
		}
		parts, start = append(parts, strings.TrimSpace(line[start:i])), i+1
	}
	return append(parts, strings.TrimSpace(line[start:]))
}

func repeaterOptions(text string) []option {
	var out []option
	for item := range strings.SplitSeq(text, "|") {
		if strings.TrimSpace(item) == "" {
			continue
		}
		label, value, given := strings.Cut(item, "=")
		if !given {
			value = item
		}
		out = append(out, option{label: strings.TrimSpace(label), value: strings.TrimSpace(value)})
	}
	return out
}

func (c *column) isRepeater() bool { return c.kind == "repeater" }

func (c *column) repeater() (fields []repeaterField, least, most int) {
	fields, _ = parseRepeater(c.raw["colsRepeater"])
	limit := func(key string, fallback int) int {
		text := c.text(key)
		if n, err := strconv.Atoi(text); err == nil && n > 0 && keep(text, isDigit) == text && len(text) < 7 {
			return n
		}
		return fallback
	}
	return fields, limit("colsRepeaterMin", 0), limit("colsRepeaterMax", repeaterMax)
}

// repeaterSchema is what a client needs to draw the field.
func (c *column) repeaterSchema() object {
	fields, least, most := c.repeater()
	out := []any{}
	for _, f := range fields {
		out = append(out, object{"name": f.name, "label": f.label, "type": f.kind, "required": f.required, "options": optionList(f.options)})
	}
	return object{"fields": out, "min": least, "max": most}
}

// repeaterRows are the lines of a stored or sent value, with only the known
// fields, each with its type. An empty line is left out. A value that does not
// fit its type stays as it came, and repeaterProblem says so.
func (c *column) repeaterRows(value any) []any {
	if text, ok := value.(string); ok {
		value, _ = decodeJSON([]byte(text))
	}
	fields, _, _ := c.repeater()
	rows := []any{}
	for _, given := range asList(value) {
		row, empty := map[string]any{}, true
		for _, f := range fields {
			cell := f.cell(asMap(given)[f.name])
			row[f.name] = cell
			empty = empty && (cell == nil || cell == false)
		}
		if !empty {
			rows = append(rows, row)
		}
	}
	return rows
}

// repeaterStored is the lines as the database keeps them: a text column shows
// the fields in the order of the config. No line is null, when the column
// accepts it.
func (c *column) repeaterStored(value any) any {
	fields, _, _ := c.repeater()
	keys := make([]string, len(fields))
	for i, f := range fields {
		keys[i] = f.name
	}
	rows := []any{}
	for _, row := range asList(value) {
		rows = append(rows, ordered{keys, asMap(row)})
	}
	if len(rows) == 0 && c.nullable {
		return nil
	}
	return rows
}

func (f repeaterField) cell(value any) any {
	text := ""
	if isScalar(value) {
		text = fieldText(value)
	}
	if f.kind == "boolean" {
		return text == "1" || text == "true"
	}
	if text == "" {
		return nil
	}
	switch f.kind {
	case "number":
		// More than 15 digits do not survive a JSON number.
		if number := decimalComma(text); repeaterNumber.MatchString(number) && len(keep(number, isDigit)) <= 15 {
			if strings.Contains(number, ".") {
				number = strings.TrimRight(strings.TrimRight(number, "0"), ".")
			}
			if n, err := strconv.ParseInt(number, 10, 64); err == nil {
				return n
			}
			n, _ := strconv.ParseFloat(number, 64)
			return n
		}
	case "date":
		if found := repeaterDate.FindStringSubmatch(text); found != nil && isDay(found[1]) {
			return found[1]
		}
	}
	return text
}

func isDay(text string) bool { _, err := time.Parse(time.DateOnly, text); return err == nil }

// repeaterProblem is why these lines cannot be saved, or "".
func (p *Ptah) repeaterProblem(c *column, rows []any) string {
	fields, least, most := c.repeater()
	switch count := len(rows); {
	case count == 0 && c.required:
		return p.t("validation_required", "label", c.label)
	case count == 0:
		return ""
	case count < least:
		return p.t("repeater_min", "label", c.label, "n", strconv.Itoa(least))
	case count > most:
		return p.t("repeater_max", "label", c.label, "n", strconv.Itoa(most))
	}
	for i, row := range rows {
		for _, f := range fields {
			value, key := asMap(row)[f.name], ""
			text, isText := value.(string)
			switch {
			case value == nil:
				if f.required {
					key = "validation_required"
				}
			case f.kind == "number" && isText:
				key = "validation_numeric"
			case f.kind == "date" && !isDay(text):
				key = "validation_date_invalid"
			case f.kind == "select" && !slices.ContainsFunc(f.options, func(o option) bool { return o.value == text }):
				key = "sd_value_not_allowed"
			}
			if key != "" {
				return p.t("repeater_line", "line", strconv.Itoa(i+1), "message", p.t(key, "label", f.label))
			}
		}
	}
	return ""
}

// repeaterText is the lines as one text, for the cell, the export, and the
// history: "Cable, 3, Box; Fuse, 2, Can". A boolean shows its label when it is
// on.
func (c *column) repeaterText(value any) string {
	fields, _, _ := c.repeater()
	var lines []string
	for _, row := range c.repeaterRows(value) {
		var shown []string
		for _, f := range fields {
			cell := asMap(row)[f.name]
			text, isText := cell.(string)
			switch {
			case cell == nil || cell == false:
				continue
			case cell == true:
				text = f.label
			case !isText:
				text = scalarText(cell)
			case f.kind == "select":
				if i := slices.IndexFunc(f.options, func(o option) bool { return o.value == text }); i >= 0 {
					text = f.options[i].label
				}
			case f.kind == "date" && isDay(text):
				text = text[8:] + "/" + text[5:7] + "/" + text[:4]
			}
			shown = append(shown, text)
		}
		lines = append(lines, strings.Join(shown, ", "))
	}
	return strings.Join(lines, "; ")
}

// shortText is the start of a text, for a cell.
func shortText(text string) string {
	if runes := []rune(text); len(runes) > richExcerpt {
		return strings.TrimRight(string(runes[:richExcerpt]), " ") + "…"
	}
	return text
}
