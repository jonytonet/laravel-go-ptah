package ptah

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/web"
)

// Widget is a card of the dashboard.
type Widget struct {
	// Type is stat, trend, breakdown, or latest. The default is stat.
	Type string `json:"type"`
	// Label is the title.
	Label string `json:"label"`
	// Table is where the numbers come from. Deleted rows never count.
	Table string `json:"table"`
	// Aggregate is count, sum, or avg, over Field. The default is count.
	Aggregate string `json:"aggregate"`
	Field     string `json:"field"`
	// Period is today, week, month, year, or all, over DateField. The defaults
	// are all and created_at.
	Period    string `json:"period"`
	DateField string `json:"date_field"`
	// Format is number, money, or percent.
	Format string `json:"format"`
	// Color is primary, success, danger, or warn.
	Color string `json:"color"`
	// Link is where a click leads.
	Link string `json:"link"`
	// Permission hides the widget from who may not read the object.
	Permission string `json:"permission"`
	// Cache is how long the numbers are kept: one minute by default, and not at
	// all when negative.
	Cache time.Duration `json:"cache"`
	// CompanyField is the company column. The default is company_id.
	CompanyField string `json:"company_field"`
	// Where filters the rows.
	Where []Condition `json:"where"`
	// Group is day, week, or month, and Days how far back a trend goes. The
	// defaults are day and 30.
	Group string `json:"group"`
	Days  int    `json:"days"`
	// GroupBy is the column of a breakdown, or one of a relation, as in
	// category.name. Labels name its values.
	GroupBy string            `json:"group_by"`
	Labels  map[string]string `json:"labels"`
	// Limit is how many groups or rows appear. The default is 5.
	Limit int `json:"limit"`
	// Columns are the columns of latest.
	Columns []string `json:"columns"`
	// Stat answers the number of a stat, in place of Table. It may also answer
	// the color; an empty one keeps Color.
	Stat func(ctx context.Context) (value float64, color string, err error) `json:"-"`
	// Gate hides the widget from who may not read. The screen it receives is
	// empty.
	Gate Gate `json:"-"`
}

// Condition is a filter of a [Widget]: a column, one of = != < <= > >= like in
// not in null not null, and a value.
type Condition struct {
	Column   string `json:"column"`
	Operator string `json:"operator"`
	Value    any    `json:"value"`
}

const defaultDashboard = "dashboard"

// widgetError is a mistake in a widget, in words of whoever wrote it.
type widgetError string

func (e widgetError) Error() string { return string(e) }

func wrongWidget(format string, args ...any) error { return widgetError(fmt.Sprintf(format, args...)) }

// widgetSource is the table of a widget with its filters.
type widgetSource struct {
	table, from string
	catalog     *catalog
	where       []fragment
	// listing is a query of a screen: each bar brings the filter a click sends.
	listing bool
	// cents are sums to divide by 100.
	cents bool
	// group is the column of a breakdown, once known.
	group string
}

// sumOf is the sum of a row of amounts.
func (s *widgetSource) sumOf(row Record) float64 {
	if s.cents {
		return floatOf(row["s"]) / 100
	}
	return floatOf(row["s"])
}

func (s *widgetSource) column(name string) (string, error) {
	if !isSafe(name) {
		return "", wrongWidget("%q is not a valid column name.", name)
	}
	if !strings.Contains(name, ".") {
		name = s.table + "." + name
	}
	return name, nil
}

func (s *widgetSource) kind(ctx context.Context, qualified string) (string, error) {
	table, column, _ := strings.Cut(qualified, ".")
	return s.catalog.columnType(ctx, table, column)
}

func (s *widgetSource) query(columns, rest string, args ...any) fragment {
	where := allOf(append([]fragment{frag("true")}, s.where...)...)
	return frag("select "+columns+" from "+s.from+" where "+where.sql+rest, append(slices.Clone(where.args), args...)...)
}

func (w *Widget) source(ctx context.Context, company int64) (*widgetSource, error) {
	s := &widgetSource{table: w.Table, from: quote(w.Table), catalog: newCatalog("", nil)}
	exists := false
	if isPlain(w.Table) {
		var err error
		if exists, err = s.catalog.hasTable(ctx, w.Table); err != nil {
			return nil, err
		}
	}
	if !exists {
		return nil, wrongWidget("Model %q does not exist.", w.Table)
	}
	if soft, err := s.catalog.has(ctx, s.table, "deleted_at"); err != nil {
		return nil, err
	} else if soft {
		s.where = append(s.where, frag(quote(s.table+".deleted_at")+" is null"))
	}
	if column := firstFilled(w.CompanyField, "company_id"); company > 0 && isPlain(column) {
		if has, err := s.catalog.has(ctx, s.table, column); err != nil {
			return nil, err
		} else if has {
			s.where = append(s.where, frag(quote(s.table+"."+column)+" = ?", company))
		}
	}
	for _, c := range w.Where {
		op := strings.ToLower(strings.TrimSpace(c.Operator))
		if !slices.Contains([]string{"=", "!=", "<>", ">", ">=", "<", "<=", "like", "in", "not in", "null", "not null"}, op) {
			return nil, wrongWidget("Operator %q is not allowed in a widget.", op)
		}
		name, err := s.column(c.Column)
		if err != nil {
			return nil, err
		}
		kind, err := s.kind(ctx, name)
		if err != nil {
			return nil, err
		}
		expr, value := quote(name), roundTrip(c.Value)
		switch op {
		case "null", "not null":
			s.where = append(s.where, frag(expr+" is "+op))
		case "in", "not in":
			items := asList(value)
			if items == nil && value != nil {
				items = []any{value}
			}
			s.where = append(s.where, inList(expr, kind, items, op == "not in"))
		case "like":
			s.where = append(s.where, like(expr, scalarText(value), false))
		default:
			s.where = append(s.where, compareText(expr, kind, op, scalarText(value)))
		}
	}
	return s, nil
}

func (s *widgetSource) between(ctx context.Context, column string, from, to time.Time) error {
	name, err := s.column(column)
	if err != nil {
		return err
	}
	kind, err := s.kind(ctx, name)
	if err != nil {
		return err
	}
	expr := quote(name)
	s.where = append(s.where, compare(expr, kind, ">=", timeOperand(kind, from)), compare(expr, kind, "<=", timeOperand(kind, to.Add(24*time.Hour-time.Second))))
	return nil
}

func (p *Ptah) inPeriod(ctx context.Context, s *widgetSource, w *Widget, today time.Time) error {
	period := firstFilled(w.Period, "all")
	if period == "all" {
		return nil
	}
	from, to, ok := p.quickRange(period, today)
	if !ok || !slices.Contains([]string{"today", "week", "month", "year"}, period) {
		return wrongWidget("Unknown period %q (today, week, month, year, all).", period)
	}
	return s.between(ctx, firstFilled(w.DateField, "created_at"), from, to)
}

// amounts are the count and the sum of the rows.
func (w *Widget) amounts(s *widgetSource) (string, error) {
	switch w.Aggregate {
	case "", "count":
		return "count(*) as n, 0 as s", nil
	case "sum", "avg":
		field, err := s.column(w.Field)
		return "count(*) as n, coalesce(sum(" + quote(field) + "), 0) as s", err
	}
	return "", wrongWidget("Unknown aggregate %q (count, sum, avg).", w.Aggregate)
}

func (w *Widget) fold(count int64, sum float64) any {
	switch {
	case w.Aggregate == "sum":
		return math.Round(sum*100) / 100
	case w.Aggregate == "avg" && count > 0:
		return math.Round(sum/float64(count)*100) / 100
	case w.Aggregate == "avg":
		return int64(0)
	}
	return count
}

func (p *Ptah) widgetNumber(value any, format string) string {
	n := floatOf(value)
	point, thousands := p.t("number_dec_point"), p.t("number_thousands")
	switch format {
	case "money":
		return "R$ " + numberFormat(n, 2, ",", ".")
	case "percent":
		return numberFormat(n, 1, point, thousands) + "%"
	}
	decimals := 0
	if n != math.Floor(n) {
		decimals = 2
	}
	return numberFormat(n, decimals, point, thousands)
}

// wholeOr is an integer when the value has no cents.
func wholeOr(n float64) any {
	if n == math.Trunc(n) && math.Abs(n) < 9e15 {
		return int64(n)
	}
	return n
}

func (p *Ptah) statWidget(ctx context.Context, w *Widget, company int64, today time.Time) (object, error) {
	if w.Stat != nil {
		value, color, err := w.Stat(ctx)
		return object{"value": p.widgetNumber(value, w.Format), "raw": wholeOr(value), "color": color}, err
	}
	s, err := w.source(ctx, company)
	if err != nil {
		return nil, err
	}
	if err := p.inPeriod(ctx, s, w, today); err != nil {
		return nil, err
	}
	if _, err := w.amounts(s); err != nil {
		return nil, err
	}
	expr := "count(*)"
	if w.Aggregate == "sum" || w.Aggregate == "avg" {
		field, err := s.column(w.Field)
		if err != nil {
			return nil, err
		}
		expr = w.Aggregate + "(" + quote(field) + ")"
	}
	row, err := firstRecord(ctx, s.query(expr+" as v", ""))
	if err != nil {
		return nil, err
	}
	raw := row["v"]
	if expr != "count(*)" {
		raw = floatOf(raw)
	}
	return object{"value": p.widgetNumber(raw, w.Format), "raw": raw}, nil
}

func (p *Ptah) trendWidget(ctx context.Context, w *Widget, company int64, today time.Time) (object, error) {
	s, err := w.source(ctx, company)
	if err != nil {
		return nil, err
	}
	return p.trendOf(ctx, s, w, today)
}

func (p *Ptah) trendOf(ctx context.Context, s *widgetSource, w *Widget, today time.Time) (object, error) {
	group, days := firstFilled(w.Group, "day"), 30
	if w.Days != 0 {
		days = w.Days
	}
	days = min(max(days, 2), 366)
	var from time.Time
	var step func(day time.Time) time.Time
	bucket, layout := func(day time.Time) time.Time { return day }, "02/01"
	switch group {
	case "day":
		from, step = today.AddDate(0, 0, 1-days), func(day time.Time) time.Time { return day.AddDate(0, 0, 1) }
	case "week":
		weeks := max(int(math.Round(float64(days)/7)), 2)
		from, step, bucket = p.weekStart(today).AddDate(0, 0, -7*(weeks-1)), func(day time.Time) time.Time { return day.AddDate(0, 0, 7) }, p.weekStart
	case "month":
		months := max(int(math.Round(float64(days)/30.4375)), 2)
		bucket = func(day time.Time) time.Time { return day.AddDate(0, 0, 1-day.Day()) }
		from, step, layout = bucket(today).AddDate(0, 1-months, 0), func(day time.Time) time.Time { return day.AddDate(0, 1, 0) }, "01/2006"
	default:
		return nil, wrongWidget("Unknown group %q (day, week, month).", group)
	}

	amounts, err := w.amounts(s)
	if err != nil {
		return nil, err
	}
	dated := firstFilled(w.DateField, "created_at")
	if err := s.between(ctx, dated, from, today); err != nil {
		return nil, err
	}
	column, _ := s.column(dated)
	kind, err := s.kind(ctx, column)
	if err != nil {
		return nil, err
	}
	day := quote(column)
	if kind == "timestamp with time zone" {
		day = "(" + day + " at time zone 'UTC')"
	}
	rows, err := selectRecords(ctx, s.query(day+"::date::text as day, "+amounts, " group by 1"))
	if err != nil {
		return nil, err
	}
	counts, sums := map[time.Time]int64{}, map[time.Time]float64{}
	var count int64
	var sum float64
	for _, row := range rows {
		at, _ := parseDate(textAt(row, "day"))
		n, amount := intValue(row["n"]), s.sumOf(row)
		counts[bucket(at)] += n
		sums[bucket(at)] += amount
		count, sum = count+n, sum+amount
	}
	points, highest := []any{}, 1.0
	for at := from; !at.After(today); at = step(at) {
		value := w.fold(counts[at], sums[at])
		highest = max(highest, floatOf(value))
		point := object{
			"date": at.Format(time.DateOnly), "label": at.Format(layout), "count": counts[at], "value": value, "display": p.widgetNumber(value, w.Format),
		}
		if s.listing {
			point["filter"] = "=" + at.Format(time.DateOnly)
		}
		points = append(points, point)
	}
	total := w.fold(count, sum)
	return object{"points": points, "total": total, "display_total": p.widgetNumber(total, w.Format), "max": wholeOr(highest), "group": group}, nil
}

// groupColumn is the column a breakdown groups by; one of a belongsTo relation
// joins its table.
func (s *widgetSource) groupColumn(ctx context.Context, name string) (string, error) {
	if name == "" {
		return "", wrongWidget("A breakdown widget needs \"group_by\".")
	}
	relation, column, nested := strings.Cut(name, ".")
	if nested && relation != s.table {
		hops, err := s.catalog.resolvePath(ctx, s.table, relation, nil)
		if err != nil {
			return "", err
		}
		if hops != nil {
			if !hops[0].belongsTo {
				return "", wrongWidget("%q is not a belongsTo relation (breakdown groups by a belongsTo).", relation)
			}
			if !isPlain(column) || slices.Contains(alwaysHidden, column) {
				return "", wrongWidget("%q cannot be grouped by.", column)
			}
			s.from += " left join " + quote(hops[0].table) + " as ptah_bd on " + quote("ptah_bd."+hops[0].key) + " = " + quote(s.table+"."+hops[0].parentKey)
			return quote("ptah_bd." + column), nil
		}
	}
	qualified, err := s.column(name)
	if err == nil && slices.Contains(alwaysHidden, name[strings.LastIndexByte(name, '.')+1:]) {
		err = wrongWidget("%q cannot be grouped by.", name)
	}
	return quote(qualified), err
}

func (p *Ptah) breakdownWidget(ctx context.Context, w *Widget, company int64, today time.Time) (object, error) {
	s, err := w.source(ctx, company)
	if err != nil {
		return nil, err
	}
	if err := p.inPeriod(ctx, s, w, today); err != nil {
		return nil, err
	}
	if s.group, err = s.groupColumn(ctx, w.GroupBy); err != nil {
		return nil, err
	}
	return p.breakdownOf(ctx, s, w)
}

func (p *Ptah) breakdownOf(ctx context.Context, s *widgetSource, w *Widget) (object, error) {
	amounts, err := w.amounts(s)
	if err != nil {
		return nil, err
	}
	group := s.group
	order := "count(*)"
	if w.Aggregate == "sum" || w.Aggregate == "avg" {
		field, _ := s.column(w.Field)
		order = w.Aggregate + "(" + quote(field) + ")"
	}
	rows, err := selectRecords(ctx, s.query(group+" as g, "+amounts, " group by "+group+
		// A sum of nothing counts as 0, and the group without a value is the last of a tie, on both databases.
		" order by coalesce("+order+", 0) desc, case when "+group+" is null then 1 else 0 end, "+group+" asc limit ?", w.limit(20)))
	if err != nil {
		return nil, err
	}
	totals, err := firstRecord(ctx, s.query(amounts, ""))
	if err != nil {
		return nil, err
	}
	items, highest := []any{}, 1.0
	add := func(label string, count int64, sum float64) object {
		value := w.fold(count, sum)
		highest = max(highest, floatOf(value))
		item := object{"label": label, "value": value, "display": p.widgetNumber(value, w.Format)}
		items = append(items, item)
		return item
	}
	count, sum := intValue(totals["n"]), s.sumOf(totals)
	restCount, restSum := count, sum
	for _, row := range rows {
		value := phpString(row["g"])
		if row["g"] == false {
			value = "0"
		}
		value, label := momentOf(value)
		if label == "" {
			label = p.t("dashboard_no_value")
		} else if named, ok := w.Labels[value]; ok {
			label = named
		}
		n, amount := intValue(row["n"]), s.sumOf(row)
		if item := add(label, n, amount); s.listing && row["g"] == nil {
			item["filter"] = "null"
		} else if s.listing {
			item["filter"] = "=" + value
		}
		restCount, restSum = restCount-n, restSum-amount
	}
	if restCount > 0 {
		others := add(p.t("dashboard_others"), restCount, restSum)
		if others["others"] = true; s.listing {
			others["filter"] = nil
		}
	}
	total := w.fold(count, sum)
	return object{"items": items, "total": total, "display_total": p.widgetNumber(total, w.Format), "max": wholeOr(highest)}, nil
}

func (w *Widget) limit(most int) int {
	if w.Limit == 0 {
		return 5
	}
	return min(max(w.Limit, 1), most)
}

func latestCell(value any) string {
	text := phpString(value)
	if at, ok := parseDateTime(text); ok && len(text) >= 10 && text[4] == '-' && text[7] == '-' {
		return at.Format("02/01/2006 15:04:05")
	}
	return text
}

func (p *Ptah) latestWidget(ctx context.Context, w *Widget, company int64) (object, error) {
	s, err := w.source(ctx, company)
	if err != nil {
		return nil, err
	}
	hidden := p.screens.hiddenColumns(s.table)
	columns := slices.DeleteFunc(slices.Clone(w.Columns), func(c string) bool {
		return !isSafe(c) || slices.Contains(alwaysHidden, c) || slices.Contains(hidden, c)
	})
	if len(columns) == 0 {
		return nil, wrongWidget("A latest widget needs \"columns\".")
	}
	dated := w.DateField
	if dated == "" {
		dated = "id"
		if has, err := s.catalog.has(ctx, s.table, "created_at"); err != nil {
			return nil, err
		} else if has {
			dated = "created_at"
		}
	}
	order, err := s.column(dated)
	if err != nil {
		return nil, err
	}
	rows, err := selectRecords(ctx, s.query(quote(s.table)+".*", " order by "+quote(order)+" desc limit ?", w.limit(50)))
	out := []any{}
	for _, row := range rows {
		cells := []any{}
		for _, column := range columns {
			cells = append(cells, latestCell(row[column]))
		}
		out = append(out, cells)
	}
	return object{"columns": listOf(columns), "rows": out}, err
}

func (p *Ptah) widgetData(ctx context.Context, w *Widget, company int64) (object, error) {
	switch w.Type {
	case "", "stat":
		return p.statWidget(ctx, w, company, today(ctx))
	case "trend":
		return p.trendWidget(ctx, w, company, today(ctx))
	case "breakdown":
		return p.breakdownWidget(ctx, w, company, today(ctx))
	case "latest":
		return p.latestWidget(ctx, w, company)
	}
	return nil, wrongWidget("Unknown widget type %q (stat, trend, breakdown, latest).", w.Type)
}

// drawWidget never fails the page: a widget with a mistake says so in its card.
func (p *Ptah) drawWidget(r *web.Request, w *Widget, index int, company int64) object {
	colors := []string{"primary", "success", "danger", "warn"}
	out := object{
		"type": firstFilled(w.Type, "stat"), "label": w.Label, "color": firstFilled(oneOf(w.Color, colors), "primary"),
		"link": nil, "error": nil,
	}
	if w.Link != "" && isMenuURL(w.Link) {
		out["link"] = w.Link
	}
	var data any
	var err error
	if w.Cache < 0 {
		data, err = p.widgetData(r, w, company)
	} else {
		digest := md5.Sum(encodeJSON(roundTrip(w)))
		key := fmt.Sprintf("ptah.dashboard.%d.%s.%d.%s", index, hex.EncodeToString(digest[:]), company, auth.ID(r))
		ttl := w.Cache
		if ttl == 0 {
			ttl = time.Minute
		}
		data, err = cachedJSON(r, key, ttl, func() (any, error) { return p.widgetData(r, w, company) })
	}
	if err != nil {
		slog.WarnContext(r, "ptah: a widget of the dashboard failed", "widget", w.Label, "error", err)
		message := p.t("dashboard_widget_error")
		if config.From(r).App.Debug {
			message += " (" + err.Error() + ")"
		}
		out["error"] = message
		return out
	}
	if color := oneOf(textAt(asMap(data), "color"), colors); color != "" {
		out["color"] = color
	}
	return merged(asMap(data), out)
}

func (p *Ptah) showDashboard(r *web.Request) *web.Response {
	asked := plainText(requestQuery(r), "group")
	group := firstFilled(asked, defaultDashboard)
	company, err := p.currentCompany(r)
	if err != nil {
		return web.Fail(err)
	}
	data := []any{}
	for i := range p.widgets[group] {
		w := &p.widgets[group][i]
		if w.Permission != "" && p.cfg.enforced() {
			allowed, err := p.canDo(r, w.Permission, Read)
			if err != nil {
				return web.Fail(err)
			}
			if !allowed {
				continue
			}
		}
		if w.Gate != nil {
			allowed, err := w.Gate.Allows(r, "", Read)
			if err != nil {
				return web.Fail(err)
			}
			if !allowed {
				continue
			}
		}
		data = append(data, p.drawWidget(r, w, i, company))
	}
	var fallback any
	if asked == "" && len(p.widgets[defaultDashboard]) == 0 {
		app := config.From(r).App
		fallback = object{"app": app.Name, "environment": ucfirst(string(app.Env)), "laravel": "Laravel for Go " + laravel.Version}
	}
	return respond(object{"data": data, "fallback": fallback})
}
