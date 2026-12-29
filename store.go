package ptah

import (
	"slices"
	"strconv"
	"strings"
	"time"
)

// assignment is a column and the value a write gives it.
type assignment struct {
	column string
	value  fragment
}

type assignments []assignment

func (a *assignments) set(column string, value fragment) {
	if i := slices.IndexFunc(*a, func(x assignment) bool { return x.column == column }); i >= 0 {
		(*a)[i].value = value
		return
	}
	*a = append(*a, assignment{column, value})
}

func (a assignments) has(column string) bool {
	return slices.ContainsFunc(a, func(x assignment) bool { return x.column == column })
}

func (a *assignments) drop(column string) {
	*a = slices.DeleteFunc(*a, func(x assignment) bool { return x.column == column })
}

func insertInto(table string, values assignments) fragment {
	if len(values) == 0 {
		return frag("insert into " + quote(table) + " default values")
	}
	var columns, marks []string
	var args []any
	for _, v := range values {
		columns, marks, args = append(columns, quote(v.column)), append(marks, v.value.sql), append(args, v.value.args...)
	}
	return frag("insert into "+quote(table)+" ("+strings.Join(columns, ", ")+") values ("+strings.Join(marks, ", ")+")", args...)
}

func updateTable(table string, values assignments, where fragment) fragment {
	var sets []string
	var args []any
	for _, v := range values {
		sets, args = append(sets, quote(v.column)+" = "+v.value.sql), append(args, v.value.args...)
	}
	return frag("update "+quote(table)+" set "+strings.Join(sets, ", ")+" where "+where.sql, append(args, where.args...)...)
}

// columnFragment turns a value of the form into the type of its column. problem
// is the message for the field when the column cannot hold it.
func (p *Ptah) columnFragment(value any, kind string, nullable bool, label string) (stored fragment, problem string) {
	text := fieldText(value)
	bad := func(key string) (fragment, string) { return fragment{}, p.t(key, "label", label) }
	if text == "" {
		if !nullable && slices.Contains([]string{"text", "character varying", "character", "citext"}, kind) {
			return frag("?::text", ""), ""
		}
		return frag("null"), ""
	}
	switch {
	case isInteger(kind):
		n, err := strconv.ParseInt(text, 10, 64)
		if err != nil {
			return bad("validation_integer")
		}
		return frag("?::bigint", n), ""
	case isDecimal(kind):
		number := decimalComma(text)
		if !isNumericText(number) {
			return bad("validation_numeric")
		}
		return frag("?::numeric", number), ""
	case kind == "boolean":
		return frag("?::boolean", slices.Contains([]string{"1", "true", "S", "s", "on", "sim", "Sim"}, text)), ""
	case kind == "date":
		for _, layout := range []string{time.DateOnly, "2/1/2006"} {
			if day, err := time.Parse(layout, strings.SplitN(text, "T", 2)[0]); err == nil {
				return frag("?::date", day.Format(time.DateOnly)), ""
			}
		}
		return bad("validation_date_invalid")
	case isTemporal(kind):
		for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04", time.RFC3339, time.DateOnly} {
			if at, err := time.Parse(layout, strings.Replace(text, " ", "T", 1)); err == nil {
				return timeOperand(kind, at.UTC()).fragment(), ""
			}
		}
		return bad("validation_date_invalid")
	case kind == "time without time zone":
		at, ok := bind(kind, text)
		if !ok {
			return bad("coerce_time")
		}
		return at.fragment(), ""
	case kind == "json", kind == "jsonb":
		return frag("?::"+kind, string(encodeJSON(value))), ""
	case slices.Contains(textTypes, kind):
		return textOperand(text).fragment(), ""
	}
	// uuid, inet, an enum: the database reads the text.
	return frag("?", text), ""
}

// transformed applies colsMaskTransform. A name nobody knows changes nothing.
func transformed(name string, value any) any {
	text := scalarText(value)
	reversed := func(sep, to string) any {
		parts := strings.Split(text, sep)
		if len(parts) != 3 || keep(text, func(c rune) bool { return isDigit(c) || string(c) == sep }) != text {
			return text
		}
		day, year := parts[0], parts[2]
		if sep == "-" {
			day, year = year, day
		}
		if len(day) != 2 || len(parts[1]) != 2 || len(year) != 4 {
			return text
		}
		return parts[2] + to + parts[1] + to + parts[0]
	}
	switch name {
	case "money_to_float":
		amount := maskDecimal(keep(text, func(c rune) bool { return isDigit(c) || c == '.' || c == ',' }))
		if strings.HasPrefix(strings.TrimSpace(text), "-") {
			amount = -amount
		}
		return amount
	case "digits_only":
		return keep(text, isDigit)
	case "plate_clean":
		return keep(strings.ToUpper(text), isAlnum)
	case "date_br_to_iso":
		return reversed("/", "-")
	case "date_iso_to_br":
		return reversed("-", "/")
	case "uppercase":
		return strings.ToUpper(text)
	case "lowercase":
		return strings.ToLower(text)
	case "trim":
		return strings.TrimSpace(text)
	}
	return value
}

// storedValue is a value of the form as the record keeps it.
func (p *Ptah) storedValue(c *column, value any) any {
	text, isText := value.(string)
	empty := value == nil || isText && strings.TrimSpace(text) == ""
	if empty && c.emptyIsNull() {
		return nil
	}
	if kind := p.typeOf(c); kind != nil && kind.Store != nil && isText {
		if m := p.mask(c.text("colsMask")); m != nil {
			text = m.stored(text)
		}
		return kind.Store(text)
	}
	if transform := strings.TrimSpace(c.text("colsMaskTransform")); transform != "" {
		return transformed(transform, value)
	}
	name := strings.TrimSpace(c.text("colsMask"))
	if m := p.mask(name); m != nil && isText {
		return m.stored(text)
	}
	if name == "money_brl" && !empty {
		return transformed("money_to_float", value)
	}
	if name == "uppercase" {
		return transformed(name, value)
	}
	return value
}
