package ptah_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"go.laravel.com/hash"
	"go.laravel.com/laraveltest"
	"go.laravel.com/mail"
	"go.laravel.com/mailtest"
	"go.laravel.com/webtest"

	"github.com/jonytonet/laravel-go-ptah"
	"github.com/jonytonet/laravel-go-ptah/internal/totp"
)

// person sends requests as one user, and keeps the session between them.
type person struct {
	testing.TB
	client *laraveltest.Client
}

func as(t testing.TB, client *laraveltest.Client, id int64) person {
	return person{t, client.NewBrowser().ActingAs(&user{ID: id})}
}

func (p person) send(method, path string, body any) *webtest.Response {
	client := p.client.WithHeader("Accept", "application/json")
	switch method {
	case "GET":
		return client.Get(path)
	case "POST":
		return client.PostJSON(path, body)
	case "PUT":
		return client.PutJSON(path, body)
	}
	return client.DeleteJSON(path, body)
}

// want sends a request, checks its status, and compares parts of the answer
// written as "path: value".
func (p person) want(status int, method, path string, body any, parts ...string) map[string]any {
	p.Helper()
	res := p.send(method, path, body)
	if res.Status != status {
		p.Fatalf("%s %s: %d, want %d: %.600s", method, path, res.Status, status, res.Body)
	}
	out, _ := decode(res.Body).(map[string]any)
	for _, part := range parts {
		at, want, _ := strings.Cut(part, ": ")
		got := dig(out, at)
		text, isText := got.(string)
		if !isText {
			raw, _ := json.Marshal(got)
			text = string(raw)
		}
		if text != want {
			p.Errorf("%s %s: %s = %s, want %s", method, path, at, text, want)
		}
	}
	return out
}

func modules(env map[string]string) laraveltest.Option {
	return laraveltest.Env(env)
}

const access = `
insert into ptah_companies (id, name, slug, label, is_default) values (1, 'North', 'north', 'NO', true), (2, 'South', 'south', 'SO', false);
insert into ptah_roles (id, name, is_master) values (1, 'Root', true), (2, 'Clerk', false);
insert into ptah_pages (id, slug, name) values (1, 'sales', 'Sales');
insert into ptah_page_objects (id, page_id, obj_key, obj_label) values (1, 1, 'orders', 'Orders'), (2, 1, 'orders.approve', 'Approve');
insert into ptah_role_permissions (role_id, page_object_id, can_read, can_update) values (2, 1, true, true);
insert into ptah_user_roles (user_id, role_id, company_id) values (1, 1, null), (2, 2, 1);
update users set email = lower(name) || '@example.test';
select setval(pg_get_serial_sequence(t, 'id'), 100) from unnest(array['ptah_companies', 'ptah_roles', 'ptah_pages', 'ptah_page_objects', 'ptah_user_roles']) t;`

func TestPermissions(t *testing.T) {
	p := ptah.Auth[user](ptah.New().Screens(ptah.NewScreen("orders", "orders").Page("/orders")), ptah.AuthConfig{})
	client := newApp(t, p, modules(map[string]string{"PTAH_MODULE_PERMISSIONS": "true", "PTAH_PERMISSION_AUDIT": "true"}))
	run(t, client, access)
	configure(t, client, "orders", "", strings.Replace(ordersConfig, `"displayName": "Orders",`,
		`"displayName": "Orders", "permissions": {"permissionIdentifier": "orders"},`, 1))
	root, clerk := as(t, client, 1), as(t, client, 2)

	clerk.want(200, "GET", "/ptah/api/crud/orders", nil)
	clerk.want(403, "GET", "/ptah/api/crud/orders/create", nil)
	clerk.want(403, "DELETE", "/ptah/api/crud/orders/1", nil)
	clerk.want(200, "GET", "/ptah/api/crud/orders/1", nil)
	clerk.want(403, "GET", "/ptah/api/admin/roles", nil)
	clerk.want(200, "GET", "/ptah/api/crud/orders/config/can", nil, "can: false")
	root.want(200, "GET", "/ptah/api/crud/orders/create", nil)
	root.want(200, "GET", "/ptah/api/crud/orders/config/can", nil, "can: true")

	// The clerk loses the read in the other company.
	clerk.want(200, "GET", "/ptah/api/admin/company-switcher", nil)
	root.want(200, "GET", "/ptah/api/admin/roles", nil, "data.0.name: Root")
	root.want(200, "GET", "/ptah/api/admin/roles/2", nil)
	root.want(200, "GET", "/ptah/api/admin/roles/2/permissions", nil)
	root.want(422, "POST", "/ptah/api/admin/roles", map[string]any{"name": ""})
	root.want(200, "POST", "/ptah/api/admin/roles", map[string]any{"name": "Auditor", "color": "#ff0000", "is_active": true})
	root.want(200, "POST", "/ptah/api/admin/departments", map[string]any{"name": "Billing", "is_active": true})
	root.want(200, "GET", "/ptah/api/admin/departments", nil, "data.0.name: Billing")
	root.want(200, "GET", "/ptah/api/admin/pages", nil)
	root.want(200, "GET", "/ptah/api/admin/pages/1/objects", nil)
	root.want(200, "GET", "/ptah/api/admin/permission-guide", nil)

	// A grant counts at once, although the permissions are cached.
	grants := map[string]any{"objects": []any{map[string]any{"id": 1, "can_create": true, "can_read": true, "can_update": true, "can_delete": true}}}
	root.want(200, "PUT", "/ptah/api/admin/roles/2/permissions", grants)
	clerk.want(200, "GET", "/ptah/api/crud/orders/create", nil)

	root.want(200, "GET", "/ptah/api/admin/access/users", nil)
	root.want(200, "GET", "/ptah/api/admin/access/users/2", nil)
	root.want(200, "GET", "/ptah/api/admin/access/users/2/roles", nil)
	root.want(200, "POST", "/ptah/api/admin/access/users", map[string]any{"name": "Caio", "email": "caio@example.test", "password": "12345678"})
	root.want(422, "POST", "/ptah/api/admin/access/users", map[string]any{"name": "Caio", "email": "caio@example.test", "password": "12345678"})
	root.want(200, "GET", "/ptah/api/admin/access/audit?result=denied", nil, "data.0.result: denied")
	person{t, root.client.WithHeader("X-Inertia", "true")}.want(200, "GET", "/ptah-roles", nil, "component: Ptah/Admin/Roles")
	clerk.client.Get("/ptah-roles").AssertForbidden()
}

// The menu reads the configs of its screens at once: each one still counts by
// its own identifier, from the config of its route or else from the global one.
func TestMenuShowsReadableScreens(t *testing.T) {
	p := ptah.Auth[user](ptah.New().Screens(
		ptah.NewScreen("orders", "orders").Page("/orders"),
		ptah.NewScreen("desk", "orders").Page("/desk").ConfigRoute("desk"),
		ptah.NewScreen("customers", "customers").Page("/customers").ConfigRoute("nowhere"),
		ptah.NewScreen("cities", "cities").Page("/cities"),
	), ptah.AuthConfig{})
	client := newApp(t, p, modules(map[string]string{"PTAH_MODULE_PERMISSIONS": "true"}))
	run(t, client, access)
	guarded := func(name, identifier string) string {
		return `{"displayName": "` + name + `", "permissions": {"permissionIdentifier": "` + identifier + `"}, "cols": [{"colsNomeFisico": "id"}]}`
	}
	configure(t, client, "orders", "", guarded("Orders", "orders"))
	configure(t, client, "orders", "desk", guarded("Desk", "secret"))
	configure(t, client, "customers", "", guarded("Customers", "secret"))
	root, clerk := as(t, client, 1), as(t, client, 2)

	pages := func(who person) string {
		var out []string
		flat, _ := who.want(200, "GET", "/ptah/api/menu", nil)["flat"].([]any)
		for _, link := range flat {
			out = append(out, fmt.Sprint(link.(map[string]any)["url"]))
		}
		return strings.Join(out, " ")
	}
	if got := pages(root); got != "/orders /desk /customers /cities" {
		t.Errorf("menu of a master = %s", got)
	}
	if got := pages(clerk); got != "/orders /cities" {
		t.Errorf("menu of the clerk = %s", got)
	}

	// Another identifier counts from the next request on.
	configure(t, client, "orders", "", guarded("Orders", "secret"))
	if got := pages(clerk); got != "/cities" {
		t.Errorf("menu after the change = %s", got)
	}
}

func TestCompanies(t *testing.T) {
	p := ptah.New().Screens(ptah.NewScreen("orders", "orders"), ptah.NewScreen("places", "places"))
	client := newApp(t, p, modules(map[string]string{"PTAH_MODULE_COMPANY": "true", "PTAH_STRUCTURE_EDITOR": "true"}))
	run(t, client, access+`
		create table places (id bigserial primary key, name varchar(80), company_id bigint);
		insert into places (name, company_id) values ('A', 1), ('B', 2), ('C', 1);`)
	configure(t, client, "places", "", `{"displayName": "Places", "cols": [{"colsNomeFisico": "id"}, {"colsNomeFisico": "name", "colsGravar": true, "colsTipo": "text"}]}`)
	me := as(t, client, 1)

	if got := ids(me.want(200, "GET", "/ptah/api/crud/places?sort=id&direction=asc", nil)); got != "1,3" {
		t.Errorf("places of North = %s", got)
	}
	me.want(404, "GET", "/ptah/api/crud/places/2", nil)
	me.want(200, "POST", "/ptah/api/admin/company-switcher", map[string]any{"id": 2})
	if got := ids(me.want(200, "GET", "/ptah/api/crud/places", nil)); got != "2" {
		t.Errorf("places of South = %s", got)
	}
	me.want(201, "POST", "/ptah/api/crud/places", map[string]any{"data": map[string]any{"name": "D"}})
	client.AssertDatabaseHas("places", map[string]any{"name": "D", "company_id": 2})

	me.want(200, "GET", "/ptah/api/admin/companies", nil, "data.0.name: North")
	me.want(200, "POST", "/ptah/api/admin/companies", map[string]any{"name": "West", "label": "WE", "is_active": true})
	me.want(422, "POST", "/ptah/api/admin/companies", map[string]any{"name": ""})
	client.AssertDatabaseHas("ptah_companies", map[string]any{"slug": "west"})
}

func TestMenuAndShell(t *testing.T) {
	p := ptah.Auth[user](ptah.New().Screens(ptah.NewScreen("orders", "orders").Page("/orders")), ptah.AuthConfig{Home: "/orders"}).
		Menu(ptah.MenuItem{Label: "Records", Icon: "bx bx-folder", Children: []ptah.MenuItem{{Label: "Orders", URL: "/orders"}}},
			ptah.MenuItem{Label: "Site", URL: "https://example.test", NewTab: true})
	client := newApp(t, p, modules(map[string]string{"PTAH_MODULE_MENU": "true", "PTAH_MENU_PERSONAL": "true", "PTAH_STRUCTURE_EDITOR": "true",
		"PTAH_BRAND_LOGO": "img/logo.svg", "PTAH_COLOR_PRIMARY": "#112233"}))
	me := as(t, client, 1)

	menu := me.want(200, "GET", "/ptah/api/menu", nil, "brand.logo: /img/logo.svg", "personal.enabled: true", "shell.admin.0.url: /ptah-menu",
		"data.0.children.0.url: /orders")
	if flat, _ := menu["flat"].([]any); len(flat) != 2 {
		t.Errorf("flat = %v", menu["flat"])
	}
	me.want(200, "GET", "/ptah/api/me", nil, "user.name: Ana", "screens.0: orders", "locale: en")
	me.want(200, "PUT", "/ptah/menu/personal", map[string]any{"layer": map[string]any{"favorites": []any{"/orders"}}})
	me.want(200, "POST", "/ptah/api/admin/menu", map[string]any{"text": "Reports", "type": "menuLink", "url": "/reports", "is_active": true})
	me.want(200, "GET", "/ptah/api/admin/menu", nil)
	me.want(422, "POST", "/ptah/api/admin/menu", map[string]any{"text": "", "type": "menuLink"})

	visit := person{t, me.client.WithHeader("X-Inertia", "true")}
	visit.want(200, "GET", "/orders", nil, "component: Ptah/Crud", "props.screen: orders", "props.ptah.boot: null", "props.ptah.home: /orders")
	visit.want(200, "GET", "/profile", nil, "component: Ptah/Profile")
	visit.want(200, "GET", "/ptah-menu", nil, "component: Ptah/Admin/Menu")
}

func TestNotifications(t *testing.T) {
	p := ptah.New().Screens(ptah.NewScreen("orders", "orders"))
	client := newApp(t, p, modules(map[string]string{"PTAH_MODULE_NOTIFICATIONS": "true", "PTAH_NOTIFICATIONS_BROADCAST": "true", "BROADCAST_CONNECTION": "null"}))
	configure(t, client, "orders", "", strings.Replace(ordersConfig, `"displayName": "Orders",`, `"displayName": "Orders",
		"notifications": {"rules": [
			{"event": "deleted", "audience": "user", "audienceValue": "2", "title": "Order %id% left (%status%)", "body": "%secret%%nope%", "url": "/orders?id=%id%"},
			{"event": "deleted", "audience": "user", "audienceValue": "1", "title": "Not to who did it"}]},`, 1))
	ana, bia := as(t, client, 1), as(t, client, 2)
	ana.want(200, "DELETE", "/ptah/api/crud/orders/2", nil)

	bell := bia.want(200, "GET", "/ptah/api/notifications?items=1", nil, "unread: 1", "poll_ms: 60000", "items.0.title: Order 2 left (paid)",
		"items.0.url: /orders?id=2", "items.0.created_at_human: 1 second ago", "broadcast.channel: ptah.notifications.2")
	ana.want(200, "GET", "/ptah/api/notifications", nil, "unread: 0", "items: null")
	path := fmt.Sprintf("/ptah/api/notifications/%v", dig(bell, "items.0.id"))
	ana.want(404, "POST", path+"/open", nil)
	bia.want(200, "POST", path+"/open", nil, "redirect: /orders?id=2", "unread: 0", "items.0.read: true")
	bia.want(200, "POST", "/ptah/api/notifications/read-all", nil, "ok: true")
	bia.want(200, "POST", path+"/dismiss", nil, "items: []")

	ctx := client.Context()
	for _, title := range []string{"First", "Second"} {
		if err := ptah.Notify(ctx, 2, ptah.Notification{Title: title, DedupeKey: "one", URL: "javascript:alert(1)"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := ptah.NotifyAll(ctx, ptah.Notification{Title: "Everyone"}); err != nil {
		t.Fatal(err)
	}
	ana.want(200, "GET", "/ptah/api/notifications?items=1", nil, "unread: 1", "items.0.title: Everyone")
	bia.want(200, "GET", "/ptah/api/notifications?items=1", nil, "unread: 2", "items.1.title: Second", "items.1.url: null")
}

func TestEmptyDashboard(t *testing.T) {
	as(t, newApp(t, orders()), 1).want(200, "GET", "/ptah/api/dashboard", nil, "data: []", "fallback.environment: Testing")
}

func TestDashboard(t *testing.T) {
	p := orders().Widgets(
		ptah.Widget{Label: "Orders", Table: "orders", Color: "success", Link: "/orders", Cache: -1},
		ptah.Widget{Label: "Sold", Table: "orders", Aggregate: "sum", Field: "total", Format: "money", Where: []ptah.Condition{{"status", "in", []string{"paid"}}}},
		ptah.Widget{Type: "breakdown", Label: "By customer", Table: "orders", GroupBy: "customer.name", Limit: 1},
		ptah.Widget{Type: "latest", Label: "Last", Table: "orders", Columns: []string{"id", "secret", "status"}, Limit: 2},
		ptah.Widget{Type: "trend", Label: "Trend", Table: "orders", DateField: "due", Days: 7},
		ptah.Widget{Type: "pie", Label: "Wrong"},
		ptah.Widget{Label: "Injection", Table: "orders", Where: []ptah.Condition{{"id; drop", "=", 1}}},
	)
	client := newApp(t, p)
	client.TravelTo(time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC))
	out := as(t, client, 1).want(200, "GET", "/ptah/api/dashboard", nil, "fallback: null",
		"data.0.value: 4", "data.0.link: /orders", "data.1.value: R$ 299,90", "data.2.items.0: {\"display\":\"2\",\"label\":\"Acme\",\"value\":2}",
		"data.2.items.1.others: true", "data.3.columns: [\"id\",\"status\"]", "data.3.rows.0.0: 4", "data.4.total: 1", "data.4.points.5.value: 1")
	for _, i := range []string{"5", "6"} {
		if message, _ := dig(out, "data."+i+".error").(string); message == "" {
			t.Errorf("widget %s has no error", i)
		}
	}
}

func TestSettings(t *testing.T) {
	p := orders().Settings(
		ptah.SettingDef{Key: "shop.name", Type: "text", Label: "Name", Default: "Shop", Rules: "required|max:10", Group: "Store"},
		ptah.SettingDef{Key: "shop.days", Type: "integer", Label: "Days", Default: 30, Rules: "between:1,90"},
		ptah.SettingDef{Key: "shop.token", Type: "text", Label: "Token", Secret: true},
	)
	client := newApp(t, p, modules(map[string]string{"PTAH_MODULE_COMPANY": "true", "PTAH_STRUCTURE_EDITOR": "true"}))
	run(t, client, access)
	me, path := as(t, client, 1), "/ptah/api/admin/settings"
	save := func(status int, scope string, values map[string]any, parts ...string) {
		t.Helper()
		me.want(status, "PUT", path, map[string]any{"scope": scope, "values": values}, parts...)
	}
	setting := func(company int64, key string) string {
		value, err := ptah.SettingIn(client.Context(), company, key)
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprint(value)
	}
	me.want(200, "GET", path, nil, "installed: true", "scope: company", "per_company: true", "groups.0.name: Store", "groups.0.fields.0.source: default")
	save(422, "", map[string]any{"shop.name": "", "shop.days": 91}, "errors.shop.name: null")
	save(422, "planet", nil)
	save(200, "global", map[string]any{"shop.name": "All", "shop.token": "s3cret"}, "settings.groups.0.fields.0.source: global")
	save(200, "company", map[string]any{"shop.name": "All", "shop.days": "45", "shop.token": ""}, "settings.groups.0.fields.0.source: global",
		"settings.groups.1.fields.0.value: 45", "settings.groups.1.fields.0.source: company", "settings.groups.1.fields.1.value: ")
	if got := []string{setting(1, "shop.name"), setting(1, "shop.days"), setting(2, "shop.days"), setting(2, "shop.token")}; !slices.Equal(got, []string{"All", "45", "30", "s3cret"}) {
		t.Errorf("settings = %v", got)
	}
	me.want(200, "POST", path+"/shop.days/reset", nil, "settings.groups.1.fields.0.source: default")
	if got := setting(1, "shop.days"); got != "30" {
		t.Errorf("after the reset = %s", got)
	}
}

func TestLogin(t *testing.T) {
	client := newApp(t, ptah.Auth[user](orders(), ptah.AuthConfig{Home: "/orders"}), modules(map[string]string{"APP_NAME": "Shop", "MAIL_FROM_ADDRESS": "shop@example.test"}))
	sent := mailtest.New(client)
	secret, err := hash.Make(client.Context(), "secret-1")
	if err != nil {
		t.Fatal(err)
	}
	run(t, client, "update users set email = lower(name) || '@example.test', password = $1", secret)
	read := map[*mail.Email]bool{}
	nextMail := func() (text string) {
		t.Helper()
		sent.AssertSent(func(_ mail.Message, email *mail.Email) bool {
			if text != "" || read[email] {
				return false
			}
			read[email], text = true, email.Text
			return true
		})
		return text
	}
	guest := person{t, client.NewBrowser()}
	guest.want(401, "GET", "/ptah/api/crud/orders", nil)
	guest.want(200, "GET", "/ptah/api/auth/config", nil, "app: Shop", "signed_in: false", "two_factor_pending: false")
	guest.want(422, "POST", "/ptah/api/auth/login", map[string]any{"email": "nope"}, "errors.password.0: The password field is required.")
	guest.want(422, "POST", "/ptah/api/auth/login", map[string]any{"email": "ana@example.test", "password": "wrong"}, "ok: false", "two_factor: false")
	guest.want(409, "POST", "/ptah/api/auth/two-factor", map[string]any{"code": "1"})
	login := map[string]any{"email": "ana@example.test", "password": "secret-1"}
	guest.want(200, "POST", "/ptah/api/auth/login", login, "redirect: /orders", "two_factor: false")
	guest.want(200, "GET", "/ptah/api/auth/profile", nil, "email: ana@example.test", "two_factor.enabled: false", "appearance.dark: grafite")

	// The authenticator app.
	guest.want(422, "POST", "/ptah/api/auth/two-factor/totp", map[string]any{"current_password": "wrong"}, "secret: null")
	setup := guest.want(200, "POST", "/ptah/api/auth/two-factor/totp", map[string]any{"current_password": "secret-1"})
	key, _ := setup["secret"].(string)
	code := func() string { return totp.At(key, client.Now().Unix()) }
	guest.want(422, "POST", "/ptah/api/auth/two-factor/totp/confirm", map[string]any{"code": "000000"})
	guest.want(200, "POST", "/ptah/api/auth/two-factor/totp/confirm", map[string]any{"code": code()}, "profile.two_factor.type: totp")
	guest.want(200, "POST", "/ptah/api/auth/logout", nil, "redirect: /login")
	guest.want(401, "GET", "/ptah/api/auth/profile", nil)
	guest.want(200, "POST", "/ptah/api/auth/login", login, "two_factor: true", "redirect: /two-factor-challenge")
	guest.want(401, "GET", "/ptah/api/auth/profile", nil)
	guest.want(422, "POST", "/ptah/api/auth/two-factor", map[string]any{"code": code()}, "redirect: null") // already used
	client.Travel(time.Minute)
	guest.want(200, "POST", "/ptah/api/auth/two-factor", map[string]any{"code": code()}, "redirect: /orders")
	recovery := fmt.Sprint(dig(setup, "recovery_codes.0"))
	other := person{t, client.NewBrowser()}
	other.want(200, "POST", "/ptah/api/auth/login", login)
	other.want(200, "POST", "/ptah/api/auth/two-factor", map[string]any{"code": recovery, "recovery": true})
	if left := guest.want(200, "POST", "/ptah/api/auth/two-factor/recovery-codes", map[string]any{"current_password": "secret-1"}); len(left["recovery_codes"].([]any)) != 7 {
		t.Errorf("recovery codes left = %v", left["recovery_codes"])
	}
	guest.want(200, "POST", "/ptah/api/auth/two-factor/disable", map[string]any{"current_password": "secret-1"}, "profile.two_factor.enabled: false")

	// Codes by email.
	guest.want(200, "POST", "/ptah/api/auth/two-factor/email-method", map[string]any{"current_password": "secret-1"}, "profile.two_factor.type: email")
	nextMail()
	third := person{t, client.NewBrowser()}
	third.want(200, "POST", "/ptah/api/auth/login", login, "two_factor: true")
	third.want(200, "GET", "/ptah/api/auth/config", nil, "two_factor_method: email", "two_factor_notice.ok: true")
	mailed := ""
	for word := range strings.FieldsSeq(nextMail()) {
		if word = strings.Trim(word, ".:"); len(word) == 6 && strings.Trim(word, "0123456789") == "" {
			mailed = word
		}
	}
	third.want(200, "POST", "/ptah/api/auth/two-factor", map[string]any{"code": mailed}, "redirect: /orders")

	// The profile.
	guest.want(422, "PUT", "/ptah/api/auth/profile", map[string]any{"name": "Ana", "email": "bia@example.test"}, "errors.email.0: The email has already been taken.")
	guest.want(422, "PUT", "/ptah/api/auth/profile", map[string]any{"name": "Ana", "email": "new@example.test"})
	guest.want(200, "PUT", "/ptah/api/auth/profile", map[string]any{"name": "Ana B", "email": "ana@example.test"}, "profile.name: Ana B")
	guest.want(200, "PUT", "/ptah/api/auth/appearance", map[string]any{"dark": "carvao", "density": "huge"}, "profile.appearance.dark: carvao")
	guest.want(204, "POST", "/ptah/appearance/theme-mode", map[string]any{"mode": "dark"})
	guest.want(422, "PUT", "/ptah/api/auth/password", map[string]any{"current_password": "secret-1", "password": "short", "password_confirmation": "short"})
	guest.want(200, "PUT", "/ptah/api/auth/password", map[string]any{"current_password": "secret-1", "password": "secret-2", "password_confirmation": "secret-2"})
	guest.want(200, "GET", "/ptah/api/auth/sessions", nil, "data: []")

	// A forgotten password.
	guest.want(200, "POST", "/ptah/api/auth/forgot-password", map[string]any{"email": "nobody@example.test"})
	guest.want(200, "POST", "/ptah/api/auth/forgot-password", map[string]any{"email": "bia@example.test"})
	_, link, _ := strings.Cut(nextMail(), "/reset-password/")
	link, _, _ = strings.Cut(link, "\n")
	token, _, _ := strings.Cut(link, "?")
	fresh := person{t, client.NewBrowser()}
	reset := map[string]any{"token": token, "email": "bia@example.test", "password": "secret-3", "password_confirmation": "secret-3"}
	fresh.want(200, "POST", "/ptah/api/auth/reset-password", reset, "redirect: /login")
	fresh.want(422, "POST", "/ptah/api/auth/reset-password", reset, "ok: false")
	fresh.want(200, "POST", "/ptah/api/auth/login", map[string]any{"email": "bia@example.test", "password": "secret-3"}, "two_factor: false")
	for range 6 {
		(person{t, client.NewBrowser()}).want(422, "POST", "/ptah/api/auth/login", map[string]any{"email": "bia@example.test", "password": "x"})
	}
}

func TestErrorPage(t *testing.T) {
	client := newApp(t, orders())
	client.Get("/vendor/ptah/ptah-tokens.css").AssertOK().AssertSee("--ptah-primary-ring")
	page := client.NewBrowser().ActingAs(&user{ID: 1}).Get("/nowhere")
	for _, part := range []string{"<html ", "<title>404 · Page not found — ", `<p class="err-code">404</p>`, `class="err-btn err-btn--primary"`} {
		if page.Status != 404 || !strings.Contains(page.Body, part) {
			t.Fatalf("%d, without %s: %.3000s", page.Status, part, page.Body)
		}
	}
}
