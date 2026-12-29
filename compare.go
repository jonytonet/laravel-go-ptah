package ptah

import (
	"context"
	"slices"
	"strconv"

	"go.laravel.com/web"
)

// The selected records side by side: a line per field, a column per record,
// each cell as the listing draws it. The ids come from the person, so they are
// read through the query of the listing.

const compareMin, compareMax = 2, 10

func (e *engine) compareEnabled() bool {
	// With groupBy a row is not a record.
	if !phpEmpty(e.cfg.raw["groupBy"]) {
		return false
	}
	if enabled := objectAt(e.cfg.raw, "compare")["enabled"]; enabled != nil {
		return !phpEmpty(enabled)
	}
	return e.app.cfg.Compare
}

// comparable are the columns this person may read, with the ones they took off
// the listing: what differs may be there.
func (e *engine) comparable() []*column {
	chosen := e.columns
	e.columns = nil
	defer func() { e.columns = chosen }()
	return slices.DeleteFunc(e.visibleColumns(), func(c *column) bool { return c.kind == "password" })
}

// comparison is nil when the ids are not 2 to 10 records of the listing.
func (e *engine) comparison(ctx context.Context, given []any) (object, error) {
	var ids []string
	var keys []any
	for _, id := range given {
		if text := scalarText(id); isScalar(id) && !slices.Contains(ids, text) {
			ids, keys = append(ids, text), append(keys, text)
		}
	}
	if len(ids) < compareMin || len(ids) > compareMax {
		return nil, nil
	}
	q, err := e.listingQuery(ctx)
	if err != nil {
		return nil, err
	}
	q.where = append(q.where, inList(e.name("id"), e.idKind(), keys, false))
	found, err := selectRecords(ctx, q.fragment(0, 0))
	if err != nil {
		return nil, err
	}
	var rows []Record
	records := []any{}
	for _, id := range ids {
		if i := slices.IndexFunc(found, func(r Record) bool { return scalarText(r["id"]) == id }); i >= 0 {
			e.strip(found[i])
			rows, records = append(rows, found[i]), append(records, object{"id": found[i]["id"]})
		}
	}
	if len(rows) < compareMin {
		return nil, nil
	}
	cols := e.comparable()
	shown, err := e.relationValues(ctx, cols, rows)
	if err != nil {
		return nil, err
	}
	fields := []any{}
	for _, c := range cols {
		var cells []string
		whole := *c
		whole.whole = true
		for i, row := range rows {
			value := row[c.field]
			cells = append(cells, e.relationLink(c, value, e.app.cell(&whole, shown.at(c, i, value), row)))
		}
		same := !slices.ContainsFunc(cells, func(cell string) bool { return cell != cells[0] })
		fields = append(fields, object{"field": c.field, "label": c.label, "same": same, "cells": cells})
	}
	return object{"records": records, "fields": fields}, nil
}

func (p *Ptah) compareRecords(r *web.Request) *web.Response {
	input := requestBody(r)
	e, err := p.open(r, false)
	if err != nil {
		return web.Fail(err)
	}
	if !e.compareEnabled() {
		return web.Fail(p.forbidden())
	}
	if err := e.apply(r, asMap(input["state"])); err != nil {
		return web.Fail(err)
	}
	answer, err := e.comparison(r, asList(input["ids"]))
	if err != nil {
		return web.Fail(err)
	}
	if answer == nil {
		return unprocessable(object{"message": p.t("compare_choose", "min", strconv.Itoa(compareMin), "max", strconv.Itoa(compareMax))})
	}
	return respond(answer)
}
