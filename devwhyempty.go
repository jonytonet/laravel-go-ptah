package ptah

import (
	"context"
	"flag"
	"fmt"
	"strings"

	laravel "go.laravel.com"
	"go.laravel.com/console"
)

type whyEmptyCommand struct {
	as      string
	company int64
	json    bool
	unused  string
}

func (*whyEmptyCommand) Name() string { return "ptah:why-empty" }
func (*whyEmptyCommand) Description() string {
	return "Explain why a screen lists no rows for a person, layer by layer"
}

func (w *whyEmptyCommand) Flags(flags *flag.FlagSet) {
	flags.StringVar(&w.as, "as", "", "Open the screen as the user with this `id`")
	flags.Int64Var(&w.company, "company", 0, "Open the screen in the company with this `id`, instead of the one the person starts in")
	flags.BoolVar(&w.json, "json", false, "Print JSON")
	flags.StringVar(&w.unused, "guard", "", "Accepted as in ptah PHP; a Go application has one kind of user")
	flags.StringVar(&w.unused, "route", "", "Accepted as in ptah PHP; the screen decides its config")
}

func (*whyEmptyCommand) Arguments() []laravel.Argument {
	return []laravel.Argument{{Name: "MODEL", Description: "The key of the screen, or its table", Required: true}}
}

func (w *whyEmptyCommand) Run(ctx context.Context, c *console.Console) error {
	p := servicesOf(ctx)
	v, err := p.viewerOf(ctx, w.as, w.company)
	if err != nil {
		return err
	}
	report, err := p.whyEmpty(ctx, c.Args[0], v)
	if err != nil {
		return failed("opening the screen", err)
	}
	if w.json {
		printJSON(c, report)
		return nil
	}
	who := "anonymous (pass --as=<id>: preferences and company are per user)"
	if v.user != "" {
		who = "user " + v.user
	}
	c.Line(report.text(who))
	return nil
}

type emptyLayer struct {
	Layer string `json:"layer"`
	// Rows is null when the query of the layer fails.
	Rows *int64 `json:"rows"`
	Note string `json:"note"`
}

type emptyReport struct {
	Model   string       `json:"model"`
	Table   *string      `json:"table"`
	Layers  []emptyLayer `json:"layers"`
	Final   *int64       `json:"final"`
	SQL     *string      `json:"sql"`
	Error   *string      `json:"error"`
	CanRead bool         `json:"can_read"`
	State   object       `json:"state"`
}

func (r *emptyReport) fail(format string, args ...any) {
	message := fmt.Sprintf(format, args...)
	r.Error = &message
}

func (r *emptyReport) add(layer string, rows *int64, note string) {
	r.Layers = append(r.Layers, emptyLayer{layer, rows, note})
}

// whyEmpty counts the rows of a screen as each filter of the listing goes on.
func (p *Ptah) whyEmpty(ctx context.Context, model string, v viewer) (*emptyReport, error) {
	out := &emptyReport{Model: model, Layers: []emptyLayer{}, State: object{}}
	s := p.screens.find(model)
	if s == nil {
		s = p.screens.byTable(model)
	}
	if s == nil {
		out.fail("no registered screen %q (nor a screen of that table)", model)
		return out, nil
	}
	out.Table = &s.table
	var err error
	if out.CanRead, err = p.mayOpen(ctx, s, v); err != nil {
		return nil, err
	}
	stored, err := findStoredConfig(ctx, s.table, s.route())
	if err != nil {
		return nil, err
	}
	if stored == nil && s.defaults == "" {
		out.fail("no crud_config for %q — the screen lists every column of the table", s.table)
	}
	e, err := p.openAs(ctx, s.key, v)
	if err != nil {
		return nil, err
	}
	if e == nil {
		out.fail("table %q does not exist — run the migration", s.table)
		return out, nil
	}

	count := func(q query) *int64 {
		if n, err := q.count(ctx); err == nil {
			return &n
		}
		return nil
	}
	whole := query{columns: []string{"1"}, from: quote(s.table)}
	out.add("table "+s.table, count(whole), "every row, no scope")
	note := "none"
	if e.cfg.softDeletes() {
		whole.where, note = []fragment{frag(e.name("deleted_at") + " is null")}, "SoftDeletes (deleted_at)"
	}
	out.add("model global scopes", count(whole), note)

	screenRows := func() *int64 {
		if q, err := e.listingQuery(ctx); err == nil {
			return count(q)
		}
		return nil
	}
	saved := *e
	out.State = object{
		"showTrashed": saved.trashed, "companyFilter": saved.company, "search": saved.search, "filters": withoutEmpty(saved.filters),
		"dateRanges": withoutEmpty(saved.dateRanges), "quickDateFilter": saved.quickDate,
	}
	e.clearState()
	e.company, e.linkFilters = 0, map[string]any{}
	out.add("screen base (locked, whereHas, custom)", screenRows(), e.baseNote())
	for _, layer := range saved.layers() {
		layer.restore(e)
		if layer.active {
			out.add(layer.name, screenRows(), layer.note)
		}
	}

	// The whole page runs, order included: the screen shows an error as an empty
	// page.
	e.page = saved.page
	q, err := e.orderedListing(ctx)
	if err == nil {
		sql := sqlText(q.fragment(0, 0))
		out.SQL = &sql
		var total int64
		if _, total, _, err = e.pageRows(ctx); err == nil {
			out.Final = &total
		}
	}
	if err != nil {
		out.fail("the listing query fails — the screen shows an empty page and clears the user's preferences: %s", oneLine(err.Error(), 400))
	}
	return out, nil
}

type listingLayer struct {
	name    string
	active  bool
	note    string
	restore func(e *engine)
}

// layers are the filters of the listing, in the order they are explained.
func (e *engine) layers() []listingLayer {
	filters := withoutEmpty(e.filters)
	for field, value := range e.linkFilters {
		filters[field] = value
	}
	operators := withoutEmpty(e.operators)
	filterNote := pairsText(filters) + " (saved or URL filters)"
	if len(operators) > 0 {
		filterNote += "; operators " + pairsText(operators)
	}
	if len(e.advanced) > 0 {
		filterNote += "; advanced search " + string(encodeJSON(e.advanced))
	}
	return []listingLayer{
		{"trash view", e.trashed, "only deleted records are listed (trash view saved in preferences)", func(to *engine) { to.trashed = e.trashed }},
		{"company filter", e.company != 0 && e.companyColumn != "", fmt.Sprintf("%s = %d (the user's active company)", e.companyColumn, e.company),
			func(to *engine) { to.company = e.company }},
		{"global search", e.search != "", fmt.Sprintf("%q (saved search)", e.search), func(to *engine) { to.search = e.search }},
		{"column filters", len(filters)+len(operators)+len(e.advanced) > 0, filterNote, func(to *engine) {
			to.filters, to.operators, to.linkFilters, to.advanced = e.filters, e.operators, e.linkFilters, e.advanced
		}},
		{"date ranges", len(withoutEmpty(e.dateRanges)) > 0, pairsText(withoutEmpty(e.dateRanges)), func(to *engine) {
			to.dateRanges, to.dateOperators = e.dateRanges, e.dateOperators
		}},
		{"quick date filter", e.quickDate != "", e.quickDate + " on " + e.quickDateColumn, func(to *engine) { to.quickDate = e.quickDate }},
	}
}

func (e *engine) baseNote() string {
	var parts []string
	if len(e.screen.locked) > 0 {
		var locks []string
		for _, lock := range e.screen.locked {
			locks = append(locks, lock.column+"='"+lock.value+"'")
		}
		parts = append(parts, "locked "+strings.Join(locks, ", "))
	}
	for _, j := range e.joins {
		if j.inner {
			parts = append(parts, "inner join "+j.table)
		}
	}
	if len(asList(e.cfg.raw["customFilters"])) > 0 {
		parts = append(parts, "customFilters")
	}
	if e.cfg.softDeletes() {
		parts = append(parts, "soft deletes hidden")
	}
	return firstFilled(strings.Join(parts, "; "), "nothing extra")
}

func (r *emptyReport) text(who string) string {
	lines := []string{r.Model + " as " + who}
	if !r.CanRead && r.Table != nil {
		lines = append(lines, "  ✖ this user cannot READ the screen — the listing is hidden, not empty. See: laravel ptah:permission:why")
	}
	previous := int64(-1)
	for _, layer := range r.Layers {
		mark, rows := " ", "error"
		if layer.Rows != nil {
			n := *layer.Rows
			switch {
			case n < previous && n == 0:
				mark = "←"
			case n < previous:
				mark = "↓"
			}
			previous, rows = n, fmt.Sprint(n)
		}
		lines = append(lines, fmt.Sprintf("  %s %-40s %8s  %s", mark, layer.Layer, rows, layer.Note))
	}
	if r.Final != nil {
		lines = append(lines, fmt.Sprintf("  rows on screen: %d", *r.Final))
	}
	if r.SQL != nil {
		lines = append(lines, "  SQL: "+*r.SQL)
	}
	if r.Error != nil {
		lines = append(lines, "  ✖ "+*r.Error)
	}
	return strings.Join(lines, "\n")
}
