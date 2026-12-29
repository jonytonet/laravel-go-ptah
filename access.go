package ptah

import (
	"cmp"
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.laravel.com/hash"
	"go.laravel.com/web"
)

// The screens of users, their roles, and the audit of the permissions. Only a
// MASTER reaches them.

const (
	usersPageSize = 25
	auditPageSize = 50
)

// withCurrentPage names the page as these two screens do.
func withCurrentPage(meta object) object {
	meta["current_page"] = meta["page"]
	delete(meta, "page")
	return meta
}

func (p *Ptah) listUsers(r *web.Request) *web.Response {
	query := requestQuery(r)
	where := searching(plainText(query, "search"), "name", "email")
	if role := wholeAt(query, "role"); role > 0 {
		where = allOf(where, frag("id in (select user_id from ptah_user_roles where role_id = ? and is_active and deleted_at is null)", role))
	}
	rows, meta, err := adminQuery{table: "users", columns: "id, name, email", where: where, order: "name", size: usersPageSize, ranges: true}.read(r, pageAt(query))
	if err != nil {
		return web.Fail(err)
	}
	ids := []any{int64(0)}
	for _, row := range rows {
		ids = append(ids, row["id"])
	}
	people := inList("ur.user_id", "bigint", ids, false)
	bindings, err := selectRecords(r, frag(`select ur.id, ur.user_id, r.name, r.is_master, c.name as company from ptah_user_roles ur
		join ptah_roles r on r.id = ur.role_id left join ptah_companies c on c.id = ur.company_id
		where `+people.sql+` and ur.is_active and ur.deleted_at is null order by ur.id`, people.args...))
	if err != nil {
		return web.Fail(err)
	}
	enter, err := p.mayImpersonate(r)
	if err != nil {
		return web.Fail(err)
	}
	data := []any{}
	for _, row := range rows {
		mine := []any{}
		for _, b := range bindings {
			if b["user_id"] == row["id"] {
				mine = append(mine, object{"id": b["id"], "name": textAt(b, "name"), "master": b["is_master"] == true, "company": b["company"]})
			}
		}
		person := object{"id": row["id"], "name": textAt(row, "name"), "email": textAt(row, "email"), "roles": mine}
		if enter {
			if person["impersonate"], err = p.mayEnter(r, intValue(row["id"])); err != nil {
				return web.Fail(err)
			}
		}
		data = append(data, person)
	}
	found, err := selectRecords(r, frag("select id, name, is_master from ptah_roles where is_active and deleted_at is null order by is_master desc, name"))
	if err != nil {
		return web.Fail(err)
	}
	roles := []any{}
	for _, row := range found {
		roles = append(roles, object{"id": row["id"], "name": textAt(row, "name"), "master": row["is_master"] == true})
	}
	companies, err := namedRows(r, frag("select id, name from ptah_companies where is_active and deleted_at is null order by name"))
	out := object{"data": data, "meta": withCurrentPage(meta), "roles": roles, "companies": companies, "can_send_link": p.accounts != nil}
	if enter {
		out["impersonate_url"] = impersonationPath
	}
	return sendAdmin(out, err)
}

// personIn is the person of the path.
func personIn(r *web.Request) (Record, error) {
	row, err := firstRecord(r, frag("select id, name, email from users where id = ?", pathID(r, "id")))
	if err == nil && row == nil {
		err = notFound()
	}
	return row, err
}

func (p *Ptah) showUser(r *web.Request) *web.Response {
	row, err := personIn(r)
	return sendAdmin(object{"id": row["id"], "name": textAt(row, "name"), "email": textAt(row, "email")}, err)
}

func (p *Ptah) sendPasswordLink(r *web.Request, email string) bool {
	if p.accounts == nil {
		return false
	}
	if err := p.accounts.sendResetLink(r, email); err != nil {
		r.Report(err)
		return false
	}
	return true
}

func (p *Ptah) createUser(r *web.Request) *web.Response { return p.saveUser(r, 0) }

func (p *Ptah) updateUser(r *web.Request) *web.Response {
	row, err := personIn(r)
	if err != nil {
		return web.Fail(err)
	}
	return p.saveUser(r, intValue(row["id"]))
}

func (p *Ptah) saveUser(r *web.Request, id int64) *web.Response {
	body := requestBody(r)
	name, email, password := plainText(body, "name"), plainText(body, "email"), plainText(body, "password")
	attribute := func(field string) string { return p.t("users_field_" + field) }

	var wrong ordered
	if isBlank(name) {
		wrong.set("name", p.rule("v_required", attribute("name")))
	} else if isLonger(name, 255) {
		wrong.set("name", p.rule("v_max", attribute("name"), 255))
	}
	if isBlank(email) {
		wrong.set("email", p.rule("v_required", attribute("email")))
	} else if !looksLikeEmail(email) || isLonger(email, 255) {
		wrong.set("email", p.rule("v_email", attribute("email")))
	} else {
		taken, err := anyRow(r, frag("select 1 as hit from users where email = ? and id <> ?", email, id))
		if err != nil {
			return web.Fail(err)
		}
		if taken {
			wrong.set("email", p.rule("v_unique", attribute("email")))
		}
	}
	if password != "" && !isLonger(password, 7) {
		wrong.set("password", p.rule("v_min", attribute("password"), 8))
	} else if len(password) > hash.MaxBytes {
		wrong.set("password", p.rule("v_max", attribute("password"), hash.MaxBytes))
	}
	if len(wrong.keys) > 0 {
		return outcome(nil, wrong, nil, true)
	}

	values := []any{"name", name, "email", email}
	if password != "" || id == 0 {
		// Without a password, nobody knows the one of a new person: they set it by
		// the link.
		hashed, err := hash.Make(r, cmp.Or(password, randomToken(30)))
		if err != nil {
			return web.Fail(err)
		}
		values = append(values, "password", hashed)
	}
	if err := saveRow(r, "users", id, values...); err != nil {
		return web.Fail(err)
	}
	message := p.t("users_saved")
	if id == 0 {
		message = p.t("users_created")
	}
	if p.accounts != nil && adminFlag(body, "send_link", false) {
		if p.sendPasswordLink(r, email) {
			message += " " + p.t("users_link_sent")
		} else {
			message += " " + p.t("users_link_failed")
		}
	}
	return doneListed(message)
}

func (p *Ptah) emailPasswordLink(r *web.Request) *web.Response {
	row, err := personIn(r)
	if err != nil {
		return web.Fail(err)
	}
	if !p.sendPasswordLink(r, textAt(row, "email")) {
		return p.danger(p.t("users_link_failed"), true)
	}
	return doneListed(p.t("users_link_sent"))
}

// personRoles is what the window with the roles of a person shows.
func personRoles(ctx context.Context, person Record) (object, error) {
	rows, err := selectRecords(ctx, frag(`select ur.id, ur.role_id, r.name as role_name, r.is_master, ur.company_id, c.name as company_name from ptah_user_roles ur
		left join ptah_roles r on r.id = ur.role_id left join ptah_companies c on c.id = ur.company_id
		where ur.user_id = ? and ur.is_active and ur.deleted_at is null order by ur.id`, person["id"]))
	assigned := []any{}
	for _, row := range rows {
		var company any
		if row["company_id"] != nil {
			company = firstFilled(textAt(row, "company_name"), "Global")
		}
		assigned = append(assigned, object{
			"id": row["id"], "role_id": row["role_id"], "role_name": firstFilled(textAt(row, "role_name"), "—"), "role_master": row["is_master"] == true,
			"company_id": row["company_id"], "company_name": company,
		})
	}
	return object{"user": object{"id": person["id"], "name": textAt(person, "name")}, "assigned": assigned}, err
}

func (p *Ptah) showUserRoles(r *web.Request) *web.Response {
	person, err := personIn(r)
	if err != nil {
		return web.Fail(err)
	}
	return sendAdmin(personRoles(r, person))
}

// answerRoles is the outcome of a change of the roles, with the roles.
func answerRoles(r *web.Request, person Record, message object, errors ordered) *web.Response {
	roles, err := personRoles(r, person)
	if err != nil {
		return web.Fail(err)
	}
	return outcome([]any{message}, errors, roles, true)
}

func (p *Ptah) addUserRole(r *web.Request) *web.Response {
	person, err := personIn(r)
	if err != nil {
		return web.Fail(err)
	}
	body := requestBody(r)
	role, company := wholeAt(body, "role_id"), wholeAt(body, "company_id")
	if role <= 0 {
		var wrong ordered
		wrong.set("role_id", p.t("acl_select_role"))
		return answerRoles(r, person, toast(p.t("acl_select_role"), "danger"), wrong)
	}
	found, err := kept(r, "ptah_roles", role)
	if err != nil {
		return web.Fail(err)
	}
	if found == nil {
		return answerRoles(r, person, toast(p.t("acl_error", "message", p.t("record_not_found")), "danger"), ordered{})
	}
	var companies []int64
	if company > 0 {
		companies = append(companies, company)
	}
	if err := AssignRole(r, intValue(person["id"]), role, companies...); err != nil {
		return web.Fail(err)
	}
	return answerRoles(r, person, toast(p.t("acl_role_added"), "success"), ordered{})
}

func (p *Ptah) removeUserRole(r *web.Request) *web.Response {
	person, err := personIn(r)
	if err != nil {
		return web.Fail(err)
	}
	binding := pathID(r, "binding")
	row, err := firstRecord(r, frag(`select ur.id, r.is_master from ptah_user_roles ur left join ptah_roles r on r.id = ur.role_id
		where ur.id = ? and ur.user_id = ? and ur.deleted_at is null`, binding, person["id"]))
	switch {
	case err != nil:
		return web.Fail(err)
	case row == nil:
		return answerRoles(r, person, toast(p.t("acl_error", "message", p.t("record_not_found")), "danger"), ordered{})
	case row["is_master"] == true:
		return answerRoles(r, person, toast(p.t("acl_master_cannot_remove"), "danger"), ordered{})
	}
	if err := trash(r, "ptah_user_roles", frag("id = ?", binding)); err != nil {
		return web.Fail(err)
	}
	ClearPermissionCache(r, intValue(person["id"]))
	return answerRoles(r, person, toast(p.t("acl_role_removed"), "success"), ordered{})
}

var isoDate = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

func (p *Ptah) listAudit(r *web.Request) *web.Response {
	query := requestQuery(r)
	search := plainText(query, "search")
	where := []fragment{searching(search, "resource_key", "ip_address")}
	if user, err := strconv.ParseInt(strings.TrimSpace(search), 10, 64); err == nil {
		where[0] = anyOf(where[0], frag("user_id = ?", user))
	}
	for _, column := range []string{"result", "action"} {
		if value := plainText(query, column); value != "" {
			where = append(where, frag(column+" = ?", value))
		}
	}
	for key, bound := range map[string]string{"date_from": "created_at >= ?::text::date", "date_to": "created_at < ?::text::date + 1"} {
		value := plainText(query, key)
		if _, valid := parseDate(value); valid && isoDate.MatchString(value) {
			where = append(where, frag(bound, value))
		}
	}
	rows, meta, err := adminQuery{
		table: "ptah_permission_audits", where: allOf(where...), order: "created_at desc, id desc", size: auditPageSize, ranges: true,
	}.read(r, pageAt(query))
	if err != nil {
		return web.Fail(err)
	}
	data := []any{}
	for _, row := range rows {
		var shown any
		if at, ok := parseDateTime(scalarText(row["created_at"])); ok {
			shown = dateFormat(at, "d/m/Y H:i:s")
		}
		entry := object{
			"id": row["id"], "created_at": row["created_at"], "created_at_display": shown, "user_id": row["user_id"],
			"resource_key": row["resource_key"], "action": textAt(row, "action"), "result": textAt(row, "result"), "ip_address": row["ip_address"],
		}
		if detail := impersonationDetail(row); detail != "" {
			entry["detail"] = detail
		}
		data = append(data, entry)
	}
	return respond(object{"data": data, "meta": withCurrentPage(meta)})
}

// looksLikeEmail accepts what a person would call an address.
func looksLikeEmail(text string) bool {
	name, host, ok := strings.Cut(text, "@")
	if !ok || name == "" || host == "" || strings.ContainsAny(text, " \t\r\n") || strings.Contains(host, "@") {
		return false
	}
	return !slices.Contains(strings.Split(host, "."), "")
}
