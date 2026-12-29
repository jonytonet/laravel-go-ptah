package ptah

import (
	"bytes"
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"html/template"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"go.laravel.com/cache"
	"go.laravel.com/date"
	"go.laravel.com/web"

	"github.com/jonytonet/laravel-go-ptah/internal/pdf"
	"github.com/jonytonet/laravel-go-ptah/internal/sheet"
)

// An export answers a link that works once, for ten minutes, and only for the
// person who asked. The state of the listing decides the rows, so the file has
// what the screen shows.

const (
	exportChunk = 500
	// exportSample is how many rows decide the widths of the columns.
	exportSample  = 100
	exportMaxRows = 5000
	exportLink    = 10 * time.Minute
)

func (e *engine) exportEnabled() bool {
	return e.perms.export && !phpEmpty(at(e.cfg.raw, "exportConfig", "enabled"))
}

func (cfg *screenConfig) exportLimit() int64 {
	limit := at(cfg.raw, "exportConfig", "maxRows")
	if limit == nil {
		return exportMaxRows
	}
	return max(int64(floatOf(limit)), 1)
}

func isExportable(c *column) bool { return c.kind != "action" && c.kind != "password" }

// exportColumns are the columns on the screen, in its order.
func (e *engine) exportColumns() []*column {
	return slices.DeleteFunc(slices.Clone(e.visibleColumns()), func(c *column) bool { return !isExportable(c) })
}

func fieldsOf(cols []*column) []any {
	out := []any{}
	for _, c := range cols {
		out = append(out, c.field)
	}
	return out
}

// listingIDs are the ids of the whole listing in its order, up to limit; zero
// is no limit.
func (e *engine) listingIDs(ctx context.Context, limit int64) (ids []any, truncated bool, err error) {
	q, err := e.orderedListing(ctx)
	if err != nil {
		return nil, false, err
	}
	fetch := limit
	if limit > 0 {
		fetch++
	}
	inner := q.fragment(fetch, 0)
	ids, err = idsOf(selectRecords(ctx, frag(`select "id" from (`+inner.sql+`) as ptah_rows`, inner.args...)))
	if limit > 0 && int64(len(ids)) > limit {
		return ids[:limit], true, err
	}
	return ids, false, err
}

// selectedIDs keeps the ids the listing reaches, in its order.
func (e *engine) selectedIDs(ctx context.Context, ids []any, limit int64) ([]any, error) {
	ids = slices.DeleteFunc(slices.Clone(ids), func(id any) bool { return !isScalar(id) || isBool(id) })
	q, err := e.listingQuery(ctx)
	if err != nil {
		return nil, err
	}
	q.where = append(q.where, inList(e.name("id"), e.idKind(), ids, false))
	if q, err = e.ordered(ctx, q); err != nil {
		return nil, err
	}
	return idsOf(selectRecords(ctx, q.fragment(limit, 0)))
}

// exportRows reads the rows of ids, in the order of ids.
func (e *engine) exportRows(ctx context.Context, ids []any, cols []*column) ([]Record, shownValues, error) {
	q, err := e.listingQuery(ctx)
	if err != nil {
		return nil, nil, err
	}
	q.where = append(q.where, inList(e.name("id"), e.idKind(), ids, false))
	found, err := selectRecords(ctx, q.fragment(0, 0))
	if err != nil {
		return nil, nil, err
	}
	byID := map[string]Record{}
	for _, row := range found {
		byID[scalarText(row["id"])] = row
	}
	var rows []Record
	for _, id := range ids {
		if row, ok := byID[scalarText(id)]; ok {
			delete(byID, scalarText(id))
			e.strip(row)
			rows = append(rows, row)
		}
	}
	shown, err := e.relationValues(ctx, cols, rows)
	return rows, shown, err
}

func (p *Ptah) limitText(limit int64) string {
	return p.t("print_truncated", "n", p.numberText(float64(limit), 0))
}

func (p *Ptah) numberText(n float64, decimals int) string {
	return numberFormat(n, decimals, p.t("number_dec_point"), p.t("number_thousands"))
}

func randomToken(size int) string {
	bytes := make([]byte, size)
	rand.Read(bytes)
	return hex.EncodeToString(bytes)
}

func (p *Ptah) startExport(r *web.Request) *web.Response {
	input := requestBody(r)
	e, err := p.open(r, false)
	if err != nil {
		return web.Fail(err)
	}
	if !e.perms.export {
		return web.Fail(p.forbidden())
	}
	if !e.exportEnabled() {
		return unprocessable(object{"ok": false, "url": nil, "messages": []any{}})
	}
	if err := e.apply(r, asMap(input["state"])); err != nil {
		return web.Fail(err)
	}

	format := textOr(input, "format", "excel")
	limit := e.cfg.exportLimit()
	payload := object{"user": e.user, "screen": e.screen.key, "trashed": e.trashed, "maxRows": limit}
	path := "/ptah/export/download/"
	truncated := false
	if format == "print" {
		path = "/ptah/print/"
		if truncated, err = e.printPayload(r, payload, limit); err != nil {
			return web.Fail(err)
		}
	} else {
		if format != "pdf" {
			format = "excel"
		}
		var ids []any
		if selected := asList(input["ids"]); len(selected) > 0 {
			ids, err = e.selectedIDs(r, selected, limit)
		} else {
			// A selection is never large enough for the queue.
			if queued, err := e.queueExport(r, format); err != nil {
				return web.Fail(err)
			} else if queued {
				return respond(object{"ok": true, "url": nil, "messages": []any{object{"text": p.t("export_queued_toast"), "level": "success"}}})
			}
			ids, truncated, err = e.listingIDs(r, limit)
		}
		if err != nil {
			return web.Fail(err)
		}
		if len(ids) == 0 {
			return unprocessable(object{"ok": false, "url": nil, "messages": []any{object{"text": p.t("export_no_data"), "level": "warn"}}})
		}
		payload["format"], payload["ids"], payload["columns"] = format, ids, fieldsOf(e.exportColumns())
	}
	payload["truncated"] = truncated
	messages := []any{}
	if truncated {
		messages = append(messages, object{"text": p.limitText(limit), "level": "warn"})
	}

	token := randomToken(16)
	if err := cache.Put(r, exportKey(path, token), string(encodeJSON(payload)), exportLink); err != nil {
		return web.Fail(failed("keeping an export", err))
	}
	return respond(object{"ok": true, "url": path + token, "messages": messages})
}

func exportKey(path, token string) string { return "ptah:export:" + path + token }

// claimExport uses up a link. The person, the screen, and the gate are checked
// again.
func (p *Ptah) claimExport(r *web.Request, path string) (map[string]any, *engine, error) {
	text, found, err := cache.Pull[string](r, exportKey(path, r.PathValue("token")))
	if err != nil {
		return nil, nil, failed("reading an export", err)
	}
	if !found {
		return nil, nil, notFound()
	}
	decoded, err := decodeJSON([]byte(text))
	if err != nil {
		return nil, nil, failed("reading an export", err)
	}
	payload := asMap(decoded)
	e, err := p.openScreen(r, textAt(payload, "screen"), false)
	if err != nil {
		return nil, nil, err
	}
	if e.user != textAt(payload, "user") || !e.exportEnabled() {
		return nil, nil, p.forbidden()
	}
	e.trashed = payload["trashed"] == true && e.cfg.allows("restore")
	return payload, e, nil
}

func (p *Ptah) downloadExport(r *web.Request) *web.Response {
	payload, e, err := p.claimExport(r, "/ptah/export/download/")
	if err != nil {
		return web.Fail(err)
	}
	file, err := e.exportFile(r, payload)
	if err != nil {
		return web.Fail(err)
	}
	if file == nil {
		return web.Fail(p.forbidden())
	}
	name := fileSlug(e.screen.key) + "-" + date.Now(r).UTC().Format("2006-01-02-150405") + "." + file.extension
	return web.Attachment(name, bytes.NewReader(file.content)).WithHeader("Content-Type", file.contentType())
}

func fileSlug(key string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, strings.ToLower(key))
}

type exportedFile struct {
	extension string
	content   []byte
	rows      int
}

func (f *exportedFile) contentType() string {
	if f.extension == "pdf" {
		return "application/pdf"
	}
	return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
}

// exportFile writes the file of a payload. It is nil when the config no longer
// shows any of the columns that were asked for.
func (e *engine) exportFile(ctx context.Context, payload map[string]any) (*exportedFile, error) {
	var cols []*column
	for _, field := range asList(payload["columns"]) {
		if c := e.cfg.find(scalarText(field)); c != nil && isExportable(c) && !e.hidden(c.field) {
			cols = append(cols, c)
		}
	}
	if len(cols) == 0 {
		return nil, nil
	}
	if payload["format"] == "pdf" {
		return e.exportPDF(ctx, cols, payload)
	}
	return e.exportSheet(ctx, cols, asList(payload["ids"]))
}

// eachExported calls visit for every row, in chunks that fit in memory.
func (e *engine) eachExported(ctx context.Context, ids []any, cols []*column, visit func(row Record, cells []exportCell)) error {
	for chunk := range slices.Chunk(ids, exportChunk) {
		rows, shown, err := e.exportRows(ctx, chunk, cols)
		if err != nil {
			return err
		}
		for i, row := range rows {
			cells := make([]exportCell, len(cols))
			for n, c := range cols {
				var related any
				if values := shown[c.field]; values != nil {
					related = values[i]
				}
				cells[n] = e.exportCell(c, row, related)
			}
			visit(row, cells)
		}
	}
	return nil
}

func (e *engine) exportSheet(ctx context.Context, cols []*column, ids []any) (*exportedFile, error) {
	headers := make([]string, len(cols))
	for i, c := range cols {
		headers[i] = c.heading()
	}
	var file *sheet.Writer
	var waiting [][]any
	begin := func() {
		widths := make([]int, len(cols))
		for i, header := range headers {
			widths[i] = utf8.RuneCountInString(header) + 2
			for _, cells := range waiting {
				widths[i] = max(widths[i], utf8.RuneCountInString(cellText(cells[i])))
			}
			widths[i] = min(max(widths[i], 6), 60) + 1
		}
		file = sheet.NewWriter(headers, widths)
		for _, cells := range waiting {
			file.Row(cells)
		}
		waiting = nil
	}
	rows := 0
	err := e.eachExported(ctx, ids, cols, func(_ Record, cells []exportCell) {
		rows++
		values := make([]any, len(cells))
		for i, cell := range cells {
			values[i] = cell.value
		}
		if file != nil {
			file.Row(values)
		} else if waiting = append(waiting, values); len(waiting) == exportChunk {
			begin()
		}
	})
	if err != nil {
		return nil, err
	}
	if file == nil {
		begin()
	}
	content, err := file.Finish()
	return &exportedFile{"xlsx", content, rows}, err
}

func (e *engine) exportPDF(ctx context.Context, cols []*column, payload map[string]any) (*exportedFile, error) {
	ids := asList(payload["ids"])
	headers := make([]string, len(cols))
	for i, c := range cols {
		headers[i] = strings.ToUpper(c.heading())
	}
	// More columns take a wider page and a smaller letter.
	landscape := at(e.cfg.raw, "exportConfig", "orientation") == "landscape" || len(cols) > 6
	pixels := 9.0
	switch n := len(cols); {
	case n > 16:
		pixels = 6
	case n > 12:
		pixels = 7
	case n > 8:
		pixels = 8
	}
	t := e.app.t
	doc := pdf.New(landscape, max(pixels*0.75, 5), t("export_page_of", "page", "{p}", "total", "{nb}"))
	notice := ""
	if payload["truncated"] == true {
		limit, _ := intOf(payload["maxRows"])
		notice = e.app.limitText(limit)
	}
	doc.Title(e.cfg.title, t("export_date")+": "+nowText(ctx)+" | "+t("export_total_records")+": "+strconv.Itoa(len(ids)), notice)

	type summed struct {
		total
		*aggregate
	}
	var totals []summed
	for _, x := range e.totalsConfig() {
		if a := newAggregate(x.aggregate); a != nil && !e.hidden(x.field) {
			totals = append(totals, summed{x, a})
		}
	}

	var sample [][]string
	started := false
	begin := func() {
		weights, sum := make([]float64, len(cols)), 0.0
		for i, header := range headers {
			longest := utf8.RuneCountInString(header)
			for _, cells := range sample {
				longest = max(longest, utf8.RuneCountInString(cells[i]))
			}
			weights[i] = float64(min(max(longest, 4), 30))
			sum += weights[i]
		}
		for i := range weights {
			weights[i] *= doc.UsableWidth() / sum
		}
		doc.StartTable(headers, weights)
		for _, cells := range sample {
			doc.Row(cells)
		}
		started = true
	}
	rows := 0
	err := e.eachExported(ctx, ids, cols, func(row Record, cells []exportCell) {
		rows++
		for _, x := range totals {
			x.push(row[x.field])
		}
		texts := make([]string, len(cells))
		for i, cell := range cells {
			texts[i] = cell.text
		}
		if started {
			doc.Row(texts)
		} else if sample = append(sample, texts); len(sample) == exportSample {
			begin()
		}
	})
	if err != nil {
		return nil, err
	}
	if !started {
		begin()
	}
	if len(totals) > 0 {
		var items [][2]string
		for _, x := range totals {
			c := e.cfg.find(x.field)
			label := x.field
			if c != nil {
				label = c.label
			}
			value := x.value()
			text := scalarText(value)
			if isNumeric(value) {
				n, decimals := floatOf(value), 2
				if x.total.aggregate == "count" {
					decimals = 0
				} else if c != nil && c.cents() {
					n /= 100
				}
				text = e.app.numberText(n, decimals)
			}
			items = append(items, [2]string{label + " (" + t("export_"+x.total.aggregate) + ")", text})
		}
		doc.Totals(t("export_totalizers"), items)
	}
	return &exportedFile{"pdf", doc.Finish(e.cfg.title), rows}, nil
}

func nowText(ctx context.Context) string { return dateFormat(date.Now(ctx).UTC(), "d/m/Y H:i:s") }

// exportCell is a cell of a file: value for a sheet (a float64, a string, or
// nil), text for a PDF.
type exportCell struct {
	value any
	text  string
}

// exportCell takes the value a relation shows in related, or nil.
func (e *engine) exportCell(c *column, row Record, related any) exportCell {
	if related != nil {
		return textCell(phpString(related))
	}
	raw := row[c.field]
	if c.isLinks() {
		if text := linkText(raw); text != "" {
			return textCell(text)
		}
		return exportCell{}
	}
	if raw == nil {
		return exportCell{nil, "-"}
	}
	if c.cents() && isNumeric(raw) {
		n := floatOf(raw) / 100
		return exportCell{n, e.app.numberText(n, 2)}
	}
	if on, ok := raw.(bool); ok {
		if on {
			return textCell(e.app.t("export_yes"))
		}
		return textCell(e.app.t("export_no"))
	}
	if c.isRepeater() {
		return textCell(c.repeaterText(raw))
	}
	if !isScalar(raw) {
		return textCell(string(encodeJSON(raw)))
	}
	text := scalarText(raw)
	if c.kind == "richtext" {
		return textCell(richText(text))
	}
	for _, o := range c.options {
		if o.value == text {
			return textCell(o.label)
		}
	}
	format := ""
	switch {
	case c.dataType == "date":
		format = "d/m/Y"
	case strings.HasPrefix(c.dataType, "timestamp"):
		format = "d/m/Y H:i:s"
	}
	if at, ok := parseDateTime(text); ok && format != "" {
		return textCell(dateFormat(at, format))
	}
	if (isInteger(c.dataType) || isDecimal(c.dataType)) && isNumericText(text) {
		// The PDF has the number as the database writes it, 1.50 and not 1.5.
		return exportCell{phpFloat(text), strings.TrimSpace(text)}
	}
	if text == "" {
		return exportCell{}
	}
	return textCell(text)
}

func textCell(text string) exportCell {
	shown := []rune(text)
	if len(shown) > 100 {
		return exportCell{text, string(shown[:100]) + "..."}
	}
	return exportCell{text, text}
}

// heading is the label, or the field in title case.
func (c *column) heading() string {
	if strings.TrimSpace(c.label) != "" && c.label != c.field {
		return c.label
	}
	words := strings.FieldsFunc(c.field, func(r rune) bool { return r == '_' })
	for i, word := range words {
		words[i] = ucfirst(word)
	}
	return strings.Join(words, " ")
}

//go:embed views
var viewFiles embed.FS

//go:embed public
var publicFiles embed.FS

// printPayload adds the listing to payload, with the cells as the screen shows
// them.
func (e *engine) printPayload(ctx context.Context, payload map[string]any, limit int64) (truncated bool, err error) {
	q, err := e.orderedListing(ctx)
	if err != nil {
		return false, err
	}
	rows, err := selectRecords(ctx, q.fragment(limit+1, 0))
	if err != nil {
		return false, err
	}
	if int64(len(rows)) > limit {
		rows, truncated = rows[:limit], true
	}
	for _, row := range rows {
		e.strip(row)
	}
	cols := e.exportColumns()
	shown, err := e.relationValues(ctx, cols, rows)
	if err != nil {
		return false, err
	}
	totals, err := e.totals(ctx)
	if err != nil {
		return false, err
	}

	lines, columns := []any{}, []any{}
	for i, row := range rows {
		cells := []any{}
		for _, c := range cols {
			cells = append(cells, e.app.cell(c, shown.at(c, i, row[c.field]), row))
		}
		lines = append(lines, object{"cells": cells, "style": e.cfg.rowStyle(row)})
	}
	for _, c := range cols {
		var here []any
		for _, total := range totals {
			if at(total, "field") == c.field && at(total, "text") != nil {
				here = append(here, total)
			}
		}
		var parts []string
		for _, total := range here {
			text := textAt(total, "text")
			if len(here) > 1 {
				text = e.app.t("export_"+textAt(total, "aggregate")) + " " + text
			}
			parts = append(parts, text)
		}
		columns = append(columns, object{"label": c.label, "align": c.align, "total": strings.Join(parts, " · ")})
	}
	payload["title"], payload["generatedAt"] = e.cfg.title, nowText(ctx)
	payload["columns"], payload["rows"], payload["filters"] = columns, lines, e.printFilters()
	return truncated, nil
}

// printFilters says what the listing was filtered by.
func (e *engine) printFilters() []any {
	out := []any{}
	add := func(label, value string) {
		if value != "" {
			out = append(out, object{"label": label, "value": value})
		}
	}
	add(e.app.t("search_placeholder"), e.search)
	for _, field := range e.inOrder(e.filters).keys {
		text := scalarText(e.filters[field])
		if items := asList(e.filters[field]); items != nil {
			var texts []string
			for _, item := range items {
				texts = append(texts, scalarText(item))
			}
			text = strings.Join(texts, ", ")
		}
		label := field
		if c := e.cfg.find(field); c != nil {
			label = c.label
			for _, o := range c.options {
				if o.value == text {
					text = o.label
					break
				}
			}
		}
		add(label, text)
	}
	for _, key := range e.inOrder(e.dateRanges).keys {
		label := baseField(key)
		if c := e.cfg.find(label); c != nil {
			label = c.label
		}
		side := " ≤"
		if strings.HasSuffix(key, "_start") || strings.HasSuffix(key, "_from") {
			side = " ≥"
		}
		add(label+side, scalarText(e.dateRanges[key]))
	}
	return out
}

func (p *Ptah) printListing(r *web.Request) *web.Response {
	payload, _, err := p.claimExport(r, "/ptah/print/")
	if err != nil {
		return web.Fail(err)
	}
	var page strings.Builder
	if err := p.writePrintPage(&page, payload); err != nil {
		return web.Fail(failed("printing a listing", err))
	}
	return web.HTML(page.String())
}

func (p *Ptah) writePrintPage(out io.Writer, payload map[string]any) error {
	page, err := template.New("print.html").Funcs(template.FuncMap{"ptahText": func(key string) string { return p.t(key) }}).ParseFS(viewFiles, "views/print.html")
	if err != nil {
		return err
	}
	type cell struct {
		Align, Label string
		HTML         template.HTML
	}
	type row struct {
		Style template.CSS
		Cells []cell
	}
	data := struct {
		Lang, Title, Generated, Total, Notice string
		Filters                               []struct{ Label, Value string }
		Columns, Totals                       []cell
		Rows                                  []row
	}{Lang: strings.ReplaceAll(p.locale, "_", "-"), Title: textAt(payload, "title"), Generated: textAt(payload, "generatedAt")}

	hasTotals, placed := false, false
	for _, c := range asList(payload["columns"]) {
		align := map[string]string{"right": "text-end", "center": "text-center"}[textAt(c, "align")]
		align = firstFilled(align, "text-start")
		data.Columns = append(data.Columns, cell{Align: align, Label: textAt(c, "label")})
		total := cell{Align: align, Label: textAt(c, "total")}
		if total.Label != "" {
			hasTotals = true
		} else if !placed {
			placed = true
			total = cell{Align: "text-start", Label: p.t("print_totals_label")}
		}
		data.Totals = append(data.Totals, total)
	}
	if !hasTotals {
		data.Totals = nil
	}
	for _, item := range asList(payload["rows"]) {
		line := row{Style: template.CSS(textAt(item, "style"))}
		for i, html := range asList(at(item, "cells")) {
			// The renderer of the listing escaped the cell.
			line.Cells = append(line.Cells, cell{Align: data.Columns[i].Align, HTML: template.HTML(scalarText(html))})
		}
		data.Rows = append(data.Rows, line)
	}
	data.Total = p.numberText(float64(len(data.Rows)), 0)
	for _, f := range asList(payload["filters"]) {
		value := []rune(textAt(f, "value"))
		data.Filters = append(data.Filters, struct{ Label, Value string }{textAt(f, "label"), string(value[:min(len(value), 40)])})
	}
	if payload["truncated"] == true {
		limit, _ := intOf(payload["maxRows"])
		data.Notice = p.limitText(limit)
	}
	return page.Execute(out, data)
}
