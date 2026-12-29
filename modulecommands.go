package ptah

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/console"
	"go.laravel.com/hash"
)

func moduleCommands() []laravel.Command {
	return []laravel.Command{
		&turnOnModule{}, &seedDefaults{}, &syncPermissions{}, &explainPermission{}, &pruneAudit{}, &pruneNotifications{}, &syncMenu{}, clearMenuCache{},
	}
}

// ptah:module

var moduleKeys = map[string][]string{
	"company": {"PTAH_MODULE_COMPANY"}, "permissions": {"PTAH_MODULE_COMPANY", "PTAH_MODULE_PERMISSIONS"}, "menu": {"PTAH_MODULE_MENU"},
	"notifications": {"PTAH_MODULE_NOTIFICATIONS"}, "ai_agent": {"PTAH_MODULE_AI_AGENT"},
}

var moduleNotes = map[string][]string{
	"company": {"laravel migrate", "laravel ptah:seed-defaults    creates the default company"},
	"permissions": {"laravel migrate", "laravel ptah:seed-defaults    creates the default company, the MASTER role, and the first administrator",
		"laravel ptah:permission:sync  registers the screens with a permissionIdentifier", "PTAH_PERMISSION_AUDIT=true keeps an audit, and laravel ptah:audit-prune shortens it"},
	"menu": {"laravel migrate", "PTAH_MENU_DRIVER=database reads the menu from the table, and laravel ptah:menu-sync fills it"},
	"notifications": {"laravel migrate", "Send with ptah.Notify, ptah.NotifyRole, or ptah.NotifyAll, or with the notification rules in the config of a screen",
		"PTAH_NOTIFICATIONS_BROADCAST=true updates the bell at once", "laravel ptah:notification-prune deletes the old ones"},
	"ai_agent": {"laravel migrate", "Open /ptah-ai/models and create an active, default provider", "Add tools with (*ptah.Ptah).AITools, and commands with AICommand"},
}

type turnOnModule struct{}

func (*turnOnModule) Name() string        { return "ptah:module" }
func (*turnOnModule) Description() string { return "Turn a module of ptah on in the .env file" }
func (*turnOnModule) Arguments() []laravel.Argument {
	return []laravel.Argument{{Name: "NAME", Description: "company, permissions, menu, notifications, ai_agent, or list", Required: true}}
}

func (*turnOnModule) Run(ctx context.Context, c *console.Console) error {
	name := c.Args[0]
	if name == "list" {
		cfg := servicesOf(ctx).cfg
		for _, module := range []struct {
			name string
			on   bool
		}{{"company", cfg.Company}, {"permissions", cfg.Permissions}, {"menu", cfg.Menu}, {"notifications", cfg.Notifications.Enabled}, {"ai_agent", cfg.AI.Enabled}} {
			state := "off"
			if module.on {
				state = "on"
			}
			c.Linef("%-14s %s", module.name, state)
		}
		return nil
	}
	keys, known := moduleKeys[name]
	if !known {
		return fmt.Errorf("unknown module %q: use company, permissions, menu, notifications, ai_agent, or list", name)
	}
	data, err := os.ReadFile(".env")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	text := string(data)
	for _, key := range keys {
		text = setEnv(text, key, "true")
		c.Successf(".env: %s=true", key)
	}
	if err := os.WriteFile(".env", []byte(text), 0o600); err != nil {
		return err
	}
	c.NewLine()
	c.Line("Next:")
	for _, note := range moduleNotes[name] {
		c.Line("  " + note)
	}
	return nil
}

// setEnv changes a key of a .env file, or adds it at the end.
func setEnv(text, key, value string) string {
	lines, found := strings.Split(strings.TrimRight(strings.ReplaceAll(text, "\r\n", "\n"), "\n"), "\n"), false
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimLeft(line, " \t"), key+"=") {
			lines[i], found = key+"="+value, true
		}
	}
	if !found {
		lines = append(lines, key+"="+value)
	}
	return strings.TrimLeft(strings.Join(lines, "\n"), "\n") + "\n"
}

// ptah:seed-defaults

type seedDefaults struct{}

func (*seedDefaults) Name() string { return "ptah:seed-defaults" }
func (*seedDefaults) Description() string {
	return "Create the default company and, with permissions, the MASTER role and its administrator"
}

// ensure returns the id of the first row, which it creates when there is none.
func ensure(ctx context.Context, found, create fragment) (id int64, created bool, err error) {
	row, err := firstRecord(ctx, found)
	if row == nil && err == nil {
		created = true
		row, err = firstRecord(ctx, create)
	}
	return intValue(row["id"]), created, err
}

func (*seedDefaults) Run(ctx context.Context, c *console.Console) error {
	p := servicesOf(ctx)
	if !p.cfg.companyOn() {
		return errors.New("the modules are off: run `laravel ptah:module company` (or permissions) first")
	}
	say := func(created bool, what, name string) {
		if created {
			c.Successf("Created the %s: %s", what, name)
		} else {
			c.Infof("The %s is already there: %s", what, name)
		}
	}
	app := config.From(ctx).App.Name
	slug, err := companySlug(ctx, app)
	if err != nil {
		return err
	}
	_, created, err := ensure(ctx, frag("select id from ptah_companies where is_default limit 1"), frag(`insert into ptah_companies
		(name, slug, label, is_default, is_active, created_at, updated_at) values (?, ?, ?, true, true, current_timestamp, current_timestamp) returning id`,
		app, slug, initials(app)))
	if err != nil {
		return err
	}
	say(created, "default company", app)
	if !p.cfg.Permissions {
		return nil
	}
	department, _, err := ensure(ctx, frag("select id from ptah_departments where name = 'Administration' limit 1"), frag(`insert into ptah_departments
		(name, is_active, created_at, updated_at) values ('Administration', true, current_timestamp, current_timestamp) returning id`))
	if err != nil {
		return err
	}
	master, created, err := ensure(ctx, frag("select id from ptah_roles where is_master limit 1"), frag(`insert into ptah_roles
		(name, description, color, department_id, is_master, is_active, created_at, updated_at)
		values ('MASTER', 'Role with full system access. Cannot be deleted.', '#fbbf24', ?, true, true, current_timestamp, current_timestamp) returning id`, department))
	if err != nil {
		return err
	}
	say(created, "role", "MASTER")

	password, generated := p.cfg.AdminPassword, p.cfg.AdminPassword == ""
	if generated {
		password = randomToken(12)
	}
	hashed, err := hash.Make(ctx, password)
	if err != nil {
		return err
	}
	admin, created, err := ensure(ctx, frag("select id from users where email = ? limit 1", p.cfg.AdminEmail), frag(`insert into users
		(name, email, password, created_at, updated_at) values (?, ?, ?, current_timestamp, current_timestamp) returning id`,
		p.cfg.AdminName, p.cfg.AdminEmail, string(hashed)))
	if err != nil {
		return err
	}
	say(created, "administrator", p.cfg.AdminEmail)
	if created && generated {
		c.Warnf("Its password, shown only this time: %s", password)
	}
	if err := AssignRole(ctx, admin, master); err != nil {
		return err
	}
	c.Success("The administrator has the MASTER role in every company.")
	return nil
}

func initials(name string) string {
	letters := []rune(strings.Join(strings.Fields(foldText(name)), ""))
	return strings.ToUpper(string(letters[:min(len(letters), 4)]))
}

// ptah:permission:sync

type syncPermissions struct {
	role, grant string
	keys        listFlag
	dryRun      bool
}

// listFlag is an option that may be repeated.
type listFlag []string

func (l *listFlag) String() string         { return strings.Join(*l, ", ") }
func (l *listFlag) Set(value string) error { *l = append(*l, value); return nil }

func (*syncPermissions) Name() string { return "ptah:permission:sync" }
func (*syncPermissions) Description() string {
	return "Register the screens with a permissionIdentifier as pages and objects"
}

func (s *syncPermissions) Flags(flags *flag.FlagSet) {
	flags.StringVar(&s.role, "role", "", "also grant the objects to this `role`; needs --grant")
	flags.StringVar(&s.grant, "grant", "", "the `actions` to grant: create,read,update,delete, or all")
	flags.Var(&s.keys, "key", "grant only the object with this `key`; may be repeated")
	flags.BoolVar(&s.dryRun, "dry-run", false, "show what would change")
}

func (s *syncPermissions) Run(ctx context.Context, c *console.Console) error {
	if (s.role == "") != (s.grant == "") {
		return errors.New("--role and --grant go together")
	}
	all := []Action{Create, Read, Update, Delete}
	var actions []Action
	if strings.EqualFold(strings.TrimSpace(s.grant), "all") {
		actions = all
	} else if s.grant != "" {
		for part := range strings.SplitSeq(s.grant, ",") {
			action, known := actionNamed(part)
			if !known {
				return fmt.Errorf("unknown action %q in --grant: use create, read, update, delete, or all", strings.TrimSpace(part))
			}
			actions = append(actions, action)
		}
	}
	var role any
	if s.role != "" {
		row, err := firstRecord(ctx, frag("select id from ptah_roles where name = ? and deleted_at is null", s.role))
		if err != nil {
			return err
		}
		if row == nil {
			return fmt.Errorf("there is no role %q", s.role)
		}
		role = row["id"]
	}
	rows, err := selectRecords(ctx, frag("select model, config from crud_configs order by id"))
	if err != nil {
		return err
	}
	var checked, skipped, pages, objects, granted int
	for _, row := range rows {
		stored, table := asMap(row["config"]), textAt(row, "model")
		key := strings.TrimSpace(scalarText(at(stored, "permissions", "permissionIdentifier")))
		if key == "" {
			skipped++
			continue
		}
		checked++
		label := firstFilled(strings.TrimSpace(textAt(stored, "displayName")), table)
		grants := role != nil && (len(s.keys) == 0 || slices.Contains(s.keys, key))
		if grants {
			granted++
		}
		page, err := firstRecord(ctx, frag("select id from ptah_pages where slug = ?", table))
		if err != nil {
			return err
		}
		object, err := firstRecord(ctx, frag("select id from ptah_page_objects where page_id = ? and section = 'main' and obj_key = ?", intValue(page["id"]), key))
		if err != nil {
			return err
		}
		if page == nil {
			pages++
		}
		if object == nil {
			objects++
		}
		if s.dryRun {
			c.Linef("  %s: key %s, page %s, object %s", table, key, thereOrNew(page), thereOrNew(object))
			continue
		}
		if page == nil {
			page, err = firstRecord(ctx, frag(`insert into ptah_pages (slug, name, is_active, sort_order, created_at, updated_at)
				values (?, ?, true, 0, current_timestamp, current_timestamp) returning id`, table, label))
			if err != nil {
				return err
			}
		}
		if object == nil {
			object, err = firstRecord(ctx, frag(`insert into ptah_page_objects (page_id, section, obj_key, obj_label, obj_type, obj_order, is_active, created_at, updated_at)
				values (?, 'main', ?, ?, 'page', 0, true, current_timestamp, current_timestamp) returning id`, page["id"], key, label))
			if err != nil {
				return err
			}
		}
		if !grants {
			continue
		}
		had, err := firstRecord(ctx, frag(`select can_create, can_read, can_update, can_delete from ptah_role_permissions
			where role_id = ? and page_object_id = ? and deleted_at is null`, role, object["id"]))
		if err != nil {
			return err
		}
		var flags []bool
		for _, action := range all {
			flags = append(flags, slices.Contains(actions, action) || had["can_"+string(action)] == true)
		}
		if err := grant(ctx, role, object["id"], flags); err != nil {
			return err
		}
	}
	verb := "created"
	if s.dryRun {
		verb = "to create"
	} else {
		bumpVersion(ctx, globalVersion)
	}
	c.Infof("%d configs with a key (%d without a permissionIdentifier): %d pages and %d objects %s", checked, skipped, pages, objects, verb)
	if role != nil {
		c.Infof("%d objects granted to %s", granted, s.role)
	}
	return nil
}

func thereOrNew(row Record) string {
	if row == nil {
		return "new"
	}
	return "exists"
}

// ptah:permission:why

type explainPermission struct {
	action  string
	company int64
}

func (*explainPermission) Name() string { return "ptah:permission:why" }
func (*explainPermission) Description() string {
	return "Explain why a person may or may not do something"
}

func (*explainPermission) Arguments() []laravel.Argument {
	return []laravel.Argument{
		{Name: "USER", Description: "the id or the email of the person", Required: true},
		{Name: "KEY", Description: "the key of the object, such as orders or page::key", Required: true},
	}
}

func (e *explainPermission) Flags(flags *flag.FlagSet) {
	flags.StringVar(&e.action, "action", "read", "create, read, update, or delete")
	flags.Int64Var(&e.company, "company", 0, "the `id` of the active company; without it only the roles of every company count")
}

func (e *explainPermission) Run(ctx context.Context, c *console.Console) error {
	p, who, key := servicesOf(ctx), c.Args[0], c.Args[1]
	user, isID := userKey(who)
	if !isID {
		row, err := firstRecord(ctx, frag("select id from users where email = ?", who))
		if err != nil {
			return err
		}
		if row == nil {
			return fmt.Errorf("there is no person %q, neither as an id nor as an email", who)
		}
		user = intValue(row["id"])
	}
	asked, known := actionNamed(e.action)
	if !known {
		return fmt.Errorf("unknown action %q: use create, read, update, or delete", e.action)
	}

	roles, err := selectRecords(ctx, frag(`select ur.is_active, ur.company_id, ur.deleted_at, r.name, r.is_master, r.is_active as role_active, r.deleted_at as role_deleted
		from ptah_user_roles ur left join ptah_roles r on r.id = ur.role_id where ur.user_id = ? order by ur.id`, user))
	if err != nil {
		return err
	}
	company := "none"
	if e.company > 0 {
		company = strconv.FormatInt(e.company, 10)
	}
	c.Linef("Active company: %s", company)
	c.Line("Roles:")
	for _, role := range roles {
		var reasons []string
		for _, reason := range []struct {
			applies bool
			text    string
		}{
			{role["deleted_at"] != nil, "in the trash"}, {role["is_active"] != true, "not active for this person"},
			{role["name"] == nil || role["role_deleted"] != nil, "the role was deleted"}, {role["name"] != nil && role["role_active"] != true, "the role is not active"},
			{role["company_id"] != nil && intValue(role["company_id"]) != e.company, "it is for company " + textAt(role, "company_id")},
		} {
			if reason.applies {
				reasons = append(reasons, reason.text)
			}
		}
		verdict := "counts"
		if reasons != nil {
			verdict = "does not count: " + strings.Join(reasons, "; ")
		}
		master := ""
		if role["is_master"] == true {
			master = " (MASTER)"
		}
		c.Linef("  %s%s %s", firstFilled(textAt(role, "name"), "?"), master, verdict)
	}
	if len(roles) == 0 {
		c.Line("  none")
	}

	objects, err := e.objects(ctx, key)
	if err != nil {
		return err
	}
	c.Linef("Objects with the key %s:", key)
	for _, object := range objects {
		c.Linef("  page %s (active: %t), section %s, active: %t", firstFilled(textAt(object, "slug"), "?"), object["page_active"] == true, textAt(object, "section"), object["is_active"] == true)
	}
	if len(objects) == 0 {
		c.Line("  none")
	}

	master, err := p.userIsMaster(ctx, user)
	if err != nil {
		return err
	}
	grants, err := p.grantsOf(ctx, user, e.company)
	if err != nil {
		return err
	}
	c.Line("Actions:")
	for _, action := range []Action{Create, Read, Update, Delete} {
		verdict := "no "
		if master || grants.allows(key, action) {
			verdict = "yes"
		}
		c.Linef("  %s %s", verdict, action)
	}
	if master || grants.allows(key, asked) {
		c.Successf("%s may %s %s.", who, asked, key)
		return nil
	}
	reason, err := e.missing(ctx, objects, roles, user, asked, company)
	if err != nil {
		return err
	}
	return fmt.Errorf("%s may not %s %s: %s", who, asked, key, reason)
}

// objects are the ones a key names; page::key and page::section::key narrow it.
func (e *explainPermission) objects(ctx context.Context, key string) ([]Record, error) {
	const from = `select po.id, po.section, po.is_active, p.slug, p.is_active as page_active
		from ptah_page_objects po left join ptah_pages p on p.id = po.page_id where `
	rows, err := selectRecords(ctx, frag(from+"po.obj_key = ? order by po.id", key))
	parts := strings.SplitN(key, keyQualifier, 3)
	if err != nil || len(rows) > 0 || len(parts) == 1 {
		return rows, err
	}
	if len(parts) == 2 {
		return selectRecords(ctx, frag(from+"p.slug = ? and po.obj_key = ? order by po.id", parts[0], parts[1]))
	}
	return selectRecords(ctx, frag(from+"p.slug = ? and po.section = ? and po.obj_key = ? order by po.id", parts[0], parts[1], parts[2]))
}

// missing is the first thing that keeps a person from an action.
func (e *explainPermission) missing(ctx context.Context, objects, roles []Record, user int64, action Action, company string) (string, error) {
	if len(objects) == 0 {
		return "no object has this key; register it with ptah:permission:sync or in /ptah-pages", nil
	}
	active := slices.DeleteFunc(slices.Clone(objects), func(o Record) bool { return o["is_active"] != true })
	if len(active) == 0 {
		return "the object is not active", nil
	}
	active = slices.DeleteFunc(active, func(o Record) bool { return o["page_active"] != true })
	if len(active) == 0 {
		return "the page of the object is not active", nil
	}
	if !slices.ContainsFunc(roles, func(r Record) bool {
		return r["deleted_at"] == nil && r["is_active"] == true && r["role_active"] == true && r["role_deleted"] == nil
	}) {
		return "the person has no active role", nil
	}
	var ids []any
	for _, object := range active {
		ids = append(ids, object["id"])
	}
	column := "can_" + string(action)
	bound, err := selectRecords(ctx, allOfAfter(`select rp.deleted_at, ur.company_id, rp.`+column+` as granted from ptah_role_permissions rp
		join ptah_user_roles ur on ur.role_id = rp.role_id where`, frag("ur.user_id = ? and ur.is_active and ur.deleted_at is null", user), inList("rp.page_object_id", "", ids, false)))
	if err != nil {
		return "", err
	}
	if len(bound) == 0 {
		return "no active role of the person has a permission on this object", nil
	}
	bound = slices.DeleteFunc(bound, func(b Record) bool { return b["granted"] != true })
	if len(bound) == 0 {
		return "the roles of the person have the object, but not this action", nil
	}
	bound = slices.DeleteFunc(bound, func(b Record) bool { return b["deleted_at"] != nil })
	if len(bound) == 0 {
		return "the permission that granted it was removed", nil
	}
	var companies []string
	for _, b := range bound {
		companies = append(companies, firstFilled(textAt(b, "company_id"), "all"))
	}
	return "it is granted in the companies " + strings.Join(companies, ", ") + ", and the active company is " + company, nil
}

func allOfAfter(sql string, conditions ...fragment) fragment {
	where := allOf(conditions...)
	return frag(sql+" "+where.sql, where.args...)
}

// ptah:audit-prune and ptah:notification-prune

type pruneOptions struct {
	days, chunk int
	dryRun      bool
}

func (o *pruneOptions) Flags(flags *flag.FlagSet) {
	flags.IntVar(&o.days, "days", 0, "delete what is older than these `days`; the default comes from the settings")
	flags.IntVar(&o.chunk, "chunk", 1000, "how many `rows` each statement deletes")
	flags.BoolVar(&o.dryRun, "dry-run", false, "count without deleting")
}

// prune deletes the old rows of a table, a few at a time.
func (o *pruneOptions) prune(ctx context.Context, c *console.Console, table, column string, days int) error {
	if o.days != 0 {
		days = o.days
	}
	if days < 1 {
		return fmt.Errorf("--days must be at least 1, not %d, or everything would be deleted", days)
	}
	old := frag(column+" < current_timestamp - ? * interval '1 day'", days)
	if o.dryRun {
		row, err := firstRecord(ctx, frag("select count(*) as total from "+table+" where "+old.sql, old.args...))
		if err == nil {
			c.Infof("%s rows older than %d days would be deleted.", textAt(row, "total"), days)
		}
		return err
	}
	var total int64
	oldest := "(select id from " + table + " where " + old.sql + " order by id limit ?)"
	if onMySQL(ctx) {
		// MySQL takes a limit only inside a table of its own.
		oldest = "(select id from " + oldest + " as oldest)"
	}
	for chunk := int64(max(o.chunk, 1)); ; {
		deleted, err := execute(ctx, frag("delete from "+table+" where id in "+oldest, append(old.args, chunk)...))
		if err != nil {
			return err
		}
		if total += deleted; deleted < chunk {
			c.Infof("Deleted %d rows older than %d days.", total, days)
			return nil
		}
	}
}

type pruneAudit struct{ pruneOptions }

func (*pruneAudit) Name() string        { return "ptah:audit-prune" }
func (*pruneAudit) Description() string { return "Delete the old entries of the permission audit" }
func (a *pruneAudit) Run(ctx context.Context, c *console.Console) error {
	return a.prune(ctx, c, "ptah_permission_audits", "created_at", servicesOf(ctx).cfg.AuditDays)
}

type pruneNotifications struct{ pruneOptions }

func (*pruneNotifications) Name() string        { return "ptah:notification-prune" }
func (*pruneNotifications) Description() string { return "Delete the notifications read long ago" }
func (n *pruneNotifications) Run(ctx context.Context, c *console.Console) error {
	settings := servicesOf(ctx).cfg.Notifications
	if !settings.Enabled {
		c.Warn("The notifications module is off: there is nothing to do.")
		return nil
	}
	return n.prune(ctx, c, "ptah_notifications", "read_at", settings.Days)
}

// ptah:menu-sync and ptah:menu-cache-clear

type clearMenuCache struct{}

func (clearMenuCache) Name() string        { return "ptah:menu-cache-clear" }
func (clearMenuCache) Description() string { return "Clear the cached menu" }
func (clearMenuCache) Run(ctx context.Context, c *console.Console) error {
	if err := ClearMenuCache(ctx); err != nil {
		return err
	}
	c.Info("Menu cache cleared.")
	return nil
}

type syncMenu struct{ fresh, force, prune, dryRun bool }

func (*syncMenu) Name() string { return "ptah:menu-sync" }
func (*syncMenu) Description() string {
	return "Write the declared menu and the screens to the menus table"
}

func (s *syncMenu) Flags(flags *flag.FlagSet) {
	flags.BoolVar(&s.fresh, "fresh", false, "delete every item first, including the ones made in the menu editor")
	flags.BoolVar(&s.force, "force", false, "do not ask before --fresh")
	flags.BoolVar(&s.prune, "prune", false, "turn off the active items that are no longer declared")
	flags.BoolVar(&s.dryRun, "dry-run", false, "with --prune, only list the items")
}

type menuSync struct {
	context.Context
	write                bool
	seen                 []any
	groups, links, roots int
}

func (s *syncMenu) Run(ctx context.Context, c *console.Console) error {
	p := servicesOf(ctx)
	if exists, err := newCatalog("", nil).hasTable(ctx, "menus"); err != nil || !exists {
		return orError(err, errors.New("there is no menus table: run `laravel ptah:module menu` and `laravel migrate`"))
	}
	var visible []*Screen
	for _, screen := range p.screens {
		if screen.page != "" && !screen.hiddenFromMenu {
			visible = append(visible, screen)
		}
	}
	tree, err := p.declaredMenu(ctx, visible)
	if err != nil {
		return err
	}
	if s.fresh {
		if !s.force {
			sure, err := c.Confirm(ctx, "--fresh DELETES every menu item, including the ones made in the menu editor. Prefer --prune. Continue?", false)
			if err != nil {
				return err
			}
			if !sure {
				return errors.New("aborted: nothing was deleted")
			}
		}
		if _, err := execute(ctx, frag("delete from menus where id is not null")); err != nil {
			return err
		}
	}
	listing := s.prune && s.dryRun
	sync := &menuSync{Context: ctx, write: !listing}
	if err := sync.items(tree, nil); err != nil {
		return err
	}
	if s.prune {
		undeclared := allOfAfter("select id, type, text, url from menus where", frag("is_active and deleted_at is null"),
			inList("id", "", append(sync.seen, int64(0)), true))
		undeclared.sql += " order by type, text"
		stale, err := selectRecords(ctx, undeclared)
		if err != nil {
			return err
		}
		c.Infof("%d active items are not declared:", len(stale))
		var ids []any
		for _, item := range stale {
			c.Linef("  #%s [%s] %s %s", textAt(item, "id"), textAt(item, "type"), textAt(item, "text"), textAt(item, "url"))
			ids = append(ids, item["id"])
		}
		if listing {
			return nil
		}
		if ids != nil {
			if _, err := execute(ctx, updateTable("menus", assignments{{"is_active", frag("false")}, {"updated_at", frag("current_timestamp")}}, inList("id", "", ids, false))); err != nil {
				return err
			}
			c.Line("They were turned off; the menu editor turns them on again.")
		}
	}
	if err := ClearMenuCache(ctx); err != nil {
		return err
	}
	c.Successf("Menu synced: %d groups, %d links in groups, %d links outside.", sync.groups, sync.links, sync.roots)
	return nil
}

func orError(err, otherwise error) error {
	if err != nil {
		return err
	}
	return otherwise
}

// items finds a group by its text and a link by its URL, under the same parent.
func (s *menuSync) items(nodes []any, parent any) error {
	for i, node := range nodes {
		kind, by, text, link := "menuLink", "url", menuLabel(node), any(textAt(node, "url"))
		key := link
		if textAt(node, "type") == "menuGroup" {
			kind, by, link, key = "menuGroup", "text", nil, text
		}
		icon := firstFilled(textAt(node, "icon"), "bx bx-circle")
		found, err := firstRecord(s, frag("select id from menus where type = ? and "+by+" = ? and parent_id is not distinct from ?::bigint order by id limit 1", kind, key, parent))
		if err != nil {
			return err
		}
		switch {
		case !s.write && found == nil:
			continue
		case !s.write:
		case found != nil:
			_, err = execute(s, frag("update menus set text = ?, icon = ?, link_order = ?, is_active = true, updated_at = current_timestamp where id = ?", text, icon, i+1, found["id"]))
		default:
			found, err = firstRecord(s, frag(`insert into menus (parent_id, text, url, icon, type, target, link_order, is_active, created_at, updated_at)
				values (?::bigint, ?, ?::text, ?, ?, '_self', ?, true, current_timestamp, current_timestamp) returning id`, parent, text, link, icon, kind, i+1))
		}
		if err != nil {
			return err
		}
		s.seen = append(s.seen, found["id"])
		switch {
		case kind == "menuGroup":
			s.groups++
			err = s.items(childrenOf(node), found["id"])
		case parent != nil:
			s.links++
		default:
			s.roots++
		}
		if err != nil {
			return err
		}
	}
	return nil
}
