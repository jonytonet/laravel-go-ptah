package ptah

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/web"
)

// The board and the calendar are the listing drawn in another way: the same
// search, filters, and company. Moving a card is an update of one field.

const (
	// kanbanOther holds the records whose value is not an option. It is never a
	// destination.
	kanbanOther   = "__ptah_other__"
	calendarLimit = 500
	// The calendar opens these years.
	firstYear, lastYear = 1900, 2199
)

func (e *engine) board(section, key string) string {
	return textAt(e.cfg.raw[section], key)
}

// kanbanOptions are the options of the field; kanbanConfig.columns puts the
// ones it names first.
func (e *engine) kanbanOptions() []option {
	c := e.cfg.find(e.board("kanbanConfig", "field"))
	if c == nil {
		return nil
	}
	options := slices.Clone(c.options)
	var first []option
	for _, wanted := range asList(at(e.cfg.raw, "kanbanConfig", "columns")) {
		key := scalarText(wanted)
		if i := slices.IndexFunc(options, func(o option) bool { return o.value == key || o.label == key }); i >= 0 {
			first = append(first, options[i])
			options = slices.Delete(options, i, i+1)
		}
	}
	return append(first, options...)
}

func (e *engine) kanbanEnabled() bool {
	field := e.board("kanbanConfig", "field")
	return e.cfg.hasColumn(field) && !slices.Contains(e.cfg.denied, field) && len(e.kanbanOptions()) > 0
}

func (e *engine) calendarEnabled() bool {
	start := e.board("calendarConfig", "start")
	return isPlain(start) && e.cfg.hasColumn(start) && !slices.Contains(e.cfg.denied, start)
}

// kanbanTargets are the columns a card can go to, by the column it is in. A
// locked column neither receives nor releases cards, and with transitions only
// the listed moves exist.
func (e *engine) kanbanTargets() ordered {
	options := e.kanbanOptions()
	locked := textList(at(e.cfg.raw, "kanbanConfig", "locked"))
	transitions := at(e.cfg.raw, "kanbanConfig", "transitions")
	listed := func(from, to string) bool {
		switch x := transitions.(type) {
		case map[string]any:
			return slices.Contains(textList(x[from]), to)
		case []any:
			i, err := strconv.Atoi(from)
			return err == nil && i >= 0 && i < len(x) && slices.Contains(textList(x[i]), to)
		}
		return true
	}
	var out ordered
	for _, from := range append(options, option{value: kanbanOther}) {
		to := []any{}
		for _, o := range options {
			free := !slices.Contains(locked, o.value)
			if from.value != kanbanOther {
				free = free && from.value != o.value && !slices.Contains(locked, from.value) && listed(from.value, o.value)
			}
			if free {
				to = append(to, o.value)
			}
		}
		out.set(from.value, to)
	}
	return out
}

// card has the title and the subtitle of a record: the field in title, and the
// first text columns the person can see.
func (e *engine) card(section string, row Record) object {
	var fields []string
	if title := e.board(section, "title"); title != "" && !e.hidden(title) {
		fields = append(fields, title)
	}
	for _, c := range e.cfg.cols {
		textual := slices.Contains([]string{"text", "textarea", "email"}, c.kind)
		if len(fields) < 2 && textual && c.field != "id" && !strings.Contains(c.field, ".") && !e.hidden(c.field) && !slices.Contains(fields, c.field) {
			fields = append(fields, c.field)
		}
	}
	text := func(i int) string {
		if i >= len(fields) || !isScalar(row[fields[i]]) {
			return ""
		}
		return strings.TrimSpace(phpString(row[fields[i]]))
	}
	return object{"id": row["id"], "title": firstFilled(text(0), "#"+scalarText(row["id"])), "subtitle": text(1)}
}

func (e *engine) cards(ctx context.Context, section string, rows []Record) ([]any, error) {
	titles, err := e.relationTitles(ctx, section, rows)
	if err != nil {
		return nil, err
	}
	out := []any{}
	for i, row := range rows {
		e.strip(row)
		card := e.card(section, row)
		if section == "kanbanConfig" {
			card["style"] = e.cfg.rowStyle(row)
		}
		if i < len(titles) && isScalar(titles[i]) {
			if title := strings.TrimSpace(phpString(titles[i])); title != "" {
				card["title"] = title
			}
		}
		out = append(out, card)
	}
	return out, nil
}

// relationTitles reads a title such as customer.name, whose relation is in
// with, for all the rows at once.
func (e *engine) relationTitles(ctx context.Context, section string, rows []Record) ([]any, error) {
	title := e.board(section, "title")
	i := strings.LastIndexByte(title, '.')
	if i < 0 || len(rows) == 0 {
		return nil, nil
	}
	path, column := title[:i], title[i+1:]
	if !slices.Contains(textList(at(e.cfg.raw, section, "with")), path) || !isPlain(column) || slices.Contains(alwaysHidden, column) {
		return nil, nil
	}
	hops, err := e.scope.catalog.resolvePath(ctx, e.cfg.table, path, e.scope.relations)
	if err != nil || hops == nil || slices.ContainsFunc(hops, func(h hop) bool { return !h.belongsTo }) || slices.Contains(e.cfg.denied, hops[0].parentKey) {
		return nil, err
	}
	if ok, err := e.scope.catalog.has(ctx, hops[len(hops)-1].table, column); !ok || err != nil {
		return nil, err
	}
	return loadValues(ctx, hops, column, rows)
}

// kanbanColumn is one column of the board: the records that match where.
func (e *engine) kanbanColumn(ctx context.Context, o option, where fragment) (object, error) {
	q, err := e.listingQuery(ctx)
	if err != nil {
		return nil, err
	}
	q.where = append(q.where, where)
	total, err := q.count(ctx)
	if err != nil {
		return nil, err
	}
	q.orderBy = []string{e.name("id") + " desc"}
	limit := max(int64(floatAt(asMap(e.cfg.raw["kanbanConfig"]), "limit", 50)), 1)
	rows, err := selectRecords(ctx, q.fragment(limit, 0))
	if err != nil {
		return nil, err
	}
	cards, err := e.cards(ctx, "kanbanConfig", rows)
	locked := slices.Contains(textList(at(e.cfg.raw, "kanbanConfig", "locked")), o.value)
	return object{"label": o.label, "value": o.value, "total": total, "locked": locked, "other": o.value == kanbanOther, "cards": cards}, err
}

func (e *engine) kanbanColumns(ctx context.Context) ([]any, error) {
	field := e.board("kanbanConfig", "field")
	name, kind := e.name(field), e.cfg.tableColumn(field).dataType
	out := []any{}
	var known []fragment
	for _, o := range e.kanbanOptions() {
		where := never
		if value, ok := bind(kind, o.value); ok {
			where = compare(name, kind, "=", value)
			known = append(known, where)
		}
		column, err := e.kanbanColumn(ctx, o, where)
		if err != nil {
			return nil, err
		}
		out = append(out, column)
	}
	// Without this column, a record with another value would vanish from the
	// board.
	where := frag(name + " is null")
	if is := anyOf(known...); !is.empty() {
		where = anyOf(where, frag("not ("+is.sql+")", is.args...))
	} else {
		where = frag("true")
	}
	other, err := e.kanbanColumn(ctx, option{e.app.t("kanban_other"), kanbanOther}, where)
	if err != nil {
		return nil, err
	}
	if other["total"] != int64(0) {
		out = append(out, other)
	}
	return out, nil
}

// openBoard opens the listing with the state the client shows.
func (p *Ptah) openBoard(r *web.Request, enabled func(e *engine) bool) (*engine, error) {
	e, err := p.open(r, false)
	if err != nil {
		return nil, err
	}
	if !enabled(e) {
		return nil, notFound()
	}
	return e, e.apply(r, requestQuery(r))
}

func (p *Ptah) showKanban(r *web.Request) *web.Response {
	e, err := p.openBoard(r, (*engine).kanbanEnabled)
	if err != nil {
		return web.Fail(err)
	}
	columns, err := e.kanbanColumns(r)
	if err != nil {
		return web.Fail(err)
	}
	var targets any = object{}
	if e.perms.update {
		targets = e.kanbanTargets()
	}
	return respond(object{
		"columns": columns, "options": optionList(e.kanbanOptions()), "targets": targets, "can_move": e.perms.update,
		"locked_message": e.board("kanbanConfig", "lockedMessage"),
	})
}

// moveCard answers 422 with the reason when the card has to go back.
func (p *Ptah) moveCard(r *web.Request) *web.Response {
	e, err := p.open(r, false)
	if err != nil {
		return web.Fail(err)
	}
	if !e.perms.update {
		return web.Fail(p.forbidden())
	}
	if !e.kanbanEnabled() {
		return web.Fail(notFound())
	}
	refuse := func(text, level string) *web.Response {
		return unprocessable(object{"ok": false, "messages": []any{object{"text": text, "level": level}}})
	}
	body := requestBody(r)
	given := body["value"]
	_, isFloat := given.(float64)
	value := scalarText(given)
	isOption := func(value string) bool {
		return slices.ContainsFunc(e.kanbanOptions(), func(o option) bool { return o.value == value })
	}
	if given == nil || isFloat || isBool(given) || !isOption(value) {
		return refuse(p.t("kanban_move_not_allowed"), "warn")
	}
	id := r.PathValue("id")
	if !isRowID(id) {
		return web.Fail(notFound())
	}
	record, err := e.record(r, id)
	if err == nil && record == nil {
		err = notFound()
	}
	if err != nil {
		return web.Fail(err)
	}
	field := e.board("kanbanConfig", "field")
	from := scalarText(record[field])
	if !isOption(from) {
		from = kanbanOther
	}
	// The column the person saw the card in: somebody else may have moved it.
	if seen := body["from"]; seen != nil && isScalar(seen) && scalarText(seen) != from && e.conflictCheckEnabled() {
		return refuse(p.t("kanban_already_moved"), "warn")
	}
	if !slices.Contains(asList(e.kanbanTargets().values[from]), any(value)) {
		return refuse(firstFilled(e.board("kanbanConfig", "lockedMessage"), p.t("kanban_move_not_allowed")), "warn")
	}
	if _, _, _, err := e.put(r, Record{field: value}, record); err != nil {
		return refuse(e.putMessage(r, err), "danger")
	}
	return respond(object{"ok": true, "messages": []any{object{"text": p.t("toast_saved"), "level": "success"}}})
}

func today(ctx context.Context) time.Time { return date.Now(ctx).UTC().Truncate(24 * time.Hour) }

// monthOf is the first day of a month written as 2026-12, or of this month.
func monthOf(text string, today time.Time) time.Time {
	if month, err := time.Parse("2006-01", text); err == nil && len(text) == 7 && month.Year() >= firstYear && month.Year() <= lastYear {
		return month
	}
	return time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC)
}

func (p *Ptah) showCalendar(r *web.Request) *web.Response {
	e, err := p.openBoard(r, (*engine).calendarEnabled)
	if err != nil {
		return web.Fail(err)
	}
	input := requestQuery(r)
	month := monthOf(textAt(input, "month"), today(r))
	// The arrows move from -12 to 12 months, inside the years.
	if n, err := strconv.Atoi(textAt(input, "shift")); err == nil && n > -1000 && n < 1000 {
		if moved := month.AddDate(0, min(max(n, -12), 12), 0); moved.Year() >= firstYear && moved.Year() <= lastYear {
			month = moved
		}
	}
	grid, err := e.calendar(r, month)
	if err != nil {
		return web.Fail(err)
	}
	return respond(grid)
}

// calendar is the grid of a month, from a Sunday to a Saturday.
func (e *engine) calendar(ctx context.Context, month time.Time) (object, error) {
	last := month.AddDate(0, 1, -1)
	from, to := month.AddDate(0, 0, -int(month.Weekday())), last.AddDate(0, 0, 6-int(last.Weekday()))
	start, end := e.board("calendarConfig", "start"), e.board("calendarConfig", "end")
	if !isPlain(end) || !e.cfg.hasColumn(end) || slices.Contains(e.cfg.denied, end) {
		end = ""
	}
	kind := e.cfg.tableColumn(start).dataType
	since := compare(e.name(start), kind, ">=", timeOperand(kind, from))
	window := allOf(since, compare(e.name(start), kind, "<=", timeOperand(kind, endOfDay(to))))
	if end != "" {
		// What began before the month and ends in it also shows.
		endKind := e.cfg.tableColumn(end).dataType
		window = anyOf(window, allOf(compare(e.name(start), kind, "<", timeOperand(kind, from)), compare(e.name(end), endKind, ">=", timeOperand(endKind, from))))
	}
	q, err := e.listingQuery(ctx)
	if err != nil {
		return nil, err
	}
	q.where, q.orderBy = append(q.where, window), []string{e.name(start) + " asc"}
	rows, err := selectRecords(ctx, q.fragment(calendarLimit+1, 0))
	if err != nil {
		return nil, err
	}
	overflow := len(rows) > calendarLimit
	rows = rows[:min(len(rows), calendarLimit)]
	cards, err := e.cards(ctx, "calendarConfig", rows)
	if err != nil {
		return nil, err
	}
	byDay := map[time.Time][]any{}
	for i, row := range rows {
		first, ok := parseDate(scalarText(row[start]))
		if !ok {
			continue
		}
		until := first
		if at, ok := parseDate(scalarText(row[end])); ok {
			until = at
		}
		for day := latest(first, from); !day.After(until) && !day.After(to); day = day.AddDate(0, 0, 1) {
			byDay[day] = append(byDay[day], cards[i])
		}
	}

	weeks, week := []any{}, []any{}
	for day := from; !day.After(to); day = day.AddDate(0, 0, 1) {
		week = append(week, object{
			"date": day.Format(time.DateOnly), "day": int64(day.Day()), "in_month": day.Month() == month.Month(), "today": day.Equal(today(ctx)),
			"items": append([]any{}, byDay[day]...),
		})
		if len(week) == 7 {
			weeks, week = append(weeks, week), []any{}
		}
	}
	var nearest any
	if len(byDay) == 0 {
		if nearest, err = e.nearestMonth(ctx, start, kind, month, last); err != nil {
			return nil, err
		}
	}
	return object{"month": month.Format("2006-01"), "weeks": weeks, "overflow": overflow, "empty": len(byDay) == 0, "nearest": nearest}, nil
}

func latest(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// nearestMonth is the month of the record closest to an empty month.
func (e *engine) nearestMonth(ctx context.Context, start, kind string, first, last time.Time) (any, error) {
	closest := func(where fragment, order string) (time.Time, bool, error) {
		q, err := e.listingQuery(ctx)
		if err != nil {
			return time.Time{}, false, err
		}
		q.distinct, q.columns = false, []string{e.name(start) + " as day"}
		q.where, q.orderBy = append(q.where, where), []string{e.name(start) + order}
		row, err := firstRecord(ctx, q.fragment(1, 0))
		day, ok := parseDate(scalarText(row["day"]))
		return day, ok, err
	}
	before, hasBefore, err := closest(compare(e.name(start), kind, "<", timeOperand(kind, first)), " desc")
	if err != nil {
		return nil, err
	}
	after, hasAfter, err := closest(compare(e.name(start), kind, ">", timeOperand(kind, endOfDay(last))), " asc")
	switch {
	case err != nil:
		return nil, err
	case hasBefore && (!hasAfter || first.Sub(before) <= after.Sub(last)):
		return before.Format("2006-01"), nil
	case hasAfter:
		return after.Format("2006-01"), nil
	}
	return nil, nil
}
