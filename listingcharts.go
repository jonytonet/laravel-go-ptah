package ptah

import (
	"cmp"
	"context"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/config"
	"go.laravel.com/web"
)

// Charts over the listing, with the keys of the widgets of the dashboard:
//
//	"charts": [
//		{"key": "month", "type": "trend", "label": "Revenue", "aggregate": "sum", "field": "total",
//			"format": "money", "date_field": "issued_at", "group": "month", "days": 365},
//		{"key": "status", "type": "breakdown", "label": "By status", "group_by": "status"}
//	]
//
// They count the records of the listing. A bar a person chose is one more
// filter of it, and of the other charts; its own chart keeps all of its bars,
// so that another can be chosen.

type listingChart struct {
	key    string
	style  string
	widget Widget
	// name and kind are the column a bar filters by: the date, or the group.
	name, kind string
	// relation is where the group is when it is a column of a belongsTo.
	relation *hop
	cents    bool
}

var (
	chartTypes = []string{"trend", "breakdown"}
	// chartStyles is how each type can be drawn; the first is the default.
	chartStyles     = map[string][]string{"trend": {"bar", "line", "area"}, "breakdown": {"bar", "donut"}}
	chartAggregates = []string{"count", "sum", "avg"}
	chartGroups     = []string{"day", "week", "month"}
	chartFormats    = []string{"number", "money", "percent"}
	chartColors     = []string{"primary", "success", "danger", "warn"}
	// chartOptions are the options of a line, in the order it writes them.
	chartOptions = []string{"type", "style", "label", "aggregate", "field", "format", "date_field", "group", "days", "group_by", "limit", "color", "labels"}
	moment       = regexp.MustCompile(`^(\d{4})-(\d\d)-(\d\d)(?:[ T](\d\d:\d\d)(:\d\d)(?:\.(\d+))?(?:Z|[+-]\d\d(?::?\d\d)?)?)?$`)
	allDigits    = regexp.MustCompile(`^\d{1,9}$`)
)

// chartLabels are the names a chart gives to its values. A list names 0, 1, ...
func chartLabels(chart any) map[string]string {
	out := map[string]string{}
	add := func(value string, label any) {
		if out[value] = ""; isScalar(label) {
			out[value] = phpString(label)
		}
	}
	switch labels := at(chart, "labels").(type) {
	case map[string]any:
		for value, label := range labels {
			add(value, label)
		}
	case []any:
		for i, label := range labels {
			add(strconv.Itoa(i), label)
		}
	}
	return out
}

// chartProblem is why a chart does not show, or empty.
func chartProblem(item any) string {
	chart, ok := item.(map[string]any)
	if !ok {
		return "it is not an object"
	}
	if key, _ := chart["key"].(string); !tabKey.MatchString(key) {
		return `the key takes letters, digits, "-" and "_"`
	}
	if label, _ := chart["label"].(string); strings.TrimSpace(label) == "" {
		return "it has no label"
	}
	kind, _ := chart["type"].(string)
	if !slices.Contains(chartTypes, kind) {
		return "the type is not one of " + strings.Join(chartTypes, ", ")
	}
	style, _ := chart["style"].(string)
	if known := chartStyles[kind]; chart["style"] != nil && !slices.Contains(known, style) {
		return "the style of a " + kind + " is not one of " + strings.Join(known, ", ")
	}
	if style == "donut" && chart["aggregate"] == "avg" {
		return "a donut takes count or sum: averages do not add up to a whole"
	}
	for _, x := range []struct {
		name  string
		known []string
	}{{"aggregate", chartAggregates}, {"group", chartGroups}, {"format", chartFormats}, {"color", chartColors}} {
		if text, _ := chart[x.name].(string); chart[x.name] != nil && !slices.Contains(x.known, text) {
			return "the " + x.name + " is not one of " + strings.Join(x.known, ", ")
		}
	}
	for _, x := range []struct {
		name string
		most int
	}{{"days", 366}, {"limit", 20}} {
		if v := chart[x.name]; v != nil && (!isNumeric(v) || floatOf(v) < 1 || floatOf(v) > float64(x.most)) {
			return x.name + " goes from 1 to " + strconv.Itoa(x.most)
		}
	}
	switch chart["labels"].(type) {
	case nil, []any, map[string]any:
	default:
		return "labels is not an object"
	}
	valid := func(name, fallback string) bool {
		text, isText := chart[name].(string)
		if chart[name] == nil {
			text, isText = fallback, true
		}
		return isText && isPlain(text)
	}
	if aggregate := textOr(chart, "aggregate", "count"); aggregate != "count" && !valid("field", "") {
		return aggregate + " needs a valid field"
	}
	if kind == "trend" {
		if !valid("date_field", "created_at") {
			return "the date_field is not valid"
		}
		return ""
	}
	group, _ := chart["group_by"].(string)
	parts := strings.Split(group, ".")
	if len(parts) > 2 || slices.ContainsFunc(parts, func(part string) bool { return !isPlain(part) }) {
		return "a breakdown needs a valid group_by"
	}
	return ""
}

func checkCharts(charts any) *configError { return checkKeyed(charts, "Chart", "charts", chartProblem) }

// readCharts keeps the charts this person may see. One over a column they may
// not read, or that the database does not have, is left out.
func (e *engine) readCharts(ctx context.Context) error {
	e.charts = nil
	for _, item := range asList(e.cfg.raw["charts"]) {
		if chartProblem(item) != "" || slices.ContainsFunc(e.charts, func(c listingChart) bool { return c.key == textAt(item, "key") }) {
			continue
		}
		chart, err := e.readChart(ctx, asMap(item))
		if err != nil {
			return err
		}
		if chart != nil {
			e.charts = append(e.charts, *chart)
		}
	}
	return nil
}

func (e *engine) readChart(ctx context.Context, raw map[string]any) (*listingChart, error) {
	c := &listingChart{key: textAt(raw, "key"), style: textOr(raw, "style", "bar"), widget: Widget{
		Type: textAt(raw, "type"), Label: strings.TrimSpace(textAt(raw, "label")), Aggregate: textAt(raw, "aggregate"),
		Format: textAt(raw, "format"), Color: textAt(raw, "color"), Group: textAt(raw, "group"),
		Days: int(floatOf(raw["days"])), Limit: int(floatOf(raw["limit"])),
	}}
	column := func(field string) (name, kind string, err error) {
		if e.hidden(field) {
			return "", "", nil
		}
		source := field
		if found := e.cfg.find(field); found != nil {
			source = firstFilled(found.text("colsSource"), field)
		}
		return e.scope.column(ctx, source)
	}
	var err error
	if firstFilled(c.widget.Aggregate, "count") != "count" {
		field, kind := textAt(raw, "field"), ""
		if c.widget.Field, kind, err = column(field); kind == "" || err != nil {
			return nil, err
		}
		found := e.cfg.find(field)
		c.cents = found != nil && found.cents()
	}
	if c.widget.Type == "trend" {
		c.name, c.kind, err = column(textOr(raw, "date_field", "created_at"))
		c.widget.DateField = c.name
	} else if err = e.readGroup(ctx, c, raw, column); err == nil && c.kind != "" {
		c.widget.Labels = e.valueNames(raw, c)
	}
	if c.kind == "" || err != nil {
		return nil, err
	}
	return c, nil
}

// readGroup leaves the kind empty when the group is not for this person.
func (e *engine) readGroup(ctx context.Context, c *listingChart, raw map[string]any, column func(string) (string, string, error)) (err error) {
	path := textAt(raw, "group_by")
	relation, field, nested := strings.Cut(path, ".")
	if !nested {
		c.name, c.kind, err = column(path)
		return err
	}
	hops, err := e.scope.catalog.resolvePath(ctx, e.cfg.table, relation, e.scope.relations)
	if err != nil || hops == nil || !hops[0].belongsTo {
		return err
	}
	h := hops[0]
	if e.cfg.isHidden(h.parentKey) || slices.Contains(alwaysHidden, field) || slices.Contains(e.app.screens.hiddenColumns(h.table), field) {
		return nil
	}
	for _, denied := range e.cfg.denied {
		if denied == path || denied == h.parentKey || textAt(columnRaw(e.cfg.find(denied)), "colsRelacao") == relation {
			return nil
		}
	}
	c.relation, c.name = &h, field
	c.kind, err = e.scope.catalog.columnType(ctx, h.table, field)
	return err
}

func columnRaw(c *column) map[string]any {
	if c == nil {
		return nil
	}
	return c.raw
}

// valueNames are the labels of the chart, then the options of the column, and
// yes and no in one that is true or false.
func (e *engine) valueNames(raw map[string]any, c *listingChart) map[string]string {
	names := chartLabels(raw)
	add := func(value, label string) {
		if _, named := names[value]; !named {
			names[value] = label
		}
	}
	found := e.cfg.find(textAt(raw, "group_by"))
	if found != nil {
		for _, o := range found.options {
			add(o.value, o.label)
		}
	}
	if found != nil && found.kind == "boolean" || c.relation == nil && c.kind == "boolean" {
		add("1", e.app.t("bool_yes"))
		add("0", e.app.t("bool_no"))
	}
	return names
}

// setCharts keeps the bars that are of a chart of this person.
func (e *engine) setCharts(chosen map[string]any) {
	e.chartFilters = map[string]string{}
	for i := range e.charts {
		c := &e.charts[i]
		value, ok := chosen[c.key].(string)
		if !ok {
			continue
		}
		if c.widget.Type == "trend" {
			_, err := time.Parse("="+time.DateOnly, value)
			ok = err == nil
		} else {
			ok = value == "null" || strings.HasPrefix(value, "=") && len(value) <= 1000
		}
		if ok {
			e.chartFilters[c.key] = value
		}
	}
	e.page = 1
}

// chartConditions are the bars that are on.
func (e *engine) chartConditions() []fragment {
	var out []fragment
	for i := range e.charts {
		c := &e.charts[i]
		if value, on := e.chartFilters[c.key]; on && c.key != e.withoutChart {
			out = append(out, c.condition(e.cfg.table, value))
		}
	}
	return out
}

func (c *listingChart) condition(table, value string) fragment {
	raw := strings.TrimPrefix(value, "=")
	if c.widget.Type == "trend" {
		from, _ := time.Parse(time.DateOnly, raw)
		to := from.AddDate(0, 0, 1)
		switch c.widget.Group {
		case "week":
			to = from.AddDate(0, 0, 7)
		case "month":
			to = from.AddDate(0, 1, 0)
		}
		name := quote(c.name)
		return allOf(compare(name, c.kind, ">=", timeOperand(c.kind, from)), compare(name, c.kind, "<", timeOperand(c.kind, to)))
	}
	matches := func(name string) fragment {
		if value == "null" {
			return frag(name + " is null")
		}
		return compareText(name, c.kind, "=", raw)
	}
	if c.relation == nil {
		return matches(quote(c.name))
	}
	// The record of the relation, as the bar counts it: by a join.
	name, h := quote("ptah_cf."+c.name), c.relation
	exists := "exists (select 1 from " + quote(h.table) + ` as "ptah_cf" where ` + quote("ptah_cf."+h.key) + " = " + quote(table+"."+h.parentKey) + " and "
	if value == "null" {
		return frag("not " + exists + name + " is not null)")
	}
	same := matches(name)
	return frag(exists+same.sql+")", same.args...)
}

// chartSource is the listing without the bar of the chart itself.
func (e *engine) chartSource(ctx context.Context, c *listingChart) (*widgetSource, error) {
	e.withoutChart = c.key
	q, err := e.listingQuery(ctx)
	e.withoutChart = ""
	if err != nil {
		return nil, err
	}
	s := &widgetSource{table: e.cfg.table, from: q.from, catalog: e.scope.catalog, where: q.where, listing: true, cents: c.cents}
	if q.distinct {
		// One row per record: a join may bring the same one twice.
		q.columns = []string{e.name("id") + " as ptah_id"}
		rows := q.fragment(0, 0)
		s.where = []fragment{frag(e.name("id")+" in (select ptah_id from ("+rows.sql+") as ptah_rows)", rows.args...)}
	} else if len(q.joins) > 0 {
		s.from += " " + strings.Join(q.joins, " ")
	}
	if h := c.relation; h != nil {
		s.from += " left join " + quote(h.table) + ` as "ptah_bd" on ` + quote("ptah_bd."+h.key) + " = " + e.name(h.parentKey)
		s.group = quote("ptah_bd." + c.name)
	} else if c.widget.Type == "breakdown" {
		s.group = quote(c.name)
	}
	return s, nil
}

func (e *engine) chartData(ctx context.Context, c *listingChart, debug bool) object {
	s, err := e.chartSource(ctx, c)
	var data object
	if err == nil {
		if c.widget.Type == "trend" {
			data, err = e.app.trendOf(ctx, s, &c.widget, today(ctx))
		} else {
			data, err = e.app.breakdownOf(ctx, s, &c.widget)
		}
	}
	out := object{"key": c.key, "type": c.widget.Type, "style": c.style, "label": c.widget.Label, "color": firstFilled(c.widget.Color, "primary"), "error": nil, "selected": nil}
	if err != nil {
		slog.WarnContext(ctx, "ptah: a chart of a listing failed", "screen", e.screen.key, "chart", c.key, "error", err)
		message := e.app.t("dashboard_widget_error")
		if debug {
			message += " (" + err.Error() + ")"
		}
		out["error"] = message
	}
	if value, on := e.chartFilters[c.key]; on {
		out["selected"] = object{"value": value, "label": c.valueLabel(e.app, value)}
	}
	return merged(data, out)
}

func (c *listingChart) valueLabel(p *Ptah, value string) string {
	raw := strings.TrimPrefix(value, "=")
	if c.widget.Type == "trend" {
		day, _ := time.Parse(time.DateOnly, raw)
		if c.widget.Group == "month" {
			return day.Format("01/2006")
		}
		return day.Format("02/01")
	}
	if value == "null" || raw == "" {
		return p.t("dashboard_no_value")
	}
	if label, named := c.widget.Labels[raw]; named {
		return label
	}
	_, label := momentOf(raw)
	return label
}

// momentOf reads a date, or a date and time, as each database writes it: the
// value a filter takes, and how a person reads it. Any other text is both.
func momentOf(text string) (value, label string) {
	m := moment.FindStringSubmatch(text)
	if m == nil {
		return text, text
	}
	label = m[3] + "/" + m[2] + "/" + m[1]
	if m[4] == "" {
		return text, label
	}
	value = m[1] + "-" + m[2] + "-" + m[3] + " " + m[4] + m[5]
	if fraction := strings.TrimRight(m[6], "0"); fraction != "" {
		value += "." + fraction
	}
	return value, label + " " + m[4]
}

func (e *engine) chartSchema() []any {
	var out []any
	for _, c := range e.charts {
		out = append(out, object{"key": c.key, "type": c.widget.Type, "style": c.style, "label": c.widget.Label})
	}
	return out
}

func (p *Ptah) showCharts(r *web.Request) *web.Response {
	e, err := p.open(r, false)
	if err != nil {
		return web.Fail(err)
	}
	if len(e.charts) == 0 {
		return web.Fail(notFound())
	}
	if err := e.apply(r, requestQuery(r)); err != nil {
		return web.Fail(err)
	}
	data := []any{}
	for i := range e.charts {
		data = append(data, e.chartData(r, &e.charts[i], config.From(r).App.Debug))
	}
	return respond(object{"data": data})
}

// parseChart reads a chart as --chart and a line of the editor write it:
//
//	month:type=trend:label=Revenue:aggregate=sum:field=total:format=money:group=month:days=365
//	status:type=breakdown:label=By status:group_by=status:labels=open=Open;paid=Paid
func parseChart(line string) map[string]any {
	parts := splitOptions(line, chartOptions)
	key := strings.TrimSpace(parts[0])
	chart := map[string]any{"key": key, "label": titleCase(strings.NewReplacer("_", " ", "-", " ").Replace(key))}
	for _, part := range parts[1:] {
		name, value, _ := strings.Cut(part, "=")
		value = strings.TrimSpace(value)
		switch {
		case value == "":
		case (name == "days" || name == "limit") && allDigits.MatchString(value):
			chart[name] = floatOf(value)
		case name == "labels":
			labels := map[string]any{}
			for _, pair := range strings.Split(value, ";") {
				value, label, _ := strings.Cut(pair, "=")
				if value, label = strings.TrimSpace(value), strings.TrimSpace(label); value != "" && label != "" {
					labels[value] = label
				}
			}
			chart[name] = labels
		default:
			chart[name] = value
		}
	}
	return chart
}

func chartLine(chart map[string]any) string {
	line := ""
	if isScalar(chart["key"]) {
		line = phpString(chart["key"])
	}
	for _, name := range chartOptions {
		value := ""
		if name == "labels" {
			labels := chartLabels(chart)
			var pairs []string
			for _, value := range slices.SortedFunc(maps.Keys(labels), byNumber) {
				pairs = append(pairs, value+"="+labels[value])
			}
			value = strings.Join(pairs, ";")
		} else if isScalar(chart[name]) {
			value = phpString(chart[name])
		}
		if value != "" {
			line += ":" + name + "=" + value
		}
	}
	return line
}

// byNumber puts 2 before 10.
func byNumber(a, b string) int {
	return cmp.Or(cmp.Compare(floatOf(a), floatOf(b)), cmp.Compare(a, b))
}

// chartsText is what the editor shows, one chart per line.
func chartsText(charts any) string {
	var lines []string
	for _, item := range asList(charts) {
		if chart, ok := item.(map[string]any); ok {
			lines = append(lines, chartLine(chart))
		}
	}
	return strings.Join(lines, "\n")
}

func parseCharts(text string) []any {
	out := []any{}
	for _, line := range lineBreak.Split(text, -1) {
		if strings.TrimSpace(line) != "" {
			out = append(out, parseChart(line))
		}
	}
	return out
}
