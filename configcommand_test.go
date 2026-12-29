package ptah_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"

	"github.com/jonytonet/laravel-go-ptah"
)

// storedConfig is the config of a table and a route, or nil.
func storedConfig(t *testing.T, client *laraveltest.Client, table, route string) map[string]any {
	t.Helper()
	var text string
	row := db.From(client.Context()).QueryRowContext(client.Context(), ptah.ForDatabase(client.Context(), "select config::text from crud_configs where model = $1 and route = $2")[0], table, route)
	if row.Scan(&text) != nil {
		return nil
	}
	config, _ := decode(text).(map[string]any)
	return config
}

func text(v any) string {
	out, _ := json.Marshal(v)
	return string(out)
}

func TestConfigCommand(t *testing.T) {
	client := newApp(t, orders())
	client.CommandArgs([]string{"ptah:config", "customers",
		"--column", "name:text:required", "--column=city_id:number:sortable=true", "--action", "open:link:/c/%id%:icon=bx-link",
		"--filter=document:text:operator=LIKE", "--style=name:==:x:color:red", "--join=left:cities:customers.city_id=cities.id:select=cities.name:town",
		"--set=itemsPerPage=50", "--set=cacheTtl=9", "--permission=create=customers.create"}).
		AssertSuccessful().
		AssertOutputContains("added column 'name'").AssertOutputContains("- Columns: 3").
		AssertErrorOutputContains("did you mean `:sortable`").AssertErrorOutputContains(`--set "cacheTtl"`)
	config := storedConfig(t, client, "customers", "")
	for path, want := range map[string]string{
		"cols.0.colsRequired": "true", "cols.2.colsTipo": `"action"`, "customFilters.0.operator": `"LIKE"`, "contitionStyles.0.style": `"color:red"`,
		"joins.0.select.0.alias": `"town"`, "uiPreferences.perPage": "50", "permissions": `{"create":"customers.create"}`,
	} {
		if got := text(dig(config, path)); got != want {
			t.Errorf("%s is %s, want %s", path, got, want)
		}
	}

	// What follows changes nothing.
	before := text(config)
	client.Command("ptah:config customers --column=name:text:label=Other --dry-run").AssertSuccessful().AssertErrorOutputContains("No changes were saved")
	client.Command("ptah:config customers --column=name:nope").AssertExitCode(1).AssertErrorOutputContains(`Invalid column type "nope"`).AssertOutputContains("Path: $.cols[0].colsTipo")
	client.Command("ptah:config customers --action=x --style=bad").AssertExitCode(1).AssertErrorOutputContains("Action syntax").AssertErrorOutputMissing("Style syntax")
	client.Command("ptah:config customers --only=bogus").AssertExitCode(1).AssertErrorOutputContains("Unknown section(s): bogus")
	client.Command("ptah:config nothing --list").AssertExitCode(1).AssertErrorOutputContains("'nothing' not found")
	client.Command("ptah:config customers --reset", laraveltest.Answer("Are you sure you want to reset configuration for customers (global config)?", "no")).
		AssertSuccessful().AssertErrorOutputContains("Reset cancelled")
	client.Command("ptah:config customers --reset --list").AssertSuccessful().
		AssertOutputContains("COLUMNS (2)").AssertOutputContains("CUSTOM ACTIONS (1)").AssertOutputContains("LEFT").AssertOutputContains("customers.create")
	if got := text(storedConfig(t, client, "customers", "")); got != before {
		t.Errorf("the config changed: %s", got)
	}

	client.Command("ptah:config customers --reset", laraveltest.Answer("Are you sure you want to reset configuration for customers (global config)?", "yes")).AssertSuccessful()
	if storedConfig(t, client, "customers", "") != nil || storedConfig(t, client, "orders", "") == nil {
		t.Error("the reset must delete this config, and only this one")
	}
}

func TestConfigFiles(t *testing.T) {
	client := newApp(t, orders())
	dir := t.TempDir()
	configure(t, client, "orders", "sales/orders", `{"cols": [{"colsNomeFisico": "id"}], "crud": "App\\Models\\Sales\\Order"}`)
	client.CommandArgs([]string{"ptah:config:export-all", dir}).AssertSuccessful().AssertErrorOutputContains("Exported 2 config(s)")
	for _, name := range []string{"Order.json", "Sales.Order__sales.orders.json"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Error(err)
		}
	}
	write := func(name, content string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}

	before := text(storedConfig(t, client, "orders", ""))
	exported := filepath.Join(dir, "Order.json")
	client.CommandArgs([]string{"ptah:config", "orders", "--import", exported}).AssertSuccessful()
	after := storedConfig(t, client, "orders", "")
	if got := text(dig(after, "cols.3.colsSelectOrder")); got != `["late","open","paid"]` {
		t.Errorf("order of the options: %s", got)
	}
	delete(dig(after, "cols.3").(map[string]any), "colsSelectOrder")
	if got := text(after); got != before {
		t.Errorf("the import changed the config:\n%s\n%s", got, before)
	}
	client.CommandArgs([]string{"ptah:config", "customers", "--import", exported}).AssertExitCode(1).AssertErrorOutputContains("This export is for Order, not customers")
	client.CommandArgs([]string{"ptah:config", "customers", "--import", write("list.txt", "[]")}).AssertExitCode(1)
	client.CommandArgs([]string{"ptah:config", "customers", "--import", filepath.Join(dir, "none")}).AssertExitCode(1).AssertErrorOutputContains("File not found")

	write("City.json", `{"model": "City", "route": "", "config": {"cols": [{"colsNomeFisico": "name"}]}}`)
	write("Bad.json", `{"model": "Customer", "config": {"cols": [{"colsNomeFisico": "name", "colsTipo": "nope"}]}}`)
	write("Other.json", `{"cols": []}`)
	client.CommandArgs([]string{"ptah:config:import-all", dir}).AssertExitCode(1).
		AssertErrorOutputContains("Imported 3 config(s), skipped 1").AssertErrorOutputContains("Refused 1 config(s) that failed validation: Bad.json")
	if storedConfig(t, client, "cities", "") == nil || storedConfig(t, client, "customers", "") != nil {
		t.Error("City must be imported, and Customer refused")
	}
	client.CommandArgs([]string{"ptah:config:import-all", filepath.Join(dir, "none")}).AssertExitCode(1).AssertErrorOutputContains("Directory not found")
}

func TestConfigDoctorCommand(t *testing.T) {
	client := newApp(t, orders())
	configure(t, client, "App/Models/City", "", `{"cols": [{"colsNomeFisico": "name"}], "permissions": {"identifier": "x"}}`)
	configure(t, client, "Order", "", `{"cols": [{"colsNomeFisico": "id"}], "permissions": {"identifier": "x"}}`)
	configure(t, client, "ghosts", "", `{"cols": [{"colsNomeFisico": "name"}], "permissions": {"permissionIdentifier": "x"}}`)
	client.Command("ptah:config:doctor").AssertExitCode(1).
		AssertOutputContains("orphan config [App/Models/City]: the screens read 'cities'").AssertOutputContains("unknown table [ghosts]").
		AssertOutputContains("old permission key [cities]").AssertErrorOutputContains("Checked 4 config(s)")

	before := text(storedConfig(t, client, "orders", ""))
	client.Command("ptah:config:doctor --fix").AssertExitCode(1).AssertOutputContains("'App/Models/City' is now 'cities'").AssertOutputContains("'orders' already has a config")
	if got := text(dig(storedConfig(t, client, "cities", ""), "permissions")); got != `{"permissionIdentifier":"x"}` {
		t.Errorf("permissions of cities: %s", got)
	}
	if text(storedConfig(t, client, "orders", "")) != before || storedConfig(t, client, "Order", "") == nil {
		t.Error("an old config must not replace the one the screens read")
	}

	client.CommandArgs([]string{"ptah:config:doctor", "--config", `{"cols": [{"colsNomeFisico": "id"}]}`}).AssertExitCode(1).AssertErrorOutputContains("Pass --model")
	client.CommandArgs([]string{"ptah:config:doctor", "--config", `{"cols": [{"colsNomeFisico": "id"}]}`, "--model=orders"}).AssertSuccessful().AssertErrorOutputContains("Checked 1 config(s): 0 error(s), 0 warning(s)")
	client.CommandArgs([]string{"ptah:config:doctor", "--config={}", "--fix"}).AssertExitCode(1)
}

func TestConfigWizard(t *testing.T) {
	client := newApp(t, orders())
	var answers []laraveltest.CommandOption
	for line := range strings.SplitSeq(`Configure a column?=yes
Field name (physical column)=name
Label (display name)=
Column type=select
Text alignment=
Column min-width (such as 120px or 20%; blank for none)=auto
Placeholder text=
Help text=
Default value=
Save to database?=
Required field?=yes
Filterable?=
Visible in list?=
Editable in form?=
Add option?=yes
Value=b
Label=Bravo
Add option?=yes
Value=a
Label=Acme
Add option?=no
Configure renderer options?=yes
Renderer type=badge
Add badge color mapping?=yes
Value=a
Color=red
Label=
Add badge color mapping?=no
Add validation rules?=no
Save this column configuration?=yes
Configure a column?=no
Configure general settings?=yes
Screen title (displayName)=Clients
Default rows per page=10
Compact rows by default?=
Enable export?=yes
Export formats (comma-separated)=excel, pdf
PDF orientation=
Maximum exportable rows=
Configure permissions?=yes
Set permission for 'create' action?=yes
Permission string=
Set permission for 'edit' action?=
Set permission for 'delete' action?=
Set permission for 'export' action?=
Set permission for 'restore' action?=
Add custom permission?=no`, "\n") {
		question, answer, _ := strings.Cut(line, "=")
		answers = append(answers, laraveltest.Answer(question, answer))
	}
	client.Command("ptah:config customers --skip=actions,filters,styles,joins", answers...).AssertSuccessful().AssertErrorOutputContains("Column 'name' added.")
	config := storedConfig(t, client, "customers", "")
	for path, want := range map[string]string{
		"cols.0.colsNomeLogico": `"Name"`, "cols.0.colsSelectOrder": `["b","a"]`, "cols.0.colsMinWidth": `""`, "cols.0.colsRequired": "true",
		"cols.0.colsRendererBadges": `[{"color":"red","label":"A","value":"a"}]`, "displayName": `"Clients"`, "uiPreferences": `{"compactMode":false,"perPage":10}`,
		"exportConfig": `{"enabled":true,"formats":["excel","pdf"],"maxRows":10000,"orientation":"landscape"}`, "permissions": `{"create":"create.resource"}`,
	} {
		if got := text(dig(config, path)); got != want {
			t.Errorf("%s is %s, want %s", path, got, want)
		}
	}
	// Nobody to answer: every question takes its default, and it ends.
	client.Command("ptah:config cities -n").AssertSuccessful()
	client.Command("ptah:config:relabel -n").AssertSuccessful()
}
