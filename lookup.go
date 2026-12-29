package ptah

import (
	"context"
	"log/slog"
	"slices"
	"strings"
)

// LookupItem is an option of a searchdropdown; LabelTwo and LabelThree are
// extra lines.
type LookupItem struct {
	Value                       any
	Label, LabelTwo, LabelThree string
}

// LookupSource answers a searchdropdown in service mode. query is what the
// person typed, empty for the first list; key is what the config has after the
// name of the source, so one source can serve several fields.
type LookupSource func(ctx context.Context, query, key string) ([]LookupItem, error)

// lookupSource finds the source of Branches\active, Branches/active, or
// Branches@active; the last name before the key counts.
func (p *Ptah) lookupSource(target string) (source LookupSource, key string) {
	target = strings.TrimSpace(target)
	if source := p.lookups[target]; source != nil {
		return source, ""
	}
	i := strings.LastIndexAny(target, `\/@`)
	if i < 0 {
		return nil, ""
	}
	path, key := target[:i], target[i+1:]
	if source := p.lookups[path]; source != nil {
		return source, key
	}
	return p.lookups[path[strings.LastIndexAny(path, `\/`)+1:]], key
}

// labelMask formats a label of a dropdown: cnpj, cpf, money, phone, or date.
func labelMask(value, name string) string {
	digits := keep(value, isDigit)
	pattern := ""
	switch {
	case name == "cnpj" && bareCNPJ(value) != "":
		digits, pattern = bareCNPJ(value), "**.***.***/****-00"
	case name == "cpf" && len(digits) == 11:
		pattern = "000.000.000-00"
	case name == "phone" && len(digits) == 11:
		pattern = "(00) 0 0000-0000"
	case name == "phone" && len(digits) == 10:
		pattern = "(00) 0000-0000"
	case name == "money":
		clean := keep(value, func(c rune) bool { return isDigit(c) || c == ',' || c == '.' })
		return "R$ " + numberFormat(phpFloat(strings.ReplaceAll(clean, ",", ".")), 2, ",", ".")
	case name == "date":
		if at, ok := parseDateTime(value); ok {
			return dateFormat(at, "d/m/Y")
		}
	}
	if pattern == "" {
		return value
	}
	return (&Mask{Patterns: []string{pattern}}).format(digits)
}

type lookupSettings struct {
	service       bool
	target        string
	label, value  string
	masks, extras [3]string
}

func (c *column) firstText(fallback string, keys ...string) string {
	for _, key := range keys {
		if text := c.text(key); text != "" {
			return text
		}
	}
	return fallback
}

func (c *column) lookupSettings() lookupSettings {
	mode := c.text("colsSDMode")
	if mode != "service" {
		mode = "model"
	}
	s := lookupSettings{
		service: c.firstText(mode, "colsSDTipo") == "service",
		target:  c.firstText("", "colsSDModel", "colsSdTable"),
		label:   c.firstText("name", "colsSDLabel", "colsSDLabelField", "colsSdSelectColumn"),
		value:   c.firstText("id", "colsSDValor", "colsSDValueField", "colsSdValueColumn"),
		masks:   [3]string{c.text("colsSDMaskOne"), c.text("colsSDMaskTwo"), c.text("colsSDMaskThree")},
		extras:  [3]string{"", c.text("colsSDLabelTwo"), c.text("colsSDLabelThree")},
	}
	if service, method := c.text("colsSDService"), c.text("colsSDServiceMethod"); s.target == "" && s.service && service != "" && method != "" {
		s.target = strings.TrimRight(service, `\/`) + `\` + method
	}
	s.service = s.service && !c.isLinks()
	return s
}

// lookupTable is colsSdTable, or the table of colsSDModel: Customer is
// customers. It is empty when the table does not exist.
func (c *catalog) lookupTable(ctx context.Context, col *column) (string, error) {
	model := col.text("colsSDModel")
	name := snake(model[strings.LastIndexAny(model, `\/`)+1:])
	candidates := []string{plural(name), name}
	if table := col.text("colsSdTable"); table != "" {
		candidates = []string{table}
	} else if name == "" {
		return "", nil
	}
	for _, table := range candidates {
		if ok, err := c.hasTable(ctx, table); ok || err != nil {
			return table, err
		}
	}
	return "", nil
}

// lookupColumn is a column a dropdown shows: its own, or relation.column.
type lookupColumn struct {
	hops   []hop
	column string
}

func (c *catalog) lookupColumn(ctx context.Context, table, name string) (*lookupColumn, error) {
	out := &lookupColumn{column: name}
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		hops, err := c.resolvePath(ctx, table, name[:i], nil)
		if hops == nil || err != nil {
			return nil, err
		}
		out.hops, out.column, table = hops, name[i+1:], hops[len(hops)-1].table
	}
	if !isPlain(out.column) {
		return nil, nil
	}
	if ok, err := c.has(ctx, table, out.column); !ok || err != nil {
		return nil, err
	}
	return out, nil
}

// selected is the column the query needs to show this one.
func (l *lookupColumn) selected() string {
	if l.hops != nil {
		return l.hops[0].parentKey
	}
	return l.column
}

func (l *lookupColumn) values(ctx context.Context, rows []Record) ([]any, error) {
	if l.hops != nil {
		return loadValues(ctx, l.hops, l.column, rows)
	}
	out := make([]any, len(rows))
	for i, row := range rows {
		out[i] = row[l.column]
	}
	return out, nil
}

func (l *lookupColumn) contains(table, text string) fragment {
	if l.hops == nil {
		return contains(quote(table+"."+l.column), text, false)
	}
	return existsThrough(l.hops, table, func(alias string) fragment { return contains(quote(alias+"."+l.column), text, false) })
}

// fixedFilters reads colsSDFilters: an object, or a list of {field, op, value}
// or [field, op, value], also as JSON text.
func fixedFilters(raw any) []filter {
	if text, ok := raw.(string); ok {
		raw, _ = decodeJSON([]byte(text))
	}
	var out []filter
	add := func(field, op string, value any) {
		if op = strings.ToUpper(op); isPlain(field) && (op == "LIKE" || op != "<>" && comparison(op, "") != "") {
			out = append(out, filter{place: place{column: field}, op: op, value: value})
		}
	}
	for _, field := range storedKeys(asMap(raw)) {
		add(field, "=", asMap(raw)[field])
	}
	for _, item := range asList(raw) {
		if triple := asList(item); len(triple) == 3 {
			add(scalarText(triple[0]), scalarText(triple[1]), triple[2])
		} else if m := asMap(item); m != nil {
			add(textAt(m, "field"), textOr(m, "op", "="), m["value"])
		}
	}
	return out
}

// lookupScope is what a dropdown may offer: the rows of the active company, or
// of none, that match colsSDFilters.
func (e *engine) lookupScope(ctx context.Context, table string, c *column) ([]fragment, error) {
	cat := e.scope.catalog
	inTable := func(column string) string { return quote(table + "." + column) }
	company, err := e.lookupCompany(ctx, table)
	if err != nil {
		return nil, err
	}
	where := []fragment{company}
	for _, f := range fixedFilters(c.raw["colsSDFilters"]) {
		kind, err := cat.columnType(ctx, table, f.column)
		if err != nil {
			return nil, err
		}
		if kind == "" {
			continue
		}
		condition := textCondition(inTable(f.column), kind, f.op, f.value)
		if condition.empty() {
			condition = never
		}
		where = append(where, condition)
	}
	return where, nil
}

// lookupCompany keeps the rows of the active company, or of none. A record in
// the trash is never an option. It is empty when the table has neither.
func (e *engine) lookupCompany(ctx context.Context, table string) (fragment, error) {
	var alive fragment
	if soft, err := e.scope.catalog.has(ctx, table, "deleted_at"); err != nil {
		return fragment{}, err
	} else if soft {
		alive = frag(quote(table+".deleted_at") + " is null")
	}
	column := firstFilled(textAt(e.cfg.raw, "companyField"), "company_id")
	if e.company == 0 || !isPlain(column) {
		return alive, nil
	}
	if ok, err := e.scope.catalog.has(ctx, table, column); !ok || err != nil {
		return alive, err
	}
	name := quote(table + "." + column)
	return allOf(alive, frag(name+" = ? or "+name+" is null", e.company)), nil
}

// lookup lists the options of a searchdropdown. given are the values of the
// form, or of the filter panel, for a field that depends on another.
func (e *engine) lookup(ctx context.Context, field, typed string, given map[string]any) ([]any, error) {
	out := []any{}
	c := e.cfg.find(field)
	if c == nil || e.hidden(field) {
		return out, nil
	}
	s := c.lookupSettings()
	limit := int64(15)
	if v, ok := firstPresent(c.raw, "colsSDLimit", "colsSdLimit"); ok {
		limit = min(max(int64(floatOf(v)), 1), 100)
	}
	mask := func(i int, text string) string {
		if s.masks[i] == "" || s.masks[i] == "defaultMask" {
			return text
		}
		return labelMask(text, s.masks[i])
	}
	if start, ok := c.raw["colsSDInitWithData"]; ok && typed == "" && phpEmpty(start) {
		return out, nil
	}

	if s.service {
		source, key := e.app.lookupSource(s.target)
		if source == nil {
			slog.WarnContext(ctx, "ptah: a searchdropdown names a source that is not registered", "field", field, "source", s.target)
			return out, nil
		}
		items, err := source(ctx, typed, key)
		if err != nil {
			return nil, err
		}
		for _, item := range items[:min(int64(len(items)), limit)] {
			value := canonical(item.Value)
			if !isScalar(value) {
				value = ""
			}
			o := object{"value": value, "label": mask(0, item.Label)}
			if item.LabelTwo != "" {
				o["labelTwo"] = mask(1, item.LabelTwo)
			}
			if item.LabelThree != "" {
				o["labelThree"] = mask(2, item.LabelThree)
			}
			out = append(out, o)
		}
		return out, nil
	}

	cat := e.scope.catalog
	table, err := cat.lookupTable(ctx, c)
	if table == "" || err != nil {
		return out, err
	}
	label, err := cat.lookupColumn(ctx, table, s.label)
	if label == nil || err != nil {
		return out, err
	}
	if ok, err := cat.has(ctx, table, s.value); !ok || err != nil || !isPlain(s.value) {
		return out, err
	}

	q := query{from: quote(table)}
	inTable := func(column string) string { return quote(table + "." + column) }
	if q.where, err = e.lookupScope(ctx, table, c); err != nil {
		return nil, err
	}
	if parent := c.text("colsSDDependsOn"); parent != "" {
		value := given[parent]
		column := firstFilled(c.text("colsSDFilterColumn"), parent)
		kind, err := cat.columnType(ctx, table, column)
		if emptyValue(value) || kind == "" || !isPlain(column) || err != nil {
			return out, err
		}
		if items, ok := value.([]any); ok {
			q.where = append(q.where, inList(inTable(column), kind, filterValues(items), false))
		} else {
			q.where = append(q.where, compareText(inTable(column), kind, "=", scalarText(value)))
		}
	}
	if typed != "" {
		places := []fragment{label.contains(table, typed)}
		more := asList(c.raw["colsSDArraySearch"])
		if text, ok := c.raw["colsSDArraySearch"].(string); ok {
			more = listOf(strings.Split(text, ","))
		}
		for _, item := range more {
			name := strings.TrimSpace(scalarText(item))
			if ok, err := cat.has(ctx, table, name); err != nil {
				return nil, err
			} else if ok && isPlain(name) {
				places = append(places, contains(inTable(name), typed, false))
			}
		}
		q.where = append(q.where, anyOf(places...))
	}

	order, direction, _ := strings.Cut(c.firstText(s.label+" ASC", "colsSDOrder", "colsSDOrderBy", "colsSdOrderBy"), " ")
	if ok, err := cat.has(ctx, table, order); err != nil {
		return nil, err
	} else if !ok || !isPlain(order) {
		order = s.value
		if label.hops == nil {
			order = label.column
		}
	}
	q.orderBy = []string{inTable(order) + " " + strings.ToLower(directionOf(firstFilled(strings.TrimSpace(direction), "ASC")))}

	shown := [3]*lookupColumn{label}
	for i := 1; i < 3; i++ {
		if s.extras[i] != "" {
			if shown[i], err = cat.lookupColumn(ctx, table, s.extras[i]); err != nil {
				return nil, err
			}
		}
	}
	selected := []string{inTable(s.value)}
	for _, l := range shown {
		if l != nil && !slices.Contains(selected, inTable(l.selected())) {
			selected = append(selected, inTable(l.selected()))
		}
	}
	q.columns = selected
	rows, err := selectRecords(ctx, q.fragment(limit, 0))
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		out = append(out, object{"value": row[s.value]})
	}
	for i, name := range []string{"label", "labelTwo", "labelThree"} {
		if shown[i] == nil {
			continue
		}
		values, err := shown[i].values(ctx, rows)
		if err != nil {
			return nil, err
		}
		for j, value := range values {
			out[j].(object)[name] = mask(i, scalarText(value))
		}
	}
	return out, nil
}
