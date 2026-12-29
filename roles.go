package ptah

import (
	"context"
	"slices"
	"strings"

	"go.laravel.com/web"
)

// The screens of roles, and of the pages and objects they grant. Only a MASTER
// reaches them.

var (
	objectTypes = []string{"page", "button", "field", "link", "section", "api", "report", "tab"}
	grantFlags  = []string{"can_create", "can_read", "can_update", "can_delete"}
)

func (p *Ptah) missingRecord() *web.Response {
	return p.danger(p.t("acl_error", "message", p.t("record_not_found")), true)
}

func doneListed(text string) *web.Response {
	return outcome([]any{toast(text, "success")}, ordered{}, nil, true)
}

func (p *Ptah) listRoles(r *web.Request) *web.Response {
	query := requestQuery(r)
	rows, meta, err := adminQuery{
		table: "ptah_roles",
		columns: `*, (select d.name from ptah_departments d where d.id = ptah_roles.department_id and d.deleted_at is null) as department,
			(select count(*) from ptah_role_permissions rp where rp.role_id = ptah_roles.id and rp.deleted_at is null) as permissions_count`,
		where: allOf(frag("deleted_at is null"), searching(plainText(query, "search"), "name")), order: "is_master desc, name", size: adminPageSize,
	}.read(r, pageAt(query))
	if err != nil {
		return web.Fail(err)
	}
	data := []any{}
	for _, row := range rows {
		data = append(data, object{
			"id": row["id"], "name": textAt(row, "name"), "description": row["description"], "color": row["color"], "department_id": row["department_id"],
			"department": row["department"], "is_master": row["is_master"] == true, "is_active": row["is_active"] == true, "permissions_count": row["permissions_count"],
		})
	}
	departments, err := namedRows(r, frag("select id, name from ptah_departments where is_active and deleted_at is null order by name"))
	if err != nil {
		return web.Fail(err)
	}
	return respond(object{"data": data, "meta": meta, "departments": departments})
}

func namedRows(ctx context.Context, query fragment) ([]any, error) {
	rows, err := selectRecords(ctx, query)
	out := []any{}
	for _, row := range rows {
		out = append(out, object{"id": row["id"], "name": textAt(row, "name")})
	}
	return out, err
}

func (p *Ptah) showRole(r *web.Request) *web.Response {
	row, err := rowIn(r, "ptah_roles")
	if err != nil {
		return web.Fail(err)
	}
	return respond(object{"data": object{
		"id": row["id"], "name": textAt(row, "name"), "description": textAt(row, "description"), "color": textAt(row, "color"),
		"department_id": row["department_id"], "is_master": row["is_master"] == true, "is_active": row["is_active"] == true,
	}})
}

func (p *Ptah) createRole(r *web.Request) *web.Response { return p.saveRole(r, nil) }

func (p *Ptah) updateRole(r *web.Request) *web.Response {
	row, err := kept(r, "ptah_roles", pathID(r, "id"))
	if err != nil {
		return web.Fail(err)
	}
	if row == nil {
		return p.missingRecord()
	}
	return p.saveRole(r, row)
}

func (p *Ptah) saveRole(r *web.Request, current Record) *web.Response {
	body := requestBody(r)
	name, description, color := plainText(body, "name"), plainText(body, "description"), plainText(body, "color")
	department, active := optionalNumber(body["department_id"]), adminFlag(body, "is_active", true)
	wasMaster := current["is_master"] == true
	master := wasMaster || adminFlag(body, "is_master", false)

	var wrong ordered
	if isBlank(name) {
		wrong.set("name", p.rule("v_required", p.t("attr_name")))
	} else if isLonger(name, 255) {
		wrong.set("name", p.rule("v_max", p.t("attr_name"), 255))
	}
	if isLonger(description, 500) {
		wrong.set("description", p.rule("v_max", "description", 500))
	}
	if isLonger(color, 20) {
		wrong.set("color", p.rule("v_max", "color", 20))
	}
	if department != nil {
		exists, err := anyRow(r, frag("select 1 as hit from ptah_departments where id = ?", department))
		if err != nil {
			return web.Fail(err)
		}
		if !exists {
			wrong.set("department_id", p.rule("v_selected", "department id"))
		}
	}
	if len(wrong.keys) > 0 {
		return outcome(nil, wrong, nil, true)
	}
	if master && !wasMaster {
		exists, err := anyRow(r, frag("select 1 as hit from ptah_roles where is_master and deleted_at is null"))
		if err != nil {
			return web.Fail(err)
		}
		if exists {
			return p.danger(p.t("role_master_already_exists"), true)
		}
	}
	if wasMaster && !active {
		return p.danger(p.t("role_master_cannot_deactivate"), true)
	}
	if master && color == "" && current == nil {
		color = "#fbbf24"
	}
	err := saveRow(r, "ptah_roles", intValue(current["id"]), "name", name, "description", emptyAsNil(description), "color", emptyAsNil(color),
		"department_id", department, "is_master", master, "is_active", active)
	if err != nil {
		return web.Fail(err)
	}
	ClearPermissionCache(r, 0)
	if current == nil {
		return doneListed(p.t("acl_role_created"))
	}
	return doneListed(p.t("acl_role_updated"))
}

func (p *Ptah) deleteRole(r *web.Request) *web.Response {
	id := pathID(r, "id")
	row, err := kept(r, "ptah_roles", id)
	switch {
	case err != nil:
		return web.Fail(err)
	case row == nil:
		return p.missingRecord()
	case row["is_master"] == true:
		return p.danger(p.t("role_master_cannot_delete"), true)
	}
	if err := trash(r, "ptah_roles", frag("id = ?", id)); err != nil {
		return web.Fail(err)
	}
	ClearPermissionCache(r, 0)
	return doneListed(p.t("acl_role_deleted"))
}

// grantMatrix is every active object with what the role grants on it.
func grantMatrix(ctx context.Context, role any) ([]any, error) {
	rows, err := selectRecords(ctx, frag(`select po.id, po.page_id, coalesce(p.name, '—') as page_name, po.section, po.obj_key, po.obj_label, po.obj_type,
			coalesce(rp.can_create, false) as can_create, coalesce(rp.can_read, false) as can_read,
			coalesce(rp.can_update, false) as can_update, coalesce(rp.can_delete, false) as can_delete
		from ptah_page_objects po left join ptah_pages p on p.id = po.page_id
		left join ptah_role_permissions rp on rp.page_object_id = po.id and rp.role_id = ? and rp.deleted_at is null
		where po.is_active order by po.obj_order, po.id`, role))
	for _, row := range rows {
		for _, can := range []string{"can_create", "can_read", "can_update", "can_delete"} {
			row[can] = ptahBool(row[can])
		}
	}
	return listOf(rows), err
}

func (p *Ptah) showGrants(r *web.Request) *web.Response {
	row, err := rowIn(r, "ptah_roles")
	if err != nil {
		return web.Fail(err)
	}
	matrix, err := grantMatrix(r, row["id"])
	return sendAdmin(object{"role": object{"id": row["id"], "name": textAt(row, "name")}, "data": matrix}, err)
}

// grant writes what a role may do on an object.
func grant(ctx context.Context, role, object any, flags []bool) error {
	_, err := execute(ctx, frag(`insert into ptah_role_permissions (role_id, page_object_id, can_create, can_read, can_update, can_delete, created_at, updated_at)
		values (?, ?, ?, ?, ?, ?, current_timestamp, current_timestamp)
		on conflict (role_id, page_object_id) do update set can_create = excluded.can_create, can_read = excluded.can_read,
			can_update = excluded.can_update, can_delete = excluded.can_delete, deleted_at = null, deleted_by = null, updated_at = current_timestamp`,
		role, object, flags[0], flags[1], flags[2], flags[3]))
	return err
}

// saveGrants changes the objects of the request and keeps the others. An
// object without any action leaves the role.
func (p *Ptah) saveGrants(r *web.Request) *web.Response {
	id := pathID(r, "id")
	row, err := kept(r, "ptah_roles", id)
	if err != nil {
		return web.Fail(err)
	}
	if row == nil {
		return p.missingRecord()
	}
	sent := map[int64][]bool{}
	for _, item := range asList(requestBody(r)["objects"]) {
		object, ok := optionalNumber(asMap(item)["id"]).(int64)
		if _, again := sent[object]; !ok || again {
			continue
		}
		for _, flag := range grantFlags {
			sent[object] = append(sent[object], adminFlag(asMap(item), flag, false))
		}
	}
	matrix, err := grantMatrix(r, id)
	if err != nil {
		return web.Fail(err)
	}
	kept := []any{}
	for _, item := range matrix {
		object := item.(Record)["id"]
		flags := sent[object.(int64)]
		if flags == nil {
			for _, flag := range grantFlags {
				flags = append(flags, item.(Record)[flag] == true)
			}
		}
		if !slices.Contains(flags, true) {
			continue
		}
		kept = append(kept, object)
		if err := grant(r, id, object, flags); err != nil {
			return web.Fail(err)
		}
	}
	where := frag("role_id = ?", id)
	if len(kept) > 0 {
		where = allOf(where, inList("page_object_id", "bigint", kept, true))
	}
	if err := trash(r, "ptah_role_permissions", where); err != nil {
		return web.Fail(err)
	}
	ClearPermissionCache(r, 0)
	return doneListed(p.t("acl_role_permissions_saved", "role", textAt(row, "name")))
}

// The pages and their objects.

func (p *Ptah) listPages(r *web.Request) *web.Response {
	query := requestQuery(r)
	rows, meta, err := adminQuery{
		table: "ptah_pages", columns: "*, (select count(*) from ptah_page_objects o where o.page_id = ptah_pages.id) as objects_count",
		where: searching(plainText(query, "search"), "name", "slug"), order: "name", size: adminPageSize,
	}.read(r, pageAt(query))
	if err != nil {
		return web.Fail(err)
	}
	data := []any{}
	for _, row := range rows {
		data = append(data, object{
			"id": row["id"], "slug": textAt(row, "slug"), "name": textAt(row, "name"), "description": row["description"], "route": row["route"],
			"icon": row["icon"], "is_active": row["is_active"] == true, "sort_order": intValue(row["sort_order"]), "objects_count": row["objects_count"],
		})
	}
	return respond(object{"data": data, "meta": meta, "types": listOf(objectTypes)})
}

func pageRow(ctx context.Context, id int64) (Record, error) {
	return firstRecord(ctx, frag("select * from ptah_pages where id = ?", id))
}

// fields checks texts of a form that names each field in the message.
type fieldChecks struct {
	app *Ptah
	ordered
}

func (c *fieldChecks) add(field, message string) {
	if _, known := c.values[field]; !known {
		c.set(field, message)
	}
}

func (c *fieldChecks) text(field, value string, required bool, limit int64) {
	name := strings.ReplaceAll(field, "_", " ")
	if required && isBlank(value) {
		c.add(field, c.app.rule("v_required", name))
	}
	if isLonger(value, int(limit)) {
		c.add(field, c.app.rule("v_max", name, limit))
	}
}

func (c *fieldChecks) order(field string, value int64) {
	if value < 0 {
		c.add(field, c.app.rule("v_min_number", strings.ReplaceAll(field, "_", " "), 0))
	}
}

func (p *Ptah) createPage(r *web.Request) *web.Response { return p.savePage(r, 0) }

func (p *Ptah) updatePage(r *web.Request) *web.Response {
	id := pathID(r, "id")
	row, err := pageRow(r, id)
	if err != nil {
		return web.Fail(err)
	}
	if row == nil {
		return p.missingRecord()
	}
	return p.savePage(r, id)
}

func (p *Ptah) savePage(r *web.Request, id int64) *web.Response {
	body := requestBody(r)
	slug, name, description := plainText(body, "slug"), plainText(body, "name"), plainText(body, "description")
	route, icon, order := plainText(body, "route"), plainText(body, "icon"), wholeAt(body, "sort_order")
	checks := fieldChecks{app: p}
	checks.text("page_slug", slug, true, 100)
	checks.text("page_name", name, true, 255)
	checks.text("page_description", description, false, 500)
	checks.text("page_route", route, false, 255)
	checks.text("page_icon", icon, false, 100)
	checks.order("page_sort_order", order)
	if len(checks.keys) > 0 {
		return outcome(nil, checks.ordered, nil, true)
	}
	taken, err := anyRow(r, frag("select 1 as hit from ptah_pages where slug = ? and id <> ?", slug, id))
	if err != nil {
		return web.Fail(err)
	}
	if taken {
		return p.danger(p.t("acl_error", "message", p.rule("v_unique", "slug")), true)
	}
	err = saveRow(r, "ptah_pages", id, "slug", slug, "name", name, "description", emptyAsNil(description), "route", emptyAsNil(route),
		"icon", emptyAsNil(icon), "is_active", adminFlag(body, "is_active", true), "sort_order", order)
	if err != nil {
		return web.Fail(err)
	}
	ClearPermissionCache(r, 0)
	if id == 0 {
		return doneListed(p.t("acl_page_created"))
	}
	return doneListed(p.t("acl_page_updated"))
}

func (p *Ptah) deletePage(r *web.Request) *web.Response {
	id := pathID(r, "id")
	removed, err := execute(r, frag("delete from ptah_pages where id = ?", id))
	if err != nil {
		return web.Fail(err)
	}
	if removed == 0 {
		return p.missingRecord()
	}
	ClearPermissionCache(r, 0)
	return doneListed(p.t("acl_page_deleted"))
}

// pageIn is the page of the path.
func pageIn(r *web.Request) (Record, error) {
	row, err := pageRow(r, pathID(r, "page"))
	if err == nil && row == nil {
		err = notFound()
	}
	return row, err
}

func (p *Ptah) listObjects(r *web.Request) *web.Response {
	page, err := pageIn(r)
	if err != nil {
		return web.Fail(err)
	}
	query := requestQuery(r)
	rows, meta, err := adminQuery{
		table: "ptah_page_objects", where: allOf(frag("page_id = ?", page["id"]), searching(plainText(query, "search"), "obj_key", "obj_label")),
		order: "obj_order, id", size: adminPageSize,
	}.read(r, pageAt(query))
	if err != nil {
		return web.Fail(err)
	}
	data := []any{}
	for _, row := range rows {
		data = append(data, object{
			"id": row["id"], "page_id": row["page_id"], "section": textAt(row, "section"), "obj_key": textAt(row, "obj_key"), "obj_label": textAt(row, "obj_label"),
			"obj_type": textAt(row, "obj_type"), "obj_order": intValue(row["obj_order"]), "is_active": row["is_active"] == true,
		})
	}
	return respond(object{"page": object{"id": page["id"], "name": textAt(page, "name")}, "data": data, "meta": meta})
}

func (p *Ptah) createObject(r *web.Request) *web.Response {
	page, err := pageIn(r)
	if err != nil {
		return web.Fail(err)
	}
	return p.saveObject(r, page["id"], 0)
}

// objectIn is the object of the path, and its page.
func objectIn(r *web.Request) (page any, id int64, err error) {
	id = pathID(r, "object")
	row, err := firstRecord(r, frag("select page_id from ptah_page_objects where id = ? and page_id = ?", id, pathID(r, "page")))
	if err == nil && row == nil {
		err = notFound()
	}
	return row["page_id"], id, err
}

func (p *Ptah) updateObject(r *web.Request) *web.Response {
	page, id, err := objectIn(r)
	if err != nil {
		return web.Fail(err)
	}
	return p.saveObject(r, page, id)
}

func (p *Ptah) saveObject(r *web.Request, page any, id int64) *web.Response {
	body := requestBody(r)
	sent := func(key, fallback string) string {
		if _, ok := body[key]; ok {
			return plainText(body, key)
		}
		return fallback
	}
	section, key, label := sent("section", "main"), plainText(body, "obj_key"), plainText(body, "obj_label")
	kind, order := sent("obj_type", "button"), wholeAt(body, "obj_order")
	checks := fieldChecks{app: p}
	checks.text("obj_section", section, true, 100)
	checks.text("obj_key", key, true, 255)
	checks.text("obj_label", label, true, 255)
	if !slices.Contains(objectTypes, kind) {
		checks.add("obj_type", p.rule("v_selected", "obj type"))
	}
	checks.order("obj_order", order)
	if len(checks.keys) > 0 {
		return outcome(nil, checks.ordered, nil, true)
	}
	taken, err := anyRow(r, frag("select 1 as hit from ptah_page_objects where page_id = ? and section = ? and obj_key = ? and id <> ?", page, section, key, id))
	if err != nil {
		return web.Fail(err)
	}
	if taken {
		return p.danger(p.t("acl_error", "message", p.rule("v_unique", "obj key")), true)
	}
	err = saveRow(r, "ptah_page_objects", id, "page_id", page, "section", section, "obj_key", key, "obj_label", label, "obj_type", kind,
		"obj_order", order, "is_active", adminFlag(body, "is_active", true))
	if err != nil {
		return web.Fail(err)
	}
	ClearPermissionCache(r, 0)
	if id == 0 {
		return doneListed(p.t("acl_object_created"))
	}
	return doneListed(p.t("acl_object_updated"))
}

func (p *Ptah) deleteObject(r *web.Request) *web.Response {
	_, id, err := objectIn(r)
	if err == nil {
		_, err = execute(r, frag("delete from ptah_page_objects where id = ?", id))
	}
	if err != nil {
		return web.Fail(err)
	}
	ClearPermissionCache(r, 0)
	return doneListed(p.t("acl_object_deleted"))
}

func (p *Ptah) permissionGuide(*web.Request) *web.Response {
	return respond(object{"version": "laravel-go-ptah " + Version, "urls": object{
		"departments": "/ptah-departments", "pages": "/ptah-pages", "roles": "/ptah-roles", "users": "/ptah-users-acl", "audit": "/ptah-audit",
	}})
}
