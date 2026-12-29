package ptah

import (
	"cmp"
	"context"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/auth"
	"go.laravel.com/cache"
	"go.laravel.com/config"
	"go.laravel.com/web"
)

// Roles and permissions. A role grants actions on objects of pages; a person
// has roles, in one company or in all of them. A MASTER role may do everything.

// Grants are the actions a person may do on an object.
type Grants struct {
	Create bool `json:"create"`
	Read   bool `json:"read"`
	Update bool `json:"update"`
	Delete bool `json:"delete"`
}

func (g Grants) allows(action Action) bool {
	switch action {
	case Create:
		return g.Create
	case Read:
		return g.Read
	case Update:
		return g.Update
	case Delete:
		return g.Delete
	}
	return false
}

func (g Grants) or(other Grants) Grants {
	return Grants{g.Create || other.Create, g.Read || other.Read, g.Update || other.Update, g.Delete || other.Delete}
}

type grantMap map[string]Grants

func (m grantMap) add(key string, grants Grants) { m[key] = m[key].or(grants) }

func actionNamed(text string) (Action, bool) {
	action := Action(strings.ToLower(strings.TrimSpace(text)))
	return action, slices.Contains([]Action{Create, Read, Update, Delete}, action)
}

// keyQualifier tells two objects with one key apart: page::key, or
// page::section::key.
const keyQualifier = "::"

// grantMaps index rows of objects by their key, and by their qualified keys.
func grantMaps(rows []Record, all bool) (bare, qualified grantMap) {
	bare, qualified = grantMap{}, grantMap{}
	for _, row := range rows {
		key, page, section := textAt(row, "obj_key"), textAt(row, "slug"), textAt(row, "section")
		if key == "" {
			continue
		}
		grants := Grants{true, true, true, true}
		if !all {
			grants = Grants{row["can_create"] == true, row["can_read"] == true, row["can_update"] == true, row["can_delete"] == true}
		}
		bare.add(key, grants)
		if page == "" {
			continue
		}
		qualified.add(page+keyQualifier+key, grants)
		if section != "" {
			qualified.add(page+keyQualifier+section+keyQualifier+key, grants)
		}
	}
	return bare, qualified
}

// aclAbility splits an ability such as orders.approve:update.
func aclAbility(ability string) (key string, action Action, ok bool) {
	i := strings.LastIndexByte(ability, ':')
	if i <= 0 {
		return "", "", false
	}
	key, action = ability[:i], Action(ability[i+1:])
	plain := !strings.ContainsFunc(key, func(c rune) bool {
		return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("_.-", c))
	})
	return key, action, plain && slices.Contains([]Action{Create, Read, Update, Delete}, action)
}

// labelDisplay is the short name of a company: its label, or its initials.
func labelDisplay(label, name string) string {
	if label = strings.TrimSpace(label); label != "" {
		return strings.ToUpper(label)
	}
	initials := ""
	for _, word := range strings.Fields(name) {
		if len([]rune(initials)) >= 4 {
			break
		}
		initials += strings.ToUpper(string([]rune(word)[:1]))
	}
	if initials == "" {
		letters := []rune(name)
		initials = strings.ToUpper(string(letters[:min(len(letters), 4)]))
	}
	return initials
}

// The cache. A generation for everyone and one per person are part of each
// key, so a change makes the old entries unreachable at once.

const (
	globalVersion = "ptah_perm_gver"
	notePrefix    = "permission:"
)

func userVersion(user int64) string { return "ptah_perm_uver:" + strconv.FormatInt(user, 10) }

func (p *Ptah) version(ctx context.Context, key string) string {
	if n, ok := recall[int64](ctx, notePrefix+key); ok {
		return strconv.FormatInt(n, 10)
	}
	n := int64(1)
	if p.cfg.PermissionCache {
		if stored, ok, err := cache.Get[int64](ctx, key); ok && err == nil {
			n = stored
		}
	}
	note(ctx, notePrefix+key, n)
	return strconv.FormatInt(n, 10)
}

func bumpVersion(ctx context.Context, key string) {
	_, ok, err := cache.Increment(ctx, key, 1)
	if err == nil && !ok {
		err = cache.Put(ctx, key, int64(2), 3650*24*time.Hour)
	}
	if err != nil {
		slog.WarnContext(ctx, "ptah: the cache of the permissions was not renewed", "error", err)
	}
	forgetNotes(ctx, notePrefix)
}

// ClearPermissionCache makes a change of the roles of a person count now. A
// zero user clears everyone.
func ClearPermissionCache(ctx context.Context, user int64) {
	if user == 0 {
		bumpVersion(ctx, globalVersion)
		return
	}
	bumpVersion(ctx, userVersion(user))
}

func cached[T any](ctx context.Context, p *Ptah, key string, compute func() (T, error)) (T, error) {
	if value, ok := recall[T](ctx, notePrefix+key); ok {
		return value, nil
	}
	if p.cfg.PermissionCache {
		if value, ok, err := cache.Get[T](ctx, key); ok && err == nil {
			note(ctx, notePrefix+key, value)
			return value, nil
		}
	}
	value, err := compute()
	if err != nil {
		return value, err
	}
	if p.cfg.PermissionCache {
		if err := cache.Put(ctx, key, value, p.cfg.PermissionTTL); err != nil {
			slog.DebugContext(ctx, "ptah: the permissions were not cached", "error", err)
		}
	}
	note(ctx, notePrefix+key, value)
	return value, nil
}

func (p *Ptah) permissionKey(ctx context.Context, kind string, user, company int64) string {
	return "ptah_" + kind + ":g" + p.version(ctx, globalVersion) + ":u" + p.version(ctx, userVersion(user)) + ":" +
		strconv.FormatInt(user, 10) + ":" + strconv.FormatInt(company, 10)
}

const activeRole = `join ptah_roles r on r.id = ur.role_id and r.is_active and r.deleted_at is null`

func (p *Ptah) userIsMaster(ctx context.Context, user int64) (bool, error) {
	return cached(ctx, p, p.permissionKey(ctx, "is_master", user, 0), func() (bool, error) {
		return anyRow(ctx, frag("select 1 as hit from ptah_user_roles ur "+activeRole+
			" where ur.user_id = ? and ur.is_active and ur.deleted_at is null and r.is_master limit 1", user))
	})
}

type grantIndex struct{ Bare, Qualified grantMap }

// grantsOf are the permissions of a person in a company; zero for the roles
// that count in all of them.
func (p *Ptah) grantsOf(ctx context.Context, user, company int64) (grantIndex, error) {
	master, err := p.userIsMaster(ctx, user)
	if err != nil {
		return grantIndex{}, err
	}
	if master {
		return p.knownObjects(ctx)
	}
	return cached(ctx, p, p.permissionKey(ctx, "perms", user, company), func() (grantIndex, error) {
		rows, err := selectRecords(ctx, frag(`select po.obj_key, po.section, p.slug, rp.can_create, rp.can_read, rp.can_update, rp.can_delete
			from ptah_user_roles ur `+activeRole+`
			join ptah_role_permissions rp on rp.role_id = r.id and rp.deleted_at is null
			join ptah_page_objects po on po.id = rp.page_object_id and po.is_active
			join ptah_pages p on p.id = po.page_id and p.is_active
			where ur.user_id = ? and ur.is_active and ur.deleted_at is null and (ur.company_id = ? or ur.company_id is null)`, user, company))
		bare, qualified := grantMaps(rows, false)
		return grantIndex{bare, qualified}, err
	})
}

// knownObjects grants everything on every active object: what a MASTER has.
func (p *Ptah) knownObjects(ctx context.Context) (grantIndex, error) {
	return cached(ctx, p, "ptah_master_maps:g"+p.version(ctx, globalVersion), func() (grantIndex, error) {
		rows, err := selectRecords(ctx, frag(`select po.obj_key, po.section, p.slug from ptah_page_objects po
			join ptah_pages p on p.id = po.page_id and p.is_active where po.is_active`))
		bare, qualified := grantMaps(rows, true)
		return grantIndex{bare, qualified}, err
	})
}

func (g grantIndex) allows(key string, action Action) bool {
	if grants, ok := g.Bare[key]; ok {
		return grants.allows(action)
	}
	return g.Qualified[key].allows(action)
}

// permissionCompany is the company the roles are asked for.
func (p *Ptah) permissionCompany(r *web.Request) (int64, error) {
	if !p.cfg.MultiCompany {
		return 0, nil
	}
	return p.currentCompany(r)
}

func (p *Ptah) check(r *web.Request, key, verb string, company int64) (bool, error) {
	user, known := userKey(auth.ID(r))
	if !known {
		return p.cfg.AllowGuest, nil
	}
	action, valid := actionNamed(verb)
	if !valid {
		return false, nil
	}
	master, err := p.userIsMaster(r, user)
	if err != nil {
		return false, err
	}
	if master {
		if p.cfg.Audit && p.cfg.AuditMaster {
			p.audit(r, user, company, key, action, "granted")
		}
		return true, nil
	}
	grants, err := p.grantsOf(r, user, company)
	if err != nil {
		return false, err
	}
	allowed, result := grants.allows(key, action), "granted"
	if !allowed {
		result = "denied"
		p.warnUnknownKey(r, key)
	}
	if p.cfg.Audit && (allowed || p.cfg.AuditDenied) {
		p.audit(r, user, company, key, action, result)
	}
	return allowed, nil
}

func (p *Ptah) warnUnknownKey(ctx context.Context, key string) {
	if !config.From(ctx).App.Debug {
		return
	}
	objects, err := p.knownObjects(ctx)
	if err == nil && !objects.allows(key, Read) {
		p.warnOnce("permission:"+key, "ptah: a permission key is not a registered page object, so only a MASTER passes. Register it in /ptah-pages or fix the key", "key", key)
	}
}

func (p *Ptah) audit(r *web.Request, user, company int64, key string, action Action, result string) {
	origin := object{"uri": r.URL.RequestURI(), "method": r.Method}
	if by := ImpersonatorOf(r); by != nil {
		origin["impersonator_id"] = by.ID
	}
	if err := insertAudit(r, user, company, key, string(action), result, origin); err != nil {
		slog.DebugContext(r, "ptah: a permission was not audited", "error", err)
	}
}

func insertAudit(r *web.Request, user, company int64, key, action, result string, about object) error {
	_, err := execute(r, frag(`insert into ptah_permission_audits (user_id, company_id, resource_key, action, result, ip_address, user_agent, context, created_at)
		values (?, nullif(?::bigint, 0), ?, ?, ?, ?, ?, ?::json, current_timestamp)`,
		user, company, key, action, result, r.IP(), r.Header.Get("User-Agent"), string(encodeJSON(about))))
	return err
}

// Can reports whether the person of a request may do an action on an object.
// It is false when the permissions module is off.
func Can(r *web.Request, key string, action Action) (bool, error) {
	return servicesOf(r).canDo(r, key, action)
}

func (p *Ptah) canDo(r *web.Request, key string, action Action) (bool, error) {
	if !p.cfg.Permissions {
		return false, nil
	}
	company, err := p.permissionCompany(r)
	if err != nil {
		return false, err
	}
	return p.check(r, key, string(action), company)
}

// CanIn is [Can] in a company other than the active one.
func CanIn(r *web.Request, key string, action Action, company int64) (bool, error) {
	p := servicesOf(r)
	if !p.cfg.Permissions {
		return false, nil
	}
	return p.check(r, key, string(action), company)
}

// IsMaster reports whether the person of a request has a MASTER role.
func IsMaster(r *web.Request) (bool, error) { return servicesOf(r).isMaster(r) }

func (p *Ptah) isMaster(r *web.Request) (bool, error) {
	user, known := userKey(auth.ID(r))
	if !p.cfg.Permissions || !known {
		return false, nil
	}
	return p.userIsMaster(r, user)
}

// HasRole reports whether the person of a request has one of the roles in the
// active company. Case does not matter.
func HasRole(r *web.Request, roles ...string) (bool, error) {
	p := servicesOf(r)
	user, known := userKey(auth.ID(r))
	if !p.cfg.Permissions || !known {
		return false, nil
	}
	company, err := p.permissionCompany(r)
	if err != nil {
		return false, err
	}
	rows, err := selectRecords(r, frag("select r.name from ptah_user_roles ur "+activeRole+
		" where ur.user_id = ? and ur.is_active and ur.deleted_at is null and (ur.company_id = ? or ur.company_id is null)", user, company))
	return slices.ContainsFunc(rows, func(row Record) bool {
		name := strings.TrimSpace(textAt(row, "name"))
		return name != "" && slices.ContainsFunc(roles, func(want string) bool { return strings.EqualFold(strings.TrimSpace(want), name) })
	}), err
}

// Permissions are what the person of a request may do in the active company,
// by object.
func Permissions(r *web.Request) (map[string]Grants, error) {
	p := servicesOf(r)
	user, known := userKey(auth.ID(r))
	if !p.cfg.Permissions || !known {
		return map[string]Grants{}, nil
	}
	company, err := p.permissionCompany(r)
	if err != nil {
		return nil, err
	}
	grants, err := p.grantsOf(r, user, company)
	return grants.Bare, err
}

// AssignRole gives a role to a person in the companies, or in all of them when
// there is none. A MASTER role always counts in all of them.
func AssignRole(ctx context.Context, user, role int64, companies ...int64) error {
	found, err := firstRecord(ctx, frag("select is_master from ptah_roles where id = ?", role))
	if err != nil {
		return err
	}
	if len(companies) == 0 || found["is_master"] == true {
		companies = []int64{0}
	}
	for _, company := range companies {
		binding, err := firstRecord(ctx, frag(`select id from ptah_user_roles
			where user_id = ? and role_id = ? and coalesce(company_id, 0) = ? order by id limit 1`, user, role, company))
		if err != nil {
			return err
		}
		statement := frag(`insert into ptah_user_roles (user_id, role_id, company_id, is_active, created_at, updated_at)
			values (?, ?, nullif(?::bigint, 0), true, current_timestamp, current_timestamp)`, user, role, company)
		if binding != nil {
			statement = frag(`update ptah_user_roles set is_active = true, deleted_at = null, deleted_by = null, updated_at = current_timestamp where id = ?`, binding["id"])
		}
		if _, err := execute(ctx, statement); err != nil {
			return err
		}
	}
	ClearPermissionCache(ctx, user)
	return nil
}

// RemoveRole takes a role from a person in a company, or in all of them when
// company is zero.
func RemoveRole(ctx context.Context, user, role, company int64) error {
	where := frag("user_id = ? and role_id = ?", user, role)
	if company != 0 {
		where = allOf(where, frag("company_id = ?", company))
	}
	if err := trash(ctx, "ptah_user_roles", where); err != nil {
		return err
	}
	ClearPermissionCache(ctx, user)
	return nil
}

// CompaniesFor are the companies where a person may do an action on an object,
// by a role that belongs to the company.
func CompaniesFor(ctx context.Context, user int64, key string, action Action) ([]int64, error) {
	var out []int64
	if !servicesOf(ctx).cfg.Permissions {
		return out, nil
	}
	bindings, err := selectRecords(ctx, frag(`select ur.company_id, po.obj_key, po.section, p.slug,
			rp.can_create, rp.can_read, rp.can_update, rp.can_delete
		from ptah_user_roles ur `+activeRole+`
		join ptah_role_permissions rp on rp.role_id = r.id and rp.deleted_at is null
		join ptah_page_objects po on po.id = rp.page_object_id and po.is_active
		join ptah_pages p on p.id = po.page_id and p.is_active
		where ur.user_id = ? and ur.is_active and ur.deleted_at is null and ur.company_id is not null order by ur.company_id`, user))
	for _, row := range bindings {
		company, _ := intOf(row["company_id"])
		bare, qualified := grantMaps([]Record{row}, false)
		if (grantIndex{bare, qualified}).allows(key, action) && !slices.Contains(out, company) {
			out = append(out, company)
		}
	}
	return out, err
}

// CanManageStructure reports whether the person of a request may open the
// administration screens: a MASTER or, with the permissions module off, anyone
// when PTAH_STRUCTURE_EDITOR is on.
func CanManageStructure(r *web.Request) (bool, error) { return servicesOf(r).canManageStructure(r) }

func (p *Ptah) canManageStructure(r *web.Request) (bool, error) {
	if p.cfg.Permissions {
		return p.isMaster(r)
	}
	return p.cfg.StructureEditor, nil
}

// canManageConfig: the visual editor of the screens.
func (p *Ptah) canManageConfig(r *web.Request) (bool, error) {
	if !p.cfg.Permissions {
		return p.cfg.ConfigEditor, nil
	}
	if master, err := p.isMaster(r); master || err != nil {
		return master, err
	}
	return p.canDo(r, "crud.config", Read)
}

// RequirePermission lets a request pass only when its person may do the action
// on the object.
func RequirePermission(key string, action Action) web.Middleware {
	action = cmp.Or(action, Read)
	return web.MiddlewareFunc(func(r *web.Request, next web.Next) *web.Response {
		allowed, err := Can(r, key, action)
		if err != nil {
			return web.Fail(err)
		}
		if !allowed {
			return servicesOf(r).refuse(r, object{"key": key, "action": string(action)})
		}
		return next(r)
	})
}

// RequireMaster lets a request pass only when its person has a MASTER role.
func RequireMaster() web.Middleware { return web.MiddlewareFunc(requireMaster) }

func requireMaster(r *web.Request, next web.Next) *web.Response {
	master, err := IsMaster(r)
	if err != nil {
		return web.Fail(err)
	}
	if !master {
		return servicesOf(r).refuse(r, nil)
	}
	return next(r)
}

func (p *Ptah) refuse(r *web.Request, about object) *web.Response {
	if !r.WantsJSON() {
		return web.Fail(denied())
	}
	return respond(merged(object{"message": p.t("permission_denied"), "error": "permission_denied"}, about)).WithStatus(http.StatusForbidden)
}

// The permissions of a screen come from permissionIdentifier in its config,
// and those of a column from its colsPermission.

const identifierNote = "identifier:"

func (p *Ptah) identifierOf(ctx context.Context, s *Screen) (string, error) {
	key := identifierNote + s.table + "|" + s.route()
	if known, ok := recall[string](ctx, key); ok {
		return known, nil
	}
	stored, err := currentConfig(ctx, s.table, s.route())
	if err == nil {
		stored, err = s.orDefault(stored)
	}
	if err != nil {
		return "", err
	}
	identifier := strings.TrimSpace(scalarText(at(stored, "permissions", "permissionIdentifier")))
	note(ctx, key, identifier)
	return identifier, nil
}

func (p *Ptah) askGate(r *web.Request, s *Screen, ability string) (bool, error) {
	gate, ok := p.gate.(AbilityGate)
	if !ok {
		gate, ok = s.gate.(AbilityGate)
	}
	if !ok {
		return false, nil
	}
	return gate.AllowsAbility(r, s.key, ability)
}

func (p *Ptah) screenAllows(r *web.Request, s *Screen, action Action) (bool, error) {
	if !p.cfg.enforced() {
		return true, nil
	}
	identifier, err := p.identifierOf(r, s)
	if identifier == "" || err != nil {
		return err == nil, err
	}
	if _, known := userKey(auth.ID(r)); !known {
		return false, nil
	}
	if p.cfg.gateDriver() {
		return p.askGate(r, s, p.cfg.abilityOf(identifier, string(action)))
	}
	return p.canDo(r, identifier, action)
}

func columnPermission(c any) string {
	text, _ := asMap(c)["colsPermission"].(string)
	return strings.TrimSpace(text)
}

// denyColumns takes out of a config the columns the person may not read, and
// everything that would show them. Outside a request the gate has nobody to
// ask, so it denies them.
func (p *Ptah) denyColumns(ctx context.Context, s *Screen, cfg *screenConfig, user string, company int64) error {
	if !p.cfg.enforced() {
		return nil
	}
	answers := map[string]bool{}
	for _, c := range asList(cfg.raw["cols"]) {
		key := columnPermission(c)
		if _, asked := answers[key]; key == "" || asked {
			continue
		}
		allowed, err := p.mayRead(ctx, s, key, user, company)
		if err != nil {
			return err
		}
		answers[key] = allowed
	}
	var hidden []string
	for _, c := range asList(cfg.raw["cols"]) {
		if key, field := columnPermission(c), textAt(c, "colsNomeFisico"); key != "" && !answers[key] && field != "" {
			hidden = append(hidden, field)
		}
	}
	cfg.deny(hidden)
	return nil
}

func (p *Ptah) mayRead(ctx context.Context, s *Screen, key, user string, company int64) (bool, error) {
	if p.cfg.gateDriver() {
		r, ok := ctx.(*web.Request)
		if !ok {
			return false, nil
		}
		return p.askGate(r, s, key)
	}
	id, known := userKey(user)
	if !known {
		return p.cfg.AllowGuest, nil
	}
	if master, err := p.userIsMaster(ctx, id); master || err != nil {
		return master, err
	}
	if !p.cfg.MultiCompany {
		company = 0
	}
	grants, err := p.grantsOf(ctx, id, company)
	return grants.allows(key, Read), err
}

func (cfg *screenConfig) deny(fields []string) {
	cfg.denied = fields
	if len(fields) == 0 {
		return
	}
	isDenied := func(field string) bool { return slices.Contains(fields, field) }
	drop := func(list any, about func(item any) bool) any {
		if asList(list) == nil {
			return list
		}
		return slices.DeleteFunc(slices.Clone(asList(list)), about)
	}
	cfg.cols = slices.DeleteFunc(cfg.cols, func(c *column) bool { return isDenied(c.field) })
	cfg.raw["cols"] = drop(cfg.raw["cols"], func(c any) bool { return isDenied(textAt(c, "colsNomeFisico")) })
	if totals := asMap(cfg.raw["totalizadores"]); totals != nil {
		totals["columns"] = drop(totals["columns"], func(t any) bool { return isDenied(textAt(t, "field")) })
	}
	for _, key := range []string{"contitionStyles", "conditionStyles"} {
		if rules := cfg.raw[key]; rules != nil {
			cfg.raw[key] = drop(rules, func(rule any) bool {
				field := cmp.Or(textAt(rule, "field"), textAt(rule, "colsNomeFisico"), textAt(rule, "styleField"))
				return field != "" && isDenied(field)
			})
		}
	}
	if custom := cfg.raw["customFilters"]; custom != nil {
		cfg.raw["customFilters"] = drop(custom, func(f any) bool { return isDenied(textAt(f, "field")) || isDenied(textAt(f, "colRelation")) })
	}
	for _, key := range []string{"groupBy", "groupBreak"} {
		if isDenied(scalarText(cfg.raw[key])) {
			cfg.raw[key] = nil
		}
	}
}
