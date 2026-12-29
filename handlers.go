package ptah

import (
	"slices"
	"strings"
	"unicode/utf8"

	"go.laravel.com/web"
)

func (p *Ptah) showSchema(r *web.Request) *web.Response {
	e, err := p.open(r, false)
	if err != nil {
		return web.Fail(err)
	}
	return respond(e.schema())
}

// index lists a page. restore reopens where the person stopped, and remember
// saves what this request applied.
func (p *Ptah) index(r *web.Request) *web.Response {
	input := requestQuery(r)
	e, err := p.open(r, truthyFilter(input["restore"]))
	if err != nil {
		return web.Fail(err)
	}
	e.remember = truthyFilter(input["remember"])
	if err := e.apply(r, input); err != nil {
		return web.Fail(err)
	}
	page, err := e.listing(r)
	if err != nil {
		return web.Fail(err)
	}
	return respond(page)
}

// withPreferences runs change on the saved state and answers the preferences.
func (p *Ptah) withPreferences(r *web.Request, change func(e *engine) error) *web.Response {
	e, err := p.open(r, true)
	if err == nil {
		err = change(e)
	}
	if err != nil {
		return web.Fail(err)
	}
	return respond(e.preferences())
}

func (p *Ptah) showPreferences(r *web.Request) *web.Response {
	return p.withPreferences(r, func(*engine) error { return nil })
}

func (p *Ptah) updatePreferences(r *web.Request) *web.Response {
	return p.withPreferences(r, func(e *engine) error { return e.changePreferences(r, requestBody(r)) })
}

func (p *Ptah) saveFilter(r *web.Request) *web.Response {
	input := requestBody(r)
	return p.withPreferences(r, func(e *engine) error { return e.saveFilter(r, textAt(input, "name"), objectAt(input, "filters")) })
}

func (p *Ptah) forgetFilter(r *web.Request) *web.Response {
	return p.withPreferences(r, func(e *engine) error { return e.forgetFilter(r, textAt(requestBody(r), "name")) })
}

func (p *Ptah) showColumns(r *web.Request) *web.Response {
	e, err := p.open(r, false)
	if err != nil {
		return web.Fail(err)
	}
	return respond(object{"data": e.columnList()})
}

func (p *Ptah) resetColumns(r *web.Request) *web.Response {
	e, err := p.open(r, true)
	if err != nil {
		return web.Fail(err)
	}
	given := requestBody(r)["field"]
	field, _ := given.(string)
	listed := slices.ContainsFunc(e.columnList(), func(c any) bool { return textAt(c, "field") == field })
	if given != nil && !listed {
		message := p.t("v_selected", "attribute", "field")
		return unprocessable(object{"message": message, "errors": object{"field": []any{message}}})
	}
	if err := e.restoreColumns(r, field); err != nil {
		return web.Fail(err)
	}
	return respond(object{"preferences": e.preferences(), "data": e.columnList()})
}

func (p *Ptah) runBulk(r *web.Request) *web.Response {
	input := requestBody(r)
	e, err := p.open(r, false)
	if err != nil {
		return web.Fail(err)
	}
	if err := e.apply(r, asMap(input["state"])); err != nil {
		return web.Fail(err)
	}
	ids := asList(input["ids"])
	if truthyFilter(input["selectAllMatching"]) {
		if ids, err = e.matchingIDs(r); err != nil {
			return web.Fail(err)
		}
	}
	ok, remaining, err := e.runAction(r, textAt(input, "action"), ids)
	if err != nil {
		return web.Fail(err)
	}
	answer := object{"ok": ok, "remaining": listOf(remaining), "messages": append([]any{}, e.messages...)}
	if !ok {
		return unprocessable(answer)
	}
	return respond(answer)
}

func (p *Ptah) lookupOptions(r *web.Request) *web.Response {
	input := requestQuery(r)
	if r.Method == "POST" {
		input = requestBody(r)
	}
	e, err := p.open(r, false)
	if err != nil {
		return web.Fail(err)
	}
	data, err := e.lookup(r, r.PathValue("field"), strings.TrimSpace(textAt(input, "q")), objectAt(input, "context"))
	if err != nil {
		return web.Fail(err)
	}
	return respond(object{"data": data})
}

// The filter panel.

func filterOperators(kind string) []any {
	switch kind {
	case "text":
		return []any{"LIKE", "NOT LIKE", "=", "!=", "LIKE_START", "NOT_LIKE_START", "LIKE_END", "NOT_LIKE_END", "IS NULL", "IS NOT NULL"}
	case "number":
		return []any{"=", "!=", ">", ">=", "<", "<=", "BETWEEN", "IS NULL", "IS NOT NULL"}
	case "select":
		return []any{"=", "!="}
	case "searchdropdown":
		return []any{"=", "!=", "IS NULL", "IS NOT NULL"}
	}
	return []any{}
}

// filterDefinitions are the filters of the panel in its order: the columns,
// then the customFilters.
func (e *engine) filterDefinitions() (columns, custom []object) {
	kindOf := func(kind string, options []option) string {
		switch {
		case kind == "date", kind == "number", kind == "searchdropdown", kind == "select" && options != nil:
			return kind
		case kind == "manytomany":
			return "searchdropdown"
		}
		return "text"
	}
	for _, c := range e.cfg.cols {
		if !c.filterable || e.hidden(c.field) {
			continue
		}
		kind := kindOf(c.kind, c.options)
		definition := object{
			"field": c.field, "label": c.label, "type": c.kind, "kind": kind, "custom": false, "operators": filterOperators(kind),
			"date_operators": nil, "options": nil, "depends_on": nil, "placeholder": nil, "start_list": nil,
			"money_cents": c.cents(), "multiple": c.multiple(),
		}
		switch kind {
		case "date":
			definition["date_operators"] = object{"start": []any{">=", ">", "="}, "end": []any{"<=", "<", "="}}
		case "select":
			definition["options"] = optionList(c.options)
		case "searchdropdown":
			definition["depends_on"], definition["placeholder"] = orNil(c.text("colsSDDependsOn")), orNil(c.text("colsSDPlaceholder"))
			definition["start_list"] = c.startList()
		}
		columns = append(columns, definition)
	}
	for _, cf := range asList(e.cfg.raw["customFilters"]) {
		field := textAt(cf, "field")
		if field == "" || e.hidden(field) {
			continue
		}
		options := selectOptions(asMap(cf)["colsSelect"], asList(asMap(cf)["colsSelectOrder"]))
		kind := kindOf(customFilterType(cf), options)
		definition := object{
			"field": field, "label": firstFilled(textAt(cf, "label"), field), "type": customFilterType(cf), "kind": kind, "custom": true,
			"operators": []any{}, "date_operators": nil, "options": nil, "depends_on": nil, "placeholder": nil, "start_list": nil,
			"money_cents": false, "multiple": false,
		}
		if kind == "searchdropdown" {
			definition["kind"] = "text"
		} else if kind == "select" {
			definition["options"] = optionList(options)
		}
		custom = append(custom, definition)
	}
	return columns, custom
}

func (p *Ptah) filtersMeta(r *web.Request) *web.Response {
	e, err := p.open(r, true)
	if err != nil {
		return web.Fail(err)
	}
	columns, custom := e.filterDefinitions()
	labels, advanced, fields := object{}, []any{}, []any{}
	dates := false
	for _, f := range columns {
		field, kind := f["field"].(string), "text"
		switch f["type"] {
		case "number":
			kind = "number"
		case "date", "datetime":
			kind = "date"
		}
		advanced = append(advanced, object{"field": field, "label": f["label"], "kind": kind})
		fields = append(fields, field)
		dates = dates || f["kind"] == "date"
		if f["kind"] != "searchdropdown" {
			continue
		}
		if text := scalarText(e.filterLabels[field]); text != "" {
			labels[field] = text
		} else if saved := asMap(e.filterLabels[field]); len(saved) > 0 {
			labels[field] = labelTexts(saved)
		}
	}
	return respond(object{
		"filters":     append(listOf(columns), listOf(custom)...),
		"sentinels":   object{"empty": filterEmpty, "filled": filterFilled},
		"quick_dates": object{"enabled": dates, "column": e.quickDateColumn, "periods": quickPeriods},
		"advanced": object{
			"enabled": true, "fields": advanced,
			"operators": object{
				"text":   []any{"LIKE", "NOT LIKE", "=", "!=", "LIKE_START", "LIKE_END"},
				"number": []any{"=", "!=", ">", ">=", "<", "<="},
				"date":   []any{"=", "!=", ">", ">=", "<", "<="},
			},
		},
		"cell_fields": fields, "labels": labels,
	})
}

func labelTexts(labels map[string]any) object {
	out := object{}
	for value, label := range labels {
		if isScalar(label) {
			out[value] = scalarText(label)
		}
	}
	return out
}

// filtersURL says the filters of a link in words, in the order of the link.
func (p *Ptah) filtersURL(r *web.Request) *web.Response {
	e, err := p.open(r, false)
	if err != nil {
		return web.Fail(err)
	}
	if err := e.apply(r, object{"f": requestQuery(r)["f"]}); err != nil {
		return web.Fail(err)
	}
	data := []any{}
	for _, field := range queryOrder(r.URL.RawQuery, "f") {
		spec, ok := e.linkFilters[field]
		if !ok {
			continue
		}
		items, many := at(spec, "val").([]any)
		if !many {
			items = []any{at(spec, "val")}
		}
		c, label, op := e.cfg.find(field), field, textAt(spec, "op")
		if c != nil {
			label = c.label
		}
		data = append(data, object{"field": field, "label": label, "op": op, "value": p.linkFilterText(c, op, items)})
	}
	title, _ := e.cfg.raw["urlFiltersTitle"].(string)
	return respond(object{"data": data, "title": orNil(strings.TrimSpace(title))})
}

// filterByCell filters by the value of a cell. The value comes from the record,
// not from the client.
func (p *Ptah) filterByCell(r *web.Request) *web.Response {
	input := requestBody(r)
	field, _ := input["field"].(string)
	row := input["row"]
	if _, number := intOf(row); field == "" || !number && (scalarText(row) == "" || isBool(row)) {
		return unprocessable(object{"ok": false, "errors": object{"field": "required", "row": "required"}})
	}
	e, err := p.open(r, false)
	if err != nil {
		return web.Fail(err)
	}
	if err := e.apply(r, asMap(input["state"])); err != nil {
		return web.Fail(err)
	}
	// The filter of the column itself is the one being replaced.
	delete(e.filters, field)
	delete(e.operators, field)
	delete(e.dateRanges, field+"_start")
	delete(e.dateRanges, field+"_end")
	ok, err := e.filterCell(r, scalarText(row), field)
	if err != nil {
		return web.Fail(err)
	}
	if !ok {
		return unprocessable(object{"ok": false, "state": nil})
	}
	now := e.state()
	return respond(object{"ok": true, "state": object{
		"filters": now["filters"], "operators": now["operators"], "date_ranges": now["date_ranges"], "date_operators": now["date_operators"],
	}})
}

func (e *engine) filterCell(r *web.Request, id, field string) (bool, error) {
	c := e.cfg.find(field)
	if c == nil || !e.filterable(field) || !c.filterable || !c.real && c.text("colsSource") == "" {
		return false, nil
	}
	q, err := e.listingQuery(r)
	if err != nil {
		return false, err
	}
	q.where = append(q.where, compareText(e.name("id"), e.idKind(), "=", id))
	record, err := firstRecord(r, q.fragment(1, 0))
	if record == nil || err != nil {
		return false, err
	}
	e.touch(field, field+"_start", field+"_end")
	value := record[field]
	equals := func(text string) { e.filters[field], e.operators[field] = text, "=" }
	switch {
	case value == nil, value == "":
		e.operators[field] = "IS NULL"
	case c.kind == "date", c.kind == "datetime", c.kind == "datetime-local":
		at, ok := parseDateTime(scalarText(value))
		if !ok {
			return false, nil
		}
		day := at.Format("2006-01-02")
		e.dateRanges[field+"_start"], e.dateRanges[field+"_end"] = day, day
	case c.kind == "select":
		equals(phpString(value))
	case c.cents() && isNumeric(value):
		equals(fromCents(int64(floatOf(value))))
	case isScalar(value):
		equals(scalarText(value))
	default:
		return false, nil
	}
	e.linkFilters, e.page = map[string]any{}, 1
	return true, nil
}

// filterLabels saves the labels of the values chosen in a searchdropdown
// filter: the state only has their ids.
func (p *Ptah) filterLabels(r *web.Request) *web.Response {
	input := requestBody(r)
	labels, valid := input["labels"].(map[string]any)
	if _, sent := input["labels"]; sent && !valid {
		return unprocessable(object{"ok": false, "errors": object{"labels": "invalid"}})
	}
	e, err := p.open(r, true)
	if err != nil {
		return web.Fail(err)
	}
	multiple := map[string]bool{}
	columns, _ := e.filterDefinitions()
	for _, f := range columns {
		if f["kind"] == "searchdropdown" {
			multiple[f["field"].(string)] = f["multiple"].(bool)
		}
	}
	short := func(text string) bool { return utf8.RuneCountInString(text) <= 255 }
	errors := object{}
	for field, label := range labels {
		many, known := multiple[field]
		ok := label == nil || isScalar(label) && short(scalarText(label))
		switch x := label.(type) {
		case []any:
			ok = len(x) == 0
		case map[string]any:
			ok = many && len(x) <= filterListMax
			for value, text := range x {
				ok = ok && isScalar(text) && short(scalarText(text)) && short(value)
			}
		}
		if !known {
			errors[field] = "unknown"
		} else if !ok {
			errors[field] = "invalid"
		}
	}
	if len(errors) > 0 {
		return unprocessable(object{"ok": false, "errors": errors})
	}
	if truthyFilter(input["replace"]) {
		e.filterLabels = map[string]any{}
	}
	for field, label := range labels {
		if many := asMap(label); len(many) > 0 {
			e.filterLabels[field] = labelTexts(many)
		} else if text := scalarText(label); text != "" {
			e.filterLabels[field] = text
		} else {
			delete(e.filterLabels, field)
		}
	}
	e.remember = true
	if err := e.apply(r, asMap(input["state"])); err != nil {
		return web.Fail(err)
	}
	shown := object{}
	for field, label := range e.filterLabels {
		if _, known := multiple[field]; known {
			shown[field] = label
		}
	}
	return respond(object{"ok": true, "labels": shown})
}
