package ptah

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.laravel.com/db"
	"go.laravel.com/web"
)

// Two people editing the same record. The form opens with a fingerprint of
// each field (base) and sends them back. A field only the other person changed
// keeps their value; one that both changed stops the save, with a 409 that has
// what the form needs to ask. A client that sends no base is not checked.

func (e *engine) conflictCheckEnabled() bool {
	if enabled, set := objectAt(e.cfg.raw, "conflictCheck")["enabled"]; set && enabled != nil {
		return !phpEmpty(enabled)
	}
	return e.app.cfg.ConflictCheck
}

// watched are the fields the form writes. A password opens empty: there is
// nothing to compare it with.
func (e *engine) watched() []*column {
	var out []*column
	for _, c := range e.cfg.form() {
		if c.saved() && !e.cfg.writeOnly(c) && !strings.Contains(c.field, ".") {
			out = append(out, c)
		}
	}
	return out
}

var decimalNumber = regexp.MustCompile(`^-?\d+\.\d+$`)

func (e *engine) fingerprint(id any, c *column, value any) string {
	text := ""
	if c.isLinks() {
		ids := linkValues(value)
		slices.Sort(ids)
		value = strings.Join(ids, ",")
	}
	switch {
	case value == nil:
	case isScalar(value):
		text = scalarText(value)
	default:
		text = string(encodeJSON(value))
	}
	// 1234.50 of the database and 1234.5 of the mask are one number.
	if (c.kind == "number" || c.text("colsMask") != "" || c.text("colsMaskTransform") != "") && decimalNumber.MatchString(text) {
		text = strings.TrimRight(strings.TrimRight(text, "0"), ".")
	}
	sum := sha256.Sum256([]byte(e.cfg.table + "|" + scalarText(id) + "|" + c.field + "\x00" + text))
	return hex.EncodeToString(sum[:10])
}

// base are the fingerprints a form opens with; nil when the check is off.
func (e *engine) base(record Record) *ordered {
	if !e.conflictCheckEnabled() {
		return nil
	}
	data, out := e.cfg.formData(record), &ordered{}
	for _, c := range e.watched() {
		out.set(c.field, e.fingerprint(record["id"], c, data[c.field]))
	}
	return out
}

// isUnchanged reports whether what was sent is what the form opened with: as
// typed, or as it would be stored, since a mask may only format it.
func (e *engine) isUnchanged(id any, c *column, sent any, print string) bool {
	if e.fingerprint(id, c, sent) == print {
		return true
	}
	stored := e.app.storedValue(c, sent)
	if text, ok := stored.(string); ok && c.kind == "number" && strings.Contains(text, ",") {
		stored = strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(text), ".", ""), ",", ".")
	}
	return e.fingerprint(id, c, stored) == print
}

type fieldConflict struct {
	column       *column
	theirs, mine any
	upload       bool
	base         string
}

type mergedField struct {
	column *column
	value  any
	base   string
}

// conflictError stops a save: two people changed the same field.
type conflictError struct {
	conflicts []fieldConflict
	merged    []mergedField
	record    Record
}

func (c *conflictError) Error() string { return "two people changed the same field" }

// goneError stops a save: the record is not there any more.
type goneError struct{}

func (goneError) Error() string { return "the record is gone" }

// reconcile compares record, as it is now, with the base of the form. What only
// the other person changed leaves sent, so it is neither checked nor written.
func (e *engine) reconcile(base, sent map[string]any, uploads func(field string) bool, record Record) *conflictError {
	now, found := e.cfg.formData(record), &conflictError{record: record}
	id := record["id"]
	for _, c := range e.watched() {
		opened, ok := base[c.field].(string)
		theirs := now[c.field]
		print := e.fingerprint(id, c, theirs)
		if !ok || opened == print {
			continue
		}
		mine, given := sent[c.field]
		upload := uploads(c.field)
		if upload || given && !e.isUnchanged(id, c, mine, opened) && !e.isUnchanged(id, c, mine, print) {
			found.conflicts = append(found.conflicts, fieldConflict{c, theirs, mine, upload, print})
			continue
		}
		delete(sent, c.field)
		found.merged = append(found.merged, mergedField{c, theirs, print})
	}
	return found
}

func (e *engine) conflictText(ctx context.Context, c *column, value any, record Record) (string, error) {
	if c.kind == "searchdropdown" && !emptyValue(value) {
		if label, err := e.optionText(ctx, c, value, Record{c.field: value, "id": record["id"]}); err != nil || label != "" {
			return label, err
		}
	}
	text, _ := value.(string)
	switch c.kind {
	case "date":
		if day, ok := parseDate(text); ok {
			return dateFormat(day, "d/m/Y"), nil
		}
	case "datetime", "datetime-local":
		if at, ok := parseDateTime(text); ok {
			return dateFormat(at, "d/m/Y H:i"), nil
		}
	}
	if c.text("colsMask") == "money_brl" {
		if amount, err := strconv.ParseFloat(scalarText(value), 64); err == nil {
			return "R$ " + numberFormat(amount, 2, ",", "."), nil
		}
	}
	return e.app.historyValue(c, value), nil
}

// editorOf is who changed one of the fields last: by the history, which knows
// the field, or by updated_by.
func (e *engine) editorOf(ctx context.Context, record Record, fields []string) (object, error) {
	who := func(user any, at any) (object, error) {
		names, err := e.userNames(ctx, []Record{{"user_id": user}})
		var name, moment any
		if text := names[scalarText(user)]; text != "" {
			name = text
		}
		if text := momentText(at); text != "" {
			moment = text
		}
		me, known := userKey(e.user)
		return object{"name": name, "at": moment, "self": known && scalarText(user) == scalarText(me)}, err
	}
	if e.historyEnabled() {
		entries, err := selectRecords(ctx, frag(`select changes::text as changes, user_id, created_at from ptah_record_history
			where subject_type = ? and subject_id = ? order by id desc limit 10`, e.cfg.table, scalarText(record["id"])))
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			touched := func(field string) bool { return slices.Contains(fields, field) }
			if entry["user_id"] != nil && slices.ContainsFunc(keysAt([]byte(scalarText(entry["changes"]))), touched) {
				return who(entry["user_id"], entry["created_at"])
			}
		}
	}
	if user := record["updated_by"]; user != nil && !e.hidden("updated_by") {
		return who(user, record["updated_at"])
	}
	return object{"name": nil, "at": nil, "self": false}, nil
}

func (found *conflictError) fields() []string {
	var out []string
	for _, x := range found.conflicts {
		out = append(out, x.column.field)
	}
	for _, x := range found.merged {
		out = append(out, x.column.field)
	}
	return out
}

func (e *engine) respondConflict(ctx context.Context, found *conflictError) *web.Response {
	by, err := e.editorOf(ctx, found.record, found.fields())
	if err != nil {
		return web.Fail(err)
	}
	conflicts, merged := []any{}, []any{}
	for _, x := range found.conflicts {
		theirs, err := e.conflictText(ctx, x.column, x.theirs, found.record)
		if err != nil {
			return web.Fail(err)
		}
		mine := e.app.t("crud_conflict_new_file")
		if !x.upload {
			if mine, err = e.conflictText(ctx, x.column, x.mine, found.record); err != nil {
				return web.Fail(err)
			}
		}
		conflicts = append(conflicts, object{"field": x.column.field, "label": x.column.label, "theirs": theirs, "mine": mine, "value": x.theirs, "base": x.base})
	}
	for _, x := range found.merged {
		var text any
		if x.column.kind == "searchdropdown" && !emptyValue(x.value) {
			label, err := e.optionText(ctx, x.column, x.value, found.record)
			if err != nil {
				return web.Fail(err)
			}
			if label != "" {
				text = label
			}
		}
		merged = append(merged, object{"field": x.column.field, "label": x.column.label, "value": x.value, "text": text, "base": x.base})
	}
	reason := e.app.t("crud_conflict_someone")
	if by["self"] == true {
		reason = e.app.t("crud_conflict_self")
	} else if name := scalarText(by["name"]); name != "" {
		reason = e.app.t("crud_conflict_by", "name", name)
	}
	messages := []any{}
	if len(found.merged) > 0 {
		messages = append(messages, e.mergedText(found, by))
	}
	return respond(object{
		"ok": false, "id": nil, "errors": object{"_general": reason + " " + e.app.t("crud_conflict_choose")}, "messages": messages, "redirect": nil,
		"conflicts": conflicts, "merged": merged, "changedBy": by,
	}).WithStatus(http.StatusConflict)
}

// mergedMessage tells which fields of the other person were kept.
func (e *engine) mergedMessage(ctx context.Context, found *conflictError) (object, error) {
	by, err := e.editorOf(ctx, found.record, found.fields())
	if err != nil {
		return nil, err
	}
	return e.mergedText(found, by), nil
}

func (e *engine) mergedText(found *conflictError, by object) object {
	var labels []string
	for _, x := range found.merged {
		labels = append(labels, x.column.label)
	}
	fields := strings.Join(labels, ", ")
	if name := scalarText(by["name"]); name != "" && by["self"] != true {
		return object{"text": e.app.t("crud_conflict_merged_by", "name", name, "fields", fields), "level": "info"}
	}
	return object{"text": e.app.t("crud_conflict_merged", "fields", fields), "level": "info"}
}

func (p *Ptah) respondGone() *web.Response {
	return respond(object{
		"ok": false, "id": nil, "errors": object{"_general": p.t("crud_record_gone")}, "messages": []any{}, "redirect": nil,
	}).WithStatus(http.StatusNotFound)
}

// writeUnlessMoved writes values with the row locked, after check saw the record
// as it is at that moment: the rules, the uploads, and the hooks took time.
func (e *engine) writeUnlessMoved(ctx context.Context, values assignments, current Record, check func(now Record, values *assignments) error) (id any, err error) {
	err = db.Transaction(ctx, func(ctx context.Context) error {
		where, _ := e.reachID(scalarText(current["id"]))
		now, err := firstRecord(ctx, frag("select * from "+quote(e.cfg.table)+" where "+where.sql+" for update", where.args...))
		if err != nil {
			return err
		}
		if now == nil || e.cfg.softDeletes() && now["deleted_at"] != nil {
			return goneError{}
		}
		if err := e.readLinks(ctx, e.cfg.form(), []Record{now}); err != nil {
			return err
		}
		if err := check(now, &values); err != nil {
			return err
		}
		id, err = e.write(ctx, values, current)
		return err
	})
	return id, err
}
