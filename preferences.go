package ptah

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"go.laravel.com/date"
)

// The preferences of a screen per person, in user_preferences, in the 2.3.0
// format ptah PHP reads and writes. Screens of one table share them.
const preferencesVersion = "2.3.0"

// Each company has its own.
func (p *Ptah) preferencesKey(table string, company int64) string {
	if company > 0 {
		return "crud." + table + "@company:" + strconv.FormatInt(company, 10)
	}
	return "crud." + table
}

// loadPreferences also returns the names of the saved filters, in order.
func loadPreferences(ctx context.Context, user, key string) (blob map[string]any, data []byte, err error) {
	id, ok := userKey(user)
	if !ok {
		return nil, nil, nil
	}
	record, err := firstRecord(ctx, frag(`select value::text as value from user_preferences where user_id = ? and key = ?`, id, key))
	if err != nil || record == nil {
		return nil, nil, err
	}
	data = []byte(scalarText(record["value"]))
	value, _ := decodeJSON(data)
	if text, ok := value.(string); ok {
		// Another version stored the document as a JSON string.
		data = []byte(text)
		value, _ = decodeJSON(data)
	}
	return asMap(value), data, nil
}

func userKey(user string) (int64, bool) {
	id, err := strconv.ParseInt(user, 10, 64)
	return id, err == nil
}

func storePreferences(ctx context.Context, user, key string, blob any) error {
	id, ok := userKey(user)
	if !ok {
		return nil
	}
	_, err := execute(ctx, frag(`insert into user_preferences (user_id, key, value, "group", created_at, updated_at)
		values (?, ?, ?::json, 'crud', current_timestamp, current_timestamp)
		on conflict (user_id, key) do update set value = excluded.value, "group" = excluded."group", updated_at = excluded.updated_at`,
		id, key, string(encodeJSON(blob))))
	return err
}

func olderThan(stored, version string) bool {
	parse := func(text string) []int {
		var out []int
		for part := range strings.SplitSeq(text, ".") {
			n, _ := strconv.Atoi(part)
			out = append(out, n)
		}
		return out
	}
	return slices.Compare(parse(stored), parse(version)) < 0
}

func objectAt(v any, key string) map[string]any {
	if m := asMap(asMap(v)[key]); m != nil {
		return m
	}
	return map[string]any{}
}

func stringsAt(v any, key string) []string {
	var out []string
	for _, item := range asList(asMap(v)[key]) {
		if text, ok := item.(string); ok {
			out = append(out, text)
		}
	}
	return out
}

func (e *engine) readPreferences(blob map[string]any, data []byte) {
	sort, direction := e.defaultSort()
	if len(blob) == 0 {
		e.viewDensity = "global"
		if !phpEmpty(at(e.cfg.raw, "uiPreferences", "compactMode")) {
			e.viewDensity = "compact"
		}
		e.perPage, e.sort, e.direction = e.cfg.perPage, sort, direction
		e.quickDateColumn = e.configuredQuickColumn()
		return
	}
	table := blob["table"]
	e.sort = sort
	if wanted := textAt(table, "orderBy"); wanted == "id" || wanted != "" && e.sortAllowed(wanted) {
		e.sort = wanted
	}
	e.direction = direction
	if wanted := textAt(table, "direction"); wanted != "" {
		e.direction = directionOf(wanted)
	}
	e.perPage = int64(floatAt(asMap(table), "perPage", 25))
	e.page = max(1, int64(floatAt(asMap(table), "currentPage", 1)))
	e.actionsCollapsed = !phpEmpty(at(blob, "ui", "actionsCollapsed"))
	e.chartsHidden = !phpEmpty(at(blob, "ui", "chartsHidden"))
	e.columnOrder = stringsAt(blob, "columnOrder")
	e.columnWidths = objectAt(blob, "columnWidths")
	e.columns = objectAt(blob, "columns")

	version := textOr(blob, "_version", "0")
	e.viewMode = firstFilled(textAt(blob, "viewMode"), "table")
	if e.viewMode == "table" && olderThan(version, "2.2.0") {
		e.viewMode = "auto"
	}
	e.viewDensity = firstFilled(textAt(blob, "viewDensity"), "global")
	if e.viewDensity == "comfortable" && olderThan(version, "2.3.0") {
		e.viewDensity = "global"
	}

	filters := blob["filters"]
	e.filters, e.operators = objectAt(filters, "lastUsed"), objectAt(filters, "operators")
	e.dateRanges, e.dateOperators = objectAt(filters, "dateRanges"), objectAt(filters, "dateRangeOperators")
	e.savedFilters = ordered{keys: keysAt(data, "filters", "saved"), values: objectAt(filters, "saved")}
	for _, group := range []string{"lastUsed", "operators", "dateRanges"} {
		e.touch(keysAt(data, "filters", group)...)
	}
	e.quickDate = textAt(filters, "quickDate")
	e.quickDateColumn = firstFilled(textAt(filters, "quickDateColumn"), e.configuredQuickColumn())
	e.search = textAt(filters, "search")
	e.filterLabels = objectAt(filters, "sdFilterLabels")
	e.advanced = nil
	if !phpEmpty(at(blob, "advancedSearch", "active")) {
		e.advanced = asList(at(blob, "advancedSearch", "fields"))
	}
	e.searchHistory = stringsAt(blob, "searchHistory")
}

// savePreferences writes when the request asked to be remembered.
func (e *engine) savePreferences(ctx context.Context) error {
	if !e.remember {
		return nil
	}
	var company any
	if e.company != 0 {
		company = e.company
	}
	ui := object{"actionsCollapsed": e.actionsCollapsed}
	if e.chartsHidden {
		ui["chartsHidden"] = true
	}
	return storePreferences(ctx, e.user, e.preferencesKey, object{
		"_version": preferencesVersion, "_lastModified": date.Now(ctx).UTC().Format("2006-01-02T15:04:05-07:00"), "company": company,
		"table": object{"orderBy": e.sort, "direction": e.direction, "perPage": e.perPage, "columns": e.columnOrder, "currentPage": e.page},
		"filters": object{
			"lastUsed": e.inOrder(withoutEmpty(e.filters)), "operators": e.inOrder(e.operators), "dateRanges": e.inOrder(withoutEmpty(e.dateRanges)),
			"dateRangeOperators": e.dateOperators, "saved": e.savedFilters, "customFilter": []any{}, "quickDate": e.quickDate,
			"quickDateColumn": e.quickDateColumn, "search": e.search, "sdFilterLabels": e.filterLabels,
		},
		"columns": e.columns, "columnWidths": e.columnWidths, "columnOrder": e.columnOrder, "viewMode": e.viewMode,
		"viewDensity": e.viewDensity, "searchHistory": e.searchHistory, "ui": ui,
		"advancedSearch": object{"active": len(e.advanced) > 0, "fields": append([]any{}, e.advanced...)}, "export": nil,
	})
}

// withoutEmpty is array_filter: it drops null, false, 0, "", "0", and [].
func withoutEmpty(m map[string]any) map[string]any {
	out := map[string]any{}
	for key, value := range m {
		if !phpEmpty(value) {
			out[key] = value
		}
	}
	return out
}

// preferences only names columns this person can see.
func (e *engine) preferences() object {
	// The menu of columns follows the order of these keys.
	var columns ordered
	for _, c := range e.cfg.cols {
		if visible, ok := e.columns[c.field]; ok && e.known(c.field) {
			columns.set(c.field, !phpEmpty(visible))
		}
	}
	widths, order := object{}, []any{}
	for field, width := range e.columnWidths {
		if e.known(field) {
			widths[field] = width
		}
	}
	for _, field := range e.columnOrder {
		if e.known(field) {
			order = append(order, field)
		}
	}
	out := object{
		"columns": columns, "column_order": order, "column_widths": widths, "view_mode": e.viewMode, "view_density": e.viewDensity,
		"actions_collapsed": e.actionsCollapsed, "saved_filters": e.savedFilters, "search_history": e.searchHistory,
	}
	if len(e.charts) > 0 {
		out["charts_hidden"] = e.chartsHidden
	}
	return out
}

// changePreferences changes only the keys sent.
func (e *engine) changePreferences(ctx context.Context, input map[string]any) error {
	e.remember = true
	exists := func(field string) bool { _, ok := e.columns[field]; return ok }
	for field, visible := range asMap(input["columns"]) {
		if exists(field) {
			e.columns[field] = truthyFilter(visible)
		}
	}
	if _, ok := input["column_order"].([]any); ok {
		e.columnOrder = slices.DeleteFunc(stringsAt(input, "column_order"), func(f string) bool { return !exists(f) })
	}
	for field, width := range asMap(input["column_widths"]) {
		if exists(field) && isNumeric(width) {
			e.columnWidths[field] = max(int64(floatOf(width)), 60)
		}
	}
	if v := textAt(input, "view_density"); slices.Contains([]string{"global", "compact", "comfortable", "spacious"}, v) {
		e.viewDensity = v
	}
	if v := textAt(input, "view_mode"); slices.Contains([]string{"auto", "table", "cards"}, v) || v == "kanban" && e.kanbanEnabled() || v == "calendar" && e.calendarEnabled() {
		e.viewMode = v
	}
	if collapsed, ok := input["actions_collapsed"].(bool); ok {
		e.actionsCollapsed = collapsed
	}
	if hidden, ok := input["charts_hidden"].(bool); ok {
		e.chartsHidden = hidden
	}
	if input["clear_search_history"] == true {
		e.searchHistory = nil
	}
	return e.savePreferences(ctx)
}

// columnList is what the person may show or hide, in their order.
func (e *engine) columnList() []any {
	labels := map[string]string{}
	order := slices.Clone(e.columnOrder)
	for _, c := range e.cfg.cols {
		if _, seen := labels[c.field]; !seen && e.known(c.field) && c.field != "id" {
			labels[c.field] = c.label
			if !slices.Contains(order, c.field) {
				order = append(order, c.field)
			}
		}
	}
	out := []any{}
	for _, field := range order {
		if label, ok := labels[field]; ok {
			out = append(out, object{"field": field, "label": label, "visible": !phpEmpty(e.columns[field])})
		}
	}
	return out
}

// restoreColumns goes back to the default; with a field, only its width does.
func (e *engine) restoreColumns(ctx context.Context, field string) error {
	e.remember = true
	if field != "" {
		delete(e.columnWidths, field)
		return e.savePreferences(ctx)
	}
	e.columnOrder, e.columnWidths = nil, map[string]any{}
	for name := range e.columns {
		e.columns[name] = true
	}
	return e.savePreferences(ctx)
}
