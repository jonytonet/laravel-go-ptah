package ptah

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// alwaysHidden never leaves the server ($hidden of the model in the PHP): not
// listed, filtered, searched, or sorted, even when a config has it.
var alwaysHidden = []string{"password", "remember_token", "two_factor_secret", "two_factor_recovery_codes"}

// automatic is filled by the engine, never by a form.
var automatic = []string{"id", "created_at", "updated_at", "deleted_at", "created_by", "updated_by", "deleted_by"}

var textTypes = []string{"text", "character varying", "character", "citext"}

type option struct{ label, value string }

// column is a column of a config. It exists when the table has it, or when its
// value comes from somewhere the engine checks: a relation, a JOIN, or an
// aggregate. Those never enter the form.
type column struct {
	field, label, kind  string
	renderer, align     string
	sortable            bool
	dataType            string
	nullable            bool
	writable, editable  bool
	required            bool
	help, placeholder   string
	block               string
	defaultValue        any
	options             []option
	rules               []string
	real                bool
	visible, filterable bool
	// whole asks for the whole text of a richtext cell, not only its start.
	whole bool
	// raw is the whole JSON of the column, for the keys only the listing reads.
	raw map[string]any
}

func (c *column) isText() bool { return slices.Contains(textTypes, c.dataType) }

func (c *column) text(key string) string { return scalarText(c.raw[key]) }

func (c *column) flag(key string) bool { return ptahBool(c.raw[key]) }

// inForm reports the columns the form shows, read-only ones included.
func (c *column) inForm() bool {
	return (c.real || c.isLinks()) && !slices.Contains(automatic, c.field) && (isTrue(c.raw["colsReadonly"]) || c.writable && c.editable)
}

// saved reports the columns the form writes.
func (c *column) saved() bool { return c.inForm() && c.writable && c.editable }

// relation is colsRelacao and colsRelacaoExibe, when both are set.
func (c *column) relation() (name, shown string, ok bool) {
	name, shown = c.text("colsRelacao"), c.text("colsRelacaoExibe")
	return name, shown, name != "" && shown != ""
}

// cents reports money stored in cents.
func (c *column) cents() bool {
	return c.renderer == "money" && truthyFilter(c.raw["colsRendererCents"])
}

func (c *column) multiple() bool {
	return (c.kind == "select" || c.kind == "searchdropdown" || c.isLinks()) && c.flag("colsFilterMultiple")
}

func (c *column) searchable() bool { return !isFalse(c.raw["colsSearchable"]) }

// screenConfig is the config of a screen joined with its real columns.
type screenConfig struct {
	title, titleSingular string
	feminine             bool
	cols                 []*column
	columns              []tableColumn
	perPage              int64
	sort, direction      string
	table                string
	raw                  map[string]any
	actions              []map[string]any
	denied               []string
	hidden               []string
	unhashed             []string
}

func (cfg *screenConfig) tableColumn(name string) *tableColumn {
	for i := range cfg.columns {
		if cfg.columns[i].name == name {
			return &cfg.columns[i]
		}
	}
	return nil
}

func (cfg *screenConfig) hasColumn(name string) bool { return cfg.tableColumn(name) != nil }

func (cfg *screenConfig) softDeletes() bool { return cfg.hasColumn("deleted_at") }

func (cfg *screenConfig) hasDefault(name string) bool {
	c := cfg.tableColumn(name)
	return c != nil && c.defaultValue != ""
}

func (cfg *screenConfig) find(field string) *column {
	for _, c := range cfg.cols {
		if c.field == field {
			return c
		}
	}
	return nil
}

func (cfg *screenConfig) form() []*column {
	var out []*column
	for _, c := range cfg.cols {
		if c.inForm() {
			out = append(out, c)
		}
	}
	return out
}

// fieldIsRequired decides the * of the form only. Validation keeps following
// colsRequired, since a hook may fill a NOT NULL column.
func (cfg *screenConfig) fieldIsRequired(c *column) bool {
	if c.required {
		return true
	}
	if c.field == "" || strings.Contains(c.field, ".") || c.kind == "image" || c.kind == "password" || c.kind == "boolean" ||
		slices.Contains(automatic, c.field) || c.field == "remember_token" {
		return false
	}
	return c.real && !c.nullable && !cfg.hasDefault(c.field)
}

func (cfg *screenConfig) isHidden(field string) bool {
	return slices.Contains(alwaysHidden, field) || slices.Contains(cfg.hidden, field)
}

// writeOnly reports a field that opens empty, and keeps its value when saved
// empty.
func (cfg *screenConfig) writeOnly(c *column) bool {
	return c.kind == "password" || cfg.isHidden(c.field)
}

// allows reads permissions.show*Button; a missing flag is on.
func (cfg *screenConfig) allows(intent string) bool {
	flag := map[string]string{"create": "showCreateButton", "update": "showEditButton", "delete": "showDeleteButton", "restore": "showTrashButton"}[intent]
	return flag == "" || flagOn(at(cfg.raw, "permissions", flag))
}

// permissionGate is the ability named in permissions.<intent>; empty for none.
func (cfg *screenConfig) permissionGate(intent string) string {
	if intent == "update" {
		intent = "edit"
	}
	name, _ := at(cfg.raw, "permissions", intent).(string)
	return strings.TrimSpace(name)
}

// loadConfig reads the config and the columns of a screen; nil when its table
// does not exist.
func (p *Ptah) loadConfig(ctx context.Context, s *Screen) (*screenConfig, error) {
	columns, err := readColumns(ctx, s.table)
	if err != nil || len(columns) == 0 {
		return nil, err
	}
	stored, err := currentConfig(ctx, s.table, s.route())
	if err == nil {
		stored, err = s.orDefault(stored)
	}
	if err != nil {
		return nil, err
	}
	p.readTypes(s, stored)
	return buildConfig(p.screens, s, columns, stored), nil
}

// findStoredConfig reads the config of the route and, without one, the global
// config, whose route is empty.
func findStoredConfig(ctx context.Context, table, route string) (map[string]any, error) {
	record, err := firstRecord(ctx, frag(`select config from crud_configs where model = ? and route in (?, '') order by route = '' limit 1`, table, route))
	if err != nil {
		return nil, err
	}
	return asMap(record["config"]), nil
}

const configNote = "config:"

// currentConfig is findStoredConfig for a request that shows a screen, which
// reads it once. The editor and the commands read the table every time.
func currentConfig(ctx context.Context, table, route string) (map[string]any, error) {
	key := configNote + table + "|" + route
	text, known := recall[string](ctx, key)
	if !known {
		record, err := firstRecord(ctx, frag(`select config::text as config from crud_configs where model = ? and route in (?, '') order by route = '' limit 1`, table, route))
		if err != nil {
			return nil, err
		}
		text = textAt(map[string]any(record), "config")
		note(ctx, key, text)
	}
	return parsedConfig(text)
}

// parsedConfig gives each caller a config of its own: a screen drops from it
// the columns that the person may not read.
func parsedConfig(text string) (map[string]any, error) {
	if text == "" {
		return nil, nil
	}
	value, err := decodeJSON([]byte(text))
	return asMap(value), err
}

// preloadConfigs reads at once the configs that currentConfig will be asked for.
func preloadConfigs(ctx context.Context, list []*Screen) error {
	var missing []*Screen
	tables, routes := []any{}, []any{""}
	for _, s := range list {
		if _, known := recall[string](ctx, configNote+s.table+"|"+s.route()); !known {
			missing = append(missing, s)
			tables, routes = append(tables, s.table), append(routes, s.route())
		}
	}
	if len(missing) < 2 {
		return nil
	}
	models, paths := inList("model", "text", tables, false), inList("route", "text", routes, false)
	rows, err := selectRecords(ctx, frag("select model, route, config::text as config from crud_configs where "+models.sql+" and "+paths.sql, append(models.args, paths.args...)...))
	if err != nil {
		return err
	}
	stored := map[string]string{}
	for _, row := range rows {
		stored[textAt(map[string]any(row), "model")+"|"+textAt(map[string]any(row), "route")] = textAt(map[string]any(row), "config")
	}
	for _, s := range missing {
		text, own := stored[s.table+"|"+s.route()]
		if !own {
			text = stored[s.table+"|"]
		}
		note(ctx, configNote+s.table+"|"+s.route(), text)
	}
	return nil
}

// forgetConfigs makes a config that this request wrote count from now on.
func forgetConfigs(ctx context.Context) {
	forgetNotes(ctx, configNote)
	forgetNotes(ctx, identifierNote)
}

func buildConfig(list screens, s *Screen, columns []tableColumn, stored map[string]any) *screenConfig {
	cfg := &screenConfig{table: s.table, columns: columns, raw: stored, unhashed: s.passwordWithoutHash}

	if declared, ok := stored["cols"].([]any); ok {
		aliases := queryAliases(stored)
		for _, item := range declared {
			raw := asMap(item)
			if raw == nil {
				continue
			}
			if textAt(raw, "colsTipo") == "action" {
				cfg.actions = append(cfg.actions, raw)
				continue
			}
			if c := configuredColumn(raw, columns, aliases); c != nil {
				cfg.cols = append(cfg.cols, c)
			}
		}
	} else {
		// A new screen starts with every column.
		for _, c := range columns {
			cfg.cols = append(cfg.cols, &column{
				field: c.name, label: c.name, kind: "text", sortable: true, dataType: c.dataType, nullable: c.nullable,
				writable: true, editable: true, required: !c.nullable, real: true, visible: true, filterable: true, raw: map[string]any{},
			})
		}
	}

	display := textAt(stored, "displayName")
	cfg.title = firstFilled(display, s.key)
	cfg.titleSingular = firstFilled(textAt(stored, "displayNameSingular"), display, s.key)
	cfg.feminine = strings.EqualFold(textAt(stored, "displayNameGender"), "f")

	ui := stored["uiPreferences"]
	cfg.sort = firstFilled(textAt(ui, "defaultSort"), "id")
	cfg.direction = "DESC"
	if strings.EqualFold(textAt(ui, "defaultDirection"), "asc") {
		cfg.direction = "ASC"
	}
	cfg.perPage = 25
	if n, err := strconv.ParseUint(textAt(ui, "perPage"), 10, 63); err == nil && !isBool(at(ui, "perPage")) {
		cfg.perPage = min(max(int64(n), 1), 200)
	}

	cfg.hidden = slices.Clone(s.hidden)
	for _, name := range list.hiddenColumns(s.table) {
		if !slices.Contains(cfg.hidden, name) {
			cfg.hidden = append(cfg.hidden, name)
		}
	}
	return cfg
}

func isBool(v any) bool { _, ok := v.(bool); return ok }

// configuredColumn is nil for a column that neither the table nor the query
// has.
func configuredColumn(raw map[string]any, columns []tableColumn, aliases []string) *column {
	field := textAt(raw, "colsNomeFisico")
	if field == "" {
		return nil
	}
	i := slices.IndexFunc(columns, func(c tableColumn) bool { return c.name == field })
	c := &column{
		field:       field,
		label:       firstFilled(textAt(raw, "colsNomeLogico"), field),
		kind:        firstFilled(textAt(raw, "colsTipo"), "text"),
		renderer:    firstFilled(textAt(raw, "colsRenderer")),
		align:       alignment(raw["colsAlign"]),
		nullable:    true,
		real:        i >= 0,
		editable:    !isFalse(raw["colsEditableForm"]) && !isTrue(raw["colsReadonly"]),
		required:    isTrue(raw["colsRequired"]),
		help:        firstFilled(textAt(raw, "colsHelpText")),
		placeholder: firstFilled(textAt(raw, "colsPlaceholder")),
		block:       firstFilled(textAt(raw, "colsFormBlock")),

		defaultValue: raw["colsDefaultValue"],
		options:      selectOptions(raw["colsSelect"], optionOrder(raw)),
		visible:      raw["colsVisibleList"] == nil || ptahBool(raw["colsVisibleList"]),
		filterable:   ptahBool(raw["colsIsFilterable"]),
		raw:          raw,
	}
	// A dot or a custom method has no single column to sort by, and the legacy
	// colsOrderBy: false turns sorting off.
	c.sortable = !strings.Contains(field, ".") && textAt(raw, "colsMetodoCustom") == "" && !isFalse(raw["colsOrderBy"])
	if c.isRepeater() {
		// The lines are JSON: there is nothing to sort or filter by.
		c.sortable, c.filterable = false, false
	}
	if c.isLinks() {
		if _, ok := isLinksColumn(raw); !ok {
			return nil
		}
		// The links are rows of another table, even when this one has a column
		// with the same name.
		c.real, c.sortable, c.writable = false, false, !isFalse(raw["colsGravar"])
	} else if c.real {
		c.dataType, c.nullable = columns[i].dataType, columns[i].nullable
		c.writable = !isFalse(raw["colsGravar"])
	} else {
		_, _, related := c.relation()
		if !related && c.text("colsRelacaoNested") == "" && c.text("colsSource") == "" && !slices.Contains(aliases, field) {
			return nil
		}
	}
	for _, rule := range asList(raw["colsValidations"]) {
		if text, ok := rule.(string); ok {
			c.rules = append(c.rules, text)
		}
	}
	return c
}

// queryAliases are the names that exist only in the result of the query: the
// aliases of joins[].select and of groupByAggregates.
func queryAliases(stored map[string]any) []string {
	var out []string
	add := func(name string) {
		if name != "" {
			out = append(out, name)
		}
	}
	for _, join := range asList(stored["joins"]) {
		for _, selected := range asList(asMap(join)["select"]) {
			add(textAt(selected, "alias"))
		}
	}
	for _, aggregate := range asList(stored["groupByAggregates"]) {
		field := textAt(aggregate, "field")
		if field == "*" {
			field = "count"
		}
		add(firstFilled(textAt(aggregate, "alias"), field))
	}
	return out
}

// optionOrder is colsSelectOrder and, without it, the values of
// colsRendererBadges, a list whose order the database keeps.
func optionOrder(raw map[string]any) []any {
	if order := asList(raw["colsSelectOrder"]); len(order) > 0 {
		return order
	}
	var values []any
	for _, badge := range asList(raw["colsRendererBadges"]) {
		if value := asMap(badge)["value"]; isScalar(value) {
			values = append(values, value)
		}
	}
	return values
}

// selectOptions reads the three forms of colsSelect: {"Label": "value"}, a list
// of values or of {label, value}, and the text "value:Label,value".
func selectOptions(raw any, order []any) []option {
	var items []option
	push := func(label, value string) {
		if !slices.ContainsFunc(items, func(o option) bool { return o.value == value }) {
			items = append(items, option{label, value})
		}
	}
	switch x := raw.(type) {
	case map[string]any:
		for _, label := range storedKeys(x) {
			if isScalar(x[label]) {
				push(label, scalarText(x[label]))
			}
		}
	case []any:
		for _, item := range x {
			if m := asMap(item); m != nil {
				if m["value"] != nil {
					value := scalarText(m["value"])
					label := scalarText(m["label"])
					if label == "" {
						label = humanize(value)
					}
					push(label, value)
				}
			} else if isScalar(item) {
				value := scalarText(item)
				push(humanize(value), value)
			}
		}
	case string:
		for entry := range strings.SplitSeq(x, ",") {
			entry = strings.TrimSpace(entry)
			value, label, _ := strings.Cut(entry, ":")
			value, label = strings.TrimSpace(value), strings.TrimSpace(label)
			if value != "" && label != "" {
				push(label, value)
			} else if entry != "" {
				push(humanize(entry), entry)
			}
		}
	}

	if len(items) == 0 {
		return nil
	}

	ordered := make([]option, 0, len(items))
	for _, wanted := range order {
		key := scalarText(wanted)
		if i := slices.IndexFunc(items, func(o option) bool { return o.value == key || o.label == key }); i >= 0 {
			ordered = append(ordered, items[i])
			items = slices.Delete(items, i, i+1)
		}
	}
	return append(ordered, items...)
}

// humanize writes in_progress as In Progress.
func humanize(value string) string {
	words := strings.FieldsFunc(value, func(r rune) bool { return r == '_' || r == '-' || r == ' ' })
	for i := range words {
		words[i] = ucfirst(words[i])
	}
	return strings.Join(words, " ")
}

// alignment turns the CSS class of the Livewire table (text-center) into the
// alignment the client reads; empty when there is none.
func alignment(v any) string {
	class, ok := v.(string)
	switch {
	case !ok:
		return ""
	case strings.Contains(class, "center"):
		return "center"
	case strings.Contains(class, "end"), strings.Contains(class, "right"):
		return "right"
	}
	return "left"
}

// firstFilled is the first text that is not blank.
func firstFilled(texts ...string) string {
	for _, text := range texts {
		if strings.IndexFunc(text, func(r rune) bool { return !unicode.IsSpace(r) }) >= 0 {
			return text
		}
	}
	return ""
}
