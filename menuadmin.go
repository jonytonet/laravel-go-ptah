package ptah

import (
	"cmp"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"unicode"

	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/web"
)

// The screen that edits the menu in the database.

var (
	menuSorts = []string{"text", "link_order"}
	menuTypes = []string{"menuLink", "menuGroup"}
)

// managesMenu lets only who manages the structure through.
func (p *Ptah) managesMenu(handler web.Handler) web.Handler {
	return func(r *web.Request) *web.Response {
		allowed, err := p.canManageStructure(r)
		if err != nil {
			return web.Fail(err)
		}
		if !allowed {
			return respond(object{"message": p.t("permission_denied")}).WithStatus(http.StatusForbidden)
		}
		return handler(r)
	}
}

// respondAll is the 422 whose message also says how many errors there are.
func (p *Ptah) respondAll(wrong *problems) *web.Response {
	total := 0
	for _, messages := range wrong.values {
		total += len(asList(messages))
	}
	message := textAt(object{"m": asList(wrong.values[wrong.keys[0]])[0]}, "m")
	switch {
	case total == 2:
		message += " " + p.t("v_more_one")
	case total > 2:
		message += " " + p.t("v_more_many", "n", scalarText(int64(total-1)))
	}
	return unprocessable(object{"message": message, "errors": wrong.ordered})
}

// naturally compares texts with the numbers in them by value: item 2 comes
// before item 10.
func naturally(a, b string) int {
	digits := func(text string) (number, rest string) {
		i := strings.IndexFunc(text, func(c rune) bool { return !unicode.IsDigit(c) })
		if i < 0 {
			i = len(text)
		}
		return strings.TrimLeft(text[:i], "0"), text[i:]
	}
	a, b = strings.ToLower(a), strings.ToLower(b)
	for a != "" && b != "" {
		if a[0] >= '0' && a[0] <= '9' && b[0] >= '0' && b[0] <= '9' {
			var x, y string
			x, a = digits(a)
			y, b = digits(b)
			if order := cmp.Or(cmp.Compare(len(x), len(y)), cmp.Compare(x, y)); order != 0 {
				return order
			}
			continue
		}
		if a[0] != b[0] {
			return cmp.Compare(a[0], b[0])
		}
		a, b = a[1:], b[1:]
	}
	return cmp.Compare(len(a), len(b))
}

// menuBranch is an item and everything under it.
func menuBranch(rows []Record, id any) []any {
	out := []any{id}
	for i := 0; i < len(out); i++ {
		for _, row := range rows {
			if row["parent_id"] == out[i] && !slices.Contains(out, row["id"]) {
				out = append(out, row["id"])
			}
		}
	}
	return out
}

// menuGroups are the groups an item can move to, with their paths; not the
// item itself, nor a group under it.
func menuGroups(rows []Record, editing any) []any {
	var blocked []any
	if editing != nil {
		blocked = menuBranch(rows, editing)
	}
	groups := map[any]Record{}
	for _, row := range rows {
		if textAt(row, "type") == "menuGroup" {
			groups[row["id"]] = row
		}
	}
	type entry struct {
		id   any
		path string
	}
	var list []entry
	for _, row := range rows {
		id := row["id"]
		if groups[id] == nil || slices.Contains(blocked, id) {
			continue
		}
		path, seen := textAt(row, "text"), []any{id}
		for parent := groups[row["parent_id"]]; parent != nil && !slices.Contains(seen, parent["id"]); parent = groups[parent["parent_id"]] {
			seen = append(seen, parent["id"])
			path = textAt(parent, "text") + " > " + path
		}
		list = append(list, entry{id, path})
	}
	slices.SortStableFunc(list, func(a, b entry) int { return naturally(a.path, b.path) })
	out := []any{}
	for _, e := range list {
		out = append(out, object{"id": e.id, "text": e.path})
	}
	return out
}

func menuRows(r *web.Request) ([]Record, error) {
	return selectRecords(r, frag("select * from menus where deleted_at is null order by link_order, text"))
}

func (p *Ptah) listMenu(r *web.Request) *web.Response {
	query := requestQuery(r)
	given := func(key, fallback string) string {
		if _, sent := query[key]; sent {
			return plainText(query, key)
		}
		return fallback
	}
	sort, direction, kind := given("sort", "link_order"), strings.ToLower(given("direction", "asc")), plainText(query, "type")
	var wrong problems
	if !slices.Contains(menuSorts, sort) {
		wrong.add("sort", p.t("menu_sort_invalid", "columns", strings.Join(menuSorts, ", ")))
	}
	if direction != "asc" && direction != "desc" {
		wrong.add("direction", p.t("menu_direction_invalid"))
	}
	if kind != "" && !slices.Contains(menuTypes, kind) {
		wrong.add("type", p.t("menu_type_invalid"))
	}
	if !wrong.none() {
		return p.respondAll(&wrong)
	}
	letters := []rune(plainText(query, "search"))
	search, page := string(letters[:min(len(letters), 255)]), pageAt(query)
	where := frag("deleted_at is null")
	if search != "" {
		where = allOf(where, like("text", "%"+search+"%", false))
	}
	if kind != "" {
		where = allOf(where, frag("type = ?", kind))
	}
	rows, err := selectRecords(r, frag("select * from menus where "+where.sql+" order by "+sort+" "+direction+", id limit ? offset ?",
		append(slices.Clone(where.args), adminPageSize, (page-1)*adminPageSize)...))
	if err != nil {
		return web.Fail(err)
	}
	counted, err := firstRecord(r, frag("select count(*) as total from menus where "+where.sql, where.args...))
	if err != nil {
		return web.Fail(err)
	}
	all, err := menuRows(r)
	if err != nil {
		return web.Fail(err)
	}
	names := map[any]any{}
	for _, row := range all {
		names[row["id"]] = row["text"]
	}
	data := []any{}
	for _, row := range rows {
		data = append(data, object{
			"id": row["id"], "text": textAt(row, "text"), "url": row["url"], "icon": firstFilled(textAt(row, "icon"), "bx bx-circle"),
			"type": textAt(row, "type"), "target": textAt(row, "target"), "parent_id": row["parent_id"], "parent": names[row["parent_id"]],
			"link_order": row["link_order"], "is_active": row["is_active"],
		})
	}
	total, _ := intOf(counted["total"])
	return respond(object{
		"data":  data,
		"meta":  object{"current_page": page, "last_page": max((total+adminPageSize-1)/adminPageSize, 1), "per_page": int64(adminPageSize), "total": total},
		"state": object{"search": search, "type": kind, "sort": sort, "direction": direction}, "groups": menuGroups(all, nil),
	})
}

// menuForm is an item as the form edits it.
func menuForm(row Record) object {
	return object{
		"text": textAt(row, "text"), "url": textAt(row, "url"), "icon": orElse(row["icon"], "bx bx-circle"), "type": textAt(row, "type"),
		"target": textAt(row, "target"), "parent_id": row["parent_id"], "link_order": row["link_order"], "is_active": row["is_active"],
	}
}

func (p *Ptah) showMenuItem(r *web.Request) *web.Response {
	row, err := rowIn(r, "menus")
	if err != nil {
		return web.Fail(err)
	}
	all, err := menuRows(r)
	return sendAdmin(object{"data": merged(menuForm(row), object{"id": row["id"]}), "groups": menuGroups(all, row["id"])}, err)
}

func (p *Ptah) createMenuItem(r *web.Request) *web.Response {
	return p.saveMenuItem(r, nil, object{
		"text": "", "url": "", "icon": "bx bx-circle", "type": "menuLink", "target": "_self", "parent_id": nil, "link_order": int64(0), "is_active": true,
	})
}

func (p *Ptah) updateMenuItem(r *web.Request) *web.Response {
	row, err := rowIn(r, "menus")
	if err != nil {
		return web.Fail(err)
	}
	return p.saveMenuItem(r, row["id"], menuForm(row))
}

func (p *Ptah) saveMenuItem(r *web.Request, id any, form object) *web.Response {
	body := requestBody(r)
	for _, key := range []string{"text", "url", "icon", "type", "target"} {
		value, sent := body[key]
		if !sent {
			continue
		}
		form[key] = plainText(body, key)
		if isCollection(value) {
			form[key] = "Array"
		}
	}
	if parent, sent := body["parent_id"]; sent {
		form["parent_id"] = optionalNumber(parent)
		if form["parent_id"] == nil && parent != nil && parent != "" {
			form["parent_id"] = int64(-1)
		}
	}
	if _, sent := body["link_order"]; sent {
		form["link_order"] = wholeAt(body, "link_order")
	}
	form["is_active"] = adminFlag(body, "is_active", form["is_active"] == true)

	wrong, err := p.menuProblems(r, id, form)
	if err != nil {
		return web.Fail(err)
	}
	if !wrong.none() {
		return p.respondAll(wrong)
	}
	var user any
	if key, known := userKey(auth.ID(r)); known {
		user = key
	}
	text, link, parent := textAt(form, "text"), emptyAsNil(textAt(form, "url")), form["parent_id"]
	if form["type"] == "menuGroup" {
		link = nil
	}
	if parent == int64(0) {
		parent = nil
	}
	values := []any{
		"text", text, "url", link, "icon", firstFilled(textAt(form, "icon"), "bx bx-circle"), "type", form["type"], "target", form["target"],
		"parent_id", parent, "link_order", form["link_order"], "is_active", form["is_active"], "updated_by", user,
	}
	message := "menu_item_updated"
	if id == nil {
		values, message = append(values, "created_by", user), "menu_item_created"
	}
	if err := saveRow(r, "menus", intValue(id), values...); err != nil {
		slog.ErrorContext(r, "ptah: a menu item was not saved", "error", err)
		return p.danger(p.hiddenError(r, err, "crud_save_error", "crud_save_error_generic"), false)
	}
	if err := ClearMenuCache(r); err != nil {
		return web.Fail(err)
	}
	return done(p.t(message, "text", text))
}

// hiddenError shows the text of an error only in debug mode.
func (p *Ptah) hiddenError(r *web.Request, err error, detailed, generic string) string {
	if config.From(r).App.Debug {
		return p.t(detailed, "message", err.Error())
	}
	return p.t(generic)
}

func (p *Ptah) menuProblems(r *web.Request, id any, form object) (*problems, error) {
	wrong := &problems{}
	text, link := textAt(form, "text"), textAt(form, "url")
	if text == "" {
		wrong.add("text", p.t("menu_text_required"))
	} else if isLonger(text, 255) {
		wrong.add("text", p.rule("v_max", "text", 255))
	}
	if isLonger(link, 2048) {
		wrong.add("url", p.rule("v_max", "url", 2048))
	}
	if !isMenuURL(link) {
		wrong.add("url", p.t("menu_url_unsafe"))
	}
	if isLonger(textAt(form, "icon"), 100) {
		wrong.add("icon", p.rule("v_max", "icon", 100))
	}
	for _, field := range []string{"type", "target"} {
		valid := map[string][]string{"type": menuTypes, "target": {"_self", "_blank"}}[field]
		if form[field] == "" {
			wrong.add(field, p.rule("v_required", field))
		} else if !slices.Contains(valid, textAt(form, field)) {
			wrong.add(field, p.rule("v_selected", field))
		}
	}
	if parent := form["parent_id"]; parent != nil {
		exists, err := anyRow(r, frag("select 1 as hit from menus where id = ?", parent))
		if err != nil {
			return nil, err
		}
		if !exists {
			wrong.add("parent_id", p.t("menu_parent_missing"))
		} else if id != nil {
			rows, err := menuRows(r)
			if err != nil {
				return nil, err
			}
			if slices.Contains(menuBranch(rows, id), parent) {
				wrong.add("parent_id", p.t("menu_parent_cycle"))
			}
		}
	}
	if intValue(form["link_order"]) < 0 {
		wrong.add("link_order", p.rule("v_min_number", "link order", 0))
	}
	return wrong, nil
}

func (p *Ptah) toggleMenuItem(r *web.Request) *web.Response {
	row, err := rowIn(r, "menus")
	if err != nil {
		return web.Fail(err)
	}
	active := row["is_active"] != true
	var user any
	if key, known := userKey(auth.ID(r)); known {
		user = key
	}
	if err := saveRow(r, "menus", intValue(row["id"]), "is_active", active, "updated_by", user); err != nil {
		return web.Fail(err)
	}
	if err := ClearMenuCache(r); err != nil {
		return web.Fail(err)
	}
	message := "menu_item_deactivated"
	if active {
		message = "menu_item_activated"
	}
	return outcome([]any{toast(p.t(message), "success")}, ordered{}, object{"is_active": active}, false)
}

// deleteMenuItem hides an item. What was in a group goes to the root.
func (p *Ptah) deleteMenuItem(r *web.Request) *web.Response {
	row, err := kept(r, "menus", pathID(r, "id"))
	if err != nil {
		return web.Fail(err)
	}
	if row == nil {
		return respond(object{"message": p.t("menu_not_found")}).WithStatus(http.StatusNotFound)
	}
	if textAt(row, "type") == "menuGroup" {
		if _, err := execute(r, frag("update menus set parent_id = null, updated_at = current_timestamp where parent_id = ?", row["id"])); err != nil {
			return web.Fail(err)
		}
	}
	var user any
	if key, known := userKey(auth.ID(r)); known {
		user = key
	}
	if _, err := execute(r, frag("update menus set deleted_at = current_timestamp, deleted_by = ?::bigint where id = ?", user, row["id"])); err != nil {
		slog.ErrorContext(r, "ptah: a menu item was not deleted", "error", err)
		return p.danger(p.hiddenError(r, err, "menu_delete_error", "crud_delete_error_generic"), false)
	}
	if err := ClearMenuCache(r); err != nil {
		return web.Fail(err)
	}
	return done(p.t("menu_item_deleted"))
}
