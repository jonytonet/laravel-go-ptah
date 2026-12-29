package ptah

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"
)

// A colsTipo "manytomany" column: the tags of a product, the teams of a user.
// The column is not in the table of the screen: the links are rows of a pivot
// table.
//
//	{"colsNomeFisico": "tags", "colsTipo": "manytomany", "colsSDModel": "Tag", "colsSDLabel": "name",
//	 "colsPivotTable": "product_tag", "colsPivotForeign": "product_id", "colsPivotRelated": "tag_id"}
//
// A record carries its links as a list of {value, label} in the field.

var pivotKeys = []string{"colsPivotTable", "colsPivotForeign", "colsPivotRelated"}

// linksShown are the most links a cell draws; the others are a "+3".
const linksShown = 5

func (c *column) isLinks() bool { return c.kind == "manytomany" }

func isLinksColumn(raw map[string]any) (missing string, ok bool) {
	for _, key := range pivotKeys {
		if name, _ := raw[key].(string); !isPlain(strings.TrimSpace(name)) {
			return key, false
		}
	}
	if model, _ := raw["colsSDModel"].(string); strings.TrimSpace(model) == "" {
		return "colsSDModel", false
	}
	return "", true
}

// pivot are the tables behind a column, with the types of the columns.
type pivot struct {
	table, foreign, related         string
	foreignKind, relatedKind        string
	target, value, valueKind        string
	label                           *lookupColumn
	mask                            string
	softDeletes, createdAt, updated bool
}

// pivotOf is nil when a table or a column does not exist.
func (e *engine) pivotOf(ctx context.Context, c *column) (*pivot, error) {
	if _, ok := isLinksColumn(c.raw); !ok {
		return nil, nil
	}
	s, cat := c.lookupSettings(), e.scope.catalog
	name := func(key string) string { return strings.TrimSpace(c.text(key)) }
	p := &pivot{table: name("colsPivotTable"), foreign: name("colsPivotForeign"), related: name("colsPivotRelated"), value: s.value, mask: s.masks[0]}
	var err error
	if p.target, err = cat.lookupTable(ctx, c); err != nil || p.target == "" || !isPlain(p.value) {
		return nil, err
	}
	for _, x := range []struct {
		table, column string
		kind          *string
	}{{p.table, p.foreign, &p.foreignKind}, {p.table, p.related, &p.relatedKind}, {p.target, p.value, &p.valueKind}} {
		if *x.kind, err = cat.columnType(ctx, x.table, x.column); err != nil || *x.kind == "" {
			return nil, err
		}
	}
	for _, x := range []struct {
		table, column string
		found         *bool
	}{{p.target, "deleted_at", &p.softDeletes}, {p.table, "created_at", &p.createdAt}, {p.table, "updated_at", &p.updated}} {
		if *x.found, err = cat.has(ctx, x.table, x.column); err != nil {
			return nil, err
		}
	}
	p.label, err = cat.lookupColumn(ctx, p.target, s.label)
	return p, err
}

// linked reads the links of the records with these ids, by id and by label. A
// link to a record in the trash does not show.
func (p *pivot) linked(ctx context.Context, ids []any) (map[string][]any, error) {
	columns := `p.` + quote(p.foreign) + ` as ptah_id, r.` + quote(p.value) + ` as ptah_value`
	if p.label != nil {
		columns += ", r." + quote(p.label.selected())
	}
	where := []fragment{inList("p."+quote(p.foreign), p.foreignKind, ids, false)}
	if p.softDeletes {
		where = append(where, frag("r.deleted_at is null"))
	}
	all := allOf(where...)
	rows, err := selectRecords(ctx, frag("select "+columns+" from "+quote(p.table)+" as p inner join "+quote(p.target)+" as r on r."+quote(p.value)+" = p."+quote(p.related)+" where "+all.sql, all.args...))
	if err != nil {
		return nil, err
	}
	labels := make([]any, len(rows))
	if p.label != nil {
		if labels, err = p.label.values(ctx, rows); err != nil {
			return nil, err
		}
	}
	out := map[string][]any{}
	for i, row := range rows {
		id, value, label := scalarText(row["ptah_id"]), scalarText(row["ptah_value"]), ""
		if labels[i] != nil {
			label = phpString(labels[i])
		}
		if p.mask != "" && p.mask != "defaultMask" {
			label = labelMask(label, p.mask)
		}
		if label == "" {
			label = value
		}
		if !slices.ContainsFunc(out[id], func(item any) bool { return textAt(item, "value") == value }) {
			out[id] = append(out[id], map[string]any{"value": value, "label": label})
		}
	}
	for _, items := range out {
		slices.SortFunc(items, func(a, b any) int {
			return cmp.Or(strings.Compare(strings.ToLower(textAt(a, "label")), strings.ToLower(textAt(b, "label"))), strings.Compare(textAt(a, "value"), textAt(b, "value")))
		})
	}
	return out, nil
}

// readLinks puts in the rows the links of the columns that have them, with one
// query per column.
func (e *engine) readLinks(ctx context.Context, cols []*column, rows []Record) error {
	var ids []any
	for _, row := range rows {
		if row != nil && row["id"] != nil {
			ids = append(ids, row["id"])
		}
	}
	for _, c := range cols {
		if !c.isLinks() || len(ids) == 0 {
			continue
		}
		p, err := e.pivotOf(ctx, c)
		if err != nil {
			return err
		}
		found := map[string][]any{}
		if p != nil {
			if found, err = p.linked(ctx, ids); err != nil {
				return err
			}
		}
		for _, row := range rows {
			if row != nil {
				row[c.field] = append([]any{}, found[scalarText(row["id"])]...)
			}
		}
	}
	return nil
}

// linkItems reads what a form sends: a list of values, or of {value, label}.
func linkItems(value any) []any {
	list, many := value.([]any)
	if !many {
		list = []any{value}
	}
	out := []any{}
	for _, item := range list {
		id, label := item, ""
		if pair := asMap(item); pair != nil {
			id, label = pair["value"], textAt(pair, "label")
		}
		text := ""
		if isScalar(id) {
			text = strings.TrimSpace(scalarText(id))
		}
		if text == "" || slices.ContainsFunc(out, func(x any) bool { return textAt(x, "value") == text }) {
			continue
		}
		if label == "" {
			label = text
		}
		out = append(out, map[string]any{"value": text, "label": label})
	}
	return out
}

func linkValues(value any) []string {
	out := []string{}
	for _, item := range linkItems(value) {
		out = append(out, textAt(item, "value"))
	}
	return out
}

func linkText(value any) string {
	var out []string
	for _, item := range linkItems(value) {
		out = append(out, textAt(item, "label"))
	}
	return strings.Join(out, ", ")
}

func linkHTML(value any, whole bool) string {
	items := linkItems(value)
	if len(items) == 0 {
		return ""
	}
	shown := items
	if !whole {
		shown = items[:min(len(items), linksShown)]
	}
	var out strings.Builder
	out.WriteString(`<span class="ptah-tags">`)
	for _, item := range shown {
		out.WriteString(`<span class="ptah-tag">` + escapeHTML(textAt(item, "label")) + `</span>`)
	}
	if rest := items[len(shown):]; len(rest) > 0 {
		out.WriteString(`<span class="ptah-tag ptah-tag--more" title="` + escapeHTML(linkText(rest)) + `">+` + strconv.Itoa(len(rest)) + `</span>`)
	}
	return out.String() + "</span>"
}

// linkProblem is why the links of a field cannot be saved. A link the record
// has stays valid; a new one must be an option the field would offer.
func (e *engine) linkProblem(ctx context.Context, c *column, value any, current Record) (string, error) {
	sent := linkValues(value)
	if len(sent) == 0 {
		if c.required {
			return e.app.t("validation_required", "label", c.label), nil
		}
		return "", nil
	}
	p, err := e.pivotOf(ctx, c)
	if err != nil {
		return "", err
	}
	had := linkValues(current[c.field])
	for _, id := range sent {
		if slices.Contains(had, id) {
			continue
		}
		ok := false
		if p != nil {
			if ok, err = e.offers(ctx, c, id); err != nil {
				return "", err
			}
		}
		if !ok {
			return e.app.t("sd_value_not_allowed"), nil
		}
	}
	return "", nil
}

// saveLinks adds the links that are new and removes the ones the person took
// out, and returns what changed as text, for the history.
func (e *engine) saveLinks(ctx context.Context, id any, data Record) (ordered, error) {
	changed := ordered{}
	for _, c := range e.cfg.form() {
		value, given := data[c.field]
		if !c.isLinks() || !c.saved() || !given {
			continue
		}
		p, err := e.pivotOf(ctx, c)
		if p == nil {
			if err != nil {
				return changed, err
			}
			continue
		}
		read := func() ([]any, error) {
			found, err := p.linked(ctx, []any{id})
			return found[scalarText(id)], err
		}
		before, err := read()
		if err != nil {
			return changed, err
		}
		sent, had := linkValues(value), linkValues(before)
		var add, remove []any
		for _, v := range sent {
			if !slices.Contains(had, v) {
				add = append(add, v)
			}
		}
		for _, v := range had {
			if !slices.Contains(sent, v) {
				remove = append(remove, v)
			}
		}
		if len(add)+len(remove) == 0 {
			continue
		}
		owner := compareText(quote(p.foreign), p.foreignKind, "=", scalarText(id))
		if len(remove) > 0 {
			where := allOf(owner, inList(quote(p.related), p.relatedKind, remove, false))
			if _, err := execute(ctx, frag("delete from "+quote(p.table)+" where "+where.sql, where.args...)); err != nil {
				return changed, err
			}
		}
		for _, v := range add {
			var values assignments
			for _, x := range []struct {
				column, kind string
				value        any
			}{{p.foreign, p.foreignKind, id}, {p.related, p.relatedKind, v}} {
				key, ok := bind(x.kind, scalarText(x.value))
				if !ok {
					return changed, valueProblems{c.field: e.app.t("sd_value_not_allowed")}
				}
				values.set(x.column, key.fragment())
			}
			if p.createdAt {
				values.set("created_at", frag("current_timestamp"))
			}
			if p.updated {
				values.set("updated_at", frag("current_timestamp"))
			}
			if _, err := execute(ctx, insertInto(p.table, values)); err != nil {
				return changed, err
			}
		}
		after, err := read()
		if err != nil {
			return changed, err
		}
		changed.set(c.field, []any{orNil(linkText(before)), orNil(linkText(after))})
	}
	return changed, nil
}

// linkConditions are the filters of the panel and of the address over the
// links.
func (e *engine) linkConditions(ctx context.Context) ([]fragment, error) {
	var out []fragment
	for _, c := range e.cfg.cols {
		if !c.isLinks() || !e.filterable(c.field) || e.cfg.find(c.field) != c {
			continue
		}
		op, _ := e.operators[c.field].(string)
		value := e.filters[c.field]
		if link, ok := e.linkFilters[c.field]; ok {
			op, value = textAt(link, "op"), at(link, "val")
		}
		switch value {
		case filterEmpty:
			op = "IS NULL"
		case filterFilled:
			op = "IS NOT NULL"
		}
		op = strings.ToUpper(strings.TrimSpace(op))
		list, many := value.([]any)
		if !many {
			list = []any{value}
		}
		values, none := filterValues(list), isNullOperator(op)
		if len(values) == 0 && !none {
			continue
		}
		p, err := e.pivotOf(ctx, c)
		if err != nil {
			return nil, err
		}
		if p == nil {
			continue
		}
		where := []fragment{frag("ptah_p." + quote(p.foreign) + " = " + e.name("id"))}
		if p.softDeletes {
			where = append(where, frag("ptah_r.deleted_at is null"))
		}
		without := slices.Contains([]string{"!=", "<>", "NOT IN"}, op)
		if none {
			without = !strings.Contains(op, "NOT")
		} else {
			where = append(where, inList("ptah_r."+quote(p.value), p.valueKind, values, false))
		}
		all := allOf(where...)
		sql := "exists (select 1 from " + quote(p.table) + " as ptah_p inner join " + quote(p.target) + " as ptah_r on ptah_r." + quote(p.value) +
			" = ptah_p." + quote(p.related) + " where " + all.sql + ")"
		if without {
			sql = "not " + sql
		}
		out = append(out, frag(sql, all.args...))
	}
	return out, nil
}
