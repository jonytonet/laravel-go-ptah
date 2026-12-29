package ptah_test

import (
	"fmt"
	"strings"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/hash"
	"go.laravel.com/laraveltest"

	"github.com/jonytonet/laravel-go-ptah"
)

// enterable is a shop with a MASTER, Ana, and a clerk, Bia, each one with a
// password.
func enterable(t *testing.T, env map[string]string) *laraveltest.Client {
	t.Helper()
	vars := map[string]string{"PTAH_MODULE_PERMISSIONS": "true"}
	for key, value := range env {
		vars[key] = value
	}
	p := ptah.Auth[user](ptah.New().Screens(ptah.NewScreen("orders", "orders").Page("/orders").History()), ptah.AuthConfig{Home: "/orders"})
	client := newApp(t, p, modules(vars))
	run(t, client, access)
	secret, err := hash.Make(client.Context(), "secret-1")
	if err != nil {
		t.Fatal(err)
	}
	run(t, client, "update users set password = $1", secret)
	return client
}

func login(t *testing.T, client *laraveltest.Client, email string) person {
	t.Helper()
	p := person{t, client.NewBrowser()}
	p.want(200, "POST", "/ptah/api/auth/login", map[string]any{"email": email, "password": "secret-1"}, "ok: true")
	return p
}

func enter(id int64, reason string) map[string]any {
	return map[string]any{"user_id": id, "reason": reason}
}

func TestEnterAsAnotherUser(t *testing.T) {
	client := enterable(t, map[string]string{"PTAH_IMPERSONATION": "true"})
	run(t, client, "update users set remember_token = 'hers' where id = 2")
	root := login(t, client, "ana@example.test")
	root.want(200, "GET", "/ptah/api/admin/access/users", nil, "impersonate_url: /ptah-impersonation", "data.0.impersonate: false", "data.1.impersonate: true")

	// The reason, oneself, somebody unknown.
	root.want(422, "POST", "/ptah-impersonation", enter(2, "  "), "ok: false", "errors.reason.0: Say the reason, in up to 500 characters.")
	root.want(422, "POST", "/ptah-impersonation", enter(2, strings.Repeat("a", 501)))
	root.want(422, "POST", "/ptah-impersonation", enter(1, "me"), "message: You cannot enter as this user.")
	root.want(404, "POST", "/ptah-impersonation", enter(999, "x"))

	root.want(200, "POST", "/ptah/api/admin/company-switcher", map[string]any{"id": 2})
	root.want(200, "POST", "/ptah-impersonation", enter(2, "She cannot see the orders"), "redirect: /orders")
	root.want(200, "GET", "/ptah/api/me", nil, "user.name: Bia", "impersonation.by: Ana", "impersonation.url: /ptah-impersonation/stop")
	root.want(403, "GET", "/ptah/api/admin/access/users", nil)
	root.want(403, "POST", "/ptah-impersonation", enter(1, "from inside"))

	// Her account data is locked.
	const locked = "error: You are in the account of another person. Their e-mail, password, two-factor, and sessions cannot be changed."
	root.want(422, "PUT", "/ptah/api/auth/profile", map[string]any{"name": "Other", "email": "bia@example.test"}, locked, "profile.name: Bia")
	root.want(422, "PUT", "/ptah/api/auth/password", map[string]any{"current_password": "secret-1", "password": "secret-2", "password_confirmation": "secret-2"}, locked)
	root.want(422, "POST", "/ptah/api/auth/two-factor/totp", map[string]any{"current_password": "secret-1"}, locked, "secret: null")
	root.want(422, "DELETE", "/ptah/api/auth/sessions", nil, locked, "sessions: []")

	// The history shows both people.
	root.want(200, "PUT", "/ptah/api/crud/orders/1", map[string]any{"data": map[string]any{"status": "paid"}})
	history := root.want(200, "GET", "/ptah/api/crud/orders/1/history", nil, "data.0.who: Bia (by Ana)")
	if hidden := fmt.Sprint(dig(history, "data.0.hidden")); hidden != "0" {
		t.Errorf("hidden = %s, want 0", hidden)
	}

	root.want(200, "POST", "/ptah-impersonation/stop", nil, "redirect: /ptah-users-acl")
	if me := root.want(200, "GET", "/ptah/api/me", nil, "user.name: Ana", "company_id: 2"); me["impersonation"] != nil {
		t.Errorf("the bar stayed: %v", me["impersonation"])
	}
	root.want(200, "GET", "/ptah/api/admin/access/audit", nil, "data.0.action: impersonate_stop", "data.0.detail: Bia (#2)", "data.0.user_id: 1",
		"data.1.action: impersonate_start", "data.1.detail: Bia (#2): She cannot see the orders", "data.2.result: denied")

	// Signing out from inside closes the audit, and not the devices of Bia.
	root.want(200, "POST", "/ptah-impersonation", enter(2, "again"))
	root.want(200, "POST", "/ptah/api/auth/logout", nil)
	root.want(401, "GET", "/ptah/api/me", nil)
	client.AssertDatabaseHas("ptah_permission_audits", db.Values{"action": "impersonate_stop", "id": 5})
	// The remember cookies of Bia still work.
	client.AssertDatabaseHas("users", db.Values{"id": 2, "remember_token": "hers"})
}

func TestWhoMayEnter(t *testing.T) {
	client := enterable(t, map[string]string{"PTAH_IMPERSONATION": "true"})
	clerk := login(t, client, "bia@example.test")
	clerk.want(403, "POST", "/ptah-impersonation", enter(1, "x"))

	run(t, client, "insert into ptah_page_objects (id, page_id, obj_key, obj_label) values (50, 1, 'ptah.impersonate', 'Enter')")
	run(t, client, "insert into ptah_role_permissions (role_id, page_object_id, can_read) values (2, 50, true)")
	run(t, client, "insert into users (id, name, email, password) select 50, 'Caio', 'caio@example.test', password from users where id = 1")
	ptah.ClearPermissionCache(client.Context(), 0)
	// Never a MASTER, whoever asks.
	clerk.want(422, "POST", "/ptah-impersonation", enter(1, "x"))
	clerk.want(200, "POST", "/ptah-impersonation", enter(50, "x"))

	// The first account is gone: nobody stays signed in.
	run(t, client, "update users set id = 60 where id = 2")
	clerk.want(200, "POST", "/ptah-impersonation/stop", nil, "redirect: /login")
	clerk.want(401, "GET", "/ptah/api/me", nil)
}

func TestImpersonationIsOffByDefault(t *testing.T) {
	root := login(t, enterable(t, nil), "ana@example.test")
	root.want(404, "POST", "/ptah-impersonation", enter(2, "x"))
	users := root.want(200, "GET", "/ptah/api/admin/access/users", nil)
	if _, has := users["impersonate_url"]; has || dig(users, "data.0.impersonate") != nil {
		t.Errorf("the screen of the users offers it: %v", users)
	}
}
