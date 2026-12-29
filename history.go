package ptah

import (
	"context"
	"log/slog"
	"reflect"
	"slices"
	"unicode/utf8"

	"go.laravel.com/db"
	"go.laravel.com/web"
)

// The history says who changed what in the records of a table. The engine
// writes it in every way it stores a record; RecordHistory adds the writes of
// the application. A failure to write it is logged: losing a line of the
// history never loses the change.

const (
	historyShown    = 50
	historyMaxValue = 500
)

// changes are the fields that differ, as [before, after], in the order of the
// columns of the table. Hidden and automatic columns never enter.
func (e *engine) changes(before, after Record) ordered {
	short := func(v any) any {
		switch v.(type) {
		case map[string]any, []any:
			v = string(encodeJSON(v))
		}
		if text, ok := v.(string); ok && utf8.RuneCountInString(text) > historyMaxValue {
			return string([]rune(text)[:historyMaxValue]) + "…"
		}
		return v
	}
	out := e.wholeChanges(before, after)
	for _, field := range out.keys {
		pair := asList(out.values[field])
		out.values[field] = []any{short(pair[0]), short(pair[1])}
	}
	return out
}

// wholeChanges is changes with the values as they are.
func (e *engine) wholeChanges(before, after Record) (out ordered) {
	for _, column := range e.cfg.columns {
		field := column.name
		value, ok := after[field]
		if ok && !slices.Contains(automatic, field) && !e.cfg.isHidden(field) && !reflect.DeepEqual(before[field], value) {
			out.set(field, []any{before[field], value})
		}
	}
	return out
}

// recordHistory adds a line when a screen of the table has History.
func (e *engine) recordHistory(ctx context.Context, id any, event string, changes ordered) {
	if !e.app.screens.recordsHistory(e.cfg.table) {
		return
	}
	if by := impersonatorIn(ctx); by != nil {
		changes.set(historyBy, []any{by.ID, by.Name})
	}
	var stored, user, guard, company any
	if len(changes.keys) > 0 {
		stored = string(encodeJSON(changes))
	}
	if key, ok := userKey(e.user); ok {
		user, guard = key, "web"
	}
	if e.company > 0 {
		company = e.company
	}
	// In a transaction, a failed statement would undo the write too; this one
	// has a savepoint.
	err := db.Transaction(ctx, func(ctx context.Context) error {
		_, err := execute(ctx, frag(`insert into ptah_record_history (subject_type, subject_id, event, changes, user_id, user_guard, company_id, created_at)
			values (?, ?, ?, ?::json, ?::bigint, ?::text, ?::bigint, current_timestamp)`,
			e.cfg.table, scalarText(id), event, stored, user, guard, company))
		return err
	})
	if err != nil {
		slog.WarnContext(ctx, "ptah: the history was not written", "table", e.cfg.table, "id", id, "event", event, "error", err)
	}
}

// RecordHistory adds to the history a write the application did outside the
// screens. event is created, updated, deleted, or restored; before and after
// are the record around the change. It does nothing for a screen without
// History.
func RecordHistory(r *web.Request, screen string, id any, event string, before, after Record) error {
	e, err := servicesOf(r).load(r, screen)
	if e == nil || err != nil {
		return err
	}
	changes := e.changes(before, after)
	if event != "updated" || len(changes.keys) > 0 {
		e.recordHistory(r, id, event, changes)
	}
	return nil
}

func (e *engine) historyEnabled() bool {
	return !isBoolFalse(at(e.cfg.raw, "history", "enabled")) && e.app.screens.recordsHistory(e.cfg.table) && e.ability(e.cfg.permissionGate("history"))
}

func isBoolFalse(v any) bool { on, ok := v.(bool); return ok && !on }

// openRecord opens the screen for the record in the path: 403 unless allowed,
// 404 when the screen does not reach the record.
func (p *Ptah) openRecord(r *web.Request, allowed func(e *engine) bool) (*engine, Record, error) {
	e, err := p.open(r, false)
	if err != nil {
		return nil, nil, err
	}
	if !allowed(e) {
		return nil, nil, p.forbidden()
	}
	id := r.PathValue("id")
	if !isRowID(id) {
		return nil, nil, notFound()
	}
	record, err := e.record(r, id)
	if err == nil && record == nil {
		err = notFound()
	}
	return e, record, err
}

func (p *Ptah) showHistory(r *web.Request) *web.Response {
	e, _, err := p.openRecord(r, (*engine).historyEnabled)
	if err != nil {
		return web.Fail(err)
	}
	items, err := e.history(r, r.PathValue("id"))
	if err != nil {
		return web.Fail(err)
	}
	return respond(object{"data": items})
}

// history are the last changes of a record. A field this screen does not show
// to this person is only counted.
func (e *engine) history(ctx context.Context, id string) ([]any, error) {
	entries, err := selectRecords(ctx, frag(`select event, changes::text as changes, user_id, created_at from ptah_record_history
		where subject_type = ? and subject_id = ? order by id desc limit ?`, e.cfg.table, id, historyShown))
	if err != nil {
		return nil, err
	}
	names, err := e.userNames(ctx, entries)
	if err != nil {
		return nil, err
	}
	out := []any{}
	for _, entry := range entries {
		raw := []byte(scalarText(entry["changes"]))
		stored, _ := decodeJSON(raw)
		changes, hidden := []any{}, int64(0)
		for _, field := range keysAt(raw) {
			if field == historyBy {
				continue
			}
			c := e.cfg.find(field)
			if c == nil || c.kind == "action" || e.hidden(field) {
				hidden++
				continue
			}
			pair := asList(asMap(stored)[field])
			if len(pair) < 2 {
				pair = []any{asMap(stored)[field], nil}
			}
			changes = append(changes, object{"label": c.label, "old": e.app.historyValue(c, pair[0]), "new": e.app.historyValue(c, pair[1])})
		}
		who := e.app.t("history_system")
		if user := scalarText(entry["user_id"]); user != "" {
			who = firstFilled(names[user], "#"+user)
		}
		out = append(out, object{"when": momentText(entry["created_at"]), "who": who + e.app.byWhom(stored), "event": entry["event"], "changes": changes, "hidden": hidden})
	}
	return out, nil
}

func momentText(v any) string {
	at, ok := parseDateTime(scalarText(v))
	if !ok {
		return ""
	}
	return dateFormat(at, "d/m/Y H:i")
}

func (p *Ptah) historyValue(c *column, v any) string {
	if c.isRepeater() {
		v = c.repeaterText(v)
	}
	if c.isLinks() {
		v = linkText(v)
	}
	if v == nil || v == "" {
		return "—"
	}
	if label, ok := c.optionLabel(v); ok {
		return label
	}
	if c.kind == "boolean" {
		if v == true || v == int64(1) || v == "1" || v == "true" {
			return p.t("bool_yes")
		}
		return p.t("bool_no")
	}
	if c.kind == "richtext" && isScalar(v) {
		return richText(phpString(v))
	}
	if isScalar(v) {
		return phpString(v)
	}
	return string(encodeJSON(v))
}

// userNames are the name, or the email, of the people in the entries.
func (e *engine) userNames(ctx context.Context, entries []Record) (map[string]string, error) {
	names := map[string]string{}
	var ids []any
	for _, entry := range entries {
		if id := entry["user_id"]; id != nil && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return names, nil
	}
	columns := []string{"id"}
	for _, name := range []string{"name", "email"} {
		if ok, err := e.scope.catalog.has(ctx, "users", name); err != nil {
			return nil, err
		} else if ok {
			columns = append(columns, name)
		}
	}
	where := inList(`"id"`, "bigint", ids, false)
	users, err := selectRecords(ctx, query{columns: columns, from: "users", where: []fragment{where}}.fragment(0, 0))
	for _, user := range users {
		names[scalarText(user["id"])] = firstFilled(scalarText(user["name"]), scalarText(user["email"]))
	}
	return names, err
}
