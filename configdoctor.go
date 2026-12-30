package ptah

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"go.laravel.com/config"
	"go.laravel.com/console"
)

// The levels of a finding. An error makes ptah:config:doctor fail.
const (
	levelError   = "error"
	levelWarning = "warning"
	levelFixed   = "fixed"
)

// finding is something wrong with a config that no screen says, or something
// the doctor repaired.
type finding struct{ level, text string }

// configFacts is what an audit compares a config with. A nil field was not
// read, and its checks do not run.
type configFacts struct {
	tables map[string]bool
	// objects and qualified are the permission keys, alone and with their page.
	objects, qualified grantMap
	// pages are the pages that have each permission key.
	pages map[string][]string
	roles map[string]bool
	users map[string]bool
}

func (p *Ptah) configFacts(ctx context.Context, configs []storedConfig) (*configFacts, error) {
	facts := &configFacts{tables: map[string]bool{}}
	schema := "'public'"
	if onMySQL(ctx) {
		schema = "database()"
	}
	rows, err := selectRecords(ctx, frag("select table_name::text as name from information_schema.tables where table_schema = "+schema))
	if err != nil {
		return nil, failed("reading the tables", err)
	}
	for _, row := range rows {
		facts.tables[textAt(row, "name")] = true
	}
	if facts.tables["ptah_page_objects"] && facts.tables["ptah_pages"] {
		rows, err := selectRecords(ctx, frag("select o.obj_key, o.section, p.slug from ptah_page_objects o left join ptah_pages p on p.id = o.page_id order by p.slug"))
		if err != nil {
			return nil, failed("reading the permission keys", err)
		}
		facts.objects, facts.qualified = grantMaps(rows, true)
		facts.pages = map[string][]string{}
		for _, row := range rows {
			if key, page := textAt(row, "obj_key"), textAt(row, "slug"); page != "" && !slices.Contains(facts.pages[key], page) {
				facts.pages[key] = append(facts.pages[key], page)
			}
		}
	}
	if facts.tables["ptah_roles"] {
		rows, err := selectRecords(ctx, frag("select name from ptah_roles"))
		if err != nil {
			return nil, failed("reading the roles", err)
		}
		facts.roles = map[string]bool{}
		for _, row := range rows {
			facts.roles[strings.ToLower(strings.TrimSpace(textAt(row, "name")))] = true
		}
	}
	var wanted []any
	for _, stored := range configs {
		for _, rule := range itemsOf(at(stored.config, "notifications", "rules")) {
			if id, err := strconv.ParseInt(strings.TrimSpace(textAt(rule, "audienceValue")), 10, 64); err == nil && textAt(rule, "audience") == "user" {
				wanted = append(wanted, id)
			}
		}
	}
	if len(wanted) > 0 && facts.tables["users"] {
		in := strings.TrimSuffix(strings.Repeat("?, ", len(wanted)), ", ")
		rows, err := selectRecords(ctx, frag("select id from users where id in ("+in+")", wanted...))
		if err != nil {
			return nil, failed("reading the users of the rules", err)
		}
		facts.users = map[string]bool{}
		for _, row := range rows {
			facts.users[textAt(row, "id")] = true
		}
	}
	return facts, nil
}

// audit collects the findings of one config.
type audit struct {
	p      *Ptah
	facts  *configFacts
	label  string
	config map[string]any
	// fix repairs the config in place; changed says that it did.
	fix, changed bool
	findings     []finding
}

// auditConfig looks for what a config asks for and never gets: keys nothing
// reads, handlers nobody registered, people who do not exist. With fix it
// repairs the old names in config, and reports whether it changed anything.
func (p *Ptah) auditConfig(facts *configFacts, label string, config map[string]any, fix bool) (findings []finding, changed bool) {
	a := &audit{p: p, facts: facts, label: label, config: config, fix: fix}
	a.columns()
	a.handlers()
	a.identifier()
	a.selects()
	a.oldLists()
	a.oldSettings()
	a.styles()
	for i, item := range itemsOf(config["cols"]) {
		if c := asMap(item); c != nil {
			a.permission(i, c)
			if c["colsTipo"] == "searchdropdown" {
				a.lookup(c)
			}
		}
	}
	a.notifications()
	return a.findings, a.changed
}

func (a *audit) say(level, what, where, detail string, args ...any) {
	where = strings.TrimSpace("[" + a.label + "] " + where)
	a.findings = append(a.findings, finding{level, what + " " + where + ": " + fmt.Sprintf(detail, args...)})
}

// repair says what is wrong or, with fix, runs change and says what it did.
func (a *audit) repair(level, what, where, detail string, change func() string) {
	if !a.fix {
		a.say(level, what, where, "%s; run with --fix", detail)
		return
	}
	a.changed = true
	a.say(levelFixed, what, where, "%s", change())
}

func fieldName(c map[string]any) string { return firstFilled(textAt(c, "colsNomeFisico"), "?") }

func (a *audit) columns() {
	columns := itemsOf(a.config["cols"])
	if len(columns) == 0 {
		a.say(levelWarning, "no columns", "", "the listing would render empty")
	}
	for _, item := range columns {
		c := asMap(item)
		field := fieldName(c)
		if kind := textAt(c, "colsTipo"); isPluginKind(kind) && a.p.types[kind] == nil {
			plugin, _, _ := strings.Cut(kind, ".")
			a.say(levelError, "field type of a plugin", field, "the type '%s' is of the plugin '%s', which is not installed: the field is read-only", kind, plugin)
		}
		for _, key := range storedKeys(c) {
			if strings.HasPrefix(key, "cols") && !slices.Contains(columnKeys, key) {
				hint := ""
				if closest := closestColumnKey(key); closest != "" {
					hint = "; did you mean " + closest + "?"
				}
				a.say(levelWarning, "unknown column key", field+"."+key, "nothing reads it%s", hint)
			}
		}
		for _, rule := range asList(c["colsValidations"]) {
			text, _ := rule.(string)
			if target, ok := strings.CutPrefix(text, "unique:"); ok {
				target, _, _ = strings.Cut(target, ",")
				target = strings.TrimSpace(target)
				if !a.facts.tables[target] && !a.facts.tables[tableOfModel(target)] {
					a.say(levelWarning, "unique rule not enforced", field, "'%s' names no table '%s', so duplicates are accepted", text, target)
				}
			}
		}
		if helper, _ := c["colsHelper"].(string); helper != "" && !slices.Contains(columnHelpers, helper) {
			a.say(levelWarning, "unknown colsHelper", field, "'%s' does not format a value (%s); the help text below a field is colsHelpText", helper, strings.Join(columnHelpers, ", "))
		}
	}
}

// handlers finds the hooks and the bulk actions that nothing runs.
func (a *audit) handlers() {
	hooks := asMap(a.config["lifecycleHooks"])
	for _, name := range storedKeys(hooks) {
		code, _ := hooks[name].(string)
		if declared := asMap(hooks[name]); declared != nil {
			code = scalarText(orElse(declared["handler"], declared["code"]))
		}
		if code = strings.TrimSpace(code); code != "" {
			a.say(levelError, "hook not run", name, "'%s' is declared in the config, and only the functions of Screen.Hooks run", code)
		}
	}
	for _, tab := range asList(a.config["tabs"]) {
		if problem := tabProblem(tab); problem != "" {
			key, _ := at(tab, "key").(string)
			a.say(levelError, "tab not shown", "'"+firstFilled(key, "?")+"'", "%s", problem)
		}
	}
	for _, chart := range asList(a.config["charts"]) {
		if problem := chartProblem(chart); problem != "" {
			key, _ := at(chart, "key").(string)
			a.say(levelError, "chart not shown", "'"+firstFilled(key, "?")+"'", "%s", problem)
		}
	}
	for _, item := range itemsOf(a.config["bulkActions"]) {
		if handler, _, ok := strings.Cut(textAt(item, "method"), "@"); ok && a.p.bulk[handler] == nil && a.p.bulk[shortClass(handler)] == nil {
			a.say(levelError, "bulk action without a handler", "'"+firstFilled(textAt(item, "action"), "?")+"'", "'%s' was not registered with Ptah.BulkHandler, so the action does nothing", handler)
		}
	}
}

func (a *audit) identifier() {
	permissions := asMap(a.config["permissions"])
	if phpEmpty(permissions["identifier"]) || !phpEmpty(permissions["permissionIdentifier"]) {
		return
	}
	a.repair(levelError, "old permission key", "", "'identifier' is not read, only 'permissionIdentifier', so this screen is NOT protected", func() string {
		permissions["permissionIdentifier"] = permissions["identifier"]
		delete(permissions, "identifier")
		return "'identifier' is now 'permissionIdentifier'"
	})
}

// selects finds options outside the {"Label": "value"} that ptah PHP draws.
func (a *audit) selects() {
	check := func(where string, entry map[string]any, source string) {
		options := selectOptions(entry[source], optionOrder(entry))
		if len(options) == 0 {
			a.say(levelError, "unreadable select", where, "its options are not a map of label to value, so it renders empty; write them again")
			return
		}
		stored, order := storedOptions(options)
		if reflect.DeepEqual(entry["colsSelect"], any(stored)) && entry["options"] == nil {
			return
		}
		a.repair(levelWarning, "select outside the map of label to value", where, "ptah PHP does not draw it", func() string {
			entry["colsSelect"] = stored
			if order != nil {
				entry["colsSelectOrder"] = order
			}
			delete(entry, "options")
			return fmt.Sprintf("%d option(s) normalized", len(options))
		})
	}
	for _, item := range itemsOf(a.config["cols"]) {
		if c := asMap(item); c["colsTipo"] == "select" && !phpEmpty(c["colsSelect"]) {
			check("cols."+fieldName(c), c, "colsSelect")
		}
	}
	for _, item := range itemsOf(a.config["customFilters"]) {
		filter := asMap(item)
		where := "customFilters." + firstFilled(textAt(filter, "field"), "?")
		if !phpEmpty(filter["colsSelect"]) {
			check(where, filter, "colsSelect")
		} else if !phpEmpty(filter["options"]) {
			check(where, filter, "options")
		}
	}
}

// oldLists finds the lists that changed their name: styles, filters, and
// actions, which became columns.
func (a *audit) oldLists() {
	move := func(from, to string, convert func(map[string]any) map[string]any) {
		old := itemsOf(a.config[from])
		if len(old) == 0 {
			return
		}
		a.repair(levelError, "old list '"+from+"'", "", fmt.Sprintf("the screen reads '%s', so its %d item(s) do nothing", to, len(old)), func() string {
			current, moved := itemsOf(a.config[to]), 0
			for _, item := range old {
				if converted := convert(asMap(item)); converted != nil {
					current = append(current, converted)
					moved++
				}
			}
			a.config[to] = append([]any{}, current...)
			delete(a.config, from)
			return fmt.Sprintf("%d item(s) moved to '%s'", moved, to)
		})
	}
	move("styles", "contitionStyles", styleRule)
	move("filters", "customFilters", filterRule)
	var labels []string
	for _, item := range itemsOf(a.config["cols"]) {
		if textAt(item, "colsTipo") == "action" {
			labels = append(labels, textAt(item, "colsNomeLogico"))
		}
	}
	move("actions", "cols", func(action map[string]any) map[string]any {
		column := actionColumn(action)
		if action == nil || slices.Contains(labels, textAt(column, "colsNomeLogico")) {
			return nil
		}
		return column
	})
}

func (a *audit) oldSettings() {
	var names []string
	for _, alias := range settingAliases {
		names = append(names, alias.name)
	}
	names = slices.DeleteFunc(append(names, unreadSettings...), func(name string) bool { _, ok := a.config[name]; return !ok })
	if len(names) == 0 {
		return
	}
	list := strings.Join(names, ", ")
	a.repair(levelWarning, "old settings", "", list+" at the top of the config are not read (itemsPerPage is uiPreferences.perPage, exportEnabled is exportConfig.enabled)", func() string {
		for _, name := range names {
			if path := settingPath(name); path != "" && at(a.config, strings.Split(path, ".")...) == nil {
				setAt(a.config, path, a.config[name])
			}
			delete(a.config, name)
		}
		return list + " moved or removed"
	})
}

func (a *audit) styles() {
	for i, item := range itemsOf(a.config["contitionStyles"]) {
		if styleRule(asMap(item)) == nil {
			a.say(levelWarning, "unusable row style", "#"+strconv.Itoa(i), "without a field and a style, or with an unknown condition, it never applies")
		}
	}
}

func (a *audit) permission(i int, c map[string]any) {
	key := strings.TrimSpace(textAt(c, "colsPermission"))
	if key == "" || a.facts.objects == nil {
		return
	}
	if index := (grantIndex{a.facts.objects, a.facts.qualified}); !index.allows(key, Read) {
		a.say(levelWarning, "unknown column permission", firstFilled(textAt(c, "colsNomeFisico"), strconv.Itoa(i)), "'%s' is not a permission key, so only a MASTER sees the column", key)
	}
}

var labelMasks = []string{"cnpj", "cpf", "money", "phone", "date"}

// lookupKeys are the old names of the keys of a searchdropdown.
var lookupKeys = []struct{ old, key string }{
	{"colsSDMode", "colsSDTipo"}, {"colsSDValueField", "colsSDValor"}, {"colsSDLabelField", "colsSDLabel"}, {"colsSDOrderBy", "colsSDOrder"},
}

func (a *audit) lookup(c map[string]any) {
	field := fieldName(c)
	warn := func(what, detail string, args ...any) {
		a.say(levelWarning, "searchdropdown: "+what, field, detail, args...)
	}

	if limit := c["colsSDLimit"]; limit != nil && !(isNumeric(limit) && intValue(limit) >= 1) {
		warn("invalid colsSDLimit", "'%s' is not a whole number from 1", scalarText(limit))
	}
	for _, key := range []string{"colsSDMaskOne", "colsSDMaskTwo", "colsSDMaskThree"} {
		if mask := textAt(c, key); mask != "" && mask != "defaultMask" && !slices.Contains(labelMasks, mask) {
			warn("unknown mask", "%s='%s' is none of %s, so the value shows as it is", key, mask, strings.Join(labelMasks, ", "))
		}
	}
	mode, _ := c["colsSDMode"].(string)
	validMode := mode == "model" || mode == "service"
	if c["colsSDMode"] != nil && !validMode {
		warn("invalid colsSDMode", "'%s' is neither 'model' nor 'service', so 'model' applies", scalarText(c["colsSDMode"]))
	}
	for _, x := range lookupKeys {
		value, old := c[x.old]
		if _, current := c[x.key]; !old || current || x.old == "colsSDMode" && !validMode {
			continue
		}
		a.repair(levelWarning, "searchdropdown: old key", field, "'"+x.old+"' without '"+x.key+"', its name today", func() string {
			c[x.key] = value
			return "'" + x.old + "' copied to '" + x.key + "'"
		})
	}
	if text, ok := c["colsSDFilters"].(string); ok && text != "" {
		if _, err := decodeJSON([]byte(text)); err != nil {
			warn("malformed colsSDFilters", "it is not JSON, so it is ignored")
		}
	} else if v := c["colsSDFilters"]; !ok && v != nil && !isCollection(v) {
		warn("malformed colsSDFilters", "it is not a list of filters, so it is ignored")
	}
	columns := asList(c["colsSDArraySearch"])
	if columns == nil {
		columns = trimmedList(textAt(c, "colsSDArraySearch"))
	}
	for _, column := range columns {
		if name := strings.TrimSpace(scalarText(column)); name != "" && !isSafe(name) {
			warn("unsafe search column", "'%s' is not the name of a column, so it is never searched", name)
		}
	}
	if kind := orElse(c["colsSDTipo"], c["colsSDMode"]); kind != "service" {
		return
	}
	target := scalarText(orElse(c["colsSDModel"], c["colsSdTable"]))
	if service, method := textAt(c, "colsSDService"), textAt(c, "colsSDServiceMethod"); target == "" && service != "" && method != "" {
		target = strings.TrimRight(service, `\/`) + `\` + method
	}
	if source, _ := a.p.lookupSource(target); target != "" && source == nil {
		a.say(levelError, "searchdropdown: service without a source", field, "'%s' was not registered with Ptah.LookupSource, so the dropdown finds nothing", target)
	}
}

func (a *audit) notifications() {
	for i, item := range itemsOf(at(a.config, "notifications", "rules")) {
		where := "#" + strconv.Itoa(i)
		warn := func(what, detail string, args ...any) {
			a.say(levelWarning, "notifications: "+what, where, detail, args...)
		}
		rule := asMap(item)
		if rule == nil {
			warn("malformed rule", "it is not an object, so it is skipped")
			continue
		}
		audience, value := textAt(rule, "audience"), strings.TrimSpace(textAt(rule, "audienceValue"))
		needs := map[string]string{"user": "the id of a user", "role": "the name of a role"}[audience]
		if needs != "" && value == "" {
			warn("audience without a value", "'%s' needs %s, so the rule reaches nobody", audience, needs)
			continue
		}
		if audience == "role" && a.facts.roles != nil && !a.facts.roles[strings.ToLower(value)] {
			warn("unknown role", "no role is named '%s', so the rule reaches nobody", value)
		}
		if audience == "user" && !a.facts.users[value] {
			warn("unknown user", "no user has the id '%s', so the rule reaches nobody", value)
		}
		if strings.TrimSpace(textAt(rule, "title")) == "" {
			warn("empty title", "a rule without a title is dropped")
		}
	}
}

// configDoctor is ptah:config:doctor.
type configDoctor struct {
	fix                        bool
	file, inline, model, route string
}

func (*configDoctor) Name() string { return "ptah:config:doctor" }
func (*configDoctor) Description() string {
	return "Find what the configs of the screens ask for and never get"
}

func (d *configDoctor) Flags(flags *flag.FlagSet) {
	flags.BoolVar(&d.fix, "fix", false, "Repair the old keys of the stored configs")
	flags.StringVar(&d.file, "file", "", "Check the config in this `file` instead of the stored ones")
	flags.StringVar(&d.inline, "config", "", "Check this `JSON` instead of the stored configs")
	flags.StringVar(&d.model, "model", "", "The `model` or table of --file or --config")
	flags.StringVar(&d.route, "route", "", "The `route` of --file or --config")
}

// report prints findings and counts them.
type report struct {
	c      *console.Console
	counts map[string]int
}

func (r *report) add(findings ...finding) {
	tones := map[string]console.Tone{levelError: console.Error, levelWarning: console.Warning, levelFixed: console.Success}
	for _, f := range findings {
		r.counts[f.level]++
		r.c.Line(r.c.Paint(tones[f.level], fmt.Sprintf("%-7s", f.level)) + "  " + f.text)
	}
}

func (d *configDoctor) Run(ctx context.Context, c *console.Console) error {
	p := servicesOf(ctx)
	tables := newCatalog("", nil)
	given := d.file != "" || d.inline != ""
	if given && d.fix {
		c.Error("--fix rewrites stored configs; it does not apply to --file or --config.")
		return console.Exit(1)
	}
	var configs []storedConfig
	var err error
	if given {
		configs, err = d.candidate(ctx, c, tables)
	} else {
		configs, err = storedConfigs(ctx)
	}
	if err != nil {
		return err
	}
	if len(configs) == 0 {
		c.Info("No config found: nothing to check.")
		return nil
	}
	facts, err := p.configFacts(ctx, configs)
	if err != nil {
		return err
	}

	found := &report{c, map[string]int{}}
	routes, sharing := map[string][]string{}, map[string][]string{}
	rules := false
	for _, stored := range configs {
		// The runtime looks a config up by its table; an old one may have a
		// model instead.
		table := stored.table
		if !facts.tables[table] {
			if table, err = p.resolveTable(ctx, tables, stored.table); err != nil {
				return err
			}
		}
		if table == "" {
			found.add(finding{levelWarning, fmt.Sprintf("unknown table [%s]: '%s' is not a table, a screen, or a model", stored.label(), stored.table)})
		} else if table != stored.table {
			f, err := d.rename(ctx, stored, table)
			if err != nil {
				return err
			}
			found.add(f)
			stored.table = table
		}
		routes[stored.table] = append(routes[stored.table], stored.route)

		problem, err := checkConfig(stored.config, func(name string) (bool, error) { return tables.hasTable(ctx, name) })
		if err != nil {
			return err
		}
		if problem != nil {
			found.add(finding{levelError, "malformed [" + stored.label() + "]: " + problem.message})
		}
		if stored.config == nil {
			stored.config = object{}
		}
		rules = rules || !phpEmpty(at(stored.config, "notifications", "rules"))
		findings, changed := p.auditConfig(facts, stored.label(), stored.config, d.fix)
		found.add(findings...)
		if changed {
			if err := rewriteConfig(ctx, stored.id, stored.config); err != nil {
				return err
			}
		}
		if identifier := scalarText(at(stored.config, "permissions", "permissionIdentifier")); identifier != "" && !slices.Contains(sharing[identifier], stored.table) {
			sharing[identifier] = append(sharing[identifier], stored.table)
		}
	}
	if err := d.across(ctx, c, found, facts, routes, sharing, rules, given); err != nil {
		return err
	}

	c.NewLine()
	summary := fmt.Sprintf("Checked %d config(s): %d error(s), %d warning(s)", len(configs), found.counts[levelError], found.counts[levelWarning])
	if d.fix {
		summary += fmt.Sprintf(", %d fixed", found.counts[levelFixed])
	}
	if found.counts[levelError] > 0 {
		c.Error(summary)
	} else {
		c.Info(summary)
	}
	if given && found.counts[levelError]+found.counts[levelWarning] > 0 {
		c.Line("--fix rewrites the stored configs only: correct this JSON by hand, or import it and run ptah:config:doctor --fix.")
	}
	if found.counts[levelError] > 0 {
		return console.Exit(1)
	}
	return nil
}

// rename moves a config to the table the screens read, with --fix.
func (d *configDoctor) rename(ctx context.Context, stored storedConfig, table string) (finding, error) {
	if !d.fix {
		return finding{levelError, fmt.Sprintf("orphan config [%s]: the screens read '%s', not '%s'; run with --fix", stored.label(), table, stored.table)}, nil
	}
	taken := "crud_configs"
	if onMySQL(ctx) {
		// MySQL does not read the table it updates, unless through a copy.
		taken = "(select distinct model, route from crud_configs) as taken"
	}
	renamed, err := execute(ctx, frag(`update crud_configs set model = ?, updated_at = current_timestamp
		where id = ? and not exists (select 1 from `+taken+` where model = ? and route = ?)`, table, stored.id, table, stored.route))
	if err != nil {
		return finding{}, failed("renaming a config", err)
	}
	if renamed == 0 {
		return finding{levelError, fmt.Sprintf("orphan config [%s]: '%s' already has a config, so this one stays", stored.label(), table)}, nil
	}
	return finding{levelFixed, fmt.Sprintf("orphan config: '%s' is now '%s'", stored.table, table)}, nil
}

// across looks at the configs together, and at what they share.
func (d *configDoctor) across(ctx context.Context, c *console.Console, found *report, facts *configFacts, routes, sharing map[string][]string, rules, given bool) error {
	for _, table := range slices.Sorted(maps.Keys(routes)) {
		if own := slices.DeleteFunc(slices.Clone(routes[table]), func(route string) bool { return route == "" }); len(own) > 0 && len(own) < len(routes[table]) {
			c.Linef("%-7s  config per route [%s]: %s use their own config; every other route uses the global one", "note", table, strings.Join(own, ", "))
		}
	}
	for _, identifier := range slices.Sorted(maps.Keys(sharing)) {
		if tables := sharing[identifier]; len(tables) > 1 {
			found.add(finding{levelWarning, fmt.Sprintf("shared permission '%s': who gets it in one of %s gets it in all of them", identifier, strings.Join(tables, ", "))})
		}
	}
	if !given {
		for _, key := range slices.Sorted(maps.Keys(facts.pages)) {
			if pages := facts.pages[key]; len(pages) > 1 {
				var full []string
				for _, page := range pages {
					full = append(full, page+keyQualifier+key)
				}
				found.add(finding{levelWarning, fmt.Sprintf("shared permission key '%s': the pages %s have it, and a grant in one holds in all; write %s to tell them apart",
					key, strings.Join(pages, ", "), strings.Join(full, " or "))})
			}
		}
	}
	p := servicesOf(ctx)
	if !given && p.cfg.companyOn() && facts.roles != nil && facts.tables["ptah_user_roles"] {
		rows, err := selectRecords(ctx, frag(`select ur.user_id, r.name, ur.company_id from ptah_user_roles ur join ptah_roles r on r.id = ur.role_id
			where ur.company_id is not null and r.is_master and ur.deleted_at is null order by ur.user_id, ur.company_id`))
		if err != nil {
			return failed("reading the roles of the users", err)
		}
		for _, row := range rows {
			found.add(finding{levelWarning, fmt.Sprintf("SECURITY: user %s has the MASTER role '%s' in company %s only, but a MASTER is one in every company",
				textAt(row, "user_id"), textAt(row, "name"), textAt(row, "company_id"))})
		}
	}
	if rules {
		settings := config.From(ctx).Queue
		connection := cmp.Or(p.cfg.Notifications.Queue, settings.Default)
		if connection != "sync" && settings.Connections[connection].Driver != "sync" {
			c.Linef("%-7s  notifications go through the queue connection '%s': they arrive while a worker runs (queue:work)", "note", connection)
		}
	}
	return nil
}

// candidate reads the config of --file or --config.
func (d *configDoctor) candidate(ctx context.Context, c *console.Console, tables *catalog) ([]storedConfig, error) {
	text := []byte(d.inline)
	if d.file != "" {
		var err error
		if text, err = os.ReadFile(d.file); err != nil {
			c.Errorf("File not found: %s", d.file)
			return nil, console.Exit(1)
		}
	}
	file, err := readConfigFile(text)
	if err != nil {
		c.Error(err.Error())
		return nil, console.Exit(1)
	}
	name := cmp.Or(d.model, file.table, file.model)
	if name == "" {
		c.Error("Which model is this config for? Pass --model (an exported file has it).")
		return nil, console.Exit(1)
	}
	table, err := servicesOf(ctx).resolveTable(ctx, tables, name)
	if err != nil {
		return nil, err
	}
	return []storedConfig{{table: cmp.Or(table, name), route: cmp.Or(d.route, file.route), config: file.config}}, nil
}
