package ptah

import (
	"crypto/md5"
	"encoding/hex"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

	"go.laravel.com/web"
)

// A draft keeps what a person typed in a form they closed. It lives in the
// browser: the server only says its key, which fields may enter, and whether
// the record changed since.

func (e *engine) draftEnabled() bool {
	enabled, set := objectAt(e.cfg.raw, "formDraft")["enabled"]
	if !set {
		return e.app.cfg.FormDraft
	}
	return enabled == true || enabled == int64(1) || enabled == "1" || enabled == "true"
}

func textList(v any) []string {
	items, ok := v.([]any)
	if !ok && v != nil {
		items = []any{v}
	}
	out := make([]string, len(items))
	for i, item := range items {
		out[i] = scalarText(item)
	}
	return out
}

// draftFields never has a password, a file, or a column hidden from the
// person.
func (e *engine) draftFields() []string {
	out := []string{}
	excluded := textList(at(e.cfg.raw, "formDraft", "exclude"))
	for _, c := range e.cfg.form() {
		private := c.isFile() || slices.Contains([]string{"password", "upload"}, c.kind) || strings.Contains(c.field, "password") || e.hidden(c.field)
		if c.saved() && !private && !slices.Contains(excluded, c.field) {
			out = append(out, c.field)
		}
	}
	return out
}

func md5Hex(text string) string {
	sum := md5.Sum([]byte(text))
	return hex.EncodeToString(sum[:])
}

// phpJSON is json_encode, which escapes slashes and everything outside ASCII.
// The fingerprint of a record depends on it.
func phpJSON(v any) string {
	text, isText := v.(string)
	if !isText {
		return string(encodeJSON(v))
	}
	var out strings.Builder
	out.WriteByte('"')
	for _, c := range text {
		switch {
		case c == '"' || c == '\\' || c == '/':
			out.WriteByte('\\')
			out.WriteRune(c)
		case strings.ContainsRune("\n\r\t\b\f", c):
			out.WriteString(map[rune]string{'\n': `\n`, '\r': `\r`, '\t': `\t`, '\b': `\b`, '\f': `\f`}[c])
		case c < 0x20 || c > 0x7e:
			for _, unit := range utf16.AppendRune(nil, c) {
				hex := strconv.FormatUint(uint64(unit), 16)
				out.WriteString(`\u` + strings.Repeat("0", 4-len(hex)) + hex)
			}
		default:
			out.WriteRune(c)
		}
	}
	out.WriteByte('"')
	return out.String()
}

func draftValue(v any) any {
	if isScalar(v) {
		return v
	}
	return nil
}

// draftForm answers the context of a draft for a form that opens and, when the
// draft came along, the form with it.
func (p *Ptah) draftForm(r *web.Request) *web.Response {
	body := requestBody(r)
	id := scalarText(body["id"])
	if body["id"] != nil && id != "" && (isBool(body["id"]) || !isScalar(body["id"]) || !isRowID(id)) {
		return p.invalid("id", "v_integer")
	}
	e, err := p.open(r, false)
	if err != nil {
		return web.Fail(err)
	}
	if id == "" && !e.perms.create || id != "" && !e.perms.update {
		return web.Fail(p.forbidden())
	}
	if !e.draftEnabled() {
		return web.Fail(notFound())
	}
	draft := asMap(body["draft"])
	if body["draft"] != nil && asMap(draft["values"]) == nil {
		return p.invalid("draft", "v_array")
	}

	var record Record
	data, target := e.cfg.blankData(), "new"
	if id != "" {
		if record, err = e.record(r, id); err != nil {
			return web.Fail(err)
		}
		if record == nil {
			return web.Fail(notFound())
		}
		data, target = e.cfg.formData(record), "edit:"+id
	}
	fields := e.draftFields()
	var original ordered
	var print []string
	for _, field := range fields {
		value := draftValue(data[field])
		original.set(field, value)
		print = append(print, phpJSON(field)+":"+phpJSON(value))
	}
	version := ""
	if id != "" {
		version = md5Hex("{" + strings.Join(print, ",") + "}")
	}

	restored, discarded := false, false
	if draft != nil {
		if discarded = scalarText(draftValue(draft["version"])) != version; !discarded {
			values := asMap(draft["values"])
			for _, field := range fields {
				value, given := values[field]
				if given && (value == nil || isScalar(value)) && draftValue(data[field]) != value {
					data[field], restored = value, true
				}
			}
		}
	}
	form := &opened{data: object{}, labels: object{}}
	if restored {
		if form, err = e.openForm(r, data, record); err != nil {
			return web.Fail(err)
		}
		other := func(field string, _ any) bool { return !slices.Contains(fields, field) }
		maps.DeleteFunc(form.data, other)
		maps.DeleteFunc(form.labels, other)
	}

	user := md5Hex("web|" + firstFilled(e.user, "guest"))
	prefix := "ptah:draft:" + user + ":" + md5Hex(e.cfg.table + "|" + e.screen.route())[:12] + ":"
	return respond(object{
		"key": prefix + target, "prefix": prefix, "user": user, "fields": listOf(fields), "original": original, "version": version,
		"ttlDays": max(int64(floatAt(objectAt(e.cfg.raw, "formDraft"), "ttlDays", 7)), 1), "restored": restored, "discarded": discarded,
		"data": form.data, "labels": form.labels,
	})
}
