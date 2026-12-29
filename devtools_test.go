package ptah_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.laravel.com/laraveltest"

	"github.com/jonytonet/laravel-go-ptah"
)

// project is an application in a folder of its own.
func project(t *testing.T, p *ptah.Ptah, env map[string]string, files map[string]string) (*laraveltest.Client, string) {
	t.Helper()
	root := t.TempDir()
	for name, text := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	all := map[string]string{"APP_BASE_PATH": root}
	for key, value := range env {
		all[key] = value
	}
	return newApp(t, p, laraveltest.Env(all)), root
}

// says runs a command, and checks its status and the pieces of its output.
func says(t *testing.T, client *laraveltest.Client, code int, line string, pieces ...string) string {
	t.Helper()
	result := client.Command(line)
	out := result.Stdout + result.Stderr
	if result.Code != code {
		t.Fatalf("%s: status %d, not %d\n%s", line, result.Code, code, out)
	}
	for _, piece := range pieces {
		if !strings.Contains(out, piece) {
			t.Errorf("%s does not say %q:\n%s", line, piece, out)
		}
	}
	return result.Stdout
}

func TestMap(t *testing.T) {
	client, root := project(t, orders().Screens(ptah.NewScreen("people", "customers")), nil, map[string]string{
		"models/order.go": "package models\n// TODO: totals\ntype Order struct {\n\tID int64\n\tCustomer *Customer `model:\"belongs_to\"`\n}",
		"models/gone.go":  "package models\ntype Gone struct { ID int64 }",
	})
	run(t, client, `insert into menus (id, parent_id, text, url, type, link_order, is_active) values
		(1, null, 'Sales', null, 'menuGroup', 1, true), (2, 1, 'Orders', '/orders', 'menuLink', 1, true)`)
	number := "int8"
	if ptah.OnMySQL(client.Context()) {
		number = "bigint"
	}
	says(t, client, 0, "ptah:map --write", "## Entities (2)", "Gone  gones  [NO TABLE]", "Order  orders  [soft,audit]", "customer_id:"+number+"?→Customer", "due:date?",
		"  rel: customer→Customer (belongsTo)", "orders  route=(global)  perm=(none)  cols=12  filters=1\n", "customers  route=(global)  perm=(none)  cols=(no saved config)  filters=0  screen=people",
		"Sales > Orders (/orders)", "models/order.go:2  totals")
	if text, err := os.ReadFile(filepath.Join(root, ".ptah", "map.md")); err != nil || !strings.HasPrefix(string(text), "# Project map") {
		t.Errorf("map.md: %v", err)
	}
	found := decode(says(t, client, 0, "ptah:map --json"))
	if dig(found, "entities.1.table") != "orders" || dig(found, "screens.1.cols") != nil || dig(found, "screens.0.screens.0") != "orders" {
		t.Errorf("json: %v", found)
	}
}

func TestScreenSummary(t *testing.T) {
	client, _ := project(t, orders(), nil, nil)
	configure(t, client, "orders", "vip", `{"crud": "App\\Models\\Order", "cols": [
		{"colsNomeFisico": "note", "colsTipo": "text", "colsNomeLogico": "Note", "colsMetodoCustom": "Nope\\x()", "colsRequired": "S", "colsMask": "cpf"},
		{"colsTipo": "action", "colsNomeLogico": "Pay", "actionType": "link", "actionValue": "/pay/%id%", "actionPermission": "pay"}],
		"permissions": {"permissionIdentifier": "orders", "create": "orders.new", "showDeleteButton": false},
		"contitionStyles": [{"field": "status", "condition": "==", "value": "late", "style": "color:red"}],
		"joins": [{"type": "left", "table": "customers", "first": "orders.customer_id", "second": "customers.id"}],
		"exportConfig": {"enabled": true}, "uiPreferences": {"perPage": 50}}`)
	says(t, client, 0, "ptah:screen orders --route=", `orders  [global]  "Orders"`, `customer_id  searchdropdown  "Customer"  [form,filter]  rel=customer.name sd=Customer.name`,
		`items number via items.qty "Items"`, "settings: rowLink=/orders/%id%  bulkActions=1")
	says(t, client, 0, "ptah:screen Order --route=vip", "orders  [route vip]", "permission: orders  gates: create=orders.new  off: showDeleteButton  (NOT enforced",
		`note  text  "Note"  [form,required]  mask=cpf computed=Nope\x()`, `"Pay" link /pay/%id% perm=pay`, `status == "late"`, "left customers on orders.customer_id=customers.id",
		"settings: perPage=50  export=on", "is not registered")
	both := says(t, client, 0, "ptah:screen orders --json")
	if dig(decode(both), "1.gates.create") != "orders.new" || !strings.Contains(both, `"settings":{"perPage":50,"export":true}`) {
		t.Errorf("json: %s", both)
	}
	says(t, client, 1, "ptah:screen nothing", `no screen configured for "nothing"`)
	says(t, client, 2, "ptah:screen")
}

func TestCheck(t *testing.T) {
	client, _ := project(t, orders().BulkHandler("Orders", func(context.Context, []any, string, string) error { return nil }).Screens(ptah.NewScreen("people", "customers"), ptah.NewScreen("tests", "order_items")),
		map[string]string{"PTAH_MODULE_PERMISSIONS": "true"}, map[string]string{"handlers/a.go": "package a\nvar x = ptah.RequirePermission(\"reports\", ptah.Read)"})
	run(t, client, access)
	says(t, client, 1, "ptah:check orders --as=99", "no user with id 99")
	says(t, client, 0, "ptah:check orders --as=1 --write", "✔ orders", "1 screens: 1 ok, 0 with warnings, 0 failing (write round-trip rolled back)")
	says(t, client, 0, "ptah:check nothing", `No configured screen matches "nothing".`)

	configure(t, client, "customers", "", `{"cols": [
		{"colsNomeFisico": "document", "colsTipo": "text", "colsMask": "nope", "colsOrderBy": "gone"},
		{"colsNomeFisico": "ghost", "colsTipo": "text"},
		{"colsNomeFisico": "x", "colsRelacao": "nobody", "colsRelacaoExibe": "name"},
		{"colsTipo": "action", "colsNomeLogico": "Pay", "actionType": "link", "actionValue": "/x", "actionVisibleWhen": [{"field": "a", "condition": "like"}]}],
		"customFilters": [{"field": "nope"}, {"field": "c", "whereHas": "city", "colRelation": "nope"}],
		"broadcast": {"enabled": true}, "permissions": {"permissionIdentifier": "people.secret"},
		"filters": [{"field": "name", "colsColour": "red"}], "itemsPerPage": 5}`)
	configure(t, client, "cities", "", `{"cols": []}`)
	configure(t, client, "order_items", "", `{"cols": [{"colsNomeFisico": "order_id", "colsTipo": "number"}, {"colsNomeFisico": "qty", "colsTipo": "number"}]}`)
	says(t, client, 1, "ptah:check --write", `no registered screen reads table "cities"`, `mask "nope" is not registered`, `sort column "gone" is not in customers`,
		`col "ghost" is not a column of customers`, `relation "nobody" is not a relationship on Customer`, "has an invalid rule", `filter "nope" is not a column`,
		`column "nope" is not in cities`, "PUBLIC channel", `error  old list 'filters': the screen reads 'customFilters'`, "warn   old settings: itemsPerPage", `column "name" is NOT NULL without a default`, "render: HTTP 403 — run with --as=<user id>",
		"write failed on create: ", "✔ order_items", "people.secret  crud_config customers", "reports  handlers/a.go:2")
	found := decode(says(t, client, 1, "ptah:check --json"))
	if dig(found, "summary.error") != 2.0 || dig(found, "summary.ok") != 2.0 || dig(found, "screens.1.status") != "error" {
		t.Errorf("json: %v", found)
	}
	client.AssertDatabaseCount("order_items", 3)
}

func TestWhyEmpty(t *testing.T) {
	client, _ := project(t, orders(), map[string]string{"PTAH_MODULE_COMPANY": "true"}, nil)
	run(t, client, `alter table orders add company_id bigint; update orders set company_id = 7;
		insert into ptah_companies (id, name, slug, is_active, is_default) values (7, 'Seven', 'seven', true, true);
		insert into user_preferences (user_id, key, value, "group") select 1, 'crud.orders', '{"filters": {"search": "zzz", "lastUsed": {"status": ["paid"]}}}'::json, 'crud'`)
	run(t, client, `update user_preferences set key = 'crud.orders@company:7'`)
	says(t, client, 0, "ptah:why-empty orders --as=1", "orders as user 1", "table orders", "every row, no scope", "SoftDeletes (deleted_at)", "company_id = 7 (the user's active company)",
		"← global search", `"zzz" (saved search)`, `status=["paid"] (saved or URL filters)`, "rows on screen: 0", "SQL: select ")
	found := decode(says(t, client, 0, "ptah:why-empty orders --json"))
	if dig(found, "layers.0.rows") != 5.0 || dig(found, "layers.1.rows") != 4.0 || dig(found, "final") != 4.0 || dig(found, "can_read") != true || dig(found, "state.companyFilter") != 7.0 {
		t.Errorf("json: %v", found)
	}
	says(t, client, 0, "ptah:why-empty nothing", `no registered screen "nothing"`)
}

func TestUpgradeCheck(t *testing.T) {
	client, root := project(t, orders(), map[string]string{"PTAH_MODULE_MENU": "true"}, map[string]string{
		".env": "PTAH_OLD=1\n", "go.mod": "module app\nrequire github.com/jonytonet/laravel-go-ptah v0.0.1\n",
		"package.json": `{"dependencies": {"@ptah-ui/kit": "0.1.0"}}`, "resources/js/pages/Ptah/Crud.tsx": "mine",
		"database/migrations/2030_01_01_000000_later.go": "package migrations",
	})
	says(t, client, 0, "ptah:upgrade-check", "PTAH_OLD", "[go_mod] go.mod requires ptah 0.0.1", "[ui_package] the project has @ptah-ui/kit 0.1.0", "resources/js/pages/Ptah/Crud.tsx",
		"1 migration(s) not run: 2030_01_01_000000_later", "[structure_editor]", "[agents]", "5 to act on, 2 informational.")
	says(t, client, 1, "ptah:upgrade-check --strict")

	says(t, client, 0, "ptah:skills", "created  .agents/skills/ptah-config/SKILL.md", "created  AGENTS.md (ptah block)")
	says(t, client, 0, "ptah:ide", "created  .ptah/ide/crud-config.schema.json")
	says(t, client, 0, "ptah:ide", "up to date  .ptah/ide/components.json")
	skill := filepath.Join(root, ".agents", "skills", "ptah-config", "SKILL.md")
	if err := os.WriteFile(skill, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	says(t, client, 0, "ptah:skills", "SKILL.md differs from this version's", "up to date  AGENTS.md (ptah block)")
	says(t, client, 0, "ptah:upgrade-check", "[agents] ptah's agent skills and instructions are missing or from another version: .agents/skills/ptah-config/SKILL.md\n")
	says(t, client, 0, "ptah:skills --force", "updated  .agents/skills/ptah-config/SKILL.md")
	found := decode(says(t, client, 0, "ptah:upgrade-check --json"))
	if dig(found, "version") != ptah.Version || dig(found, "findings.0.check") != "config" || dig(found, "findings.0.level") != "info" {
		t.Errorf("json: %v", found)
	}

	says(t, client, 0, "ptah:last-error", "No log file found")
	if err := os.WriteFile(filepath.Join(root, "app.log"), []byte("time=2026-11-10T03:54:02Z level=ERROR msg=broken request_id=r1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	says(t, client, 0, "ptah:last-error --file=app.log", "[2026-11-10T03:54:02Z] ERROR\nbroken\nrequest: r1")
}

func TestDocs(t *testing.T) {
	client, _ := project(t, orders(), nil, nil)
	says(t, client, 0, "ptah:docs", "topics: column, filter, style, action, join, mask")
	for _, topic := range []string{"column", "filter", "style", "action", "join", "mask"} {
		says(t, client, 0, "ptah:docs "+topic, topic+" — --", "example: --")
	}
	says(t, client, 0, "ptah:docs column", "modifiers: required, ", "types: text, ", "label→colsNomeLogico")
	if found := decode(says(t, client, 0, "ptah:docs mask --json")); dig(found, "example") != "document:text:mask=digits" || dig(found, "masks.2") != "money_brl" {
		t.Errorf("json: %v", found)
	}
	says(t, client, 1, "ptah:docs nothing", `unknown topic "nothing"`)
	says(t, client, 0, "ptah:docs --search='Módulos permissions' --limit=1", "── .agents/skills/ptah-development/SKILL.md § Modules")
	says(t, client, 0, "ptah:docs --search=zzzz", "No section of the docs matches 'zzzz'")
}
