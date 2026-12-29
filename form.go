package ptah

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"

	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/hash"
	"go.laravel.com/web"
)

func (p *Ptah) formTitle(cfg *screenConfig, editing bool) string {
	key := "modal_new_prefix"
	if editing {
		key = "modal_edit_prefix"
	} else if cfg.feminine {
		key = "modal_new_prefix_f"
	}
	return p.t(key) + " " + cfg.titleSingular
}

func (p *Ptah) formSubtitle(cfg *screenConfig, editing bool) string {
	switch {
	case slices.ContainsFunc(cfg.form(), cfg.fieldIsRequired):
		return p.t("form_required_hint")
	case editing:
		return p.t("modal_edit_subtitle")
	}
	return p.t("modal_create_subtitle")
}

// reachID matches one record inside what the screen reaches. It is false when
// the id cannot be one of the table.
func (e *engine) reachID(id string) (fragment, bool) {
	value, ok := bind(e.idKind(), id)
	if !ok || id == "" {
		return fragment{}, false
	}
	return allOf(append(e.reach(), compare(e.name("id"), e.idKind(), "=", value))...), true
}

// record reads a record that is not in the trash, without the columns this
// person cannot see; nil when the screen does not reach it.
func (e *engine) record(ctx context.Context, id string) (Record, error) {
	return e.recordBy(ctx, "id", id)
}

func (e *engine) recordBy(ctx context.Context, field, text string) (Record, error) {
	column := e.cfg.tableColumn(field)
	if column == nil || text == "" {
		return nil, nil
	}
	value, ok := bind(column.dataType, text)
	if !ok {
		return nil, nil
	}
	where := allOf(append(e.reach(), compare(e.name(field), column.dataType, "=", value))...)
	if e.cfg.softDeletes() {
		where = allOf(where, frag(e.name("deleted_at")+" is null"))
	}
	record, err := firstRecord(ctx, frag("select * from "+quote(e.cfg.table)+" where "+where.sql+" limit 1", where.args...))
	for _, field := range e.cfg.denied {
		delete(record, field)
	}
	if err == nil && record != nil {
		err = e.readLinks(ctx, e.cfg.form(), []Record{record})
	}
	return record, err
}

// opened is a form with its values, the label of each chosen option, and the
// URL of each stored image.
type opened struct {
	data             map[string]any
	labels, previews map[string]any
	// base are the fingerprints of an edit.
	base *ordered
}

func (e *engine) openForm(ctx context.Context, data map[string]any, record Record) (*opened, error) {
	form := &opened{data: data, labels: map[string]any{}, previews: map[string]any{}}
	for _, c := range e.cfg.form() {
		value := data[c.field]
		if emptyValue(value) {
			continue
		}
		switch c.kind {
		case "searchdropdown":
			label, err := e.optionText(ctx, c, value, record)
			if err != nil {
				return nil, err
			}
			if label != "" {
				form.labels[c.field] = label
			}
		case "image":
			if path, ok := value.(string); ok {
				form.previews[c.field] = c.fileURL(ctx, path)
			}
		}
	}
	return form, nil
}

func (e *engine) respondForm(form *opened, editing bool) *web.Response {
	out := object{
		"data": form.data, "labels": form.labels, "previews": form.previews,
		"title": e.app.formTitle(e.cfg, editing), "subtitle": e.app.formSubtitle(e.cfg, editing),
	}
	if form.base != nil && len(form.base.keys) > 0 {
		out["base"] = *form.base
	}
	return respond(out)
}

// formData are the values of a record as the inputs take them. A password, or
// a hidden column, opens empty: what is stored never reaches the browser.
func (cfg *screenConfig) formData(record Record) map[string]any {
	data := map[string]any{}
	if id, ok := record["id"]; ok {
		data["id"] = id
	}
	for _, c := range cfg.form() {
		data[c.field] = c.inputValue(record[c.field])
		if cfg.writeOnly(c) {
			data[c.field] = ""
		}
	}
	cfg.tidy(data, true)
	return data
}

// inputValue writes dates and times as the inputs of HTML do. A masked field
// is a text, and stays as it is.
func (c *column) inputValue(value any) any {
	text, ok := value.(string)
	if !ok || strings.TrimSpace(text) == "" || strings.TrimSpace(c.text("colsMask")) != "" {
		return value
	}
	switch c.kind {
	case "date":
		if day, ok := parseDate(text); ok {
			return day.Format("2006-01-02")
		}
	case "datetime", "datetime-local":
		if at, ok := parseDateTime(text); ok {
			return at.Format("2006-01-02T15:04")
		}
	case "time":
		if text = strings.TrimSpace(text); len(text) >= 5 && text[2] == ':' {
			return text[:5]
		}
	}
	return value
}

// blankData are the values of a new form: colsDefaultValue, or for a switch the
// DEFAULT of its column.
func (cfg *screenConfig) blankData() map[string]any {
	on := func(text string) bool {
		text, _, _ = strings.Cut(strings.ToLower(strings.TrimSpace(text)), "::")
		return slices.Contains([]string{"1", "true", "t", "y", "yes", "on", "s", "sim"}, strings.Trim(text, ` ()'"`))
	}
	data := map[string]any{}
	for _, c := range cfg.form() {
		given := c.defaultValue
		data[c.field] = nil
		switch {
		case given != nil && given != "" && c.kind == "boolean":
			data[c.field] = on(fieldText(given))
		case given != nil && given != "":
			data[c.field] = given
		case c.formType() == "switch":
			if column := cfg.tableColumn(c.field); column.defaultValue != "" {
				data[c.field] = on(column.defaultValue)
			}
		}
	}
	return data
}

// optionText is the label of the value a searchdropdown has: by the relation of
// the column, by its source, or by its table.
func (e *engine) optionText(ctx context.Context, c *column, value any, record Record) (string, error) {
	s := c.lookupSettings()
	text := scalarText(value)
	masked := func(label string) string {
		if s.masks[0] == "" || s.masks[0] == "defaultMask" {
			return label
		}
		return labelMask(label, s.masks[0])
	}
	if text == "" {
		return "", nil
	}
	if relation, shown, ok := c.relation(); ok && !strings.Contains(relation, ".") && isPlain(shown) {
		hops, err := e.scope.catalog.resolvePath(ctx, e.cfg.table, relation, e.scope.relations)
		if err != nil {
			return "", err
		}
		if hops != nil {
			if ok, err := e.scope.catalog.has(ctx, hops[len(hops)-1].table, shown); err != nil {
				return "", err
			} else if ok {
				row := maps.Clone(record)
				if row == nil {
					row = Record{}
				}
				row[c.field] = value
				found, err := loadValues(ctx, hops, shown, []Record{row})
				if err != nil || found[0] == nil {
					return "", err
				}
				return masked(phpString(found[0])), nil
			}
		}
	}
	if s.service {
		source, key := e.app.lookupSource(s.target)
		if source == nil {
			return "", nil
		}
		items, err := source(ctx, text, key)
		for _, item := range items {
			if scalarText(canonical(item.Value)) == text {
				return masked(item.Label), err
			}
		}
		return "", err
	}
	table, err := e.scope.catalog.lookupTable(ctx, c)
	if table == "" || err != nil || !isPlain(s.value) {
		return "", err
	}
	shown, err := e.scope.catalog.lookupColumn(ctx, table, s.label)
	if shown == nil || err != nil {
		return "", err
	}
	kind, err := e.scope.catalog.columnType(ctx, table, s.value)
	if kind == "" || err != nil {
		return "", err
	}
	where := compareText(quote(s.value), kind, "=", text)
	row, err := firstRecord(ctx, frag("select "+quote(shown.selected())+" from "+quote(table)+" where "+where.sql+" limit 1", where.args...))
	if row == nil || err != nil {
		return "", err
	}
	values, err := shown.values(ctx, []Record{row})
	if err != nil || values[0] == nil {
		return "", err
	}
	return masked(phpString(values[0])), nil
}

// offers reports whether a searchdropdown would list the value. A source, or a
// table that does not exist, refuses nothing.
func (e *engine) offers(ctx context.Context, c *column, value any) (bool, error) {
	s := c.lookupSettings()
	if s.service {
		return true, nil
	}
	table, err := e.scope.catalog.lookupTable(ctx, c)
	if table == "" || err != nil || !isPlain(s.value) {
		return true, err
	}
	kind, err := e.scope.catalog.columnType(ctx, table, s.value)
	if kind == "" || err != nil {
		return true, err
	}
	where, err := e.lookupScope(ctx, table, c)
	if err != nil {
		return false, err
	}
	all := allOf(append(where, compareText(quote(table+"."+s.value), kind, "=", scalarText(value)))...)
	found, err := firstRecord(ctx, frag("select 1 as found from "+quote(table)+" where "+all.sql+" limit 1", all.args...))
	return found != nil, err
}

func (p *Ptah) showRecord(r *web.Request) *web.Response {
	e, record, err := p.prepareRecord(r, Update, "")
	if err != nil {
		return web.Fail(err)
	}
	form, err := e.openForm(r, e.cfg.formData(record), record)
	if err != nil {
		return web.Fail(err)
	}
	form.base = e.base(record)
	return e.respondForm(form, true)
}

func (p *Ptah) prepareRecord(r *web.Request, action Action, intent string) (*engine, Record, error) {
	e, err := p.prepare(r, action, intent)
	if err != nil {
		return nil, nil, err
	}
	record, err := e.record(r, r.PathValue("id"))
	if err == nil && record == nil {
		err = notFound()
	}
	return e, record, err
}

func (p *Ptah) newRecord(r *web.Request) *web.Response {
	e, err := p.prepare(r, Create, "create")
	if err != nil {
		return web.Fail(err)
	}
	form, err := e.openForm(r, e.cfg.blankData(), nil)
	if err != nil {
		return web.Fail(err)
	}
	return e.respondForm(form, false)
}

// duplicateRecord opens a new form with the values of a record. It stores
// nothing, and leaves the files out: deleting the copy would delete them.
func (p *Ptah) duplicateRecord(r *web.Request) *web.Response {
	e, record, err := p.prepareRecord(r, Create, "create")
	if err != nil {
		return web.Fail(err)
	}
	data := e.cfg.formData(record)
	delete(data, "id")
	for _, c := range e.cfg.form() {
		if c.isFile() {
			data[c.field] = nil
		}
	}
	form, err := e.openForm(r, data, record)
	if err != nil {
		return web.Fail(err)
	}
	return e.respondForm(form, false)
}

// recordView and recordVerb run what the last part of the path names on one
// record.
func (p *Ptah) recordView(r *web.Request) *web.Response {
	switch r.PathValue("verb") {
	case "details":
		return p.showDetails(r)
	case "history":
		return p.showHistory(r)
	case "attachments":
		return p.showAttachments(r)
	}
	return web.Fail(notFound())
}

func (p *Ptah) recordVerb(r *web.Request) *web.Response {
	switch r.PathValue("verb") {
	case "duplicate":
		return p.duplicateRecord(r)
	case "restore":
		return p.restoreRecord(r)
	case "move":
		return p.moveCard(r)
	case "attachments":
		return p.attachFiles(r)
	}
	return web.Fail(notFound())
}

func (p *Ptah) createRecord(r *web.Request) *web.Response {
	e, err := p.prepare(r, Create, "create")
	if err != nil {
		return web.Fail(err)
	}
	return e.save(r, nil)
}

func (p *Ptah) updateRecord(r *web.Request) *web.Response {
	e, err := p.prepare(r, Update, "update")
	if err != nil {
		return web.Fail(err)
	}
	record, err := e.record(r, r.PathValue("id"))
	if err != nil {
		return web.Fail(err)
	}
	if record == nil {
		// The form was open and the record went away: say it on the form.
		if body, err := submission(r); err == nil && len(body.base) > 0 {
			return p.respondGone()
		}
		return web.Fail(notFound())
	}
	return e.save(r, record)
}

// submitted is what a form sends. base is what it opened with.
type submitted struct {
	data, base map[string]any
	files      map[string]*web.Upload
}

// submission reads the body: JSON with data and base, or a multipart form with
// both as JSON text and files[field].
func submission(r *web.Request) (body submitted, err error) {
	var sent, base any
	if strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/form-data") {
		form, err := r.Bind[struct {
			Data  string                 `json:"data"`
			Base  string                 `json:"base"`
			Files map[string]*web.Upload `json:"files"`
		}]()
		if err != nil {
			return body, err
		}
		sent, base, body.files = form.Data, form.Base, form.Files
	} else {
		given := requestBody(r)
		sent, base = given["data"], given["base"]
	}
	read := func(v any) map[string]any {
		if text, ok := v.(string); ok {
			v, _ = decodeJSON([]byte(text))
		}
		return asMap(v)
	}
	body.data, body.base = read(sent), read(base)
	if body.data == nil {
		body.data = map[string]any{}
	}
	return body, nil
}

func refused(errors map[string]any) *web.Response {
	return unprocessable(object{"ok": false, "id": nil, "errors": errors, "messages": []any{}, "redirect": nil})
}

// hookErrors puts the errors of a hook in their fields; the others go to the
// top of the form.
func (e *engine) hookErrors(h *HookContext, hook string, err error) map[string]any {
	var fields FieldErrors
	if strings.HasPrefix(hook, "Before") && errors.As(err, &fields) {
		out := map[string]any{}
		for _, field := range storedKeys(fields) {
			target := "_general"
			if slices.ContainsFunc(e.cfg.form(), func(c *column) bool { return c.field == field }) {
				target = field
			}
			if out[target] == nil {
				out[target] = fields[field]
			}
		}
		return out
	}
	key := "crud_hook_aborted"
	if strings.HasPrefix(hook, "After") {
		key = "crud_hook_after_failed"
	}
	return map[string]any{"_general": e.app.t(key, "message", hookMessage(h, hook, err))}
}

// save creates a record, or changes current.
func (e *engine) save(r *web.Request, current Record) *web.Response {
	editing := current != nil
	body, err := submission(r)
	if err != nil {
		return web.Fail(err)
	}
	sent, uploads := body.data, body.files
	e.cfg.tidy(sent, editing)
	var writable []*column
	for _, c := range e.cfg.form() {
		if c.saved() {
			writable = append(writable, c)
		}
	}
	files := map[string]*web.Upload{}
	for _, c := range writable {
		if file := uploads[c.field]; file != nil && c.isFile() {
			files[c.field] = file
		}
	}

	// What another person changed since the form opened comes first.
	watching := editing && len(body.base) > 0 && e.conflictCheckEnabled()
	uploaded := func(field string) bool { return files[field] != nil }
	kept := &conflictError{}
	if watching {
		if kept = e.reconcile(body.base, sent, uploaded, current); len(kept.conflicts) > 0 {
			return e.respondConflict(r, kept)
		}
	}

	// The rules see the record as it would be.
	merged := map[string]any{}
	if editing {
		merged = e.cfg.formData(current)
	}
	maps.Copy(merged, sent)
	for _, c := range writable {
		// A switch nobody touched is off, not empty.
		if c.formType() == "switch" && (merged[c.field] == nil || merged[c.field] == "") {
			merged[c.field] = false
		}
	}
	checked := maps.Clone(merged)
	for field := range files {
		if emptyValue(checked[field]) {
			checked[field] = "__upload_pending__"
		}
	}
	// An edit only touches the fields it sent. A password left empty keeps the
	// one stored.
	var touched []*column
	for _, c := range writable {
		_, wasSent := sent[c.field]
		blank := merged[c.field] == nil || merged[c.field] == ""
		if !editing || (wasSent || files[c.field] != nil) && !(e.cfg.writeOnly(c) && blank) {
			touched = append(touched, c)
		}
	}

	problems, err := e.problems(r, touched, checked, merged, files, current)
	if err != nil {
		return web.Fail(err)
	}
	if len(problems) > 0 {
		return refused(problems)
	}

	data := Record{}
	for _, c := range touched {
		value, given := merged[c.field]
		blank := value == nil || value == ""
		// What nobody filled in a new record keeps the DEFAULT of the column.
		if !given || !editing && value == nil || e.cfg.writeOnly(c) && blank {
			continue
		}
		if c.kind == "password" && !slices.Contains(e.cfg.unhashed, c.field) {
			hashed, err := hash.Make(r, scalarText(value))
			if err != nil {
				return web.Fail(err)
			}
			data[c.field] = hashed
			continue
		}
		if c.isLinks() {
			data[c.field] = value
			continue
		}
		data[c.field] = e.app.storedValue(c, value)
		if c.isRepeater() {
			data[c.field] = c.repeaterStored(value)
		}
	}

	// The new files go to the disk first; the old ones leave after the write.
	stored := map[*column]string{}
	discard := func() {
		for c, path := range stored {
			c.forgetFile(r, path)
		}
	}
	for _, c := range touched {
		if file := files[c.field]; file != nil {
			path, err := file.Store(r, c.disk(r), c.uploadDirectory(e.cfg.table))
			if err != nil {
				discard()
				return web.Fail(failed("storing a file", err))
			}
			stored[c], data[c.field] = path, path
		}
	}

	var check func(now Record, values *assignments) error
	if watching {
		opened := map[string]any{}
		for _, field := range e.base(current).keys {
			opened[field] = e.base(current).values[field]
		}
		check = func(now Record, values *assignments) error {
			late := e.reconcile(opened, maps.Clone(sent), uploaded, now)
			if len(late.conflicts) > 0 {
				return late
			}
			for _, x := range late.merged {
				values.drop(x.column.field)
				if x.column.isLinks() {
					delete(data, x.column.field)
				}
			}
			kept.merged, kept.record = append(kept.merged, late.merged...), now
			return nil
		}
	}
	id, target, wasStored, err := e.putChecked(r, data, current, check)
	if !wasStored {
		discard()
	}
	if wasStored {
		for _, c := range touched {
			path, changed := data[c.field]
			if old := scalarText(current[c.field]); c.isFile() && changed && old != scalarText(path) {
				c.forgetFile(r, old)
			}
		}
	}
	var failure *hookFailure
	var unfit valueProblems
	var moved *conflictError
	var gone goneError
	switch {
	case errors.As(err, &moved):
		return e.respondConflict(r, moved)
	case errors.As(err, &gone):
		return e.app.respondGone()
	case errors.As(err, &failure):
		return refused(e.hookErrors(e.hookContext(r), failure.hook, failure.err))
	case errors.As(err, &unfit):
		return refused(unfit)
	case err != nil:
		// A column that cannot be null, and that the screen does not require, is a
		// field left empty.
		if c := e.notNullField(err); c != nil {
			return refused(map[string]any{c.field: e.app.t("validation_required", "label", c.label)})
		}
		return web.Fail(err)
	}
	var redirect any
	if target != "" {
		redirect = target
	}
	status := http.StatusCreated
	if editing {
		status = http.StatusOK
	}
	messages := []any{object{"text": e.app.t("toast_saved"), "level": "success"}}
	if len(kept.merged) > 0 {
		message, err := e.mergedMessage(r, kept)
		if err != nil {
			return web.Fail(err)
		}
		messages = append(messages, message)
	}
	return respond(object{"ok": true, "id": id, "errors": object{}, "redirect": redirect, "messages": messages}).WithStatus(status)
}

// problems are the errors of the form, one per field.
func (e *engine) problems(ctx context.Context, cols []*column, checked, merged map[string]any, files map[string]*web.Upload, current Record) (map[string]any, error) {
	lists := func(c *column) bool { return c.isRepeater() || c.isLinks() }
	errors := e.app.validate(ctx, slices.DeleteFunc(slices.Clone(cols), lists), checked)
	for _, c := range cols {
		if c.isLinks() {
			if problem, err := e.linkProblem(ctx, c, merged[c.field], current); err != nil {
				return nil, err
			} else if problem != "" {
				errors[c.field] = problem
			}
		}
		if !c.isRepeater() {
			continue
		}
		if problem := e.app.repeaterProblem(c, c.repeaterRows(checked[c.field])); problem != "" {
			errors[c.field] = problem
		}
	}
	for _, c := range cols {
		if file := files[c.field]; file != nil {
			if problem := e.app.uploadProblem(c, file); problem != "" {
				errors[c.field] = problem
			}
		}
	}
	for _, c := range cols {
		value := merged[c.field]
		if c.kind != "searchdropdown" || errors[c.field] != nil || emptyValue(value) {
			continue
		}
		if old, ok := current[c.field]; ok && scalarText(old) == scalarText(value) {
			continue
		}
		if ok, err := e.offers(ctx, c, value); err != nil {
			return nil, err
		} else if !ok {
			errors[c.field] = e.app.t("sd_value_not_allowed")
		}
	}
	return errors, e.uniqueErrors(ctx, cols, checked, scalarText(current["id"]), errors)
}

// typed gives each value the type of its column. A hook may add any column of
// the table but the id.
func (e *engine) typed(data Record) (values assignments, problems map[string]any) {
	problems = map[string]any{}
	for _, field := range storedKeys(data) {
		column := e.cfg.tableColumn(field)
		c := e.cfg.find(field)
		if column == nil || field == "id" || c != nil && c.isLinks() {
			continue
		}
		label, nullable := field, true
		if c != nil && c.inForm() {
			label, nullable = c.label, c.nullable
		}
		value, problem := e.app.columnFragment(data[field], column.dataType, nullable, label)
		if problem != "" {
			problems[field] = problem
			continue
		}
		values.set(field, value)
	}
	return values, problems
}

// stamp sets what the form does not decide: the active company, the locks of a
// detail screen, who wrote, and when.
func (e *engine) stamp(values *assignments, creating bool) {
	if e.company != 0 && e.companyColumn != "" {
		values.set(e.companyColumn, frag("?::bigint", e.company))
	}
	for _, lock := range e.screen.locked {
		if column := e.cfg.tableColumn(lock.column); column != nil {
			if value, ok := bind(column.dataType, lock.value); ok {
				values.set(lock.column, value.fragment())
			}
		}
	}
	user, known := userKey(e.user)
	for _, x := range []struct {
		column string
		on     bool
		value  fragment
	}{
		{"created_by", creating && known, frag("?::bigint", user)}, {"updated_by", known, frag("?::bigint", user)},
		{"created_at", creating, frag("current_timestamp")}, {"updated_at", true, frag("current_timestamp")},
	} {
		if x.on && e.cfg.hasColumn(x.column) {
			values.set(x.column, x.value)
		}
	}
}

// write stores the values and returns the id of the record.
func (e *engine) write(ctx context.Context, values assignments, current Record) (any, error) {
	if current == nil {
		statement := insertInto(e.cfg.table, values)
		statement.sql += ` returning "id"`
		record, err := firstRecord(ctx, statement)
		return record["id"], err
	}
	where, _ := e.reachID(scalarText(current["id"]))
	if len(values) == 0 {
		return current["id"], nil
	}
	_, err := execute(ctx, updateTable(e.cfg.table, values, where))
	return current["id"], err
}

func (e *engine) notNullField(err error) *column {
	_, rest, found := strings.Cut(err.Error(), `null value in column "`)
	name, _, _ := strings.Cut(rest, `"`)
	if refused := mysqlNotNull.FindStringSubmatch(err.Error()); !found && refused != nil {
		name, found = refused[1]+refused[2], true
	}
	if c := e.cfg.find(name); found && c != nil && c.inForm() {
		return c
	}
	return nil
}

func (p *Ptah) deleteRecord(r *web.Request) *web.Response {
	e, record, err := p.prepareRecord(r, Delete, "delete")
	if err != nil {
		return web.Fail(err)
	}
	refuse := func(reason string) *web.Response {
		return unprocessable(object{"ok": false, "messages": []any{object{"text": reason, "level": "danger"}}})
	}
	if reason := e.screen.hooks.deletionRefusal(e.hookContext(r), record); reason != "" {
		return refuse(reason)
	}
	where, _ := e.reachID(scalarText(record["id"]))
	statement := frag("delete from "+quote(e.cfg.table)+" where "+where.sql, where.args...)
	var undo any
	if e.cfg.softDeletes() {
		statement = updateTable(e.cfg.table, assignments{{"deleted_at", frag("current_timestamp")}}, where)
		undo = record["id"]
	}
	rules := p.rulesOf(r, e.cfg.table, "deleted")
	leaving, err := e.wholeRecord(r, record["id"])
	if err != nil {
		return web.Fail(err)
	}
	err = p.together(r, func(ctx context.Context) error {
		gone, err := execute(ctx, statement)
		if err != nil || gone == 0 {
			return err
		}
		return e.announce(ctx, r, "deleted", record["id"], leaving, nil, ordered{})
	})
	if err != nil {
		slog.WarnContext(r, "ptah: the database refused to delete", "screen", e.screen.key, "id", record["id"], "error", err)
		return refuse(p.deletionProblem(r, err))
	}
	e.recordHistory(r, record["id"], "deleted", ordered{})
	e.tell(r, rules, leaving)
	return respond(object{"ok": true, "messages": []any{object{"text": p.t("toast_deleted"), "level": "success", "undo": undo}}})
}

// deletionProblem hides the message of the database, which has SQL and values,
// unless the application is in debug mode.
func (p *Ptah) deletionProblem(ctx context.Context, err error) string {
	var query *db.QueryError
	if errors.As(err, &query) && !config.From(ctx).App.Debug {
		return p.t("crud_delete_error_generic")
	}
	return p.t("crud_delete_refused", "message", err.Error())
}

// restoreRecord undoes a deletion.
func (p *Ptah) restoreRecord(r *web.Request) *web.Response {
	e, err := p.prepare(r, Update, "restore")
	if err != nil {
		return web.Fail(err)
	}
	where, ok := e.reachID(r.PathValue("id"))
	if !ok || !e.cfg.softDeletes() {
		return web.Fail(notFound())
	}
	var restored int64
	err = p.together(r, func(ctx context.Context) (err error) {
		restored, err = execute(ctx, updateTable(e.cfg.table, assignments{{"deleted_at", frag("null")}}, allOf(where, frag(e.name("deleted_at")+" is not null"))))
		if err != nil || restored == 0 || !p.listening() {
			return err
		}
		row, err := e.wholeRecord(ctx, r.PathValue("id"))
		if err != nil {
			return err
		}
		return e.announce(ctx, r, "restored", r.PathValue("id"), nil, row, ordered{})
	})
	if err != nil {
		return web.Fail(err)
	}
	if restored == 0 {
		return web.Fail(notFound())
	}
	e.recordHistory(r, r.PathValue("id"), "restored", ordered{})
	if rules := p.rulesOf(r, e.cfg.table, "updated"); rules != nil {
		row, err := e.wholeRecord(r, r.PathValue("id"))
		if err != nil {
			return web.Fail(err)
		}
		e.tell(r, rules, row)
	}
	return respond(object{"ok": true, "messages": []any{object{"text": p.t("toast_restored"), "level": "success"}}})
}

// What the server does when a field changes.

// triggers are the fields the server wants to hear about: the ones with a
// formula, the ones another field depends on, and the ones whose type fills
// others.
func (p *Ptah) triggers(cfg *screenConfig) []any {
	out := []any{}
	for _, c := range cfg.form() {
		formula, _ := c.raw["colsOnChange"].(string)
		isParent := slices.ContainsFunc(cfg.cols, func(other *column) bool { return other.raw["colsSDDependsOn"] == c.field })
		if strings.TrimSpace(formula) != "" || isParent || p.fills(c) {
			out = append(out, c.field)
		}
	}
	return out
}

// clearDependents clears the fields that depend on parent, and theirs.
func (cfg *screenConfig) clearDependents(parent string, form *opened, depth int) {
	for _, c := range cfg.cols {
		if depth < 16 && c.raw["colsSDDependsOn"] == parent {
			delete(form.data, c.field)
			delete(form.labels, c.field)
			cfg.clearDependents(c.field, form, depth+1)
		}
	}
}

// applyFormula runs colsOnChange. A formula that fails changes nothing.
func (cfg *screenConfig) applyFormula(ctx context.Context, field string, form *opened) {
	c := cfg.find(field)
	if c == nil {
		return
	}
	formula, _ := c.raw["colsOnChange"].(string)
	if strings.TrimSpace(formula) == "" {
		return
	}
	result, err := evaluate(ctx, formula, toPHP(form.data), toPHP(form.data[field]))
	if err != nil {
		slog.WarnContext(ctx, "ptah: a formula failed", "field", field, "formula", formula, "error", err)
		return
	}
	if _, ok := result.(*phpArray); ok {
		if form.data = asMap(fromPHP(result)); form.data == nil {
			form.data = map[string]any{}
		}
	}
}

func (p *Ptah) formTriggers(r *web.Request) *web.Response {
	e, err := p.prepare(r, Read, "")
	if err != nil {
		return web.Fail(err)
	}
	return respond(object{"fields": p.triggers(e.cfg)})
}

func (p *Ptah) invalid(field, rule string) *web.Response {
	message := p.t(rule, "label", field, "attribute", field, "param", "")
	return unprocessable(object{"message": message, "errors": object{field: []any{message}}})
}

// changeField answers what changes in the form when a field does; null clears a
// field.
func (p *Ptah) changeField(r *web.Request) *web.Response {
	body := requestBody(r)
	id := scalarText(body["id"])
	if body["id"] != nil && (isBool(body["id"]) || !isScalar(body["id"]) || keep(id, isDigit) != id) {
		return p.invalid("id", "v_integer")
	}
	action, intent := Create, "create"
	if id != "" {
		action, intent = Update, "update"
	}
	e, err := p.prepare(r, Read, "")
	if err == nil {
		err = p.authorize(r, e.screen, action)
	}
	if err == nil && !e.cfg.allows(intent) {
		err = p.forbidden()
	}
	if err != nil {
		return web.Fail(err)
	}
	sent := asMap(body["data"])
	if list, ok := body["data"].([]any); ok {
		sent = asMap(fromPHP(toPHP(list)))
	} else if sent == nil && body["data"] != nil {
		return p.invalid("data", "v_array")
	}
	field, _ := body["field"].(string)
	if !slices.ContainsFunc(e.cfg.form(), func(c *column) bool { return c.field == field }) {
		return p.invalid("field", "v_selected")
	}

	var record Record
	data := e.cfg.blankData()
	if id != "" {
		if record, err = e.record(r, id); err != nil {
			return web.Fail(err)
		}
		if record == nil {
			return web.Fail(notFound())
		}
		data = e.cfg.formData(record)
	}
	form, err := e.openForm(r, data, record)
	if err != nil {
		return web.Fail(err)
	}
	maps.Copy(form.data, sent)
	before, labels := maps.Clone(form.data), maps.Clone(form.labels)
	e.cfg.clearDependents(field, form, 0)
	e.cfg.applyFormula(r, field, form)
	e.fill(r, field, id, form)

	changed, relabeled := object{}, object{}
	for _, c := range e.cfg.form() {
		// The formula may return anything; only plain values of fields go back.
		value := form.data[c.field]
		if (value == nil || isScalar(value)) && !identical(toPHP(before[c.field]), value) {
			changed[c.field] = value
		}
		if labels[c.field] != form.labels[c.field] {
			relabeled[c.field] = scalarText(form.labels[c.field])
		}
	}
	return respond(object{"data": changed, "labels": relabeled})
}
