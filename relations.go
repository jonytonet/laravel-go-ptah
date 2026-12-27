package ptah

import (
	"context"
	"slices"
	"strconv"
	"strings"
)

// Relations without models. ptah PHP asks Eloquent; here a path (customer, or
// customer.city) is resolved step by step against the real tables. A step seg
// of a table T is, in order:
//
//  1. on the first step, an entry of the relations key of the config:
//     {"customer": {"table": "clients", "foreignKey": "client_id"}};
//  2. belongsTo by convention: T has seg_id, and the table is the plural of seg;
//  3. hasMany by convention: a table named after seg has t_id.
//
// A path that does not resolve does not exist for the screen.

// hop links parent.parentKey to table.key.
type hop struct {
	table, parentKey, key string
	// belongsTo gives one record per row.
	belongsTo bool
}

// resolvePath returns nil when a step does not resolve.
func (c *catalog) resolvePath(ctx context.Context, table, path string, declared any) ([]hop, error) {
	var hops []hop
	for i, seg := range strings.Split(path, ".") {
		if !isPlain(seg) {
			return nil, nil
		}
		var next *hop
		var err error
		if spec := asMap(at(declared, seg)); i == 0 && spec != nil {
			next, err = c.declaredHop(ctx, table, spec)
		} else {
			next, err = c.conventionalHop(ctx, table, seg)
		}
		if next == nil || err != nil {
			return nil, err
		}
		hops = append(hops, *next)
		table = next.table
	}
	return hops, nil
}

func (c *catalog) has(ctx context.Context, table, column string) (bool, error) {
	kind, err := c.columnType(ctx, table, column)
	return kind != "", err
}

func (c *catalog) declaredHop(ctx context.Context, parent string, spec map[string]any) (*hop, error) {
	text := func(key, fallback string) string {
		value, _ := spec[key].(string)
		return firstFilled(value, fallback)
	}
	h := hop{table: text("table", "")}
	if strings.EqualFold(text("type", ""), "hasMany") {
		h.parentKey, h.key = text("localKey", "id"), text("foreignKey", singular(parent)+"_id")
	} else {
		h.parentKey, h.key, h.belongsTo = text("foreignKey", ""), text("ownerKey", "id"), true
	}
	if !isPlain(h.parentKey) || !isPlain(h.key) {
		return nil, nil
	}
	if ok, err := c.has(ctx, parent, h.parentKey); !ok || err != nil {
		return nil, err
	}
	if ok, err := c.has(ctx, h.table, h.key); !ok || err != nil {
		return nil, err
	}
	return &h, nil
}

func (c *catalog) conventionalHop(ctx context.Context, parent, seg string) (*hop, error) {
	name := snake(seg)
	foreign := name + "_id"
	if ok, err := c.has(ctx, parent, foreign); err != nil {
		return nil, err
	} else if ok {
		for _, table := range []string{plural(name), name} {
			if ok, err := c.has(ctx, table, "id"); err != nil {
				return nil, err
			} else if ok {
				return &hop{table: table, parentKey: foreign, key: "id", belongsTo: true}, nil
			}
		}
	}
	if ok, err := c.has(ctx, parent, "id"); !ok || err != nil {
		return nil, err
	}
	back := singular(parent) + "_id"
	// The items of orders may be in items, or in order_items.
	for _, table := range []string{name, plural(name), singular(parent) + "_" + name} {
		if ok, err := c.has(ctx, table, back); err != nil {
			return nil, err
		} else if ok {
			return &hop{table: table, parentKey: "id", key: back}, nil
		}
	}
	return nil, nil
}

// existsThrough is whereHas: a record at the end of the path matches inner,
// which receives the alias of the last table. A table may appear twice in a
// path, so each step has its own alias.
func existsThrough(hops []hop, outer string, inner func(alias string) fragment) fragment {
	return existsAt(hops, 0, outer, inner)
}

func existsAt(hops []hop, depth int, parent string, inner func(alias string) fragment) fragment {
	h, me := hops[depth], "ptah_r"+strconv.Itoa(depth)
	var rest fragment
	if depth+1 == len(hops) {
		rest = inner(me)
	} else {
		rest = existsAt(hops, depth+1, me, inner)
	}
	return frag("exists (select 1 from "+quote(h.table)+" as "+quote(me)+" where "+quote(me+"."+h.key)+" = "+quote(parent+"."+h.parentKey)+
		" and ("+rest.sql+"))", rest.args...)
}

var aggregateFunctions = []string{"sum", "count", "avg", "min", "max"}

// aggregateThrough is a scalar subquery with an aggregate of the relation;
// empty when the path or the function does not allow one.
func aggregateThrough(hops []hop, outer, function, column string) string {
	if len(hops) != 1 || !slices.Contains(aggregateFunctions, function) {
		return ""
	}
	h, me := hops[0], "ptah_r0"
	return "(select " + function + "(" + quote(me+"."+column) + ") from " + quote(h.table) + " as " + quote(me) +
		" where " + quote(me+"."+h.key) + " = " + quote(outer+"."+h.parentKey) + ")"
}

// loadValues reads column at the end of the path for each row, with one query
// per step for the whole page. A row without a value gets nil.
func loadValues(ctx context.Context, hops []hop, column string, rows []Record) ([]any, error) {
	keys := make([]any, len(rows))
	for i, row := range rows {
		keys[i] = row[hops[0].parentKey]
	}
	for i, h := range hops {
		wanted := column
		if i+1 < len(hops) {
			wanted = hops[i+1].parentKey
		}
		var distinct []string
		for _, key := range keys {
			if text := scalarText(key); key != nil && !slices.Contains(distinct, text) {
				distinct = append(distinct, text)
			}
		}
		if !h.belongsTo || len(distinct) == 0 {
			return make([]any, len(rows)), nil
		}
		// Compared as text: the two keys may have different types.
		marks := strings.TrimSuffix(strings.Repeat("?,", len(distinct)), ",")
		args := make([]any, len(distinct))
		for j, text := range distinct {
			args[j] = text
		}
		found, err := selectRecords(ctx, frag("select "+quote(h.key)+"::text as k, "+quote(wanted)+" as v from "+quote(h.table)+
			" where "+quote(h.key)+"::text in ("+marks+")", args...))
		if err != nil {
			return nil, err
		}
		values := map[string]any{}
		for _, r := range found {
			values[scalarText(r["k"])] = r["v"]
		}
		for j, key := range keys {
			if key != nil {
				keys[j] = values[scalarText(key)]
			}
		}
	}
	return keys, nil
}

// snake is Str::snake: businessPartner is business_partner.
func snake(name string) string {
	var out strings.Builder
	last := byte('_')
	for i := range len(name) {
		c := name[i]
		if c >= 'A' && c <= 'Z' {
			if last != '_' {
				out.WriteByte('_')
			}
			c += 'a' - 'A'
		}
		out.WriteByte(c)
		last = c
	}
	return out.String()
}

// plural is the simple English plural ptah:forge uses.
func plural(word string) string {
	stem, y := strings.CutSuffix(word, "y")
	switch {
	case y && stem != "" && !strings.ContainsAny(stem[len(stem)-1:], "aeiou"):
		return stem + "ies"
	case strings.HasSuffix(word, "s"), strings.HasSuffix(word, "x"), strings.HasSuffix(word, "ch"), strings.HasSuffix(word, "sh"):
		return word + "es"
	}
	return word + "s"
}

func singular(word string) string {
	if stem, ok := strings.CutSuffix(word, "ies"); ok {
		return stem + "y"
	}
	for _, end := range []string{"ses", "xes", "ches", "shes"} {
		if strings.HasSuffix(word, end) {
			return word[:len(word)-2]
		}
	}
	return strings.TrimSuffix(word, "s")
}
