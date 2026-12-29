package ptah_test

import (
	"os"
	"testing"
	"time"

	"github.com/jonytonet/laravel-go-ptah"
)

func TestModuleCommand(t *testing.T) {
	client := newApp(t, orders())
	t.Chdir(t.TempDir())
	if err := os.WriteFile(".env", []byte("A=1\r\nPTAH_MODULE_COMPANY=false\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	client.Command("ptah:module list").AssertSuccessful().AssertOutputContains("permissions    off")
	client.Command("ptah:module nope").AssertFailed()
	client.Command("ptah:module permissions").AssertSuccessful()
	if got, _ := os.ReadFile(".env"); string(got) != "A=1\nPTAH_MODULE_COMPANY=true\nPTAH_MODULE_PERMISSIONS=true\n" {
		t.Fatalf("%q", got)
	}
	client.Command("ptah:seed-defaults").AssertFailed()
}

func TestSeedDefaults(t *testing.T) {
	client := newApp(t, orders(), modules(map[string]string{"PTAH_MODULE_PERMISSIONS": "true", "APP_NAME": "Loja Única"}))
	client.Command("ptah:seed-defaults").AssertSuccessful().AssertErrorOutputContains("shown only this time")
	client.Command("ptah:seed-defaults").AssertSuccessful().AssertErrorOutputMissing("shown only this time")
	asks(t, client, "select count(*) from ptah_companies where label = 'LOJA' and slug = 'loja-unica'", 1)
	asks(t, client, "select count(*) from ptah_user_roles where company_id is null", 1)
	client.Command("ptah:permission:why admin@admin.com anything --action=delete").AssertSuccessful()
}

func TestPermissionCommands(t *testing.T) {
	client := newApp(t, orders(), modules(map[string]string{"PTAH_MODULE_PERMISSIONS": "true"}))
	run(t, client, access)
	configure(t, client, "customers", "", `{"cols": [], "displayName": "People", "permissions": {"permissionIdentifier": "people"}}`)
	client.Command("ptah:permission:why bia@example.test people --company=1").AssertExitCode(1).AssertErrorOutputContains("no object has this key")
	client.Command("ptah:permission:sync --role=Clerk").AssertFailed()
	client.Command("ptah:permission:sync --role=Clerk --grant=fly").AssertFailed()
	client.Command("ptah:permission:sync --dry-run").AssertSuccessful().AssertOutputContains("customers: key people, page new, object new")
	client.Command("ptah:permission:sync --role=Clerk --grant=read,update --key=people").AssertSuccessful()
	client.Command("ptah:permission:why bia@example.test people --company=1").AssertSuccessful()
	client.Command("ptah:permission:why 2 customers::people --company=1 --action=update").AssertSuccessful()
	client.Command("ptah:permission:why 2 people --company=1 --action=delete").AssertExitCode(1).AssertErrorOutputContains("but not this action")
	client.Command("ptah:permission:why 2 people").AssertExitCode(1).AssertErrorOutputContains("granted in the companies 1, and the active company is none")
}

func TestPruneCommands(t *testing.T) {
	client := newApp(t, orders(), modules(map[string]string{"PTAH_MODULE_PERMISSIONS": "true", "PTAH_MODULE_NOTIFICATIONS": "true"}))
	for n := 1; n <= 20; n++ {
		run(t, client, "insert into ptah_permission_audits (user_id, resource_key, action, result, created_at) values (1, 'k', 'read', 'granted', $1)", time.Now().UTC().AddDate(0, 0, -10*n).Add(time.Minute))
	}
	run(t, client, `insert into ptah_notifications (user_id, type, title, read_at) values (1, 'info', 'old', now() - interval '40 days'), (1, 'info', 'new', null)`)
	client.Command("ptah:audit-prune --days=-1").AssertFailed()
	client.Command("ptah:audit-prune --dry-run").AssertSuccessful().AssertErrorOutputContains("11 rows older than 90 days would be deleted")
	client.Command("ptah:audit-prune --chunk=5").AssertSuccessful().AssertErrorOutputContains("Deleted 11 rows")
	client.Command("ptah:notification-prune").AssertSuccessful().AssertErrorOutputContains("Deleted 1 rows")
}

func TestMenuSync(t *testing.T) {
	p := orders().Menu(ptah.MenuItem{Label: "Sales", Children: []ptah.MenuItem{{Label: "Report", URL: "/report"}}})
	client := newApp(t, p, modules(map[string]string{"PTAH_MODULE_MENU": "true"}))
	run(t, client, "insert into menus (text, url, type, target, is_active) values ('Old', '/old', 'menuLink', '_self', true)")
	client.Command("ptah:menu-sync --prune --dry-run").AssertSuccessful().AssertOutputContains("[menuLink] Old /old")
	client.Command("ptah:menu-sync").AssertSuccessful().AssertErrorOutputContains("1 groups, 1 links in groups, 1 links outside")
	client.Command("ptah:menu-sync --prune").AssertSuccessful()
	asks(t, client, "select count(*) from menus", 4)
	asks(t, client, `select count(*) from menus s join menus r on r.id > s.id join menus o on o.id > r.id
		where s.text = 'Sales' and r.text = 'Report' and o.text = 'Orders' and s.is_active and r.is_active and o.is_active`, 1)
	asks(t, client, "select count(*) from menus where is_active", 3)
	client.Command("ptah:menu-sync --fresh").AssertExitCode(1)
	client.Command("ptah:menu-sync --fresh --force").AssertSuccessful()
	client.Command("ptah:menu-cache-clear").AssertSuccessful()
}
