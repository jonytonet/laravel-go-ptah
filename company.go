package ptah

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"go.laravel.com/auth"
	"go.laravel.com/storage"
	"go.laravel.com/web"
)

// The companies. The active one is in the session; a screen whose table has a
// company column shows only its rows.

var taxTypes = []string{"cnpj", "cpf", "ein", "vat", "other"}

func (cfg *screenConfig) companyColumn() string {
	name := firstFilled(textAt(cfg.raw, "companyField"), "company_id")
	if !isPlain(name) || !cfg.hasColumn(name) {
		return ""
	}
	return name
}

func (p *Ptah) sessionCompany(r *web.Request) int64 {
	if !r.HasSession() {
		return 0
	}
	id, _ := r.Session().Value[int64](p.cfg.CompanySessionKey)
	return max(id, 0)
}

// CompanyID is the active company of a request; zero when the companies are
// off, or there is none.
func CompanyID(r *web.Request) (int64, error) { return servicesOf(r).currentCompany(r) }

func (p *Ptah) currentCompany(r *web.Request) (int64, error) {
	if !p.cfg.companyOn() {
		return 0, nil
	}
	if id := p.sessionCompany(r); id > 0 {
		return id, nil
	}
	return p.chooseCompany(r)
}

// chooseCompany keeps the active company while the person may use it, and
// otherwise picks the default one, or the first.
func (p *Ptah) chooseCompany(r *web.Request) (int64, error) {
	if !p.cfg.companyOn() || !r.HasSession() {
		return 0, nil
	}
	active := p.sessionCompany(r)
	pool, err := p.switchable(r)
	if err != nil {
		return 0, err
	}
	if active > 0 && (len(pool) == 0 || hasID(pool, active)) {
		return active, nil
	}
	if len(pool) == 0 {
		if pool, err = activeCompanies(r); err != nil || len(pool) == 0 {
			return active, err
		}
	}
	id := defaultCompany(pool)
	r.Session().Put(p.cfg.CompanySessionKey, id)
	return id, nil
}

// defaultCompany is the default of a list, or its first; zero when it is empty.
func defaultCompany(pool []Record) int64 {
	if len(pool) == 0 {
		return 0
	}
	id, _ := intOf(pool[max(slices.IndexFunc(pool, func(c Record) bool { return c["is_default"] == true }), 0)]["id"])
	return id
}

func hasID(rows []Record, id int64) bool {
	return slices.ContainsFunc(rows, func(row Record) bool { return row["id"] == id })
}

func activeCompanies(ctx context.Context) ([]Record, error) {
	return selectRecords(ctx, frag("select * from ptah_companies where is_active and deleted_at is null order by is_default desc, name"))
}

// switchable are the companies the person of a request may use: with the
// permissions, only those of their roles.
func (p *Ptah) switchable(r *web.Request) ([]Record, error) {
	user, known := userKey(auth.ID(r))
	return p.companiesOf(r, user, known)
}

func (p *Ptah) companiesOf(ctx context.Context, user int64, known bool) ([]Record, error) {
	all, err := activeCompanies(ctx)
	if err != nil || !p.cfg.Permissions {
		return all, err
	}
	if !known {
		return nil, nil
	}
	if master, err := p.userIsMaster(ctx, user); master || err != nil {
		return all, err
	}
	bindings, err := selectRecords(ctx, frag("select distinct company_id from ptah_user_roles where user_id = ? and is_active and deleted_at is null", user))
	if err != nil || slices.ContainsFunc(bindings, func(b Record) bool { return b["company_id"] == nil }) {
		return all, err
	}
	return slices.DeleteFunc(all, func(c Record) bool {
		return !slices.ContainsFunc(bindings, func(b Record) bool { return b["company_id"] == c["id"] })
	}), nil
}

func (p *Ptah) switcherPayload(r *web.Request) (object, error) {
	active, err := p.currentCompany(r)
	if err != nil {
		return nil, err
	}
	rows, err := p.switchable(r)
	companies := []any{}
	for _, c := range rows {
		companies = append(companies, object{
			"id": c["id"], "name": textAt(c, "name"), "label": labelDisplay(textAt(c, "label"), textAt(c, "name")), "is_default": c["is_default"] == true,
		})
	}
	return object{"companies": companies, "active_id": active}, err
}

func (p *Ptah) companySwitcher(r *web.Request) *web.Response { return sendAdmin(p.switcherPayload(r)) }

func (p *Ptah) switchCompany(r *web.Request) *web.Response {
	id := wholeAt(requestBody(r), "id")
	if id < 1 {
		var out problems
		out.add("id", p.rule("v_required", "id"))
		return out.respond()
	}
	rows, err := p.switchable(r)
	if err == nil && !hasID(rows, id) {
		err = denied()
	}
	if err != nil {
		return web.Fail(err)
	}
	r.Session().Put(p.cfg.CompanySessionKey, id)
	if user, known := userKey(auth.ID(r)); known {
		ClearPermissionCache(r, user)
	}
	payload, err := p.switcherPayload(r)
	if err != nil {
		return web.Fail(err)
	}
	payload["ok"] = true
	return respond(payload)
}

// The screens of companies and departments.

// manages lets only who manages the structure through.
func (p *Ptah) manages(handler web.Handler) web.Handler {
	return func(r *web.Request) *web.Response {
		allowed, err := p.canManageStructure(r)
		if err == nil && !allowed {
			err = denied()
		}
		if err != nil {
			return web.Fail(err)
		}
		return handler(r)
	}
}

// nameList is a listing by name, with a search.
type nameList struct {
	search, direction string
	page              int64
}

func (p *Ptah) nameListOf(r *web.Request) (nameList, *problems) {
	query, out := requestQuery(r), &problems{}
	sort, direction, search := plainText(query, "sort"), plainText(query, "direction"), plainText(query, "search")
	if sort != "" && sort != "name" {
		out.add("sort", p.rule("v_selected", "sort"))
	}
	if direction != "" && direction != "asc" && direction != "desc" {
		out.add("direction", p.rule("v_selected", "direction"))
	}
	if isLonger(search, 255) {
		out.add("search", p.rule("v_max", "search", 255))
	}
	return nameList{search, firstFilled(direction, "asc"), pageAt(query)}, out
}

func (l nameList) state() object {
	return object{"search": l.search, "sort": "name", "direction": l.direction}
}

// searching matches a text in any of the columns; empty for an empty text.
func searching(text string, columns ...string) fragment {
	if text == "" {
		return fragment{}
	}
	var parts []fragment
	for _, column := range columns {
		parts = append(parts, contains(column, text, false))
	}
	return anyOf(parts...)
}

func (p *Ptah) logoURL(ctx context.Context, row Record) any {
	path := textAt(row, "logo_path")
	if path == "" {
		return nil
	}
	link, err := storage.Use(p.cfg.LogoDisk).URL(ctx, path)
	if err != nil {
		return nil
	}
	return link
}

func (p *Ptah) listCompanies(r *web.Request) *web.Response {
	list, wrong := p.nameListOf(r)
	if !wrong.none() {
		return wrong.respond()
	}
	rows, meta, err := adminQuery{
		table: "ptah_companies", where: allOf(frag("deleted_at is null"), searching(list.search, "name", "email", "tax_id")),
		order: "name " + list.direction, size: adminPageSize, ranges: true,
	}.read(r, list.page)
	if err != nil {
		return web.Fail(err)
	}
	data := []any{}
	for _, row := range rows {
		data = append(data, object{
			"id": row["id"], "name": textAt(row, "name"), "label": row["label"], "label_display": labelDisplay(textAt(row, "label"), textAt(row, "name")),
			"email": row["email"], "phone": row["phone"], "tax_id": row["tax_id"], "tax_type": row["tax_type"],
			"is_default": row["is_default"] == true, "is_active": row["is_active"] == true, "logo_url": p.logoURL(r, row),
		})
	}
	return respond(object{"data": data, "meta": meta, "state": list.state(), "tax_types": listOf(taxTypes)})
}

// companyIn is the company of the path.
func (p *Ptah) companyIn(r *web.Request) (Record, error) { return rowIn(r, "ptah_companies") }

func rowIn(r *web.Request, table string) (Record, error) {
	row, err := kept(r, table, pathID(r, "id"))
	if err == nil && row == nil {
		err = notFound()
	}
	return row, err
}

func (p *Ptah) showCompany(r *web.Request) *web.Response {
	row, err := p.companyIn(r)
	if err != nil {
		return web.Fail(err)
	}
	return respond(object{"id": row["id"], "form": object{
		"name": textAt(row, "name"), "label": textAt(row, "label"), "email": textAt(row, "email"), "phone": textAt(row, "phone"),
		"tax_id": textAt(row, "tax_id"), "tax_type": firstFilled(textAt(row, "tax_type"), "cnpj"),
		"is_default": row["is_default"] == true, "is_active": row["is_active"] == true,
	}})
}

func companySlug(ctx context.Context, name string) (string, error) {
	base := firstFilled(slugOf(name), "company")
	for n, slug := 2, base; ; n++ {
		taken, err := anyRow(ctx, frag("select 1 as hit from ptah_companies where slug = ?", slug))
		if !taken || err != nil {
			return slug, err
		}
		slug = base + "-" + strconv.Itoa(n)
	}
}

func (p *Ptah) createCompany(r *web.Request) *web.Response { return p.saveCompany(r, nil) }

func (p *Ptah) updateCompany(r *web.Request) *web.Response {
	row, err := p.companyIn(r)
	if err != nil {
		return web.Fail(err)
	}
	return p.saveCompany(r, row)
}

func (p *Ptah) saveCompany(r *web.Request, current Record) *web.Response {
	body, id := requestBody(r), intValue(current["id"])
	pick := func(key string) string {
		if _, sent := body[key]; sent {
			return plainText(body, key)
		}
		return textAt(current, key)
	}
	name, label, email, phone, taxID, taxType := pick("name"), pick("label"), pick("email"), pick("phone"), pick("tax_id"), pick("tax_type")
	if _, sent := body["tax_type"]; !sent && current["tax_type"] == nil {
		taxType = "cnpj"
	}

	var wrong problems
	p.checkName(&wrong, name)
	if isLonger(label, 4) {
		wrong.add("label", p.rule("v_max", "label", 4))
	} else if !isBlank(label) {
		taken, err := anyRow(r, frag("select 1 as hit from ptah_companies where label in (?, ?) and id <> ?", strings.ToUpper(strings.TrimSpace(label)), label, id))
		if err != nil {
			return web.Fail(err)
		}
		if taken {
			wrong.add("label", p.rule("v_unique", "label"))
		}
	}
	if email != "" && !looksLikeEmail(email) {
		wrong.add("email", p.rule("v_email", p.t("attr_email")))
	}
	if isLonger(phone, 30) {
		wrong.add("phone", p.rule("v_max", "phone", 30))
	}
	if isLonger(taxID, 50) {
		wrong.add("tax_id", p.rule("v_max", "tax_id", 50))
	}
	if taxType != "" && !slices.Contains(taxTypes, taxType) {
		wrong.add("tax_type", p.rule("v_selected", "tax_type"))
	}
	if !wrong.none() {
		return wrong.respond()
	}

	values := []any{
		"name", name, "label", emptyAsNil(strings.ToUpper(strings.TrimSpace(label))), "email", emptyAsNil(email), "phone", emptyAsNil(phone),
		"tax_id", emptyAsNil(taxID), "tax_type", emptyAsNil(taxType),
		"is_default", adminFlag(body, "is_default", current["is_default"] == true),
		"is_active", adminFlag(body, "is_active", current == nil || current["is_active"] == true),
	}
	message := "company_updated"
	if current == nil {
		slug, err := companySlug(r, name)
		if err != nil {
			return web.Fail(err)
		}
		values, message = append(values, "slug", slug), "company_created"
	}
	if err := saveRow(r, "ptah_companies", id, values...); err != nil {
		return web.Fail(err)
	}
	return done(p.t(message))
}

func (p *Ptah) checkName(wrong *problems, name string) {
	if isBlank(name) {
		wrong.add("name", p.rule("v_required", p.t("attr_name")))
	} else if isLonger(name, 255) {
		wrong.add("name", p.rule("v_max", p.t("attr_name"), 255))
	}
}

func (p *Ptah) deleteCompany(r *web.Request) *web.Response {
	id := pathID(r, "id")
	row, err := kept(r, "ptah_companies", id)
	switch {
	case err != nil:
		return web.Fail(err)
	case row == nil:
		return p.danger(p.t("company_delete_error", "message", p.t("record_not_found")), false)
	case row["is_default"] == true:
		return p.danger(p.t("company_default_cannot_delete"), false)
	}
	if err := trash(r, "ptah_companies", frag("id = ?", id)); err != nil {
		return web.Fail(err)
	}
	return done(p.t("company_deleted"))
}

func (p *Ptah) danger(text string, listed bool) *web.Response {
	return outcome([]any{toast(text, "danger")}, ordered{}, nil, listed)
}

var logoTypes = []string{"image/jpeg", "image/png", "image/gif", "image/bmp", "image/webp"}

func (p *Ptah) uploadLogo(r *web.Request) *web.Response {
	row, err := p.companyIn(r)
	if err != nil {
		return web.Fail(err)
	}
	form, err := r.Bind[struct {
		Logo *web.Upload `json:"logo"`
	}]()
	if err != nil {
		return web.Fail(err)
	}
	if wrong := p.imageProblems("logo", "logo", form.Logo); !wrong.none() {
		return wrong.respond()
	}
	path, err := form.Logo.Store(r, storage.Use(p.cfg.LogoDisk), "company-logos")
	if err == nil {
		err = saveRow(r, "ptah_companies", intValue(row["id"]), "logo_path", path)
	}
	if err != nil {
		return web.Fail(failed("storing a logo", err))
	}
	forgetOwned(r, p.cfg.LogoDisk, textAt(row, "logo_path"))
	return outcome([]any{toast(p.t("company_updated"), "success")}, ordered{}, object{"logo_url": p.logoURL(r, Record{"logo_path": path})}, false)
}

// imageProblems are the errors of an image of up to 2 MB.
func (p *Ptah) imageProblems(field, attribute string, file *web.Upload) *problems {
	var out problems
	switch {
	case file == nil:
		out.add(field, p.rule("v_required", attribute))
	case !slices.Contains(logoTypes, file.ContentType()):
		out.add(field, p.rule("v_image", attribute))
	case file.Size > 2048*1024:
		out.add(field, p.rule("v_max_kb", attribute, 2048))
	}
	return &out
}

// forgetOwned removes a file this package stored before; a link, or a path of
// the server, is not one.
func forgetOwned(ctx context.Context, disk, path string) {
	if path != "" && !strings.Contains(path, "://") && !strings.HasPrefix(path, "/") {
		_ = storage.Use(disk).Delete(ctx, path)
	}
}

func (p *Ptah) removeLogo(r *web.Request) *web.Response {
	row, err := p.companyIn(r)
	if err != nil {
		return web.Fail(err)
	}
	if path := textAt(row, "logo_path"); path != "" {
		forgetOwned(r, p.cfg.LogoDisk, path)
		if err := saveRow(r, "ptah_companies", intValue(row["id"]), "logo_path", nil); err != nil {
			return web.Fail(err)
		}
	}
	return done(p.t("company_updated"))
}

func (p *Ptah) listDepartments(r *web.Request) *web.Response {
	list, wrong := p.nameListOf(r)
	if !wrong.none() {
		return wrong.respond()
	}
	rows, meta, err := adminQuery{
		table:   "ptah_departments",
		columns: "*, (select count(*) from ptah_roles r where r.department_id = ptah_departments.id and r.deleted_at is null) as roles_count",
		where:   allOf(frag("deleted_at is null"), searching(list.search, "name")), order: "name " + list.direction, size: adminPageSize, ranges: true,
	}.read(r, list.page)
	if err != nil {
		return web.Fail(err)
	}
	data := []any{}
	for _, row := range rows {
		data = append(data, object{
			"id": row["id"], "name": textAt(row, "name"), "description": row["description"], "roles_count": row["roles_count"], "is_active": row["is_active"] == true,
		})
	}
	return respond(object{"data": data, "meta": meta, "state": list.state()})
}

func (p *Ptah) showDepartment(r *web.Request) *web.Response {
	row, err := rowIn(r, "ptah_departments")
	if err != nil {
		return web.Fail(err)
	}
	return respond(object{"id": row["id"], "form": object{
		"name": textAt(row, "name"), "description": textAt(row, "description"), "is_active": row["is_active"] == true,
	}})
}

func (p *Ptah) createDepartment(r *web.Request) *web.Response { return p.saveDepartment(r, nil) }

func (p *Ptah) updateDepartment(r *web.Request) *web.Response {
	row, err := rowIn(r, "ptah_departments")
	if err != nil {
		return web.Fail(err)
	}
	return p.saveDepartment(r, row)
}

func (p *Ptah) saveDepartment(r *web.Request, current Record) *web.Response {
	body := requestBody(r)
	pick := func(key string) string {
		if _, sent := body[key]; sent {
			return plainText(body, key)
		}
		return textAt(current, key)
	}
	name, description := pick("name"), pick("description")
	var wrong problems
	p.checkName(&wrong, name)
	if isLonger(description, 500) {
		wrong.add("description", p.rule("v_max", "description", 500))
	}
	if !wrong.none() {
		return wrong.respond()
	}
	err := saveRow(r, "ptah_departments", intValue(current["id"]), "name", name, "description", emptyAsNil(description),
		"is_active", adminFlag(body, "is_active", current == nil || current["is_active"] == true))
	if err != nil {
		return web.Fail(err)
	}
	if current == nil {
		return done(p.t("department_created"))
	}
	return done(p.t("department_updated"))
}

func (p *Ptah) deleteDepartment(r *web.Request) *web.Response {
	id := pathID(r, "id")
	row, err := kept(r, "ptah_departments", id)
	if err != nil {
		return web.Fail(err)
	}
	if row == nil {
		return p.danger(p.t("company_delete_error", "message", p.t("record_not_found")), false)
	}
	if err := trash(r, "ptah_departments", frag("id = ?", id)); err != nil {
		return web.Fail(err)
	}
	if _, err := execute(r, frag("update ptah_roles set department_id = null where department_id = ?", id)); err != nil {
		return web.Fail(err)
	}
	return done(p.t("department_deleted"))
}
