package ptah

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"unicode"

	laravel "go.laravel.com"
	"go.laravel.com/console"
)

// configCommands are the commands that read and write the configs.
func configCommands() []laravel.Command {
	return []laravel.Command{&configScreen{}, &relabelConfigs{}, &exportConfigs{}, &importConfigs{}, &configDoctor{}}
}

// configSections are the parts of a config that --only and --skip name.
var configSections = []string{"columns", "actions", "filters", "styles", "joins", "tabs", "charts", "general", "permissions"}

// chosenSections are the sections to work on. Without --only and --skip, all.
func chosenSections(only, skip []string) ([]string, error) {
	given := only
	if len(only) == 0 {
		given = skip
	}
	var names, unknown []string
	for _, name := range strings.Split(strings.Join(given, ","), ",") {
		if name = strings.TrimSpace(name); name == "" {
			continue
		}
		names = append(names, name)
		if !slices.Contains(configSections, name) {
			unknown = append(unknown, name)
		}
	}
	if len(unknown) > 0 {
		return nil, fmt.Errorf("Unknown section(s): %s. Valid: %s.", strings.Join(unknown, ", "), strings.Join(configSections, ", "))
	}
	return slices.DeleteFunc(slices.Clone(configSections), func(name string) bool {
		return slices.Contains(names, name) != (len(only) > 0)
	}), nil
}

// configDraft is a config while a command changes it.
type configDraft struct {
	config   map[string]any
	warnings []string
}

func (d *configDraft) warnf(format string, args ...any) {
	d.warnings = append(d.warnings, fmt.Sprintf(format, args...))
}

func (d *configDraft) add(list string, item map[string]any) {
	d.config[list] = append(itemsOf(d.config[list]), item)
}

// moveTotal takes the total out of a column and puts it where the listing reads
// it.
func (d *configDraft) moveTotal(column map[string]any) {
	field := textAt(column, "colsNomeFisico")
	for _, key := range []string{"totalizadorFormat", "totalizadorLabel"} {
		if _, ok := column[key]; ok {
			d.warnf("column '%s': %s has no effect, since the total uses the renderer of the column. Ignored.", field, key)
		}
	}
	if aggregate, _ := column["totalizadorType"].(string); aggregate != "" && field != "" {
		totals := slices.DeleteFunc(slices.Clone(asList(at(d.config, "totalizadores", "columns"))), func(v any) bool { return textAt(v, "field") == field })
		setAt(d.config, "totalizadores.enabled", true)
		setAt(d.config, "totalizadores.columns", append(totals, object{"field": field, "aggregate": strings.ToLower(aggregate)}))
	}
	for _, key := range []string{"totalizadorType", "totalizadorEnabled", "totalizadorFormat", "totalizadorLabel"} {
		delete(column, key)
	}
}

// putColumn adds a column, or changes the one of the same field: only the keys
// of set, or every key when set is nil. It returns what it did.
func (d *configDraft) putColumn(column map[string]any, set []string) string {
	d.moveTotal(column)
	for _, item := range itemsOf(d.config["cols"]) {
		current := asMap(item)
		if current == nil || textAt(current, "colsNomeFisico") != textAt(column, "colsNomeFisico") || current["colsTipo"] == "action" {
			continue
		}
		if _, ok := column["colsSelect"]; ok {
			delete(current, "colsSelectOrder")
		}
		for key, value := range column {
			if set == nil || slices.Contains(set, key) {
				current[key] = value
			}
		}
		return "updated"
	}
	d.add("cols", column)
	return "added"
}

// putAction adds an action, or replaces the one of the same name.
func (d *configDraft) putAction(action map[string]any) string {
	column := actionColumn(action)
	for _, item := range itemsOf(d.config["cols"]) {
		if current := asMap(item); textAt(current, "colsTipo") == "action" && textAt(current, "colsNomeLogico") == column["colsNomeLogico"] {
			clear(current)
			maps.Copy(current, column)
			return "updated"
		}
	}
	d.add("cols", column)
	return "added"
}

func (d *configDraft) summarize(c *console.Console) {
	c.NewLine()
	c.Info("Configuration Summary:")
	actions := 0
	for _, item := range itemsOf(d.config["cols"]) {
		if textAt(item, "colsTipo") == "action" {
			actions++
		}
	}
	for _, line := range []struct {
		name  string
		count int
	}{
		{"Columns", len(itemsOf(d.config["cols"]))}, {"Actions", actions}, {"Filters", len(itemsOf(d.config["customFilters"]))},
		{"Styles", len(itemsOf(d.config["contitionStyles"]))}, {"Joins", len(itemsOf(d.config["joins"]))},
	} {
		c.Linef("- %s: %d", line.name, line.count)
	}
	if tabs := asList(d.config["tabs"]); len(tabs) > 0 {
		c.Linef("- Tabs: %d", len(tabs))
	}
	if charts := asList(d.config["charts"]); len(charts) > 0 {
		c.Linef("- Charts: %d", len(charts))
	}
	c.NewLine()
}

// repeated is an option that may come more than once.
type repeated []string

func (r *repeated) String() string         { return strings.Join(*r, ", ") }
func (r *repeated) Set(value string) error { *r = append(*r, value); return nil }

// configScreen is ptah:config.
type configScreen struct {
	columns, actions, filters, styles, joins, tabs, charts, settings, permissions repeated
	only, skip                                                                    repeated
	list, reset, force, dryRun, nonInteractive                                    bool
	importFile, exportFile, route                                                 string
}

func (*configScreen) Name() string { return "ptah:config" }
func (*configScreen) Description() string {
	return "Configure a screen: with options, or answering questions"
}

func (*configScreen) Arguments() []laravel.Argument {
	return []laravel.Argument{{Name: "model", Description: "The table, or the key of a registered screen", Required: true}}
}

func (s *configScreen) Flags(flags *flag.FlagSet) {
	flags.Var(&s.columns, "column", "Add or change a column: `field:type[:modifier][:key=value]`")
	flags.Var(&s.actions, "action", "Add or change an action: `name:type:value[:key=value]`")
	flags.Var(&s.filters, "filter", "Add a filter: `field:type[:key=value]`")
	flags.Var(&s.styles, "style", "Add a row style: `field:condition:value:css`")
	flags.Var(&s.joins, "join", "Add a JOIN: `type:table:first=second[:select=column:alias]`")
	flags.Var(&s.tabs, "tab", "Add or replace a tab over the listing: `key:label=Label:color=danger:where=field = value;other IN a,b`")
	flags.Var(&s.charts, "chart", "Add or replace a chart over the listing: `key:type=breakdown:label=Label:group_by=field`, or key:type=trend:aggregate=sum:field=total:group=month:days=365")
	flags.Var(&s.settings, "set", "Change a setting: `key=value`")
	flags.Var(&s.permissions, "permission", "Change a permission: `action=ability`")
	flags.BoolVar(&s.list, "list", false, "Show the config")
	flags.BoolVar(&s.reset, "reset", false, "Delete the config, after a confirmation")
	flags.StringVar(&s.importFile, "import", "", "Read the config from a JSON `file`")
	flags.StringVar(&s.exportFile, "export", "", "Write the config to a JSON `file`")
	flags.BoolVar(&s.nonInteractive, "non-interactive", false, "Never start the questions")
	flags.StringVar(&s.route, "route", "", "The `route` of the config; without it, the global one")
	flags.BoolVar(&s.force, "force", false, "Accepted for ptah PHP; it does nothing")
	flags.BoolVar(&s.dryRun, "dry-run", false, "Show the result without saving it")
	flags.Var(&s.only, "only", "Work on these `sections`: "+strings.Join(configSections, ", "))
	flags.Var(&s.skip, "skip", "Leave these `sections` out")
}

func (s *configScreen) Run(ctx context.Context, c *console.Console) error {
	tables := newCatalog("", nil)
	table, err := servicesOf(ctx).resolveTable(ctx, tables, c.Args[0])
	if err != nil {
		return err
	}
	if table == "" {
		c.Errorf("Model '%s' not found.", c.Args[0])
		c.Line("  Give a table, the key of a registered screen, or the model of a config of ptah PHP.")
		return console.Exit(1)
	}
	if s.force {
		c.Warn("--force has no effect: the command always merges into the existing config, and --reset always asks.")
	}
	sections, err := chosenSections(s.only, s.skip)
	if err != nil {
		c.Error(err.Error())
		return console.Exit(1)
	}
	switch {
	case s.list:
	case s.reset:
		return s.forget(ctx, c, table)
	case s.importFile != "":
		return s.load(ctx, c, tables, table)
	}

	config, err := findStoredConfig(ctx, table, s.route)
	if screen := servicesOf(ctx).screens.byTable(table); err == nil && screen != nil {
		config, err = screen.orDefault(config)
	}
	if err != nil {
		return err
	}
	if config == nil {
		config = object{"cols": []any{}, "joins": []any{}, "permissions": []any{}}
	}
	switch {
	case s.list:
		showConfigTables(c, config, table)
		return nil
	case s.exportFile != "":
		if err := os.WriteFile(s.exportFile, prettyJSON(config), 0o644); err != nil {
			return failed("exporting a config", err)
		}
		c.Successf("Configuration exported to %s", s.exportFile)
		return nil
	}

	draft := &configDraft{config: config}
	options := slices.Concat(s.columns, s.actions, s.filters, s.styles, s.joins, s.tabs, s.charts, s.settings, s.permissions)
	if s.nonInteractive || len(options) > 0 {
		c.Infof("Changing the config of %s...", table)
		if err := s.apply(c, draft, sections); err != nil {
			c.Error(err.Error())
			return console.Exit(1)
		}
	} else if err := runWizard(ctx, c, draft, table, sections); err != nil {
		return err
	}
	draft.summarize(c)
	if s.dryRun {
		c.Warn("Dry-run mode: No changes were saved.")
		return nil
	}
	if err := saveOrRefuse(ctx, c, table, s.route, draft.config); err != nil {
		return err
	}
	c.Success("Configuration saved.")
	return nil
}

func (s *configScreen) forget(ctx context.Context, c *console.Console, table string) error {
	scope := "global config"
	if s.route != "" {
		scope = "route '" + s.route + "'"
	}
	sure, err := c.Confirm(ctx, fmt.Sprintf("Are you sure you want to reset configuration for %s (%s)?", table, scope), false)
	if err != nil {
		return err
	}
	if !sure {
		c.Info("Reset cancelled.")
		return nil
	}
	if _, err := execute(ctx, frag("delete from crud_configs where model = ? and route = ?", table, s.route)); err != nil {
		return failed("resetting a config", err)
	}
	c.Success("Configuration reset.")
	return nil
}

// load is --import.
func (s *configScreen) load(ctx context.Context, c *console.Console, tables *catalog, table string) error {
	text, err := os.ReadFile(s.importFile)
	if err != nil {
		c.Errorf("File not found: %s", s.importFile)
		return console.Exit(1)
	}
	file, err := readConfigFile(text)
	if err != nil {
		c.Error(err.Error())
		return console.Exit(1)
	}
	if file.table != "" || file.model != "" {
		other, err := file.tableName(ctx, tables)
		if err != nil {
			return err
		}
		if other != table {
			c.Errorf("This export is for %s, not %s. Use ptah:config:import-all, or the right model.", cmp.Or(file.model, other), table)
			return console.Exit(1)
		}
	}
	if _, ok := file.config["cols"]; !ok {
		c.Warn(`This configuration has no "cols": the screen will show no columns.`)
	}
	if err := saveOrRefuse(ctx, c, table, cmp.Or(s.route, file.route), file.config); err != nil {
		return err
	}
	c.Successf("Configuration imported from %s", s.importFile)
	return nil
}

// saveOrRefuse saves a config, or shows why it was refused and exits with 1.
func saveOrRefuse(ctx context.Context, c *console.Console, table, route string, config map[string]any) error {
	err := saveConfig(ctx, table, route, config)
	problem, ok := errors.AsType[*configError](err)
	if !ok {
		return err
	}
	c.Error(problem.message)
	for _, detail := range []struct{ name, text string }{
		{"Path", problem.path}, {"Value", problem.actual}, {"Expected", problem.expected}, {"Valid", strings.Join(problem.options, ", ")}, {"Suggestion", problem.suggestion},
	} {
		if detail.text != "" {
			c.Linef("  %s: %s", detail.name, detail.text)
		}
	}
	return console.Exit(1)
}

// apply runs the options of the command line over the config.
func (s *configScreen) apply(c *console.Console, draft *configDraft, sections []string) error {
	var err error
	each := func(section string, options []string, run func(option string) error) {
		if !slices.Contains(sections, section) {
			return
		}
		for _, option := range options {
			if err != nil {
				return
			}
			err = run(option)
			for _, warning := range draft.warnings {
				c.Warn(warning)
			}
			draft.warnings = nil
		}
	}
	each("columns", s.columns, func(option string) error {
		parsed := parseColumn(option)
		field := textAt(parsed.column, "colsNomeFisico")
		for _, name := range parsed.unknown {
			hint := ""
			if meant := suggestOption(name); meant != "" {
				hint = "; did you mean `" + meant + "`?"
			}
			draft.warnf("unknown option '%s' on column '%s': it is stored, but nothing reads it%s", name, field, hint)
		}
		c.Linef("  %s column '%s'", draft.putColumn(parsed.column, parsed.set), field)
		return nil
	})
	each("actions", s.actions, func(option string) error {
		action, err := parseAction(option)
		if err == nil {
			c.Linef("  %s action '%s'", draft.putAction(action), textAt(action, "colsNomeLogico"))
		}
		return err
	})
	each("filters", s.filters, func(option string) error {
		if stray := strayFilterParts(option); len(stray) > 0 {
			draft.warnf(`--filter "%s": ignored "%s"; after field:type only key=value is read (operator=LIKE, label=...). See ptah:docs filter`, option, strings.Join(stray, `", "`))
		}
		draft.add("customFilters", parseFilter(option))
		return nil
	})
	each("styles", s.styles, func(option string) error {
		rule, err := parseStyle(option)
		if err == nil {
			draft.add("contitionStyles", rule)
		}
		return err
	})
	each("joins", s.joins, func(option string) error {
		join, err := parseJoin(option)
		if err == nil {
			draft.add("joins", join)
		}
		return err
	})
	// The same key again replaces the tab, or the chart.
	keyed := func(section string, item map[string]any) {
		items := asList(draft.config[section])
		if i := slices.IndexFunc(items, func(old any) bool { return textAt(old, "key") == item["key"] }); i >= 0 {
			items[i] = item
		} else {
			draft.config[section] = append(items, item)
		}
	}
	each("tabs", s.tabs, func(option string) error {
		tab := parseTab(option)
		if problem := tabProblem(tab); problem != "" {
			return fmt.Errorf("--tab %q: %s", option, problem)
		}
		keyed("tabs", tab)
		return nil
	})
	each("charts", s.charts, func(option string) error {
		chart := parseChart(option)
		if problem := chartProblem(chart); problem != "" {
			return fmt.Errorf("--chart %q: %s", option, problem)
		}
		keyed("charts", chart)
		return nil
	})
	each("general", s.settings, func(option string) error {
		name, text, _ := strings.Cut(option, "=")
		path := settingPath(name)
		if path == "" {
			draft.warnf(`--set "%s": no screen reads it (there is no cache or pagination switch per screen). Ignored.`, name)
			return nil
		}
		if path != name {
			c.Linef("  --set %s is %s", name, path)
		}
		setAt(draft.config, path, settingValue(path, text))
		return nil
	})
	each("permissions", s.permissions, func(option string) error {
		name, text, _ := strings.Cut(option, "=")
		permissions := merged(asMap(draft.config["permissions"]), object{name: typedOrNull(text)})
		draft.config["permissions"] = permissions
		return nil
	})
	return err
}

// relabelConfigs is ptah:config:relabel.
type relabelConfigs struct{ dryRun, all bool }

func (*relabelConfigs) Name() string { return "ptah:config:relabel" }
func (*relabelConfigs) Description() string {
	return "Write the labels of the columns again, with their accents"
}

func (l *relabelConfigs) Flags(flags *flag.FlagSet) {
	flags.BoolVar(&l.dryRun, "dry-run", false, "Show the new labels without saving them")
	flags.BoolVar(&l.all, "all", false, "Change the labels someone wrote too")
}

// withoutAccents keeps the case, which foldText does not.
func withoutAccents(text string) string {
	var out strings.Builder
	for _, r := range text {
		plain := string(r)
		if r > unicode.MaxASCII {
			plain = foldText(plain)
			if unicode.IsUpper(r) {
				plain = strings.ToUpper(plain)
			}
		}
		out.WriteString(plain)
	}
	return out.String()
}

// relabel writes the new labels in config, and returns field, before, and
// after of each one. Without all, only a missing accent changes a label.
func relabel(config map[string]any, all bool) [][]string {
	var changes [][]string
	for _, item := range asList(config["cols"]) {
		c := asMap(item)
		if phpEmpty(c["colsNomeFisico"]) || c["colsTipo"] == "action" {
			continue
		}
		field, before := textAt(c, "colsNomeFisico"), textAt(c, "colsNomeLogico")
		after := fieldLabel(field)
		if before != after && (all || withoutAccents(before) == withoutAccents(after)) {
			c["colsNomeLogico"] = after
			changes = append(changes, []string{field, before, after})
		}
	}
	return changes
}

func (l *relabelConfigs) Run(ctx context.Context, c *console.Console) error {
	configs, err := storedConfigs(ctx)
	if err != nil {
		return err
	}
	configs = slices.DeleteFunc(configs, func(stored storedConfig) bool {
		changes := relabel(stored.config, l.all)
		if len(changes) > 0 {
			c.Line("  " + stored.label())
			c.Table([]string{"Field", "Before", "After"}, changes)
		}
		return len(changes) == 0
	})
	if len(configs) == 0 {
		c.Info("Nothing to relabel: every label is up to date, or someone wrote it (--all changes those too).")
		return nil
	}
	if l.dryRun {
		c.Info("Dry-run: no changes were saved.")
		return nil
	}
	sure, err := c.Confirm(ctx, "Apply the labels above?", false)
	if err != nil {
		return err
	}
	if !sure {
		c.Warn("Nothing was saved.")
		return nil
	}
	tables := newCatalog("", nil)
	for _, stored := range configs {
		problem, err := checkConfig(stored.config, func(name string) (bool, error) { return tables.hasTable(ctx, name) })
		if err != nil {
			return err
		}
		if problem != nil {
			c.Errorf("%s: %s. Nothing was saved.", stored.label(), problem.message)
			return console.Exit(1)
		}
	}
	for _, stored := range configs {
		if err := rewriteConfig(ctx, stored.id, stored.config); err != nil {
			return err
		}
	}
	c.Successf("Relabeled %d config(s).", len(configs))
	return nil
}
