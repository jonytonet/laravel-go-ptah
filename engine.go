package ptah

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"go.laravel.com/auth"
	"go.laravel.com/web"
)

const (
	// filterListMax is how many values a filter with several values takes.
	filterListMax = 100
	// A select offers "(empty)" and "(filled)" with these values.
	filterEmpty  = "__ptah_empty__"
	filterFilled = "__ptah_filled__"
	// selectAllMax is how many records "select all results" reaches.
	selectAllMax = 1000
	maxPerPage   = 200
	advancedMax  = 20
)

type permissions struct{ create, update, delete, restore, export bool }

// engine runs one screen for one request. What the screen is comes from its
// registration, never from the request; what the person asked for goes through
// a check per key.
type engine struct {
	app    *Ptah
	screen *Screen
	cfg    *screenConfig
	scope  scope
	user   string
	// company is the active company, or zero. companyColumn is empty when the
	// table does not have one.
	company        int64
	companyColumn  string
	preferencesKey string
	perms          permissions
	abilities      map[string]bool
	// relationPages has the page of each colsRelacaoLink the person may open.
	relationPages map[string]string
	joins         []join
	distinct      bool

	// The state of the listing.
	page, perPage   int64
	sort, direction string
	search          string
	filters         map[string]any
	operators       map[string]any
	dateRanges      map[string]any
	dateOperators   map[string]any
	quickDate       string
	quickDateColumn string
	trashed         bool
	// tab is the key of the active tab, empty for all of them.
	tab  string
	tabs []listingTab
	// chartFilters are the bars that are on, by the key of the chart.
	charts       []listingChart
	chartFilters map[string]string
	withoutChart string
	advanced     []any
	linkFilters  map[string]any

	// The preferences.
	columns     map[string]any
	columnOrder []string
	// touched are the fields of the panel, in the order the person used them.
	touched          []string
	columnWidths     map[string]any
	viewMode         string
	viewDensity      string
	actionsCollapsed bool
	chartsHidden     bool
	savedFilters     ordered
	searchHistory    []string
	filterLabels     map[string]any

	remember bool
	messages []any

	// counted is the number of rows of the listing, once the totals read it.
	counted *int64
}

// join is a joins entry checked against the database.
type join struct {
	inner                bool
	table, first, second string
	// selected holds pairs of column and alias.
	selected [][2]string
}

// prepare finds the screen in the path and asks the gate: 404 without it, 403
// when the person may not run the action. intent is the switch of the config
// that also has to be on, such as create; empty for none.
func (p *Ptah) prepare(r *web.Request, action Action, intent string) (*engine, error) {
	return p.prepareScreen(r, r.PathValue("screen"), action, intent)
}

func (p *Ptah) prepareScreen(r *web.Request, key string, action Action, intent string) (*engine, error) {
	e, err := p.load(r, key)
	if err != nil {
		return nil, err
	}
	if e == nil {
		return nil, notFound()
	}
	if err := p.authorize(r, e.screen, action); err != nil {
		return nil, err
	}
	if intent != "" && !e.cfg.allows(intent) {
		return nil, p.forbidden()
	}
	return e, nil
}

// load reads the config of a screen without asking the gate; nil when the
// screen, or its table, does not exist.
func (p *Ptah) load(r *web.Request, key string) (*engine, error) {
	company, err := p.currentCompany(r)
	if err != nil {
		return nil, err
	}
	return p.loadFor(r, key, auth.ID(r), company, func(parent string) (*engine, error) { return p.prepareScreen(r, parent, Read, "") })
}

// loadFor is load for a user in a company, with openParent for the parent of a
// detail screen. ctx is the request when there is one.
func (p *Ptah) loadFor(ctx context.Context, key, user string, company int64, openParent func(key string) (*engine, error)) (*engine, error) {
	s, err := p.screen(ctx, key, openParent)
	if s == nil || err != nil {
		return nil, err
	}
	cfg, err := p.loadConfig(ctx, s)
	if err != nil {
		return nil, failed("reading the config of "+s.key, err)
	}
	if cfg == nil {
		return nil, nil
	}
	if err := p.denyColumns(ctx, s, cfg, user, company); err != nil {
		return nil, err
	}
	return &engine{
		app: p, screen: s, cfg: cfg, user: user, preferencesKey: p.preferencesKey(s.table, company), company: company, companyColumn: cfg.companyColumn(), abilities: map[string]bool{},
		scope: scope{table: s.table, catalog: newCatalog(s.table, cfg.columns), relations: cfg.raw["relations"]},
	}, nil
}

func notFound() error { return web.Errorf(http.StatusNotFound, "Not Found") }

func (p *Ptah) forbidden() error {
	return web.Errorf(http.StatusForbidden, "%s", p.t("crud_permission_denied"))
}

// open prepares the listing. restore keeps the search, the filters, and the
// page saved last.
func (p *Ptah) open(r *web.Request, restore bool) (*engine, error) {
	return p.openScreen(r, r.PathValue("screen"), restore)
}

func (p *Ptah) openScreen(r *web.Request, key string, restore bool) (*engine, error) {
	e, err := p.prepareScreen(r, key, Read, "")
	if err != nil {
		return nil, err
	}
	if err := e.readAbilities(r); err != nil {
		return nil, err
	}
	if err := e.start(r, restore); err != nil {
		return nil, err
	}
	if sent := touchedIn(r); sent != nil {
		e.touched = nil
		e.touch(sent...)
	}
	return e, nil
}

// openForOwner prepares the listing outside a request, for a job that finishes
// what a person asked for. The gates need the request: they answered when the
// person asked, and answer again when the person downloads the result. nil when
// the screen no longer exists.
func (p *Ptah) openForOwner(ctx context.Context, key, user string, company int64) (*engine, error) {
	e, err := p.loadFor(ctx, key, user, company, func(parent string) (*engine, error) { return p.openForOwner(ctx, parent, user, company) })
	if e == nil || err != nil {
		return nil, err
	}
	e.perms.export = true
	return e, e.start(ctx, false)
}

// readAbilities asks the gate once for every ability the config names.
func (e *engine) readAbilities(r *web.Request) error {
	var names []string
	for _, action := range e.cfg.actions {
		names = append(names, textAt(action, "actionPermission"))
	}
	for _, action := range asList(e.cfg.raw["bulkActions"]) {
		names = append(names, textAt(action, "permission"))
	}
	for _, intent := range []string{"create", "update", "delete", "restore", "export", "import", "history", "attachments"} {
		names = append(names, e.cfg.permissionGate(intent))
	}
	for _, name := range names {
		name = strings.TrimSpace(name)
		if _, asked := e.abilities[name]; asked || name == "" {
			continue
		}
		allowed, err := e.app.canAbility(r, e.screen, name)
		if err != nil {
			return err
		}
		e.abilities[name] = allowed
	}

	if err := e.readRelationPages(r); err != nil {
		return err
	}

	// Restoring is an update for the gate; exporting reads the same rows as the
	// listing, so the gate already answered.
	for _, x := range []struct {
		into   *bool
		intent string
		action Action
	}{
		{&e.perms.create, "create", Create}, {&e.perms.update, "update", Update}, {&e.perms.delete, "delete", Delete},
		{&e.perms.restore, "restore", Update}, {&e.perms.export, "export", ""},
	} {
		allowed := e.cfg.allows(x.intent) && e.ability(e.cfg.permissionGate(x.intent))
		if allowed && x.action != "" {
			var err error
			if allowed, err = e.app.can(r, e.screen, x.action); err != nil {
				return err
			}
		}
		*x.into = allowed
	}
	return nil
}

// ability is true for an empty name: nothing was asked.
func (e *engine) ability(name string) bool {
	name = strings.TrimSpace(name)
	return name == "" || e.abilities[name]
}

func (e *engine) start(ctx context.Context, restore bool) error {
	e.page, e.perPage, e.sort, e.direction = 1, 25, "id", "DESC"
	e.viewMode, e.viewDensity = "auto", "global"
	e.columns, e.columnWidths, e.filterLabels = map[string]any{}, map[string]any{}, map[string]any{}
	e.linkFilters = map[string]any{}
	e.clearState()

	blob, data, err := loadPreferences(ctx, e.user, e.preferencesKey)
	if err != nil {
		return failed("reading preferences", err)
	}
	e.readPreferences(blob, data)
	for _, c := range e.cfg.cols {
		if _, chosen := e.columns[c.field]; !chosen {
			e.columns[c.field] = c.visible
		}
	}
	if err := e.checkJoins(ctx); err != nil {
		return err
	}
	if err := e.readTabs(ctx); err != nil {
		return err
	}
	if err := e.readCharts(ctx); err != nil {
		return err
	}
	if !restore {
		e.clearState()
	}
	return nil
}

// clearState forgets the search, the filters, and the page. The order, the
// page size, and the columns always come from the preferences.
func (e *engine) clearState() {
	e.touched = nil
	e.search, e.quickDate, e.trashed, e.advanced, e.page = "", "", false, nil, 1
	e.filters, e.operators = map[string]any{}, map[string]any{}
	e.dateRanges, e.dateOperators = map[string]any{}, map[string]any{}
	e.chartFilters = map[string]string{}
}

func directionOf(text string) string {
	if strings.EqualFold(text, "ASC") {
		return "ASC"
	}
	return "DESC"
}

func (e *engine) defaultSort() (sort, direction string) {
	if e.cfg.sort != "id" && !e.sortAllowed(e.cfg.sort) {
		return "id", e.cfg.direction
	}
	return e.cfg.sort, e.cfg.direction
}

func (e *engine) configuredQuickColumn() string {
	return firstFilled(textAt(e.cfg.raw, "quickDateColumn"), "created_at")
}

// apply takes the state of a request. An empty panel arrives as an empty value,
// not as a map.
func (e *engine) apply(ctx context.Context, input map[string]any) error {
	if v := input["per_page"]; isNumeric(v) {
		e.perPage, e.page = int64(floatOf(v)), 1
	}
	if v, ok := input["sort"].(string); ok {
		if !e.sortAllowed(v) {
			v, _ = e.defaultSort()
		}
		e.sort, e.page = v, 1
	}
	if v, ok := input["direction"].(string); ok {
		e.direction, e.page = directionOf(v), 1
	}
	if v := input["search"]; isScalar(v) {
		e.search, e.page = strings.TrimSpace(scalarText(v)), 1
	}
	sent := func(key string) bool { _, ok := input[key]; return ok }
	if sent("operators") {
		e.operators = objectAt(input, "operators")
	}
	if sent("date_operators") {
		e.dateOperators = objectAt(input, "date_operators")
	}
	// Touching the panel drops the filters of the link.
	if sent("filters") {
		e.filters, e.linkFilters, e.page = objectAt(input, "filters"), map[string]any{}, 1
	}
	if sent("date_ranges") {
		e.dateRanges, e.linkFilters, e.page = objectAt(input, "date_ranges"), map[string]any{}, 1
	}
	if v, ok := input["quick_date"].(string); ok {
		e.quickDate, e.page = v, 1
	}
	if v, ok := input["tab"].(string); ok && v != e.tab {
		e.selectTab(v)
	}
	if sent("charts") {
		e.setCharts(objectAt(input, "charts"))
	}
	if truthyFilter(input["trashed"]) && !e.trashed && e.cfg.allows("restore") {
		e.trashed, e.page = true, 1
	}
	if sent("advanced") {
		e.applyAdvanced(asList(input["advanced"]))
	}
	if sent("f") {
		e.linkFilters = linkFilters(input["f"], e.linkFields())
	}
	if sent("search") && e.search != "" {
		history := slices.DeleteFunc(e.searchHistory, func(t string) bool { return t == e.search })
		history = append([]string{e.search}, history...)
		e.searchHistory = history[:min(len(history), 10)]
	}
	if v := input["page"]; isNumeric(v) {
		e.page = max(1, int64(floatOf(v)))
	}
	return e.savePreferences(ctx)
}

func (e *engine) applyAdvanced(rows []any) {
	e.advanced = nil
	for _, row := range rows[:min(len(rows), advancedMax)] {
		field, _ := at(row, "field").(string)
		op := "="
		if text, ok := at(row, "operator").(string); ok {
			op = strings.ToUpper(strings.TrimSpace(text))
		}
		value, logic := textAt(row, "value"), "AND"
		if text, _ := at(row, "logic").(string); strings.EqualFold(text, "OR") {
			logic = "OR"
		}
		known := slices.Contains([]string{"=", "!=", ">", ">=", "<", "<=", "LIKE", "NOT LIKE", "LIKE_START", "LIKE_END"}, op)
		if known && strings.TrimSpace(value) != "" && e.filterable(field) {
			e.advanced = append(e.advanced, object{"field": field, "operator": op, "value": value, "logic": logic})
		}
	}
}

// touch notes fields of the panel that were not used yet.
func (e *engine) touch(fields ...string) {
	for _, field := range fields {
		if !slices.Contains(e.touched, field) {
			e.touched = append(e.touched, field)
		}
	}
}

// inOrder writes filters in the order the person chose them, as the screen
// lists them.
func (e *engine) inOrder(filters map[string]any) (out ordered) {
	for _, field := range slices.Concat(e.touched, storedKeys(filters)) {
		if value, ok := filters[field]; ok {
			out.set(field, value)
		}
	}
	return out
}

// touchedIn are the fields of the panel in a request, in the order they came.
func touchedIn(r *web.Request) (fields []string) {
	for pair := range strings.SplitSeq(r.URL.RawQuery, "&") {
		name, _, _ := strings.Cut(pair, "=")
		if name, err := url.QueryUnescape(name); err == nil {
			if found := panelField.FindStringSubmatch(name); found != nil {
				fields = append(fields, found[1])
			}
		}
	}
	if r.Method == http.MethodGet {
		return fields
	}
	body, _ := r.JSON[json.RawMessage]()
	for _, group := range []string{"filters", "operators", "date_ranges"} {
		fields = append(fields, keysAt(body, group)...)
		fields = append(fields, keysAt(body, "state", group)...)
	}
	return fields
}

var panelField = regexp.MustCompile(`^(?:state\[)?(?:filters|operators|date_ranges)\]?\[([^\]]+)\]`)

// state is what the client mirrors in its controls.
func (e *engine) state() object {
	filled := func(m map[string]any) ordered {
		out := object{}
		for key, value := range m {
			if value != nil && value != "" {
				out[key] = value
			}
		}
		return e.inOrder(out)
	}
	advanced := []any{}
	for _, row := range e.advanced {
		logic := "AND"
		if textAt(row, "logic") == "OR" {
			logic = "OR"
		}
		advanced = append(advanced, object{
			"field": textAt(row, "field"), "operator": textOr(asMap(row), "operator", "="), "value": textAt(row, "value"), "logic": logic,
		})
	}
	out := object{
		"page": e.page, "per_page": e.pageSize(), "sort": e.sort, "direction": e.direction, "search": e.search,
		"filters": filled(e.filters), "operators": e.inOrder(e.operators), "date_ranges": filled(e.dateRanges), "date_operators": e.dateOperators,
		"quick_date": e.quickDate, "trashed": e.trashed, "advanced": advanced, "f": e.linkFilters,
	}
	if len(e.tabs) > 0 {
		out["tab"] = e.tab
	}
	if len(e.charts) > 0 {
		out["charts"] = e.chartFilters
	}
	return out
}

func (e *engine) pageSize() int64 { return min(max(e.perPage, 1), maxPerPage) }

// hidden reports a column this person never sees: hidden in the screen, or
// denied to them.
func (e *engine) hidden(field string) bool {
	return e.cfg.isHidden(field) || slices.Contains(e.cfg.denied, field)
}

func (e *engine) known(field string) bool { return e.cfg.find(field) != nil && !e.hidden(field) }

func (e *engine) filterable(field string) bool { return e.known(field) }

// visibleColumns follows the visibility and the order the person chose.
func (e *engine) visibleColumns() []*column {
	var cols []*column
	for _, c := range e.cfg.cols {
		visible, chosen := e.columns[c.field]
		if !e.hidden(c.field) && (!chosen || !phpEmpty(visible)) {
			cols = append(cols, c)
		}
	}
	rank := func(c *column) int {
		if i := slices.Index(e.columnOrder, c.field); i >= 0 {
			return i
		}
		return len(e.columnOrder)
	}
	slices.SortStableFunc(cols, func(a, b *column) int { return rank(a) - rank(b) })
	return cols
}

// sortKey is what a click on the header sorts by; empty when the database
// cannot sort by the column.
func (e *engine) sortKey(c *column) string {
	if !c.sortable || slices.Contains(e.cfg.denied, c.field) {
		return ""
	}
	given, _ := c.raw["colsOrderBy"].(string)
	given = strings.TrimSpace(given)
	_, _, related := c.relation()
	if !c.real && c.text("colsSource") == "" && !related && !e.cfg.hasColumn(given) {
		return ""
	}
	return firstFilled(given, c.field)
}

func (e *engine) sortAllowed(name string) bool {
	if e.cfg.isHidden(name) {
		return false
	}
	return name == "id" || name != "" && slices.ContainsFunc(e.visibleColumns(), func(c *column) bool { return e.sortKey(c) == name })
}

// linkFields are the fields a link may filter.
func (e *engine) linkFields() []string {
	var out []string
	add := func(field string) {
		if field != "" && !e.cfg.isHidden(field) && !slices.Contains(out, field) {
			out = append(out, field)
		}
	}
	for _, c := range e.cfg.cols {
		if c.filterable {
			add(c.field)
		}
	}
	for _, cf := range asList(e.cfg.raw["customFilters"]) {
		add(textAt(cf, "field"))
		add(textAt(cf, "colRelation"))
	}
	// The record itself: what the link of a relation opens.
	if e.cfg.hasColumn("id") && !slices.Contains(e.cfg.denied, "id") {
		add("id")
	}
	return out
}

func (e *engine) saveFilter(ctx context.Context, name string, filters map[string]any) error {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 80 {
		return nil
	}
	e.remember = true
	e.savedFilters.set(name, withoutEmpty(filters))
	return e.savePreferences(ctx)
}

func (e *engine) forgetFilter(ctx context.Context, name string) error {
	e.remember = true
	e.savedFilters.remove(name)
	return e.savePreferences(ctx)
}

func (e *engine) say(level, text string) {
	e.messages = append(e.messages, object{"text": text, "level": level})
}
