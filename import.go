package ptah

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"io"
	"log/slog"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/config"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/storage"
	"go.laravel.com/str"
	"go.laravel.com/web"

	"github.com/jonytonet/laravel-go-ptah/internal/sheet"
)

// The import of a spreadsheet, in steps: file, columns, review, run.
//
//	"importConfig": {"enabled": true, "mode": "upsert", "key": "sku", "maxRows": 2000, "maxKb": 10240}
//
// Every row goes through what a write of the form goes through, and all the
// rows are stored or none is. The file waits between the steps on the local
// disk, under a token that only works for the person who sent it, in the same
// screen, for two hours.

const (
	importDirectory   = "ptah-import/"
	importLifetime    = 2 * time.Hour
	importErrorsShown = 50
)

func (e *engine) importSetting(key string) any { return at(e.cfg.raw, "importConfig", key) }

func (e *engine) importLimit(key string, fallback float64) int64 {
	return max(int64(floatAt(asMap(e.cfg.raw["importConfig"]), key, fallback)), 1)
}

func (e *engine) importEnabled() bool {
	return !phpEmpty(e.importSetting("enabled")) && e.perms.create && e.ability(e.cfg.permissionGate("import"))
}

// importColumns are the fields a person types in the form. A password would be
// stored as it came, so it stays out.
func (e *engine) importColumns() []*column {
	return slices.DeleteFunc(e.cfg.form(), func(c *column) bool {
		return !c.saved() || c.kind == "image" || c.isRepeater() || c.isLinks() || e.hidden(c.field) || e.cfg.writeOnly(c)
	})
}

func (e *engine) importFields() []any {
	out := []any{}
	for _, c := range e.importColumns() {
		out = append(out, object{"field": c.field, "label": c.label, "required": c.required})
	}
	return out
}

func (p *Ptah) openImport(r *web.Request) (*engine, error) {
	e, err := p.open(r, false)
	if err == nil && !e.importEnabled() {
		err = p.forbidden()
	}
	return e, err
}

func (p *Ptah) importInfo(r *web.Request) *web.Response {
	e, err := p.openImport(r)
	if err != nil {
		return web.Fail(err)
	}
	return respond(object{
		"max_rows": e.importLimit("maxRows", 2000), "max_kb": e.importLimit("maxKb", 10240), "extensions": listOf(sheet.Extensions), "fields": e.importFields(),
	})
}

// headerKey compares headers without case, accents, or punctuation.
func headerKey(text string) string { return keep(strings.ToLower(str.ASCII(text)), isAlnum) }

func cellText(cell any) string {
	if cell == nil || cell == false {
		return ""
	}
	return phpString(cell)
}

// autoMap finds the field of each header, by its name or its label.
func autoMap(headers []string, cols []*column) object {
	fields := map[string]string{}
	for _, c := range cols {
		for _, name := range []string{c.field, c.label} {
			if key := headerKey(name); key != "" && fields[key] == "" {
				fields[key] = c.field
			}
		}
	}
	out, taken := object{}, map[string]bool{}
	for i, header := range headers {
		if field := fields[headerKey(header)]; field != "" && !taken[field] {
			out[strconv.Itoa(i)], taken[field] = field, true
		}
	}
	return out
}

// spreadsheet is an accepted file.
type spreadsheet struct {
	headers []string
	rows    [][]any
}

// readSheet checks the limits of the screen; problem is for the person.
func (e *engine) readSheet(ctx context.Context, data []byte, extension string) (s spreadsheet, problem string) {
	p := e.app
	if limit := e.importLimit("maxKb", 10240); int64(len(data)) > limit*1024 {
		return s, p.t("v_max_kb", "attribute", p.t("attr_import_file"), "n", strconv.FormatInt(limit, 10))
	}
	if !slices.Contains(sheet.Extensions, extension) {
		return s, p.t("v_mimes", "attribute", p.t("attr_import_file"), "values", strings.Join(sheet.Extensions, ", "))
	}
	rows, err := sheet.Read(data, extension)
	if err != nil {
		slog.WarnContext(ctx, "ptah: a spreadsheet was not read", "screen", e.screen.key, "error", err)
		if config.From(ctx).App.Debug {
			return s, p.t("import_unreadable", "message", err.Error())
		}
		return s, p.t("import_unreadable_generic")
	}
	if len(rows) < 2 {
		return s, p.t("import_empty")
	}
	if limit := e.importLimit("maxRows", 2000); int64(len(rows)-1) > limit {
		return s, p.t("import_too_many", "rows", strconv.Itoa(len(rows)-1), "max", strconv.FormatInt(limit, 10))
	}
	for _, header := range rows[0] {
		s.headers = append(s.headers, strings.TrimSpace(cellText(header)))
	}
	s.rows = rows[1:]
	return s, ""
}

func (p *Ptah) refuseFile(problem string) *web.Response {
	return unprocessable(object{"ok": false, "errors": object{"file": problem}})
}

// importExtension is the type of the file by its content. A CSV has no
// signature, and a zip or an OLE document may be a spreadsheet.
func importExtension(file *web.Upload) string {
	real, named := realExtension(file), strings.ToLower(file.Name[strings.LastIndexByte(file.Name, '.')+1:])
	switch {
	case slices.Contains(sheet.Extensions, real):
		return real
	case slices.Contains([]string{"zip", "ole", "msi", "doc", "ppt"}, real) && (named == "xlsx" || named == "xls"):
		return named
	}
	return ""
}

func (p *Ptah) uploadImport(r *web.Request) *web.Response {
	e, err := p.openImport(r)
	if err != nil {
		return web.Fail(err)
	}
	form, err := r.Bind[struct {
		File *web.Upload `json:"file"`
	}]()
	if err != nil {
		return web.Fail(err)
	}
	if form.File == nil {
		return p.refuseFile(p.t("v_required", "attribute", p.t("attr_import_file")))
	}
	content, err := form.File.Open()
	if err != nil {
		return web.Fail(failed("reading an import", err))
	}
	defer content.Close()
	data, err := io.ReadAll(content)
	if err != nil {
		return web.Fail(failed("reading an import", err))
	}
	extension := importExtension(form.File)
	s, problem := e.readSheet(r, data, extension)
	if problem != "" {
		return p.refuseFile(problem)
	}

	e.sweepImports(r)
	token := newToken()
	ticket := encodeJSON(object{"owner": e.importOwner(), "screen": e.screen.key, "extension": extension, "expires": date.Now(r).Add(importLifetime).Unix()})
	disk := storage.Use("local")
	if err := disk.Put(r, importDirectory+token+".upload", data); err != nil {
		return web.Fail(failed("storing an import", err))
	}
	if err := disk.Put(r, importDirectory+token+".json", ticket); err != nil {
		return web.Fail(failed("storing an import", err))
	}
	return respond(object{"ok": true, "token": token, "headers": s.headers, "mapping": autoMap(s.headers, e.importColumns()), "fields": e.importFields()})
}

func (e *engine) importOwner() string {
	sum := sha256.Sum256([]byte("web|" + e.user))
	return hex.EncodeToString(sum[:])
}

// newToken has 40 letters and digits.
func newToken() string { return (rand.Text() + rand.Text())[:40] }

func isToken(token string) bool { return len(token) == 40 && keep(token, isAlnum) == token }

func forgetImport(ctx context.Context, token string) {
	for _, end := range []string{".upload", ".json"} {
		if err := storage.Use("local").Delete(ctx, importDirectory+token+end); err != nil {
			slog.WarnContext(ctx, "ptah: an import file was not deleted", "error", err)
		}
	}
}

func readTicket(ctx context.Context, token string) (ticket map[string]any, expired bool) {
	raw, err := storage.Use("local").Get(ctx, importDirectory+token+".json")
	if err != nil {
		return nil, false
	}
	decoded, _ := decodeJSON(raw)
	ticket = asMap(decoded)
	return ticket, int64(floatOf(ticket["expires"])) < date.Now(ctx).Unix()
}

func (e *engine) ownsImport(ticket map[string]any) bool {
	return subtle.ConstantTimeCompare([]byte(textAt(ticket, "owner")), []byte(e.importOwner())) == 1 && ticket["screen"] == e.screen.key
}

// importTicket is nil for a token that does not exist, expired, or belongs to
// someone else or to another screen.
func (e *engine) importTicket(ctx context.Context, token string) map[string]any {
	if !isToken(token) {
		return nil
	}
	ticket, expired := readTicket(ctx, token)
	if ticket == nil || expired {
		if expired {
			forgetImport(ctx, token)
		}
		return nil
	}
	if !e.ownsImport(ticket) {
		return nil
	}
	return ticket
}

// sweepImports removes the expired files, and the last one of this person in
// this screen.
func (e *engine) sweepImports(ctx context.Context) {
	for path, err := range storage.Use("local").Files(ctx, strings.TrimSuffix(importDirectory, "/")) {
		if err != nil {
			return
		}
		token, isTicket := strings.CutSuffix(path[strings.LastIndexByte(path, '/')+1:], ".json")
		if !isTicket || !isToken(token) {
			continue
		}
		if ticket, expired := readTicket(ctx, token); expired || e.ownsImport(ticket) {
			forgetImport(ctx, token)
		}
	}
}

var brazilianNumber = regexp.MustCompile(`^-?[\d.]*,\d+$`)

// importValue turns a cell into what the form would send; problem is for the
// person.
func (e *engine) importValue(ctx context.Context, c *column, cell any) (value any, problem string, err error) {
	if text, ok := cell.(string); ok {
		cell = strings.TrimSpace(text)
	}
	text := cellText(cell)
	if cell == nil || cell == "" {
		return nil, "", nil
	}
	p := e.app
	refuse := func(key string) (any, string, error) { return nil, p.t(key, "label", c.label, "value", text), nil }

	switch {
	case len(c.options) > 0:
		for _, o := range c.options {
			if o.value == text {
				return o.value, "", nil
			}
		}
		for _, o := range c.options {
			if headerKey(o.label) == headerKey(text) {
				return o.value, "", nil
			}
		}
		return refuse("import_not_option")

	case c.kind == "richtext":
		if clean := cleanRichText(text); clean != "" {
			return clean, "", nil
		}
		return nil, "", nil

	case c.kind == "boolean":
		switch headerKey(text) {
		case "1", "sim", "s", "yes", "y", "true", "verdadeiro", "x":
			return int64(1), "", nil
		case "0", "nao", "n", "no", "false", "falso":
			return int64(0), "", nil
		}
		return refuse("import_not_boolean")

	case c.kind == "searchdropdown" && c.text("colsSDModel") != "" && !isNumeric(cell):
		// A person writes the name; the form sends the id.
		label, key := c.firstText("name", "colsSDLabel"), c.firstText("id", "colsSDValor", "colsSDValueField")
		table, err := e.scope.catalog.lookupTable(ctx, c)
		if table == "" || err != nil || !isPlain(label) || !isPlain(key) {
			value, problem, _ = refuse("import_sd_unresolved")
			return value, problem, err
		}
		kind, err := e.scope.catalog.columnType(ctx, table, label)
		if err != nil {
			return nil, "", err
		}
		hasKey, err := e.scope.catalog.has(ctx, table, key)
		if err != nil {
			return nil, "", err
		}
		if kind == "" || !hasKey {
			return refuse("import_sd_unresolved")
		}
		wanted, ok := bind(kind, text)
		if !ok {
			return refuse("import_sd_not_found")
		}
		company, err := e.lookupCompany(ctx, table)
		if err != nil {
			return nil, "", err
		}
		where := allOf(compare(quote(table+"."+label), kind, "=", wanted), company)
		found, err := selectRecords(ctx, frag("select "+quote(key)+" as v from "+quote(table)+" where "+where.sql+" limit 2", where.args...))
		if err != nil {
			return nil, "", err
		}
		switch len(found) {
		case 0:
			return refuse("import_sd_not_found")
		case 1:
			return found[0]["v"], "", nil
		}
		return refuse("import_sd_ambiguous")

	case c.kind == "number" && c.text("colsMask") == "" && brazilianNumber.MatchString(text):
		return phpFloat(strings.Replace(strings.ReplaceAll(text, ".", ""), ",", ".", 1)), "", nil

	case slices.Contains([]string{"date", "datetime", "datetime-local"}, c.kind) && isNumeric(cell) && floatOf(cell) > 20000:
		return excelDate(floatOf(cell), c.kind != "date"), "", nil
	}
	return cell, "", nil
}

// excelDate reads the days since 1899-12-30.
func excelDate(serial float64, withTime bool) string {
	day, part := math.Modf(serial)
	at := time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC).AddDate(0, 0, int(min(day, 3e6))).Add(time.Duration(math.Round(part*86400)) * time.Second)
	if withTime {
		return at.Format(time.DateTime)
	}
	return at.Format(time.DateOnly)
}

type importRow struct {
	line int
	data Record
}

type importReport struct {
	total            int
	rows             []importRow
	errors           []any
	unmappedRequired []any
}

// prepareImport converts and validates every row as the form would.
func (e *engine) prepareImport(ctx context.Context, s spreadsheet, mapping map[int]string) (*importReport, error) {
	cols := e.importColumns()
	from := map[*column]int{}
	var mapped, checked []*column
	for i := range s.headers {
		at := slices.IndexFunc(cols, func(c *column) bool { return c.field == mapping[i] })
		if at < 0 {
			continue
		}
		if _, taken := from[cols[at]]; !taken {
			from[cols[at]] = i
			mapped = append(mapped, cols[at])
		}
	}
	report := &importReport{total: len(s.rows), errors: []any{}, unmappedRequired: []any{}}
	for _, c := range cols {
		_, ok := from[c]
		if ok || c.required {
			checked = append(checked, c)
		}
		if !ok && c.required {
			report.unmappedRequired = append(report.unmappedRequired, c.label)
		}
	}

	for i, cells := range s.rows {
		// The header is line 1.
		line, data, problems := i+2, map[string]any{}, ordered{}
		for _, c := range mapped {
			var cell any
			if from[c] < len(cells) {
				cell = cells[from[c]]
			}
			value, problem, err := e.importValue(ctx, c, cell)
			if err != nil {
				return nil, err
			}
			if problem == "" && !emptyValue(value) && c.kind == "searchdropdown" {
				if ok, err := e.offers(ctx, c, value); err != nil {
					return nil, err
				} else if !ok {
					problem = e.app.t("sd_value_not_allowed")
				}
			}
			if problem != "" {
				problems.set(c.field, problem)
			}
			data[c.field] = value
		}
		found := e.app.validate(ctx, checked, data)
		if err := e.uniqueErrors(ctx, checked, data, "", found); err != nil {
			return nil, err
		}
		for _, c := range checked {
			if message := found[c.field]; message != nil && problems.values[c.field] == nil {
				problems.set(c.field, message)
			}
		}
		if len(problems.keys) > 0 {
			for _, field := range problems.keys {
				report.errors = append(report.errors, object{"line": int64(line), "field": field, "message": problems.values[field]})
			}
			continue
		}
		stored := Record{}
		for _, c := range mapped {
			// An empty cell leaves the DEFAULT of the column.
			if data[c.field] != nil {
				stored[c.field] = e.app.storedValue(c, data[c.field])
			}
		}
		report.rows = append(report.rows, importRow{line, stored})
	}
	return report, nil
}

func (report *importReport) preview() object {
	shown := min(len(report.errors), importErrorsShown)
	return object{
		"total": int64(report.total), "valid": int64(len(report.rows)), "errors": report.errors[:shown], "more_errors": int64(len(report.errors) - shown),
		"unmapped_required": report.unmappedRequired,
	}
}

// reviewImport reads the file of the token again: the mapping, and the limits,
// may have changed since the last step.
func (p *Ptah) reviewImport(r *web.Request) (e *engine, token string, report *importReport, refusal *web.Response) {
	e, err := p.openImport(r)
	if err != nil {
		return nil, "", nil, web.Fail(err)
	}
	body := requestBody(r)
	token, _ = body["token"].(string)
	ticket := e.importTicket(r, token)
	if ticket == nil {
		return nil, "", nil, web.Fail(notFound())
	}
	mapping := map[int]string{}
	switch x := body["mapping"].(type) {
	case nil:
	case map[string]any:
		for i, field := range x {
			if name, ok := field.(string); ok && isNumericText(i) {
				mapping[int(phpFloat(i))] = name
			}
		}
	case []any:
		for i, field := range x {
			mapping[i], _ = field.(string)
		}
	default:
		return nil, "", nil, unprocessable(object{"ok": false, "errors": object{"mapping": p.t("v_array", "attribute", "mapping")}})
	}
	data, err := storage.Use("local").Get(r, importDirectory+token+".upload")
	if err != nil {
		return nil, "", nil, web.Fail(notFound())
	}
	s, problem := e.readSheet(r, data, textAt(ticket, "extension"))
	if problem != "" {
		return nil, "", nil, p.refuseFile(problem)
	}
	if report, err = e.prepareImport(r, s, mapping); err != nil {
		return nil, "", nil, web.Fail(err)
	}
	return e, token, report, nil
}

func (p *Ptah) previewImport(r *web.Request) *web.Response {
	_, _, report, refusal := p.reviewImport(r)
	if refusal != nil {
		return refusal
	}
	return respond(object{"ok": true, "preview": report.preview()})
}

func (p *Ptah) runImport(r *web.Request) *web.Response {
	e, token, report, refusal := p.reviewImport(r)
	if refusal != nil {
		return refusal
	}
	if len(report.errors) > 0 || len(report.unmappedRequired) > 0 {
		return unprocessable(object{"ok": false, "preview": report.preview(), "messages": []any{}})
	}
	created, updated, line, problem := e.storeImport(r, report.rows)
	// A second run would import the file twice.
	forgetImport(r, token)
	if problem != "" {
		text := p.t("import_failed", "line", strconv.Itoa(line), "message", problem)
		return unprocessable(object{"ok": false, "result": object{"created": int64(0), "updated": int64(0), "error": text}, "messages": []any{}})
	}
	text := p.t("import_done", "created", strconv.FormatInt(created, 10), "updated", strconv.FormatInt(updated, 10))
	return respond(object{
		"ok": true, "result": object{"created": created, "updated": updated, "error": nil}, "messages": []any{object{"text": text, "level": "success"}},
	})
}

// storeImport stores all the rows in one transaction, or stops at the line the
// database or a hook refused.
func (e *engine) storeImport(r *web.Request, rows []importRow) (created, updated int64, line int, problem string) {
	key := textAt(e.cfg.raw["importConfig"], "key")
	upsert := e.importSetting("mode") == "upsert" && isPlain(key) && e.cfg.hasColumn(key)
	err := db.Transaction(r, func(ctx context.Context) error {
		r := r.WithContext(ctx)
		for _, row := range rows {
			line = row.line
			var current Record
			if upsert && row.data[key] != nil {
				var err error
				if current, err = e.recordBy(ctx, key, scalarText(row.data[key])); err != nil {
					return err
				}
			}
			if current != nil && !e.perms.update {
				problem = e.app.t("crud_permission_denied")
				return e.app.forbidden()
			}
			if _, _, _, err := e.put(r, row.data, current); err != nil {
				problem = e.putMessage(r, err)
				return err
			}
			if current != nil {
				updated++
			} else {
				created++
			}
		}
		return nil
	})
	if err != nil && problem == "" {
		problem = e.putMessage(r, err)
	}
	return created, updated, line, problem
}

func (p *Ptah) discardImport(r *web.Request) *web.Response {
	e, err := p.openImport(r)
	if err != nil {
		return web.Fail(err)
	}
	token := r.PathValue("token")
	if !isToken(token) {
		return web.Fail(notFound())
	}
	if e.importTicket(r, token) != nil {
		forgetImport(r, token)
	}
	return respond(object{"ok": true})
}
