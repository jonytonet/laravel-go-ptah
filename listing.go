package ptah

import (
	"context"
	"log/slog"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

// listing is a page: each cell has its raw value and its HTML.
func (e *engine) listing(ctx context.Context) (object, error) {
	// Before the page: the totals read every row, and count them on the way.
	totals, err := e.totals(ctx)
	if err != nil {
		return nil, err
	}
	rows, total, lastPage, err := e.pageRows(ctx)
	if err != nil {
		// A saved filter may be the cause, so the preferences go and the person
		// gets an empty list with a message, not an error page.
		slog.ErrorContext(ctx, "ptah: the listing failed", "screen", e.screen.key, "error", err)
		message := e.app.t("crud_load_error")
		if e.search != "" {
			term := []rune(e.search)
			shown := string(term[:min(len(term), 40)])
			if len(term) > 40 {
				shown += "..."
			}
			message = e.app.t("crud_search_error", "term", shown)
		}
		e.say("danger", message)
		if id, ok := userKey(e.user); ok {
			if _, err := execute(ctx, frag("delete from user_preferences where user_id = ? and key = ?", id, e.preferencesKey)); err != nil {
				return nil, failed("resetting preferences", err)
			}
		}
		rows, total, lastPage = nil, 0, 1
	}

	visible := e.visibleColumns()
	needed := visible
	breakColumn := e.cfg.find(textAt(e.cfg.raw, "groupBreak"))
	if breakColumn != nil && !slices.Contains(needed, breakColumn) {
		needed = append(slices.Clone(needed), breakColumn)
	}
	shown, err := e.relationValues(ctx, needed, rows)
	if err != nil {
		return nil, err
	}

	var actions []map[string]any
	for _, action := range e.cfg.actions {
		if e.ability(textAt(action, "actionPermission")) {
			actions = append(actions, action)
		}
	}
	grouped, _ := e.grouping()
	data := []any{}
	for i, row := range rows {
		cells := object{}
		for _, c := range visible {
			value := row[c.field]
			html := e.relationLink(c, value, e.app.cell(c, shown.at(c, i, value), row))
			if text, ok := value.(string); ok && grouped != "" && isInteger(c.dataType) && isNumericText(text) {
				// The sum of an integer column comes back as numeric.
				value = int64(phpFloat(text))
			}
			if c.isRepeater() {
				value = c.repeaterText(value)
			}
			if c.isLinks() {
				value = linkText(value)
			}
			if c.kind == "password" || !isScalar(value) {
				value = nil
			}
			if text, ok := value.(string); ok && c.kind == "richtext" {
				value = richText(text)
			}
			cells[c.field] = object{"value": value, "html": html}
		}
		data = append(data, object{
			"id": row["id"], "cells": cells, "style": e.cfg.rowStyle(row), "actions": e.app.rowActions(actions, row),
			"link": e.cfg.rowLink(row), "trashed": row["deleted_at"] != nil,
		})
	}
	counts, err := e.tabCounts(ctx)
	if err != nil {
		return nil, err
	}
	out := object{
		"data": data,
		"meta": object{
			"page": e.page, "per_page": e.pageSize(), "total": total, "last_page": lastPage,
			"sort": e.sort, "direction": e.direction, "search": e.search, "trashed": e.trashed,
		},
		"state": e.state(), "totals": totals, "breaks": e.breaks(rows, breakColumn, shown), "messages": append([]any{}, e.messages...),
	}
	if counts != nil {
		out["tabCounts"] = counts
	}
	return out, nil
}

func (e *engine) pageRows(ctx context.Context) (rows []Record, total, lastPage int64, err error) {
	q, err := e.orderedListing(ctx)
	if err != nil {
		return nil, 0, 0, err
	}
	if e.counted != nil {
		total = *e.counted
	} else if total, err = q.count(ctx); err != nil {
		return nil, 0, 0, err
	}
	size := e.pageSize()
	lastPage = max(1, (total+size-1)/size)
	// A page after the last one shows the last one, not an empty list.
	e.page = min(e.page, lastPage)
	if total == 0 {
		return nil, 0, lastPage, nil
	}
	rows, err = selectRecords(ctx, q.fragment(size, (e.page-1)*size))
	for _, row := range rows {
		e.strip(row)
	}
	return rows, total, lastPage, err
}

func (e *engine) orderedListing(ctx context.Context) (query, error) {
	q, err := e.listingQuery(ctx)
	if err != nil {
		return q, err
	}
	return e.ordered(ctx, q)
}

// strip removes the columns this person cannot see, so no cell, placeholder,
// or style can show them.
func (e *engine) strip(row Record) {
	for _, field := range e.cfg.denied {
		delete(row, field)
	}
	for _, field := range e.cfg.hidden {
		delete(row, field)
	}
}

// shownValues are the values relations show, per column and row.
type shownValues map[string][]any

func (s shownValues) at(c *column, row int, fallback any) any {
	if values, ok := s[c.field]; ok && values[row] != nil {
		return values[row]
	}
	return fallback
}

func (e *engine) relationValues(ctx context.Context, cols []*column, rows []Record) (shownValues, error) {
	out := shownValues{}
	if len(rows) == 0 {
		return out, nil
	}
	if err := e.readLinks(ctx, cols, rows); err != nil {
		return nil, err
	}
	for _, c := range cols {
		path, shown, _ := c.relation()
		if nested := c.text("colsRelacaoNested"); nested != "" {
			i := strings.LastIndexByte(nested, '.')
			if i < 0 {
				continue
			}
			path, shown = nested[:i], nested[i+1:]
		}
		if path == "" || !isPlain(shown) {
			continue
		}
		hops, err := e.scope.catalog.resolvePath(ctx, e.cfg.table, path, e.scope.relations)
		if err != nil {
			return nil, err
		}
		if hops == nil {
			continue
		}
		if ok, err := e.scope.catalog.has(ctx, hops[len(hops)-1].table, shown); err != nil {
			return nil, err
		} else if !ok {
			continue
		}
		if out[c.field], err = loadValues(ctx, hops, shown, rows); err != nil {
			return nil, err
		}
	}
	return out, nil
}

type total struct{ field, aggregate string }

// totalsConfig are the pairs of totalizadores, once each.
func (e *engine) totalsConfig() []total {
	var out []total
	config := e.cfg.raw["totalizadores"]
	if phpEmpty(at(config, "enabled")) {
		return nil
	}
	for _, item := range asList(at(config, "columns")) {
		t := total{textAt(item, "field"), textOr(asMap(item), "aggregate", "sum")}
		if isSafe(t.field) && !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	return out
}

func (e *engine) totals(ctx context.Context) ([]any, error) {
	out := []any{}
	var known []total
	var columns []string
	for _, t := range e.totalsConfig() {
		name, kind, err := e.scope.column(ctx, t.field)
		if err != nil {
			return nil, err
		}
		if kind != "" && slices.Contains(aggregateFunctions, t.aggregate) && !e.hidden(t.field) {
			columns = append(columns, t.aggregate+"("+quote(name)+") as t"+strconv.Itoa(len(known)))
			known = append(known, t)
		}
	}
	if len(known) == 0 {
		return out, nil
	}
	q, err := e.listingQuery(ctx)
	if err != nil {
		return nil, err
	}
	// A row of the listing is a row of the table only without these two.
	counts := !q.distinct && q.groupBy == ""
	if counts {
		columns = append(columns, "count(*) as n")
	}
	q.columns, q.distinct = columns, false
	found, err := firstRecord(ctx, q.fragment(0, 0))
	if err != nil {
		slog.ErrorContext(ctx, "ptah: the totals failed", "screen", e.screen.key, "error", err)
	} else if n, ok := intOf(found["n"]); ok && counts {
		e.counted = &n
	}
	for i, t := range known {
		value := found["t"+strconv.Itoa(i)]
		switch {
		case t.aggregate == "sum" && value == nil:
			value = int64(0)
		case t.aggregate == "count":
			value = int64(floatOf(value))
		case t.aggregate == "avg":
			value = math.Round(floatOf(value)*100) / 100
		}
		var text any
		if value != nil {
			text = e.app.totalText(e.cfg.find(t.field), value, t.aggregate != "count", false)
		}
		out = append(out, object{"field": t.field, "aggregate": t.aggregate, "value": value, "text": text})
	}
	return out, nil
}

// breaks are the headings of groupBreak: one before the first row of each
// group, with the subtotals of its rows in this page.
func (e *engine) breaks(rows []Record, c *column, shown shownValues) []any {
	out := []any{}
	field := textAt(e.cfg.raw, "groupBreak")
	if field == "" {
		return out
	}
	label := field
	if c != nil {
		label = c.label
	}
	period := textAt(e.cfg.raw, "groupBreakPeriod")
	previous := ""
	var subtotals map[string]*aggregate
	var group object
	finish := func() {
		texts := object{}
		for name, a := range subtotals {
			if value := a.value(); value != nil {
				texts[name] = e.app.totalText(e.cfg.find(name), value, a.kind != "count", true)
			}
		}
		if group != nil {
			group["subtotals"] = texts
			out = append(out, group)
		}
	}
	for i, row := range rows {
		current := phpString(row[field])
		title := ""
		if moment, ok := parseDateTime(current); ok {
			current, title = e.app.periodOf(moment, period, current)
		}
		if group == nil || current != previous {
			finish()
			switch {
			case title != "":
				title = escapeHTML(ucfirst(title))
			case c != nil:
				title = e.app.cell(c, shown.at(c, i, row[field]), row)
			default:
				title = escapeHTML(current)
			}
			group = object{"start": int64(i), "count": int64(0), "label": label, "title": title}
			subtotals = map[string]*aggregate{}
			for _, t := range e.totalsConfig() {
				if a := newAggregate(t.aggregate); a != nil && subtotals[t.field] == nil && !e.hidden(t.field) {
					subtotals[t.field] = a
				}
			}
			previous = current
		}
		group["count"] = group["count"].(int64) + 1
		for name, a := range subtotals {
			a.push(row[name])
		}
	}
	finish()
	return out
}

// periodOf is the group a moment belongs to and its title; without a period,
// each value is its own group.
func (p *Ptah) periodOf(at time.Time, period, value string) (key, title string) {
	switch period {
	case "day":
		if p.locale == "pt_BR" {
			return dateFormat(at, "Y-m-d"), dateFormat(at, "d/m/Y")
		}
		return dateFormat(at, "Y-m-d"), dateFormat(at, "m/d/Y")
	case "month":
		return dateFormat(at, "Y-m"), monthName(at.Month(), p.locale) + " " + strconv.Itoa(at.Year())
	case "year":
		return strconv.Itoa(at.Year()), strconv.Itoa(at.Year())
	}
	return value, ""
}
