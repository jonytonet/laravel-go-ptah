package ptah

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/date"
)

// Tabs over the listing, each with its number of records:
//
//	"tabs": [{"key": "late", "label": "Late", "color": "danger",
//		"filters": [{"field": "due", "operator": "<", "value": "{today}"}]}]
//
// The active tab is one more filter of the listing, so the totals, boards, and
// exports follow it. The numbers come from that same query without the tab.

type listingTab struct {
	key, label, icon, color string
	filters                 []tabFilter
}

type tabFilter struct {
	field, op string
	values    []string
	// name and kind are the column in the database.
	name, kind string
}

var (
	tabOperators = []string{"=", "!=", ">", ">=", "<", "<=", "IN", "NOT IN", "IS NULL", "IS NOT NULL"}
	tabColors    = []string{"primary", "success", "danger", "warning"}
	tabKey       = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`)
	tabCondition = regexp.MustCompile(`(?is)^(\w+)(?:\s+(IS NOT NULL|IS NULL|NOT IN|IN)\b|\s*(!=|>=|<=|=|>|<))\s*(.*)$`)
	tabDay       = regexp.MustCompile(`^\{today(?:([+-])(\d{1,4}))?\}$`)
	lineBreak    = regexp.MustCompile(`\r\n|\r|\n`)
)

func tabOperator(f map[string]any) string {
	if f["operator"] == nil {
		return "="
	}
	op, _ := f["operator"].(string)
	return strings.ToUpper(strings.TrimSpace(op))
}

// tabValues has one value, or the list of IN and NOT IN, also written a,b.
func tabValues(f map[string]any) []string {
	op, value := tabOperator(f), f["value"]
	if strings.HasPrefix(op, "IS ") {
		return nil
	}
	if op != "IN" && op != "NOT IN" {
		if text := boolText(value); isScalar(value) && text != "" {
			return []string{text}
		}
		return nil
	}
	items, isList := value.([]any)
	if !isList && isScalar(value) {
		for _, part := range strings.Split(boolText(value), ",") {
			items = append(items, part)
		}
	}
	var out []string
	for _, item := range items {
		if text := strings.TrimSpace(boolText(item)); isScalar(item) && text != "" {
			out = append(out, text)
		}
	}
	return out
}

func boolText(value any) string {
	if on, ok := value.(bool); ok {
		return strconv.FormatBool(on)
	}
	return scalarText(value)
}

// tabProblem is why a tab does not show, or empty. A tab wrong in any part is
// left out whole: with one filter less it would list more than its name says.
func tabProblem(item any) string {
	tab, ok := item.(map[string]any)
	if !ok {
		return "it is not an object"
	}
	if key, _ := tab["key"].(string); !tabKey.MatchString(key) {
		return `the key takes letters, digits, "-" and "_"`
	}
	if label, _ := tab["label"].(string); strings.TrimSpace(label) == "" {
		return "it has no label"
	}
	filters := asList(tab["filters"])
	if len(filters) == 0 {
		return "it has no filters"
	}
	for _, item := range filters {
		f, _ := item.(map[string]any)
		field, _ := f["field"].(string)
		if !isPlain(field) {
			return "a filter has no valid field"
		}
		op := tabOperator(f)
		if !slices.Contains(tabOperators, op) {
			return `the operator of "` + field + `" is not one of ` + strings.Join(tabOperators, ", ")
		}
		if !strings.HasPrefix(op, "IS ") && len(tabValues(f)) == 0 {
			return `the filter of "` + field + `" has no value`
		}
	}
	return ""
}

// checkTabs refuses a config with a tab that would not show.
func checkTabs(tabs any) *configError { return checkKeyed(tabs, "Tab", "tabs", tabProblem) }

// checkKeyed asks problemOf about each item, and refuses a repeated key.
func checkKeyed(items any, what, section string, problemOf func(any) string) *configError {
	var keys []string
	for i, item := range asList(items) {
		key, _ := at(item, "key").(string)
		problem := problemOf(item)
		if problem == "" && slices.Contains(keys, key) {
			problem = "another " + strings.ToLower(what) + " has the same key"
		}
		if problem != "" {
			name := what + " " + strconv.Itoa(i+1)
			if key != "" {
				name += ` "` + key + `"`
			}
			return &configError{message: name + ": " + problem, path: fmt.Sprintf("$.%s[%d]", section, i), section: section, field: section, actual: key}
		}
		keys = append(keys, key)
	}
	return nil
}

// readTabs keeps the tabs this person may see. One over a column they may not
// read is left out: its number would tell about the column.
func (e *engine) readTabs(ctx context.Context) error {
	e.tabs = nil
next:
	for _, item := range asList(e.cfg.raw["tabs"]) {
		if tabProblem(item) != "" || slices.ContainsFunc(e.tabs, func(t listingTab) bool { return t.key == textAt(item, "key") }) {
			continue
		}
		tab := listingTab{key: textAt(item, "key"), label: strings.TrimSpace(textAt(item, "label"))}
		tab.icon, _ = at(item, "icon").(string)
		if color, _ := at(item, "color").(string); slices.Contains(tabColors, color) {
			tab.color = color
		}
		for _, item := range asList(at(item, "filters")) {
			raw := asMap(item)
			f := tabFilter{field: textAt(raw, "field"), op: tabOperator(raw), values: tabValues(raw)}
			source := f.field
			if c := e.cfg.find(f.field); c != nil {
				source = firstFilled(c.text("colsSource"), source)
			}
			var err error
			if f.name, f.kind, err = e.scope.column(ctx, source); err != nil {
				return err
			}
			if f.kind == "" || e.hidden(f.field) {
				continue next
			}
			tab.filters = append(tab.filters, f)
		}
		e.tabs = append(e.tabs, tab)
	}
	return nil
}

// condition compares now: {today}, {today-30}, and {user} are read here.
func (t listingTab) condition(user string, today time.Time) fragment {
	var all []fragment
	for _, f := range t.filters {
		name := quote(f.name)
		values := []any{}
		for _, text := range f.values {
			if text == "{user}" {
				text = user
			} else if day := tabDay.FindStringSubmatch(text); day != nil {
				days, _ := strconv.Atoi(day[2])
				if day[1] == "-" {
					days = -days
				}
				text = today.AddDate(0, 0, days).Format(time.DateOnly)
			}
			if text != "" {
				values = append(values, text)
			}
		}
		switch {
		case f.op == "IS NULL" || f.op == "IS NOT NULL":
			all = append(all, frag(name+" "+strings.ToLower(f.op)))
		case f.op == "IN" || f.op == "NOT IN":
			all = append(all, inList(name, f.kind, values, f.op == "NOT IN"))
		case len(values) == 0:
			// {user} with nobody signed in: no row, never all of them.
			all = append(all, never)
		default:
			all = append(all, compareText(name, f.kind, f.op, scalarText(values[0])))
		}
	}
	return allOf(all...)
}

// selectTab opens a tab; an unknown one is "All".
func (e *engine) selectTab(key string) {
	e.tab, e.page = "", 1
	if slices.ContainsFunc(e.tabs, func(t listingTab) bool { return t.key == key }) {
		e.tab = key
	}
}

func (e *engine) tabSchema() []any {
	var out []any
	for _, tab := range e.tabs {
		var icon any
		if tab.icon != "" {
			icon = iconClass(tab.icon)
		}
		out = append(out, object{"key": tab.key, "label": tab.label, "icon": icon, "color": orNil(tab.color)})
	}
	return out
}

// listingQuery has everything the person filtered, without order or page. The
// listing, its totals, and "select all" share it.
func (e *engine) listingQuery(ctx context.Context) (query, error) {
	q, err := e.filteredQuery(ctx)
	if i := slices.IndexFunc(e.tabs, func(t listingTab) bool { return t.key == e.tab }); i >= 0 && err == nil {
		q.where = append(q.where, e.tabs[i].condition(e.user, date.Now(ctx).UTC()))
	}
	return q, err
}

// tabCounts is how many rows each tab lists, "All" under the empty key.
func (e *engine) tabCounts(ctx context.Context) (map[string]int64, error) {
	if len(e.tabs) == 0 {
		return nil, nil
	}
	q, err := e.filteredQuery(ctx)
	if err != nil {
		return nil, err
	}
	counts := map[string]int64{}
	today := date.Now(ctx).UTC()
	if q.distinct || q.groupBy != "" {
		if counts[""], err = q.count(ctx); err != nil {
			return nil, err
		}
		for _, tab := range e.tabs {
			one := q
			one.where = append(slices.Clone(q.where), tab.condition(e.user, today))
			if counts[tab.key], err = one.count(ctx); err != nil {
				return nil, err
			}
		}
		return counts, nil
	}
	columns := []fragment{frag("count(*) as n")}
	for i, tab := range e.tabs {
		when := tab.condition(e.user, today)
		columns = append(columns, frag("sum(case when "+when.sql+" then 1 else 0 end) as t"+strconv.Itoa(i), when.args...))
	}
	var args []any
	q.columns = nil
	for _, c := range columns {
		q.columns, args = append(q.columns, c.sql), append(args, c.args...)
	}
	sql := q.fragment(0, 0)
	found, err := firstRecord(ctx, frag(sql.sql, append(args, sql.args...)...))
	if err != nil {
		return nil, err
	}
	counts[""], _ = intOf(found["n"])
	for i, tab := range e.tabs {
		counts[tab.key] = intValue(found["t"+strconv.Itoa(i)])
	}
	return counts, nil
}

var tabOptions = []string{"label", "icon", "color", "where"}

// splitOptions cuts key:option=value:option=value where an option begins, so
// a value may have a ":" of its own.
func splitOptions(line string, options []string) []string {
	parts := []string{""}
	for i, piece := range strings.Split(strings.TrimSpace(line), ":") {
		name, _, given := strings.Cut(piece, "=")
		switch {
		case i == 0:
			parts[0] = piece
		case given && slices.Contains(options, name):
			parts = append(parts, piece)
		default:
			parts[len(parts)-1] += ":" + piece
		}
	}
	return parts
}

// parseTab reads a tab as --tab and a line of the editor write it:
//
//	late:label=Late:color=danger:where=due < {today};status IN open,partial
//
// What cannot be read stays as a filter without a field, for tabProblem to
// refuse: never a tab with one condition less.
func parseTab(line string) map[string]any {
	parts := splitOptions(line, tabOptions)
	key := strings.TrimSpace(parts[0])
	tab := map[string]any{"key": key, "label": titleCase(strings.NewReplacer("_", " ", "-", " ").Replace(key)), "filters": []any{}}
	for _, part := range parts[1:] {
		name, value, _ := strings.Cut(part, "=")
		if name != "where" {
			if value = strings.TrimSpace(value); value == "" {
				delete(tab, name)
			} else {
				tab[name] = value
			}
			continue
		}
		for _, text := range strings.Split(value, ";") {
			if text = strings.TrimSpace(text); text == "" {
				continue
			}
			f := map[string]any{"field": ""}
			if m := tabCondition.FindStringSubmatch(text); m != nil {
				op := strings.ToUpper(m[2] + m[3])
				f = map[string]any{"field": m[1], "operator": op}
				if !strings.HasPrefix(op, "IS ") {
					f["value"] = strings.TrimSpace(m[4])
				}
			}
			tab["filters"] = append(tab["filters"].([]any), f)
		}
	}
	return tab
}

func tabLine(tab map[string]any) string {
	line := boolText(tab["key"])
	for _, name := range tabOptions[:3] {
		if text := boolText(tab[name]); isScalar(tab[name]) && text != "" {
			line += ":" + name + "=" + text
		}
	}
	var conditions []string
	for _, item := range asList(tab["filters"]) {
		if f, ok := item.(map[string]any); ok {
			value := ""
			if items, isList := f["value"].([]any); isList {
				var texts []string
				for _, item := range items {
					texts = append(texts, boolText(item))
				}
				value = strings.Join(texts, ",")
			} else if isScalar(f["value"]) {
				value = boolText(f["value"])
			}
			conditions = append(conditions, strings.TrimSpace(textAt(f, "field")+" "+tabOperator(f)+" "+value))
		}
	}
	return line + ":where=" + strings.Join(conditions, ";")
}

// tabsText is what the editor shows, one tab per line.
func tabsText(tabs any) string {
	var lines []string
	for _, item := range asList(tabs) {
		if tab, ok := item.(map[string]any); ok {
			lines = append(lines, tabLine(tab))
		}
	}
	return strings.Join(lines, "\n")
}

func parseTabs(text string) []any {
	out := []any{}
	for _, line := range lineBreak.Split(text, -1) {
		if strings.TrimSpace(line) != "" {
			out = append(out, parseTab(line))
		}
	}
	return out
}
