package ptah

import (
	"context"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

type filterKind int

const (
	textFilter filterKind = iota
	numberFilter
	dateFilter
	dateTimeFilter
	relationFilter
	listFilter
)

// place is where a value is searched: a column of the screen (status), of a
// JOIN (suppliers.name), or of the end of a relation path.
type place struct{ path, column string }

// filter is the FilterDTO of ptah PHP.
type filter struct {
	place
	// anyOf tries one value in several places; it replaces place.
	anyOf []place
	value any
	op    string
	kind  filterKind
	// or puts the filter in the OR group.
	or bool
	// blank makes "empty" include the empty text.
	blank bool
	// aggregate compares an aggregate of the relation instead of its records.
	aggregate string
	// fold compares in lower case instead of with ilike. See searchFilters.
	fold bool
}

func emptyValue(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return x == ""
	case []any:
		return len(x) == 0
	case map[string]any:
		return len(x) == 0
	}
	return false
}

func isNullOperator(op string) bool {
	switch strings.ToUpper(strings.TrimSpace(op)) {
	case "IS NULL", "IS NOT NULL", "NULL", "NOT NULL":
		return true
	}
	return false
}

// inferKind is FilterDTO::inferType: the name and the value decide.
func inferKind(field string, value any) filterKind {
	if _, ok := value.([]any); ok {
		return listFilter
	}
	switch {
	case strings.Contains(field, "_at"), strings.Contains(field, "_date"):
		return dateFilter
	case strings.HasSuffix(field, "_id"):
		return relationFilter
	case isNumeric(value) && !strings.Contains(field, "name") && !strings.Contains(field, "description"):
		return numberFilter
	}
	return textFilter
}

func kindNamed(name string) filterKind {
	switch name {
	case "number", "numeric":
		return numberFilter
	case "date":
		return dateFilter
	case "datetime", "timestamp":
		return dateTimeFilter
	case "relation":
		return relationFilter
	case "array":
		return listFilter
	}
	return textFilter
}

// scope is what a condition needs to know about the screen.
type scope struct {
	table     string
	catalog   *catalog
	relations any
	// joined tables are valid in table.column.
	joined []string
}

// column qualifies a column that may become an identifier; the type is empty
// when the database does not have it.
func (s *scope) column(ctx context.Context, name string) (qualified, kind string, err error) {
	if !isSafe(name) {
		return "", "", nil
	}
	table, column, dotted := strings.Cut(name, ".")
	if !dotted {
		table, column = s.table, name
	} else if table != s.table && !slices.Contains(s.joined, table) {
		return "", "", nil
	}
	kind, err = s.catalog.columnType(ctx, table, column)
	return table + "." + column, kind, err
}

// conditions is FilterService::applyFilters: the AND filters, and the OR ones
// in a single group.
func (s *scope) conditions(ctx context.Context, filters []filter) ([]fragment, error) {
	var and, or []fragment
	for _, f := range filters {
		if !isNullOperator(f.op) && emptyValue(f.value) {
			continue
		}
		condition, err := s.condition(ctx, f)
		if err != nil {
			return nil, err
		}
		if condition.empty() {
			continue
		}
		if f.or {
			or = append(or, condition)
		} else {
			and = append(and, condition)
		}
	}
	if len(or) > 0 {
		and = append(and, anyOf(or...))
	}
	return and, nil
}

// condition is empty when the filter does not apply.
func (s *scope) condition(ctx context.Context, f filter) (fragment, error) {
	if f.anyOf != nil {
		var parts []fragment
		for _, target := range f.anyOf {
			part := filter{place: target, value: f.value, op: f.op, kind: textFilter, fold: f.fold}
			if target.path != "" {
				part.kind = relationFilter
			}
			condition, err := s.condition(ctx, part)
			if err != nil {
				return fragment{}, err
			}
			parts = append(parts, condition)
		}
		return anyOf(parts...), nil
	}
	if f.path != "" {
		return s.throughRelation(ctx, f)
	}

	name, kind, err := s.column(ctx, f.column)
	if kind == "" || err != nil {
		return fragment{}, err
	}
	expr := quote(name)
	// Null works for any type, before the rules of each kind.
	switch strings.ToUpper(strings.TrimSpace(f.op)) {
	case "IS NOT NULL", "NOT NULL":
		if f.blank {
			return frag(expr + " is not null and " + expr + " <> ''"), nil
		}
		return frag(expr + " is not null"), nil
	case "IS NULL", "NULL":
		if f.blank {
			return frag(expr + " is null or " + expr + " = ''"), nil
		}
		return frag(expr + " is null"), nil
	}
	switch f.kind {
	case numberFilter:
		return numberCondition(expr, kind, f.op, f.value), nil
	case dateFilter, dateTimeFilter:
		return dateCondition(expr, kind, f.op, f.value, f.kind == dateTimeFilter), nil
	case listFilter:
		return listCondition(expr, kind, f.op, f.value), nil
	case relationFilter:
		return relationCondition(expr, kind, f.op, f.value), nil
	}
	if f.fold {
		return frag("lower("+expr+"::text) like lower(?)", "%"+escapeLike(scalarText(f.value))+"%"), nil
	}
	return textCondition(expr, kind, f.op, f.value), nil
}

func (s *scope) throughRelation(ctx context.Context, f filter) (fragment, error) {
	hops, err := s.catalog.resolvePath(ctx, s.table, f.path, s.relations)
	if err != nil || hops == nil || !isPlain(f.column) || emptyValue(f.value) {
		return fragment{}, err
	}
	kind, err := s.catalog.columnType(ctx, hops[len(hops)-1].table, f.column)
	if kind == "" || err != nil {
		return fragment{}, err
	}
	op := relationOperator(f.op)
	if f.aggregate != "" {
		sub := aggregateThrough(hops, s.table, f.aggregate, f.column)
		if sub == "" {
			return fragment{}, nil
		}
		return compare(sub, "numeric", op, decimalOperand(floatOf(f.value))), nil
	}
	return existsThrough(hops, s.table, func(alias string) fragment {
		expr := quote(alias + "." + f.column)
		items, many := f.value.([]any)
		if !many {
			items = []any{f.value}
		}
		if op == "IN" || op == "NOT IN" {
			return inList(expr, kind, items, op == "NOT IN")
		}
		text := scalarText(items[0])
		if op == "LIKE" || op == "NOT LIKE" {
			return contains(expr, text, op == "NOT LIKE")
		}
		return compareText(expr, kind, op, text)
	}), nil
}

// never matches no row: a value the column cannot hold.
var never = frag("1 = 0")

// The rules of each kind of filter.

func like(expr, pattern string, negated bool) fragment {
	if negated {
		return frag(expr+"::text not ilike ?", pattern)
	}
	return frag(expr+"::text ilike ?", pattern)
}

// escapeLike makes % and _ mean themselves.
var escapeLike = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace

func contains(expr, text string, negated bool) fragment {
	return like(expr, "%"+escapeLike(text)+"%", negated)
}

func textCondition(expr, kind, op string, value any) fragment {
	if emptyValue(value) {
		return fragment{}
	}
	up := strings.ToUpper(strings.TrimSpace(op))
	if items, ok := value.([]any); ok {
		if up == "IN" || up == "NOT IN" {
			return inList(expr, kind, items, up == "NOT IN")
		}
		return fragment{}
	}
	text := scalarText(value)
	switch up {
	case "LIKE", "NOT LIKE":
		return contains(expr, text, up == "NOT LIKE")
	case "LIKE_START", "NOT_LIKE_START":
		return like(expr, escapeLike(text)+"%", up == "NOT_LIKE_START")
	case "LIKE_END", "NOT_LIKE_END":
		return like(expr, "%"+escapeLike(text), up == "NOT_LIKE_END")
	}
	return compareText(expr, kind, op, text)
}

// pairOf reads [from, to], or an object with both ends.
func pairOf(value any) ([]any, bool) {
	switch x := value.(type) {
	case []any:
		return x, true
	case map[string]any:
		for _, ends := range [][2]string{{"from", "to"}, {"start", "end"}, {"min", "max"}} {
			from, hasFrom := x[ends[0]]
			to, hasTo := x[ends[1]]
			if hasFrom || hasTo {
				return []any{from, to}, true
			}
		}
		var out []any
		for _, key := range storedKeys(x) {
			out = append(out, x[key])
		}
		return out, true
	}
	return nil, false
}

// numberCondition compares numbers; a pair is a range, and either end may be
// missing.
func numberCondition(expr, kind, op string, value any) fragment {
	if emptyValue(value) {
		return fragment{}
	}
	up := strings.ToUpper(strings.TrimSpace(op))
	if items, ok := pairOf(value); ok {
		if len(items) == 2 {
			from, to := scalarText(items[0]), scalarText(items[1])
			low, lowOK := typedNumber(from)
			high, highOK := typedNumber(to)
			if from != "" && !lowOK || to != "" && !highOK {
				return never
			}
			var ends []fragment
			if from != "" {
				ends = append(ends, compare(expr, kind, ">=", numberOperand(kind, low)))
			}
			if to != "" {
				ends = append(ends, compare(expr, kind, "<=", numberOperand(kind, high)))
			}
			return allOf(ends...)
		}
		if up == "IN" || up == "NOT IN" {
			return inList(expr, kind, items, up == "NOT IN")
		}
		return compare(expr, kind, op, numberOperand(kind, 0))
	}
	text := scalarText(value)
	switch up {
	case "BETWEEN":
		if a, b, ok := strings.Cut(text, ","); ok {
			low, lowOK := typedNumber(a)
			high, highOK := typedNumber(b)
			if lowOK && highOK {
				return allOf(compare(expr, kind, ">=", numberOperand(kind, low)), compare(expr, kind, "<=", numberOperand(kind, high)))
			}
		}
		op = "="
	case "LIKE", "NOT LIKE":
		return contains(expr, floatText(phpFloat(text)), up == "NOT LIKE")
	}
	number, ok := typedNumber(text)
	if !ok {
		return never
	}
	return compare(expr, kind, op, numberOperand(kind, number))
}

// typedNumber reads a number a person typed: 1.234,56 and 4,5 in the Brazilian
// way, or 1234.56.
func typedNumber(text string) (float64, bool) {
	text = strings.TrimSpace(text)
	if strings.Contains(text, ",") {
		text = strings.ReplaceAll(strings.ReplaceAll(text, ".", ""), ",", ".")
	}
	if !isNumericText(text) {
		return 0, false
	}
	n := phpFloat(text)
	return n, !math.IsInf(n, 0)
}

// dateCondition compares days, or instants when moment is set.
func dateCondition(expr, kind, op string, value any, moment bool) fragment {
	if emptyValue(value) {
		return fragment{}
	}
	up := strings.ToUpper(strings.TrimSpace(op))
	if items, ok := value.([]any); ok {
		var ends [2]string
		for i := range min(2, len(items)) {
			if !phpEmpty(items[i]) {
				ends[i] = scalarText(items[i])
			}
		}
		if ends[0] == ends[1] && len(ends[0]) == 10 {
			return onDay(expr, "=", ends[0])
		}
		return dayRange(expr, kind, ends[0], ends[1])
	}
	text := scalarText(value)
	if up == "BETWEEN" {
		if a, b, ok := strings.Cut(text, ","); ok {
			return dayRange(expr, kind, strings.TrimSpace(a), strings.TrimSpace(b))
		}
		return onDay(expr, "=", text)
	}
	if moment {
		if at, ok := parseDateTime(text); ok {
			return compare(expr, kind, op, timeOperand(kind, at))
		}
	}
	return onDay(expr, op, text)
}

func onDay(expr, op, text string) fragment {
	day, ok := parseDate(text)
	if !ok {
		return never
	}
	return compare(expr+"::date", "date", op, timeOperand("date", day))
}

// dayRange goes from the start of one day to the end of another; an empty end
// is open. Two empty ends do not filter.
func dayRange(expr, kind, from, to string) fragment {
	var ends []fragment
	for _, end := range []struct{ op, text string }{{">=", from}, {"<=", to}} {
		if end.text == "" {
			continue
		}
		day, ok := parseDate(end.text)
		switch {
		case ok && end.op == "<=":
			ends = append(ends, compare(expr, kind, end.op, timeOperand(kind, endOfDay(day))))
		case ok:
			ends = append(ends, compare(expr, kind, end.op, timeOperand(kind, day)))
		case isTemporal(kind):
			return never
		default:
			ends = append(ends, compare(expr, kind, end.op, textOperand(end.text)))
		}
	}
	return allOf(ends...)
}

func endOfDay(day time.Time) time.Time {
	return time.Date(day.Year(), day.Month(), day.Day(), 23, 59, 59, 0, time.UTC)
}

// listCondition reads a list, or text separated by commas.
func listCondition(expr, kind, op string, value any) fragment {
	var items []any
	switch x := value.(type) {
	case nil:
		return fragment{}
	case string:
		for part := range strings.SplitSeq(x, ",") {
			if part = strings.TrimSpace(part); part != "" {
				items = append(items, part)
			}
		}
	case []any:
		items = x
	default:
		items = []any{value}
	}
	if len(items) == 0 {
		return fragment{}
	}
	return inList(expr, kind, items, strings.EqualFold(strings.TrimSpace(op), "NOT IN"))
}

// relationCondition filters the foreign key itself.
func relationCondition(expr, kind, op string, value any) fragment {
	if emptyValue(value) {
		return fragment{}
	}
	op = relationOperator(op)
	items, many := value.([]any)
	switch {
	case many && (op == "IN" || op == "NOT IN"):
		return inList(expr, kind, items, op == "NOT IN")
	case op == "LIKE" || op == "NOT LIKE":
		return like(expr, scalarText(value), op == "NOT LIKE")
	case many:
		return fragment{}
	}
	return compareText(expr, kind, op, scalarText(value))
}

func relationOperator(op string) string {
	op = strings.ToUpper(strings.TrimSpace(op))
	switch op {
	case "=", "!=", ">", "<", ">=", "<=", "LIKE", "NOT LIKE", "IN", "NOT IN":
		return op
	}
	return "="
}

// operand is a value with the type the database reads it as.
type operand struct {
	kind string
	arg  any
}

func (o operand) fragment() fragment { return frag("?::"+o.kind, o.arg) }

func textOperand(text string) operand { return operand{"text", strings.ReplaceAll(text, "\x00", "")} }

func decimalOperand(n float64) operand { return operand{"numeric", floatText(n)} }

func isInteger(kind string) bool { return kind == "smallint" || kind == "integer" || kind == "bigint" }

func isDecimal(kind string) bool {
	return kind == "numeric" || kind == "real" || kind == "double precision"
}

func isTemporal(kind string) bool {
	return kind == "date" || strings.HasPrefix(kind, "timestamp")
}

func numberOperand(kind string, n float64) operand {
	switch {
	case isInteger(kind) && n == math.Trunc(n) && math.Abs(n) < 9e15:
		return operand{"bigint", int64(n)}
	case isInteger(kind), isDecimal(kind):
		return decimalOperand(n)
	case kind == "boolean" && (n == 0 || n == 1):
		return operand{"boolean", n == 1}
	}
	return textOperand(floatText(n))
}

// timeOperand keeps the clock of at; the engine works in UTC.
func timeOperand(kind string, at time.Time) operand {
	switch kind {
	case "date":
		return operand{"date", at.Format(time.DateOnly)}
	case "timestamp without time zone":
		return operand{"timestamp", at.Format("2006-01-02 15:04:05.999999")}
	case "timestamp with time zone":
		return operand{"timestamptz", at.Format("2006-01-02 15:04:05.999999") + "+00"}
	}
	return textOperand(at.Format(time.DateTime))
}

// bind reads text as a value of a column; false when the column cannot hold it.
func bind(kind, text string) (operand, bool) {
	trimmed := strings.TrimSpace(text)
	switch {
	case isInteger(kind):
		if n, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
			return operand{"bigint", n}, true
		}
		fallthrough
	case isDecimal(kind):
		if _, err := strconv.ParseFloat(trimmed, 64); err != nil || !isNumericText(trimmed) {
			return operand{}, false
		}
		return operand{"numeric", trimmed}, true
	case kind == "boolean":
		switch strings.ToLower(trimmed) {
		case "1", "true", "t", "s", "sim", "y", "yes", "on":
			return operand{"boolean", true}, true
		case "0", "false", "f", "n", "nao", "não", "no", "off", "":
			return operand{"boolean", false}, true
		}
		return operand{}, false
	case kind == "date":
		day, ok := parseDate(text)
		return timeOperand(kind, day), ok
	case isTemporal(kind):
		at, ok := parseDateTime(text)
		return timeOperand(kind, at), ok
	case kind == "time without time zone":
		for _, layout := range []string{"15:04", "15:04:05.999999"} {
			if at, err := time.Parse(layout, trimmed); err == nil {
				return operand{"time", at.Format("15:04:05.999999")}, true
			}
		}
		return operand{}, false
	}
	return textOperand(text), true
}

// compare applies a comparison operator; any other one is "=".
func compare(expr, kind, op string, value operand) fragment {
	op = strings.TrimSpace(op)
	switch op {
	case ">", ">=", "<", "<=":
	case "!=", "<>":
		op = "<>"
	default:
		op = "="
	}
	right := value.fragment()
	return frag(castFor(expr, kind, value)+" "+op+" "+right.sql, right.args...)
}

// castFor compares as text a column that is not text (uuid, jsonb), which has
// no operator for text in PostgreSQL.
func castFor(expr, kind string, value operand) string {
	if value.kind == "text" && !slices.Contains(textTypes, kind) {
		return expr + "::text"
	}
	return expr
}

func compareText(expr, kind, op, text string) fragment {
	value, ok := bind(kind, text)
	if !ok {
		return never
	}
	return compare(expr, kind, op, value)
}

func inList(expr, kind string, items []any, negated bool) fragment {
	var marks []string
	var args []any
	for _, item := range items {
		if value, ok := bind(kind, scalarText(item)); ok {
			f := value.fragment()
			marks = append(marks, f.sql)
			args = append(args, f.args...)
			expr = castFor(strings.TrimSuffix(expr, "::text"), kind, value)
		}
	}
	switch {
	case len(marks) == 0 && negated:
		return frag("1 = 1")
	case len(marks) == 0:
		return never
	case negated:
		return frag(expr+" not in ("+strings.Join(marks, ", ")+")", args...)
	}
	return frag(expr+" in ("+strings.Join(marks, ", ")+")", args...)
}

// quickPeriods are the shortcuts of the date filter, in the order of the panel.
var quickPeriods = []any{"today", "yesterday", "last7", "last30", "week", "month", "lastMonth", "quarter", "year"}

// weekStart is the first day of the week of a day: Sunday in Brazil and Monday
// in English, as in ptah PHP.
func (p *Ptah) weekStart(day time.Time) time.Time {
	back := int(day.Weekday())
	if p.locale != "pt_BR" {
		back = (back + 6) % 7
	}
	return day.AddDate(0, 0, -back)
}

// quickRange is the first and the last day of a period.
func (p *Ptah) quickRange(period string, today time.Time) (from, to time.Time, ok bool) {
	y, m, d := today.Date()
	day := func(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }
	from, to = day(y, m, d), day(y, m, d)
	switch period {
	case "today":
	case "yesterday":
		from = day(y, m, d-1)
		to = from
	case "last7":
		from = day(y, m, d-7)
	case "last30":
		from = day(y, m, d-30)
	case "week":
		from = p.weekStart(from)
		to = from.AddDate(0, 0, 6)
	case "month":
		from, to = day(y, m, 1), day(y, m+1, 0)
	case "lastMonth":
		from, to = day(y, m-1, 1), day(y, m, 0)
	case "quarter":
		first := (m-1)/3*3 + 1
		from, to = day(y, first, 1), day(y, first+3, 0)
	case "year":
		from, to = day(y, 1, 1), day(y, 12, 31)
	default:
		return time.Time{}, time.Time{}, false
	}
	return from, to, true
}

var rangeEnds = []string{"_start", "_end", "_from", "_to"}

// baseField takes _start, _end, _from, or _to off a key.
func baseField(key string) string {
	for _, end := range rangeEnds {
		if field, ok := strings.CutSuffix(key, end); ok {
			return field
		}
	}
	return key
}

// dateRangeFilters reads field_start and field_end, each with an operator of
// its own, and the older field_from and field_to.
func dateRangeFilters(ranges, operators map[string]any) []filter {
	var out []filter
	var done []string
	for _, key := range storedKeys(ranges) {
		field := baseField(key)
		if emptyValue(ranges[key]) || field == key || slices.Contains(done, field) {
			continue
		}
		done = append(done, field)
		first, last := field+"_start", field+"_end"
		modern := strings.HasSuffix(key, "_start") || strings.HasSuffix(key, "_end")
		if !modern {
			first, last = field+"_from", field+"_to"
		}
		date := func(value any, op string) {
			out = append(out, filter{place: place{column: field}, value: value, op: op, kind: dateFilter})
		}
		from, to := ranges[first], ranges[last]
		opFrom, opTo := textAt(operators, first), textAt(operators, last)
		if modern && (opFrom != "" || opTo != "") {
			if !emptyValue(from) {
				date(from, firstFilled(opFrom, ">="))
			}
			if !emptyValue(to) {
				date(to, firstFilled(opTo, "<="))
			}
			continue
		}
		switch {
		case !phpEmpty(from) && !phpEmpty(to):
			date([]any{from, to}, "BETWEEN")
		case !phpEmpty(from):
			date(from, ">=")
		case !phpEmpty(to):
			date(to, "<=")
		}
	}
	return out
}

// customFilterType reads type and its older name, colsFilterType.
func customFilterType(cf any) string {
	return firstFilled(textAt(cf, "type"), textAt(cf, "colsFilterType"), "text")
}

// customFilters are the customFilters of the config with the values of the
// panel.
func customFilters(config []any, values map[string]any) []filter {
	var out []filter
	for _, cf := range config {
		field, whereHas, column := textAt(cf, "field"), textAt(cf, "whereHas"), textAt(cf, "colRelation")
		if field == "" {
			continue
		}
		value := values[field]
		if value == nil {
			value = at(values, "custom", firstFilled(column, field))
		}
		if emptyValue(value) {
			continue
		}
		op := firstFilled(textAt(cf, "operator"), textAt(cf, "defaultOperator"), "=")
		kind := kindNamed(customFilterType(cf))
		if text, ok := value.(string); ok && strings.EqualFold(op, "IN") {
			var items []any
			for part := range strings.SplitSeq(text, ",") {
				items = append(items, strings.TrimSpace(part))
			}
			value, kind = items, listFilter
		}
		f := filter{place: place{column: field}, value: value, op: op, kind: kind, or: strings.EqualFold(textAt(cf, "logic"), "OR")}
		if whereHas != "" {
			f.place = place{whereHas, firstFilled(column, textAt(cf, "field_relation"))}
			f.kind = relationFilter
			if name := strings.ToLower(textAt(cf, "aggregate")); slices.Contains(aggregateFunctions, name) {
				f.aggregate = name
			}
		}
		out = append(out, f)
	}
	return out
}

var linkOperators = []string{"=", "!=", ">", ">=", "<", "<=", "LIKE", "NOT LIKE", "IN", "NOT IN", "BETWEEN"}

// linkFilters reads the filters of a link: f[status]=a, f[id][]=1, and
// f[total][op]=>=&f[total][val]=5. Fields outside allowed are ignored.
func linkFilters(raw any, allowed []string) map[string]any {
	out := map[string]any{}
	scalars := func(items []any) []any {
		return slices.DeleteFunc(slices.Clone(items), func(v any) bool { return !isScalar(v) })
	}
	for field, spec := range asMap(raw) {
		if !slices.Contains(allowed, field) {
			continue
		}
		op, value := "=", spec
		switch x := spec.(type) {
		case []any:
			op, value = "IN", scalars(x)
		case map[string]any:
			given, ok := x["val"]
			if !ok {
				var items []any
				for _, key := range storedKeys(x) {
					items = append(items, x[key])
				}
				op, value = "IN", scalars(items)
				break
			}
			if text, ok := x["op"].(string); ok {
				op = strings.ToUpper(strings.TrimSpace(text))
			}
			value = given
			if items, many := pairOf(given); many {
				if len(scalars(items)) != len(items) {
					continue
				}
				value = items
			}
		}
		if !slices.Contains(linkOperators, op) {
			op = "="
		}
		if text, ok := value.(string); ok && op == "BETWEEN" {
			if a, b, ok := strings.Cut(text, ","); ok {
				value = []any{strings.TrimSpace(a), strings.TrimSpace(b)}
			}
		}
		if !emptyValue(value) {
			out[field] = map[string]any{"op": op, "val": value}
		}
	}
	return out
}

// linkFilterList gives each captured filter the kind of its column; a relation
// filters its key, as a number.
func linkFilterList(captured map[string]any, find func(string) *column) []filter {
	var out []filter
	for _, field := range storedKeys(captured) {
		// The links have their own condition.
		if c := find(field); c != nil && c.isLinks() {
			continue
		}
		op, value := textAt(captured[field], "op"), at(captured[field], "val")
		sample := value
		if items := asList(value); len(items) > 0 {
			sample = items[0]
		}
		kind := listFilter
		if op != "IN" && op != "NOT IN" {
			if c := find(field); c == nil {
				kind = inferKind(field, sample)
			} else if _, _, ok := c.relation(); ok {
				kind = numberFilter
			} else if c.kind == "number" || c.kind == "date" || c.kind == "datetime" {
				kind = kindNamed(c.kind)
			} else {
				kind = textFilter
			}
		}
		if op == "BETWEEN" && (kind == textFilter || kind == relationFilter) {
			continue
		}
		out = append(out, filter{place: place{column: field}, value: value, op: op, kind: kind})
	}
	return out
}

// searchedText is what was typed with the mask, as the database keeps it.
func (p *Ptah) searchedText(c *column, typed string) string {
	out := typed
	switch c.text("colsMaskTransform") {
	case "digits_only":
		out = keep(typed, isDigit)
	case "plate_clean":
		out = keep(strings.ToUpper(typed), isAlnum)
	case "uppercase":
		out = strings.ToUpper(typed)
	case "lowercase":
		out = strings.ToLower(typed)
	case "trim":
		out = strings.TrimSpace(typed)
	case "":
		if m := p.mask(c.text("colsMask")); m != nil && m.Store != "decimal" {
			out = m.stored(typed)
		}
	}
	if out == "" {
		return typed
	}
	return out
}
