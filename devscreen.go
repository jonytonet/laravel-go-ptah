package ptah

import (
	"context"
	"flag"
	"fmt"
	"slices"
	"strings"

	laravel "go.laravel.com"
	"go.laravel.com/console"
)

type screenCommand struct {
	route optionalText
	json  bool
}

// optionalText is a flag that knows whether it was given.
type optionalText struct {
	text  string
	given bool
}

func (o *optionalText) String() string        { return o.text }
func (o *optionalText) Set(text string) error { o.text, o.given = text, true; return nil }

func (*screenCommand) Name() string { return "ptah:screen" }
func (*screenCommand) Description() string {
	return "Summarize one screen: columns, filters, actions, permission, and settings"
}

func (s *screenCommand) Flags(flags *flag.FlagSet) {
	flags.Var(&s.route, "route", "Only the config of this `route`; empty for the global one")
	flags.BoolVar(&s.json, "json", false, "Print JSON")
}

func (*screenCommand) Arguments() []laravel.Argument {
	return []laravel.Argument{{Name: "MODEL", Description: "The table of the screen, its key, or a model name such as Product", Required: true}}
}

func (s *screenCommand) Run(ctx context.Context, c *console.Console) error {
	p := servicesOf(ctx)
	rows, err := p.findConfigs(ctx, c.Args[0])
	if err != nil {
		return err
	}
	if s.route.given {
		rows = slices.DeleteFunc(rows, func(row storedConfig) bool { return strings.Trim(row.route, "/") != strings.Trim(s.route.text, "/") })
	}
	if len(rows) == 0 {
		return fmt.Errorf("no screen configured for %q; see laravel ptah:map", c.Args[0])
	}
	var summaries []any
	var texts []string
	for _, row := range rows {
		summary := p.summarize(row)
		summaries = append(summaries, summary)
		texts = append(texts, p.summaryText(summary))
	}
	switch {
	case !s.json:
		c.Line(strings.Join(texts, "\n\n"))
	case len(summaries) == 1:
		printJSON(c, summaries[0])
	default:
		printJSON(c, summaries)
	}
	return nil
}

// shortName is the class in a PHP name: App\Models\Product is Product.
func shortName(name string) string { return name[strings.LastIndexAny(name, `\/`)+1:] }

// findConfigs finds the configs of a table, of a screen, or of a model name.
func (p *Ptah) findConfigs(ctx context.Context, input string) ([]storedConfig, error) {
	rows, err := storedConfigs(ctx)
	if err != nil {
		return nil, err
	}
	of := func(table string) []storedConfig {
		return slices.DeleteFunc(slices.Clone(rows), func(row storedConfig) bool { return row.model != table })
	}
	input = strings.TrimSpace(input)
	short := strings.ToLower(shortName(input))
	tables := []string{input, strings.ReplaceAll(input, `\`, "/")}
	if s := p.screens.find(input); s != nil {
		tables = append(tables, s.table)
	}
	tables = append(tables, plural(snake(shortName(input))))
	for _, table := range tables {
		if found := of(table); len(found) > 0 {
			return found, nil
		}
	}
	var matches []storedConfig
	for _, row := range rows {
		if row.isNamed(short) || slices.ContainsFunc(p.screens.allOf(row.model), func(s *Screen) bool {
			key := strings.ToLower(s.key)
			return key == short || key == plural(short)
		}) {
			matches = append(matches, row)
		}
	}
	if len(matches) == 0 || slices.ContainsFunc(matches, func(row storedConfig) bool { return row.model != matches[0].model }) {
		return nil, nil
	}
	return matches, nil
}

func (row storedConfig) isNamed(short string) bool {
	return strings.EqualFold(row.model, short) || strings.EqualFold(shortName(textAt(row.config, "crud")), short)
}

type screenSummary struct {
	Model      string   `json:"model"`
	Route      string   `json:"route"`
	Class      any      `json:"class"`
	Title      any      `json:"title"`
	Permission any      `json:"permission"`
	Gates      ordered  `json:"gates"`
	Hidden     []string `json:"hidden_buttons"`
	Columns    []string `json:"columns"`
	Filters    []string `json:"filters"`
	Actions    []string `json:"actions"`
	Styles     []string `json:"styles"`
	Joins      []string `json:"joins"`
	Hooks      ordered  `json:"hooks"`
	Settings   ordered  `json:"settings"`
	Warnings   []string `json:"warnings,omitempty"`
}

func (p *Ptah) summarize(row storedConfig) *screenSummary {
	cfg := row.config
	out := &screenSummary{
		Model: row.model, Route: row.route, Class: orElse(cfg["crud"], row.model), Title: cfg["displayName"],
		Permission: at(cfg, "permissions", "permissionIdentifier"),
		Hidden:     []string{}, Columns: []string{}, Filters: []string{}, Actions: []string{}, Styles: []string{}, Joins: []string{},
	}
	for _, c := range itemsOf(cfg["cols"]) {
		if asMap(c) == nil {
			continue
		}
		if textAt(c, "colsTipo") == "action" {
			text := fmt.Sprintf("%q %s %s", textOr(asMap(c), "colsNomeLogico", "?"), textOr(asMap(c), "actionType", "link"), textAt(c, "actionValue"))
			if gate := textAt(c, "actionPermission"); gate != "" {
				text += " perm=" + gate
			}
			out.Actions = append(out.Actions, text)
			continue
		}
		out.Columns = append(out.Columns, columnSummary(asMap(c)))
		if method := p.unregisteredMethod(c); method != "" {
			out.Warnings = append(out.Warnings, fmt.Sprintf("col %q: colsMetodoCustom %q is not registered — the cell shows the raw value", textAt(c, "colsNomeFisico"), method))
		}
	}
	for _, action := range []string{"create", "edit", "delete", "export", "restore"} {
		if gate, _ := at(cfg, "permissions", action).(string); gate != "" {
			out.Gates.set(action, gate)
		}
	}
	for _, button := range []string{"showCreateButton", "showEditButton", "showDeleteButton", "showTrashButton"} {
		if isFalse(at(cfg, "permissions", button)) {
			out.Hidden = append(out.Hidden, button)
		}
	}
	for _, f := range itemsOf(cfg["customFilters"]) {
		out.Filters = append(out.Filters, filterSummary(asMap(f)))
	}
	for _, s := range itemsOf(orElse(cfg["contitionStyles"], cfg["conditionStyles"])) {
		condition, _ := firstPresent(asMap(s), "condition", "op")
		out.Styles = append(out.Styles, fmt.Sprintf("%s %s %s", textOr(asMap(s), "field", "?"), firstFilled(scalarText(condition), "?"), encodeJSON(asMap(s)["value"])))
	}
	for _, j := range itemsOf(cfg["joins"]) {
		side := func(keys ...string) string {
			v, _ := firstPresent(asMap(j), keys...)
			return firstFilled(scalarText(v), "?")
		}
		out.Joins = append(out.Joins, fmt.Sprintf("%s %s on %s=%s", textOr(asMap(j), "type", "left"), side("table"), side("first", "joinLeftColumn"), side("second", "joinRightColumn")))
	}
	hooks := asMap(cfg["lifecycleHooks"])
	for _, name := range storedKeys(hooks) {
		handler, _ := hooks[name].(string)
		if spec := asMap(hooks[name]); spec != nil {
			handler = firstTruthy(spec, "handler", "code")
		}
		if handler != "" {
			out.Hooks.set(name, handler)
		}
	}
	out.Settings = settingsSummary(cfg)
	return out
}

func settingsSummary(cfg map[string]any) (out ordered) {
	put := func(key string, value any) {
		if value != nil && value != "" {
			out.set(key, value)
		}
	}
	size := func(v any) any {
		if phpEmpty(v) {
			return nil
		}
		return int64(len(itemsOf(v)))
	}
	put("perPage", at(cfg, "uiPreferences", "perPage"))
	if enabled := at(cfg, "exportConfig", "enabled"); enabled != nil {
		put("export", !phpEmpty(enabled))
	}
	if !phpEmpty(at(cfg, "importConfig", "enabled")) {
		put("import", orElse(at(cfg, "importConfig", "mode"), "create"))
	}
	put("kanban", at(cfg, "kanbanConfig", "field"))
	put("calendar", at(cfg, "calendarConfig", "start"))
	put("groupBy", cfg["groupBy"])
	put("companyField", cfg["companyField"])
	put("rowLink", cfg["configLinkLinha"])
	put("masterDetail", size(cfg["masterDetail"]))
	put("bulkActions", size(cfg["bulkActions"]))
	put("notifications", size(at(cfg, "notifications", "rules")))
	return out
}

func columnSummary(c map[string]any) string {
	var flags, extra []string
	flag := func(name string, on bool) {
		if on {
			flags = append(flags, name)
		}
	}
	flag("hidden", isFalse(c["colsVisibleList"]))
	flag("form", !isFalse(c["colsGravar"]) && !isFalse(c["colsEditableForm"]))
	flag("required", ptahBool(c["colsRequired"]))
	flag("filter", ptahBool(c["colsIsFilterable"]))

	set := func(key string) string {
		if phpEmpty(c[key]) {
			return ""
		}
		return scalarText(c[key])
	}
	note := func(name, value, dotted string) {
		if value != "" && dotted != "" {
			value += "." + dotted
		}
		if value != "" {
			extra = append(extra, name+"="+value)
		}
	}
	note("renderer", set("colsRenderer"), "")
	note("mask", set("colsMask"), "")
	note("rel", set("colsRelacao"), set("colsRelacaoExibe"))
	note("rel", set("colsRelacaoNested"), "")
	note("sd", shortName(set("colsSDModel")), set("colsSDLabel"))
	note("sd-service", set("colsSDService"), "")
	if options := itemsOf(c["colsSelect"]); len(options) > 0 {
		note("options", fmt.Sprint(len(options)), "")
	}
	note("sort", set("colsOrderBy"), "")
	note("computed", set("colsMetodoCustom"), "")
	rules := set("colsValidations")
	if list := asList(c["colsValidations"]); list != nil {
		rules = joinedText(list, "|")
	}
	note("rules", rules, "")
	note("perm", set("colsPermission"), "")

	text := fmt.Sprintf("%s  %s  %q", textOr(c, "colsNomeFisico", "?"), firstFilled(textAt(c, "colsTipo"), "text"), textAt(c, "colsNomeLogico"))
	if len(flags) > 0 {
		text += "  [" + strings.Join(flags, ",") + "]"
	}
	if len(extra) > 0 {
		text += "  " + strings.Join(extra, " ")
	}
	return text
}

func joinedText(list []any, separator string) string {
	texts := make([]string, len(list))
	for i, item := range list {
		texts[i] = scalarText(item)
	}
	return strings.Join(texts, separator)
}

func filterSummary(f map[string]any) string {
	parts := []string{textOr(f, "field", "?"), customFilterType(f)}
	if op := textAt(f, "defaultOperator"); op != "" && op != "=" {
		parts = append(parts, op)
	}
	path := strings.Trim(textAt(f, "whereHas")+"."+firstFilled(textAt(f, "colRelation"), textAt(f, "field_relation")), ".")
	if path != "" {
		parts = append(parts, "via "+path)
	}
	if label := textAt(f, "label"); label != "" {
		parts = append(parts, fmt.Sprintf("%q", label))
	}
	return strings.Join(parts, " ")
}

// unregisteredMethod is the colsMetodoCustom of a column when the application
// did not register its function.
func (p *Ptah) unregisteredMethod(c any) string {
	call := textAt(c, "colsMetodoCustom")
	if call == "" {
		return ""
	}
	parts := methodCall.FindStringSubmatch(call)
	if parts != nil && p.cellMethods[methodName(parts[1]+`\`+parts[2])] != nil {
		return ""
	}
	return call
}

func (p *Ptah) summaryText(s *screenSummary) string {
	head := s.Model + "  [global]"
	if s.Route != "" {
		head = s.Model + "  [route " + s.Route + "]"
	}
	if title := scalarText(s.Title); title != "" {
		head += fmt.Sprintf("  %q", title)
	}
	permission := scalarText(s.Permission)
	access := "permission: " + firstFilled(permission, "(none)")
	if len(s.Gates.keys) > 0 {
		access += "  gates: " + settingList(s.Gates, " ")
	}
	if len(s.Hidden) > 0 {
		access += "  off: " + strings.Join(s.Hidden, ",")
	}
	if permission != "" {
		access += "  " + p.enforcement(permission)
	}
	lines := []string{head, access}
	for _, section := range []struct {
		name  string
		items []string
	}{{"columns", s.Columns}, {"filters", s.Filters}, {"actions", s.Actions}, {"styles", s.Styles}, {"joins", s.Joins}} {
		if len(section.items) == 0 && section.name != "columns" {
			continue
		}
		lines = append(lines, fmt.Sprintf("%s (%d):", section.name, len(section.items)))
		for _, item := range section.items {
			lines = append(lines, "  "+item)
		}
	}
	if len(s.Hooks.keys) > 0 {
		lines = append(lines, "hooks: "+settingList(s.Hooks, "  "))
	}
	if len(s.Settings.keys) > 0 {
		lines = append(lines, "settings: "+settingList(s.Settings, "  "))
	}
	for _, warning := range s.Warnings {
		lines = append(lines, "warning: "+warning)
	}
	return strings.Join(lines, "\n")
}

func settingList(values ordered, separator string) string {
	var out []string
	for _, key := range values.keys {
		text := scalarText(values.values[key])
		switch on, isFlag := values.values[key].(bool); {
		case isFlag && on:
			text = "on"
		case isFlag:
			text = "off"
		case len(text) > 60:
			text = fmt.Sprintf("(inline, %d chars)", len(text))
		}
		out = append(out, key+"="+text)
	}
	return strings.Join(out, separator)
}

// enforcement says who answers for a permission.
func (p *Ptah) enforcement(identifier string) string {
	switch {
	case p.cfg.gateDriver():
		return fmt.Sprintf("(Gate: %s, %s…)", p.cfg.abilityOf(identifier, "read"), p.cfg.abilityOf(identifier, "update"))
	case p.cfg.enforced():
		return "(ptah roles)"
	}
	return "(NOT enforced: the permissions module is off, and the driver is ptah)"
}
