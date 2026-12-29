package ptah

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"math/rand/v2"
	"regexp"
	"slices"
	"strings"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/console"
	"go.laravel.com/date"
	"go.laravel.com/db"
)

type checkCommand struct {
	as                 string
	company            int64
	write, force, json bool
	unused             string
}

func (*checkCommand) Name() string { return "ptah:check" }
func (*checkCommand) Description() string {
	return "Open every configured screen, and check its config against its table"
}

func (k *checkCommand) Flags(flags *flag.FlagSet) {
	flags.StringVar(&k.as, "as", "", "Open the screens as the user with this `id`")
	flags.Int64Var(&k.company, "company", 0, "Open the screens in the company with this `id`")
	flags.BoolVar(&k.write, "write", false, "Also create, change, and delete a record in each screen, and roll it back")
	flags.BoolVar(&k.force, "force", false, "Allow --write in production")
	flags.BoolVar(&k.json, "json", false, "Print JSON")
	flags.StringVar(&k.unused, "guard", "", "Accepted as in ptah PHP; a Go application has one kind of user")
}

func (*checkCommand) Arguments() []laravel.Argument {
	return []laravel.Argument{{Name: "MODEL", Description: "Only the screens of this table, key, or model name"}}
}

type checkFinding struct {
	Level   string `json:"level"`
	Message string `json:"message"`
}

type checkedScreen struct {
	Model    string         `json:"model"`
	Route    string         `json:"route"`
	Status   string         `json:"status"`
	Findings []checkFinding `json:"findings"`
}

type unknownKey struct {
	Key   string `json:"key"`
	Where string `json:"where"`
}

func (k *checkCommand) Run(ctx context.Context, c *console.Console) error {
	p := servicesOf(ctx)
	if k.write && config.From(ctx).App.Env == "production" && !k.force {
		return errors.New("--write is refused in production (it writes, then rolls back); pass --force if that is intended")
	}
	v, err := p.viewerOf(ctx, k.as, k.company)
	if err != nil {
		return err
	}
	rows, err := storedConfigs(ctx)
	if err != nil {
		return err
	}
	only := strings.TrimSpace(strings.Join(c.Args, " "))
	if only != "" {
		rows = slices.DeleteFunc(rows, func(row storedConfig) bool { return !p.isAbout(row, only) })
	}
	if len(rows) == 0 {
		if only != "" {
			c.Infof("No configured screen matches %q.", only)
		} else {
			c.Info("No screen is configured (crud_configs is empty).")
		}
		return nil
	}
	facts, err := p.configFacts(ctx, rows)
	if err != nil {
		return err
	}
	screens := []checkedScreen{}
	total := map[string]int{}
	for _, row := range rows {
		checked, err := p.checkScreen(ctx, facts, row, v, k.write)
		if err != nil {
			return err
		}
		screens = append(screens, checked)
		total[checked.Status]++
	}
	unknown := []unknownKey{}
	if only == "" {
		if unknown, err = p.unknownKeys(ctx, rows); err != nil {
			return err
		}
	}
	if k.json {
		printJSON(c, orderedOf("screens", screens, "unknown_permission_keys", unknown, "ungated_ai_tools", []any{},
			"summary", orderedOf("ok", total["ok"], "warning", total["warning"], "error", total["error"])))
	} else {
		printChecks(c, screens, unknown)
		rolledBack := ""
		if k.write {
			rolledBack = " (write round-trip rolled back)"
		}
		c.Linef("\n%d screens: %d ok, %d with warnings, %d failing%s", len(screens), total["ok"], total["warning"], total["error"], rolledBack)
	}
	if total["error"] > 0 {
		return console.Exit(1)
	}
	return nil
}

func printChecks(c *console.Console, screens []checkedScreen, unknown []unknownKey) {
	for _, s := range screens {
		line := map[string]string{"ok": "✔ ", "warning": "⚠ ", "error": "✖ "}[s.Status] + s.Model
		if s.Route != "" {
			line += "  [" + s.Route + "]"
		}
		c.Line(line)
		for _, f := range s.Findings {
			c.Linef("    %-5s  %s", map[string]string{"error": "error", "warning": "warn", "info": "info"}[f.Level], f.Message)
		}
	}
	if len(unknown) == 0 {
		return
	}
	c.Line("\n⚠ Permission keys that are not registered page objects — denied to every user but master:")
	for _, key := range unknown {
		c.Linef("    %s  %s", key.Key, key.Where)
	}
	c.Line("    register them (ptah:permission:sync, /ptah-pages) or fix the key")
}

func (p *Ptah) isAbout(row storedConfig, name string) bool {
	return row.isNamed(shortClass(name)) || strings.EqualFold(row.table, name) || row.table == tableOfModel(name) ||
		slices.ContainsFunc(p.screens.allOf(row.table), func(s *Screen) bool { return strings.EqualFold(s.key, name) })
}

func (p *Ptah) checkScreen(ctx context.Context, facts *configFacts, row storedConfig, v viewer, write bool) (checkedScreen, error) {
	k := &checker{p: p, table: row.table, config: row.config, findings: []checkFinding{}}
	err := k.screen(ctx, row, v, write)
	// What ptah:config:doctor says of the config, without naming it again.
	audited, _ := p.auditConfig(facts, row.label(), row.config, false)
	for _, f := range audited {
		k.say(f.level, "%s", strings.Replace(f.text, " ["+row.label()+"]", "", 1))
	}
	out := checkedScreen{Model: row.table, Route: row.route, Status: "ok", Findings: k.findings}
	for _, f := range k.findings {
		if f.Level == "error" || f.Level == "warning" && out.Status == "ok" {
			out.Status = f.Level
		}
	}
	return out, err
}

// checker collects what is wrong with one config.
type checker struct {
	p        *Ptah
	table    string
	config   map[string]any
	columns  []columnShape
	hooks    bool
	findings []checkFinding
}

func (k *checker) say(level, format string, args ...any) {
	k.findings = append(k.findings, checkFinding{level, fmt.Sprintf(format, args...)})
}

func (k *checker) screen(ctx context.Context, row storedConfig, v viewer, write bool) (err error) {
	list := k.p.screens.allOf(k.table)
	if len(list) == 0 {
		k.say("error", "no registered screen reads table %q — add ptah.NewScreen to screens/screens.go", k.table)
		return nil
	}
	reader := list[0]
	if route := strings.Trim(row.route, "/"); route != "" {
		if found := screens(list).first(func(s *Screen) bool { return strings.Trim(s.route(), "/") == route }); found != nil {
			reader = found
		} else {
			k.say("warning", "route-specific config %q: no registered screen of table %q reads it — use Screen.ConfigRoute(%q) (or a screen key equal to the route)", row.route, k.table, route)
		}
	}
	if k.columns, err = tableShape(ctx, k.table); err != nil {
		return err
	}
	if len(k.columns) == 0 {
		k.say("error", "table %q does not exist — run the migration", k.table)
		return nil
	}
	k.hooks = slices.ContainsFunc(list, func(s *Screen) bool { return s.hooks != nil })
	if err := k.inspect(ctx); err != nil {
		return err
	}
	if err := k.render(ctx, reader, v); err != nil {
		k.say("error", "render: %s", oneLine(err.Error(), 240))
	}
	if write {
		return k.roundTrip(ctx)
	}
	return nil
}

func (k *checker) column(name string) *columnShape {
	if i := slices.IndexFunc(k.columns, func(c columnShape) bool { return c.name == name }); i >= 0 {
		return &k.columns[i]
	}
	return nil
}

func (k *checker) canCreate() bool { return !isFalse(at(k.config, "permissions", "showCreateButton")) }

// inspect compares the config with the table, without running anything.
func (k *checker) inspect(ctx context.Context) error {
	plain := make([]tableColumn, len(k.columns))
	for i, c := range k.columns {
		plain[i] = c.tableColumn
	}
	known, model := newCatalog(k.table, plain), firstFilled(shortClass(textAt(k.config, "crud")), modelOfTable(k.table))
	if k.p.screens.recordsHistory(k.table) {
		if exists, err := known.hasTable(ctx, "ptah_record_history"); err != nil {
			return err
		} else if !exists {
			k.say("warning", "%s records history (Screen.History) but table ptah_record_history does not exist — nothing is recorded; run laravel migrate", model)
		}
	}
	if settings := asMap(k.config["broadcast"]); !phpEmpty(settings["enabled"]) && broadcastKind(settings) == "public" {
		k.say("warning", "broadcast on a PUBLIC channel — anyone with the websocket key (it is in the page) can subscribe; set broadcast.type to private, or send no record data on it")
	}
	filled, err := k.inspectColumns(ctx, known, model)
	if err != nil {
		return err
	}
	k.inspectActions()
	if err := k.inspectFilters(ctx, known, model); err != nil {
		return err
	}
	if len(filled) == 0 || !k.canCreate() {
		return nil
	}
	for _, c := range k.columns {
		if slices.Contains(managedColumns, c.name) || slices.Contains(filled, c.name) || c.nullable || c.defaultValue != "" || c.generated {
			continue
		}
		if k.hooks {
			k.say("info", "column %q is NOT NULL without a default and not in the form — confirm the BeforeCreate hook of the screen fills it", c.name)
		} else {
			k.say("warning", "column %q is NOT NULL without a default and not in the form — create fails unless a hook fills it", c.name)
		}
	}
	return nil
}

// clientMasks are drawn by the client, without a mask in the server.
var clientMasks = []string{"money_brl", "uppercase"}

// inspectColumns returns the fields the form saves.
func (k *checker) inspectColumns(ctx context.Context, known *catalog, model string) (filled []string, err error) {
	aliases := queryAliases(k.config)
	for _, item := range asList(k.config["cols"]) {
		c, field := asMap(item), textAt(item, "colsNomeFisico")
		if field == "" || textAt(item, "colsTipo") == "action" {
			continue
		}
		nested := textAt(c, "colsRelacaoNested")
		for _, relation := range [][2]string{{"relation", textAt(c, "colsRelacao")}, {"nested relation", nested[:max(strings.LastIndexByte(nested, '.'), 0)]}} {
			if relation[1] == "" {
				continue
			}
			hops, err := known.resolvePath(ctx, k.table, relation[1], k.config["relations"])
			if err != nil {
				return nil, err
			}
			if hops == nil {
				k.say("error", "col %q: %s %q is not a relationship on %s", field, relation[0], relation[1], model)
			}
		}
		method := k.p.unregisteredMethod(c)
		if method != "" {
			k.say("warning", "col %q: colsMetodoCustom %q is not registered — the cell shows the raw value (register it with Ptah.CellMethod)", field, method)
		}
		computed := !phpEmpty(c["colsMetodoCustom"]) || strings.Contains(field, ".") || !phpEmpty(c["colsSource"]) || nested != "" ||
			!phpEmpty(c["colsRelacao"]) && !phpEmpty(c["colsRelacaoExibe"]) || slices.Contains(aliases, field)
		if !computed && k.column(field) == nil {
			k.say("warning", "col %q is not a column of %s nor computed — the cell renders empty", field, k.table)
		}
		for _, use := range [][2]string{{"colsOrderBy", "sort"}, {"colsSource", "filter source"}} {
			name, _ := c[use[0]].(string)
			if name != "" && !strings.Contains(name, ".") && k.column(name) == nil {
				k.say("error", "col %q: %s column %q is not in %s — using it does nothing", field, use[1], name, k.table)
			}
		}
		if kind := k.p.types[textAt(c, "colsTipo")]; kind != nil && kind.Fill != nil {
			targets := fillTargets(c["colsFill"])
			for _, target := range targets.keys {
				if name := scalarText(targets.values[target]); k.column(name) == nil {
					k.say("warning", "col %q: colsFill sends %q to %q, which is not a column of %s", field, target, name, k.table)
				}
			}
		}
		if mask := textAt(c, "colsMask"); mask != "" && k.p.mask(mask) == nil && !slices.Contains(clientMasks, mask) {
			k.say("warning", "col %q: mask %q is not registered — the field renders without a mask (register it with Ptah.Mask or enable a preset)", field, mask)
		}
		if k.saves(c) {
			filled = append(filled, field)
		}
	}
	return filled, nil
}

func (k *checker) saves(c map[string]any) bool {
	return !isFalse(c["colsGravar"]) && !isFalse(c["colsEditableForm"]) && !slices.Contains(managedColumns, textAt(c, "colsNomeFisico")) &&
		textAt(c, "colsNomeFisico") != "remember_token"
}

func (k *checker) inspectActions() {
	for _, a := range asList(k.config["cols"]) {
		if textAt(a, "colsTipo") != "action" {
			continue
		}
		label := textAt(a, "colsNomeLogico")
		switch when := asMap(a)["actionVisibleWhen"].(type) {
		case string:
			name := strings.TrimSpace(when)
			switch {
			case name == "":
			case !strings.HasPrefix(name, "@"):
				k.say("warning", "action %q: actionVisibleWhen %q is not a rule list nor an \"@Function\" — the action stays hidden", label, name)
			case k.p.visibility[visibilityName(name)] == nil:
				k.say("warning", "action %q: actionVisibleWhen %q is not registered — the action stays hidden (register it with Ptah.ActionVisibility)", label, name)
			}
		case []any:
			for _, rule := range when {
				k.inspectRule(label, rule)
			}
		case map[string]any:
			k.inspectRule(label, when)
		}
	}
}

func (k *checker) inspectRule(label string, rule any) {
	condition := "=="
	if v, ok := firstPresent(asMap(rule), "condition", "colsOperator"); ok {
		text, _ := v.(string)
		condition = conditionNamed(strings.ToLower(strings.TrimSpace(text)))
	}
	known := slices.Contains([]string{"==", "!=", ">", "<", ">=", "<=", "*", "in", "not in"}, condition)
	if firstTruthy(asMap(rule), "field", "colsNomeFisico", "styleField") == "" || !known {
		k.say("warning", "action %q: actionVisibleWhen has an invalid rule %s — it never matches and the action stays hidden", label, encodeJSON(rule))
	}
}

func (k *checker) inspectFilters(ctx context.Context, known *catalog, model string) error {
	for _, f := range asList(k.config["customFilters"]) {
		field, through := textAt(f, "field"), textAt(f, "whereHas")
		column := firstFilled(textAt(f, "colRelation"), textAt(f, "field_relation"))
		if field == "" {
			continue
		}
		if through == "" {
			if !strings.Contains(field, ".") && k.column(field) == nil {
				k.say("error", "filter %q is not a column of %s — filtering by it does nothing", field, k.table)
			}
			continue
		}
		hops, err := known.resolvePath(ctx, k.table, through, k.config["relations"])
		if err != nil {
			return err
		}
		if hops == nil {
			k.say("error", "filter %q: relation %q is not a relationship on %s", field, through, model)
			continue
		}
		if column == "" || strings.Contains(column, ".") {
			continue
		}
		related := hops[len(hops)-1].table
		if exists, err := known.has(ctx, related, column); err != nil {
			return err
		} else if !exists {
			k.say("error", "filter %q: column %q is not in %s (the table of %q) — filtering by it does nothing", field, column, related, through)
		}
	}
	return nil
}

// render opens the listing as the viewer sees it. The query runs before the
// listing, which would answer an error by forgetting the preferences.
func (k *checker) render(ctx context.Context, s *Screen, v viewer) error {
	allowed, err := k.p.mayOpen(ctx, s, v)
	if err != nil {
		return err
	}
	if !allowed {
		hint := ""
		if v.user == "" {
			hint = " — run with --as=<user id>"
		}
		k.say("warning", "render: HTTP 403%s", hint)
		return nil
	}
	e, err := k.p.openAs(ctx, s.key, v)
	if err != nil {
		return err
	}
	if e == nil {
		return errors.New("HTTP 404 (no table or config)")
	}
	if _, _, _, err := e.pageRows(ctx); err != nil {
		return fmt.Errorf("the listing failed: %w", err)
	}
	_, err = e.listing(ctx)
	return err
}

// errRollback ends the transaction of a check that went well.
var errRollback = errors.New("ptah:check rollback")

// roundTrip creates, changes, and deletes a record in a transaction that always
// rolls back.
func (k *checker) roundTrip(ctx context.Context) error {
	if !k.canCreate() {
		k.say("info", "write skipped: creating is off on this screen (showCreateButton=false)")
		return nil
	}
	if k.hooks {
		k.say("info", "write skipped: records are created through the hooks of the screen, which the check does not run")
		return nil
	}
	keys, err := foreignKeys(ctx, k.table)
	if err != nil {
		return err
	}
	var values assignments
	for _, c := range asList(k.config["cols"]) {
		field := textAt(c, "colsNomeFisico")
		shape := k.column(field)
		if shape == nil || !k.saves(asMap(c)) || values.has(field) {
			continue
		}
		value, missing, err := k.sample(ctx, shape, keys)
		if err != nil {
			return err
		}
		if missing != "" {
			k.say("warning", "write skipped: %q needs a %s row to reference and there is none", field, missing)
			return nil
		}
		stored, problem := k.p.columnFragment(value, shape.dataType, shape.nullable, field)
		if problem != "" {
			k.say("warning", "write skipped: %q: %s", field, problem)
			return nil
		}
		values.set(field, stored)
	}
	if len(values) == 0 {
		k.say("warning", "write skipped: the form has no savable field that exists in the table")
		return nil
	}
	changed := slices.Clone(values)
	for _, stamp := range []string{"created_at", "updated_at"} {
		if k.column(stamp) != nil {
			values.set(stamp, frag("current_timestamp"))
		}
	}
	stage := "create"
	err = db.Transaction(ctx, func(ctx context.Context) error {
		insert := insertInto(k.table, values)
		row, err := firstRecord(ctx, frag(insert.sql+" returning id", insert.args...))
		if err != nil {
			return err
		}
		stage = "update"
		if _, err := execute(ctx, updateTable(k.table, changed, frag("id = ?", row["id"]))); err != nil {
			return err
		}
		stage = "delete"
		if _, err := execute(ctx, frag("delete from "+quote(k.table)+" where id = ?", row["id"])); err != nil {
			return err
		}
		return errRollback
	})
	if !errors.Is(err, errRollback) {
		k.say("error", "write failed on %s: %s", stage, oneLine(err.Error(), 300))
	}
	return nil
}

// sample is a value the column takes; missing names the model of a foreign key
// without rows.
func (k *checker) sample(ctx context.Context, c *columnShape, keys []foreignKey) (value any, missing string, err error) {
	if i := slices.IndexFunc(keys, func(key foreignKey) bool { return key.column == c.name }); i >= 0 {
		row, err := firstRecord(ctx, frag("select "+quote(keys[i].target)+" as v from "+quote(keys[i].table)+" limit 1"))
		if row == nil && !c.nullable && err == nil {
			missing = modelOfTable(keys[i].table)
		}
		return row["v"], missing, err
	}
	allowed, err := k.firstAllowed(ctx, c)
	if allowed != "" || err != nil {
		return allowed, "", err
	}
	today := date.Now(ctx).UTC().Format("2006-01-02")
	switch {
	case c.dataType == "boolean":
		return true, "", nil
	case isInteger(c.dataType):
		return int64(1), "", nil
	case isDecimal(c.dataType):
		return 1.5, "", nil
	case c.dataType == "date":
		return today, "", nil
	case isTemporal(c.dataType):
		return today + "T12:00:00", "", nil
	case strings.HasPrefix(c.dataType, "time"):
		return "12:00:00", "", nil
	case strings.HasPrefix(c.dataType, "json"):
		return "[]", "", nil
	case c.dataType == "uuid":
		return "00000000-0000-4000-8000-000000000000", "", nil
	}
	text := fmt.Sprintf("%06xptck", rand.IntN(1<<24))
	if c.length > 0 {
		text = clipText(text, int(c.length))
	}
	return text, "", nil
}

var quotedText = regexp.MustCompile(`'((?:[^']|'')*)'`)

// firstAllowed is the first value of an enum, or of a check constraint.
func (k *checker) firstAllowed(ctx context.Context, c *columnShape) (string, error) {
	query := frag(`select pg_get_constraintdef(c.oid) as def from pg_constraint c join pg_class t on t.oid = c.conrelid
		join pg_attribute a on a.attrelid = t.oid and a.attnum = any(c.conkey)
		where c.contype = 'c' and t.relname = ? and a.attname = ? order by c.conname`, k.table, c.name)
	if onMySQL(ctx) {
		if found := quotedText.FindStringSubmatch(c.udt); found != nil {
			return strings.ReplaceAll(found[1], "''", "'"), nil
		}
		query = mysqlChecks(k.table, c.name)
	} else if c.dataType == "USER-DEFINED" {
		row, err := firstRecord(ctx, frag("select e.enumlabel::text as label from pg_enum e join pg_type t on t.oid = e.enumtypid where t.typname = ? order by e.enumsortorder limit 1", c.udt))
		return textAt(row, "label"), err
	}
	rows, err := selectRecords(ctx, query)
	for _, row := range rows {
		if found := quotedText.FindStringSubmatch(textAt(row, "def")); found != nil {
			return strings.ReplaceAll(found[1], "''", "'"), err
		}
	}
	return "", err
}

var permissionCalls = []*regexp.Regexp{
	regexp.MustCompile(`\bCan(?:In)?\(\s*[^,()]+,\s*"([^"]+)"`),
	regexp.MustCompile(`\bRequirePermission\(\s*"([^"]+)"`),
}

// unknownKeys are the permission keys the code and the configs ask for that no
// page object has.
func (p *Ptah) unknownKeys(ctx context.Context, rows []storedConfig) ([]unknownKey, error) {
	out := []unknownKey{}
	if !p.cfg.Permissions || p.cfg.gateDriver() {
		return out, nil
	}
	objects, err := p.knownObjects(ctx)
	if err != nil {
		return nil, err
	}
	places := map[string][]string{}
	add := func(key, place string) {
		key = strings.TrimSpace(key)
		_, bare := objects.Bare[key]
		_, qualified := objects.Qualified[key]
		if key != "" && !bare && !qualified && !slices.Contains(places[key], place) {
			places[key] = append(places[key], place)
		}
	}
	root := projectRoot(ctx)
	for _, file := range goFiles(root) {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		code, _ := readText(file)
		for i, line := range strings.Split(code, "\n") {
			line, _, _ = strings.Cut(line, "//")
			for _, call := range permissionCalls {
				for _, found := range call.FindAllStringSubmatch(line, -1) {
					add(found[1], fmt.Sprintf("%s:%d", relativeTo(root, file), i+1))
				}
			}
		}
	}
	for _, row := range rows {
		add(textAt(row.config["permissions"], "permissionIdentifier"), "crud_config "+row.table)
	}
	for _, key := range storedKeys(places) {
		where := strings.Join(places[key][:min(len(places[key]), 3)], ", ")
		if len(places[key]) > 3 {
			where += " …"
		}
		out = append(out, unknownKey{key, where})
	}
	return out, nil
}
