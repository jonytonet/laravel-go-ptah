package ptah

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"go.laravel.com/date"
)

// query is a SELECT under construction.
type query struct {
	columns  []string
	distinct bool
	from     string
	joins    []string
	where    []fragment
	groupBy  string
	orderBy  []string
}

func (q query) fragment(limit, offset int64) fragment {
	where := allOf(q.where...)
	sql := "select "
	if q.distinct {
		sql += "distinct "
	}
	sql += strings.Join(q.columns, ", ") + " from " + q.from
	for _, join := range q.joins {
		sql += " " + join
	}
	if !where.empty() {
		sql += " where " + where.sql
	}
	if q.groupBy != "" {
		sql += " group by " + q.groupBy
	}
	if len(q.orderBy) > 0 {
		sql += " order by " + strings.Join(q.orderBy, ", ")
	}
	if limit > 0 {
		sql += " limit " + strconv.FormatInt(limit, 10)
	}
	if offset > 0 {
		sql += " offset " + strconv.FormatInt(offset, 10)
	}
	return frag(sql, where.args...)
}

func (q query) count(ctx context.Context) (int64, error) {
	q.orderBy = nil
	inner := q.fragment(0, 0)
	record, err := firstRecord(ctx, frag("select count(*) as n from ("+inner.sql+") as ptah_count", inner.args...))
	n, _ := intOf(record["n"])
	return n, err
}

func (e *engine) name(column string) string { return quote(e.cfg.table + "." + column) }

// checkJoins keeps the joins whose tables and columns exist.
func (e *engine) checkJoins(ctx context.Context) error {
	known := []string{e.cfg.table}
	exists := func(name string) (bool, error) {
		table, column, dotted := strings.Cut(name, ".")
		if !dotted || !isSafe(name) || !slices.Contains(known, table) {
			return false, nil
		}
		return e.scope.catalog.has(ctx, table, column)
	}
	for _, spec := range asList(e.cfg.raw["joins"]) {
		text := func(key string) string { return strings.TrimSpace(textAt(spec, key)) }
		j := join{inner: strings.EqualFold(text("type"), "inner"), table: text("table"), first: text("first"), second: text("second")}
		if slices.Contains(known, j.table) {
			continue
		}
		if ok, err := e.scope.catalog.hasTable(ctx, j.table); err != nil {
			return err
		} else if !ok {
			continue
		}
		known = append(known, j.table)
		valid := true
		for _, side := range []string{j.first, j.second} {
			ok, err := exists(side)
			if err != nil {
				return err
			}
			valid = valid && ok
		}
		if !valid {
			known = known[:len(known)-1]
			continue
		}
		for _, selected := range asList(asMap(spec)["select"]) {
			name, alias := textAt(selected, "column"), textAt(selected, "alias")
			if ok, err := exists(name); err != nil {
				return err
			} else if ok && isPlain(alias) {
				j.selected = append(j.selected, [2]string{name, alias})
			}
		}
		e.distinct = e.distinct || !phpEmpty(asMap(spec)["distinct"])
		e.joins = append(e.joins, j)
	}
	e.scope.joined = known[1:]
	return nil
}

// reach are the conditions every query about the screen has, whatever the
// person filters: the active company and the locks of a detail screen.
func (e *engine) reach() []fragment {
	var out []fragment
	if e.company != 0 && e.companyColumn != "" {
		out = append(out, frag(e.name(e.companyColumn)+" = ?", e.company))
	}
	for _, lock := range e.screen.locked {
		kind := ""
		if c := e.cfg.tableColumn(lock.column); c != nil {
			kind = c.dataType
		}
		if kind == "" {
			// A lock that cannot be applied must not open the table.
			return []fragment{never}
		}
		out = append(out, compareText(e.name(lock.column), kind, "=", lock.value))
	}
	return out
}

// filteredQuery is listingQuery without the active tab.
func (e *engine) filteredQuery(ctx context.Context) (query, error) {
	q := query{columns: []string{quote(e.cfg.table) + ".*"}, from: quote(e.cfg.table), where: e.reach(), distinct: e.distinct}
	for _, j := range e.joins {
		kind := "left join "
		if j.inner {
			kind = "inner join "
		}
		q.joins = append(q.joins, kind+quote(j.table)+" on "+quote(j.first)+" = "+quote(j.second))
		for _, selected := range j.selected {
			q.columns = append(q.columns, quote(selected[0])+" as "+quote(selected[1]))
		}
	}
	if e.cfg.softDeletes() {
		if e.trashed && e.cfg.allows("restore") {
			q.where = append(q.where, frag(e.name("deleted_at")+" is not null"))
		} else {
			q.where = append(q.where, frag(e.name("deleted_at")+" is null"))
		}
	}

	search, err := e.searchFilters(ctx)
	if err != nil {
		return q, err
	}
	panel, err := e.panelFilters(ctx)
	if err != nil {
		return q, err
	}
	custom := slices.DeleteFunc(slices.Clone(asList(e.cfg.raw["customFilters"])), func(cf any) bool {
		_, inLink := e.linkFilters[textAt(cf, "field")]
		return inLink
	})
	for _, group := range [][]filter{
		search, panel, e.rangeFilters(), customFilters(custom, e.filters), linkFilterList(e.linkFilters, e.cfg.find),
	} {
		conditions, err := e.scope.conditions(ctx, group)
		if err != nil {
			return q, err
		}
		q.where = append(q.where, conditions...)
	}
	links, err := e.linkConditions(ctx)
	if err != nil {
		return q, err
	}
	q.where = append(append(q.where, links...), e.quickDateCondition(ctx))
	q.where = append(q.where, e.chartConditions()...)
	return q, nil
}

// searchPlaces are where a column is searched as text.
func (e *engine) searchPlaces(ctx context.Context, c *column) ([]place, error) {
	relation, shown, related := c.relation()
	if !related {
		if source := c.text("colsSource"); source != "" {
			return []place{{column: source}}, nil
		}
		if c.real {
			return []place{{column: c.field}}, nil
		}
		return nil, nil
	}
	candidates := []string{shown}
	switch x := c.raw["colsRelacaoBusca"].(type) {
	case string:
		candidates = []string{firstFilled(x, shown)}
	case []any:
		candidates = nil
		for _, item := range x {
			candidates = append(candidates, scalarText(item))
		}
	}
	var out []place
	for _, candidate := range candidates {
		parts := strings.FieldsFunc(relation+"."+candidate, func(r rune) bool { return r == '.' })
		target := place{strings.Join(parts[:len(parts)-1], "."), parts[len(parts)-1]}
		hops, err := e.scope.catalog.resolvePath(ctx, e.cfg.table, target.path, e.scope.relations)
		if err != nil {
			return nil, err
		}
		if hops == nil || candidate == "" {
			continue
		}
		if ok, err := e.scope.catalog.has(ctx, hops[len(hops)-1].table, target.column); err != nil {
			return nil, err
		} else if ok {
			out = append(out, target)
		}
	}
	return out, nil
}

// searchFilters look for the search in every text column and relation.
//
// No index serves an OR that also looks in another table, so the search reads
// every row, and there lower() with like costs a third less than ilike. A
// search in this table alone keeps ilike, which a pg_trgm index serves.
func (e *engine) searchFilters(ctx context.Context) ([]filter, error) {
	if e.search == "" {
		return nil, nil
	}
	var out []filter
	fold := false
	for _, c := range e.cfg.cols {
		_, _, related := c.relation()
		textual := slices.Contains([]string{"text", "select", "textarea", "richtext", "email", "tel", "url"}, c.kind)
		if e.hidden(c.field) || !c.searchable() || !related && !textual {
			continue
		}
		places, err := e.searchPlaces(ctx, c)
		if err != nil {
			return nil, err
		}
		if len(places) > 0 {
			out = append(out, filter{anyOf: places, value: e.app.searchedText(c, e.search), op: "LIKE", or: true})
			fold = fold || slices.ContainsFunc(places, func(p place) bool { return p.path != "" })
		}
	}
	for i := range out {
		out[i].fold = fold
	}
	return out, nil
}

func comparison(op, fallback string) string {
	if slices.Contains([]string{"=", "!=", "<>", ">", ">=", "<", "<="}, op) {
		return op
	}
	return fallback
}

// panelFilters are the filters of the panel and of the advanced search.
func (e *engine) panelFilters(ctx context.Context) ([]filter, error) {
	var custom []string
	for _, cf := range asList(e.cfg.raw["customFilters"]) {
		custom = append(custom, textAt(cf, "field"))
	}
	var out []filter
	for _, c := range e.cfg.cols {
		_, inLink := e.linkFilters[c.field]
		if e.cfg.find(c.field) != c || !e.filterable(c.field) || inLink || c.isLinks() || slices.Contains(custom, c.field) {
			continue
		}
		op, _ := e.operators[c.field].(string)
		filters, err := e.columnFilters(ctx, c, e.filters[c.field], strings.TrimSpace(op))
		if err != nil {
			return nil, err
		}
		out = append(out, filters...)
	}
	for _, row := range e.advanced {
		field, op, value := textAt(row, "field"), textOr(asMap(row), "operator", "="), at(row, "value")
		if emptyValue(value) || !e.filterable(field) {
			continue
		}
		f := filter{place: place{column: field}, value: value, op: op, kind: inferKind(field, value), or: textAt(row, "logic") == "OR"}
		if c := e.cfg.find(field); c.isLinks() {
			continue
		} else if c.cents() {
			cents, ok := toCents(value, c.text("colsRendererCurrency"))
			if !ok {
				continue
			}
			f.value, f.op, f.kind = cents, comparison(op, "="), numberFilter
		}
		out = append(out, f)
	}
	return out, nil
}

// columnFilters turns the value and the operator of one column into filters.
func (e *engine) columnFilters(ctx context.Context, c *column, value any, op string) ([]filter, error) {
	switch value {
	case filterEmpty:
		value, op = nil, "IS NULL"
	case filterFilled:
		value, op = nil, "IS NOT NULL"
	}
	source := c.text("colsSource")
	target := place{column: firstFilled(source, c.field)}
	reachable := source != "" || c.real
	if isNullOperator(op) {
		return []filter{{place: target, op: op, blank: source == "" && c.real && c.isText()}}, nil
	}
	if value == nil || value == "" {
		return nil, nil
	}
	relation, shown, related := c.relation()
	// A path of several steps filters the record at its end.
	record := place{relation, firstFilled(c.text("colsSDValor"), "id")}
	deep := related && strings.Contains(relation, ".")

	if strings.EqualFold(op, "BETWEEN") {
		pair, ok := pairOf(value)
		if !ok {
			pair = []any{value}
		}
		var out []filter
		for i, op := range []string{">=", "<="} {
			if i >= len(pair) || !reachable {
				continue
			}
			text := strings.TrimSpace(scalarText(pair[i]))
			var bound any = text
			if c.cents() {
				cents, ok := centsOf(text, c.text("colsRendererCurrency"))
				if !ok {
					continue
				}
				bound = cents
			} else if !isNumericText(text) {
				continue
			}
			out = append(out, filter{place: target, value: bound, op: op, kind: numberFilter})
		}
		return out, nil
	}

	if items, ok := value.([]any); ok {
		list := filterValues(items)
		if len(list) == 0 {
			return nil, nil
		}
		if c.multiple() {
			in := "IN"
			if op == "!=" || op == "<>" || op == "NOT IN" {
				in = "NOT IN"
			}
			if deep {
				return []filter{{place: record, value: list, op: in, kind: relationFilter}}, nil
			}
			if !reachable {
				return nil, nil
			}
			return []filter{{place: target, value: list, op: in, kind: listFilter}}, nil
		}
		value = list[0]
	}

	if related {
		return e.relationFilters(ctx, c, value, op, record, place{relation, shown}, deep)
	}
	if !reachable {
		return nil, nil
	}
	if c.cents() {
		cents, ok := toCents(value, c.text("colsRendererCurrency"))
		if !ok {
			return nil, nil
		}
		return []filter{{place: target, value: cents, op: comparison(op, "="), kind: numberFilter}}, nil
	}
	text, isText := value.(string)
	if isText {
		text = e.app.searchedText(c, text)
		value = text
	}
	textual := slices.Contains([]string{"text", "textarea", "richtext", "email", "tel", "url"}, c.kind)
	kind := inferKind(c.field, value)
	if textual {
		kind = textFilter
	} else if c.kind == "number" {
		kind = numberFilter
	}
	if op == "" {
		op = "="
		if isText && c.kind != "select" && (textual || len(text) > 1 && kind == textFilter) {
			op = "LIKE"
		}
	}
	return []filter{{place: target, value: value, op: op, kind: kind}}, nil
}

// relationFilters: a number is the id of the related record, and a text is
// searched in it.
func (e *engine) relationFilters(ctx context.Context, c *column, value any, op string, record, shown place, deep bool) ([]filter, error) {
	if !isNumeric(value) {
		op = strings.ToUpper(op)
		if !slices.Contains([]string{"=", "!=", "LIKE", "NOT LIKE"}, op) {
			op = "LIKE"
		}
		places, err := e.searchPlaces(ctx, c)
		if err != nil || len(places) == 0 {
			return nil, err
		}
		if len(places) == 1 && places[0] == shown {
			return []filter{{place: shown, value: value, op: op, kind: relationFilter}}, nil
		}
		return []filter{{anyOf: places, value: value, op: op, kind: relationFilter}}, nil
	}
	if op != "!=" && op != "<>" {
		op = "="
	}
	if deep {
		return []filter{{place: record, value: value, op: op, kind: relationFilter}}, nil
	}
	foreign := c.field
	if !c.real {
		hops, err := e.scope.catalog.resolvePath(ctx, e.cfg.table, record.path, e.scope.relations)
		if err != nil || hops == nil || !hops[0].belongsTo {
			return nil, err
		}
		foreign = hops[0].parentKey
	}
	return []filter{{place: place{column: foreign}, value: value, op: op, kind: numberFilter}}, nil
}

// filterValues keeps the values that are not blank, once each.
func filterValues(raw []any) []any {
	out := []any{}
	for _, v := range raw {
		text := scalarText(v)
		if text != "" && text != filterEmpty && text != filterFilled && !slices.Contains(out, any(text)) && len(out) < filterListMax {
			out = append(out, text)
		}
	}
	return out
}

// rangeFilters are the date ranges. A range on a column in cents is numeric.
func (e *engine) rangeFilters() []filter {
	var out []filter
	dates := map[string]any{}
	for _, key := range storedKeys(e.dateRanges) {
		field, value := baseField(key), e.dateRanges[key]
		if op, _ := e.operators[field].(string); isNullOperator(op) || !e.filterable(field) || emptyValue(value) {
			continue
		}
		c := e.cfg.find(field)
		if !c.cents() {
			dates[key] = value
			continue
		}
		op := "<="
		if strings.HasSuffix(key, "_start") || strings.HasSuffix(key, "_from") {
			op = ">="
		}
		if given := textAt(e.dateOperators, key); given != "!=" && given != "<>" {
			op = comparison(given, op)
		}
		if cents, ok := toCents(value, c.text("colsRendererCurrency")); ok {
			out = append(out, filter{place: place{column: firstFilled(c.text("colsSource"), field)}, value: cents, op: op, kind: numberFilter})
		}
	}
	return append(out, dateRangeFilters(dates, e.dateOperators)...)
}

func (e *engine) quickDateCondition(ctx context.Context) fragment {
	name := e.quickDateColumn
	c := e.cfg.tableColumn(name)
	allowed := name == e.configuredQuickColumn() || e.filterable(name)
	if e.quickDate == "" || c == nil || !isPlain(name) || !allowed || e.hidden(name) {
		return fragment{}
	}
	from, to, ok := e.app.quickRange(e.quickDate, date.Now(ctx).UTC())
	if !ok {
		return fragment{}
	}
	return allOf(
		compare(e.name(name), c.dataType, ">=", timeOperand(c.dataType, from)),
		compare(e.name(name), c.dataType, "<=", timeOperand(c.dataType, endOfDay(to))),
	)
}

// grouping reads groupBy; the field is empty when the listing is not grouped.
func (e *engine) grouping() (field string, columns []string) {
	field = textAt(e.cfg.raw, "groupBy")
	if !isPlain(field) || !e.cfg.hasColumn(field) {
		return "", nil
	}
	columns = []string{"min(" + e.name("id") + `) as "id"`, e.name(field) + " as " + quote(field)}
	for _, item := range asList(e.cfg.raw["groupByAggregates"]) {
		function, name := strings.ToLower(textAt(item, "aggregate")), textAt(item, "field")
		target, alias := "*", "count"
		if name != "*" {
			if !isPlain(name) || !e.cfg.hasColumn(name) || slices.Contains(e.cfg.denied, name) {
				continue
			}
			target, alias = e.name(name), name
		} else if function != "count" {
			continue
		}
		alias = firstFilled(textAt(item, "alias"), alias)
		if slices.Contains(aggregateFunctions, function) && isPlain(alias) && alias != "id" && alias != field {
			columns = append(columns, function+"("+target+") as "+quote(alias))
		}
	}
	return field, columns
}

// ordered adds the order, or the groups, to a listing query.
func (e *engine) ordered(ctx context.Context, q query) (query, error) {
	direction := " " + strings.ToLower(e.direction)
	if field, columns := e.grouping(); field != "" {
		q.columns, q.groupBy, q.orderBy = columns, e.name(field), []string{e.name(field) + direction}
		return q, nil
	}
	// The rows of a break must be together.
	if field := textAt(e.cfg.raw, "groupBreak"); isPlain(field) && e.cfg.hasColumn(field) {
		q.orderBy = append(q.orderBy, e.name(field)+" asc")
	}
	sort := e.sort
	if slices.Contains(e.cfg.denied, sort) {
		sort = "id"
	}
	target, err := e.sortTarget(ctx, &q, sort)
	if err != nil {
		return q, err
	}
	q.orderBy = append(q.orderBy, target+direction)
	if sort != "id" {
		// Equal rows keep their place between pages.
		q.orderBy = append(q.orderBy, e.name("id")+" asc")
	}
	return q, nil
}

func (e *engine) sortTarget(ctx context.Context, q *query, sort string) (string, error) {
	name := sort
	if c := e.cfg.find(sort); c != nil {
		relation, shown, related := c.relation()
		if source := c.text("colsSource"); source != "" {
			name = source
		} else {
			if related && !strings.Contains(relation, ".") && isPlain(shown) {
				hops, err := e.scope.catalog.resolvePath(ctx, e.cfg.table, relation, e.scope.relations)
				if err != nil {
					return "", err
				}
				if hops != nil && hops[0].belongsTo {
					h := hops[0]
					if ok, err := e.scope.catalog.has(ctx, h.table, shown); err != nil {
						return "", err
					} else if ok {
						if slices.Contains(e.scope.joined, h.table) {
							return quote(h.table + "." + shown), nil
						}
						q.joins = append(q.joins, "left join "+quote(h.table)+` as "ptah_sort" on `+e.name(h.parentKey)+" = "+quote("ptah_sort."+h.key))
						return quote("ptah_sort." + shown), nil
					}
				}
			}
			given, _ := c.raw["colsOrderBy"].(string)
			name = firstFilled(strings.TrimSpace(given), sort)
		}
	}
	qualified, kind, err := e.scope.column(ctx, name)
	if err != nil || kind == "" {
		return e.name("id"), err
	}
	return quote(qualified), nil
}
