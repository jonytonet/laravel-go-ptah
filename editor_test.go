package ptah

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func document(t *testing.T, text string) map[string]any {
	t.Helper()
	v, err := decodeJSON([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return asMap(v)
}

func edit(t *testing.T, config string) *editor {
	return newEditor("products", document(t, config), false, true, false, true)
}

// click runs an action with a form.
func (ed *editor) click(t *testing.T, action, form string, index int64, order ...any) {
	t.Helper()
	ed.form = document(t, form)
	editorActions[action].run(ed, index, order)
}

func same(t *testing.T, name string, got any, want string) {
	t.Helper()
	if text := string(encodeJSON(got)); text != want {
		t.Errorf("%s: got %s, want %s", name, text, want)
	}
}

func TestEditorLoads(t *testing.T) {
	ed := edit(t, `{"crud": "Product", "displayName": "Products",
		"cols": [{"colsNomeFisico": "status", "colsTipo": "select", "colsSelect": {"On": "a", "Off": "i"}, "colsSelectOrder": ["i", "a"]},
			{"colsNomeFisico": "price", "totalizadorFormat": "x"}],
		"totalizadores": {"enabled": true, "columns": [{"field": "price", "aggregate": "avg"}]},
		"permissions": {"identifier": "legacy", "showTrashButton": false}, "broadcast": {"enabled": false},
		"lifecycleHooks": {"beforeCreate": {"handler": "@X", "critical": true}}, "formDraft": {"exclude": ["x"]}}`)
	same(t, "columns", ed.document()["columns"], `[{"colsTipo":"select","colsSelect":"Off;i;;On;a","colsNomeFisico":"status","totalizadorType":"sum","totalizadorEnabled":false},`+
		`{"colsNomeFisico":"price","totalizadorType":"avg","totalizadorEnabled":true}]`)
	for name, want := range map[string]any{
		"displayName": "Products", "permissionIdentifier": "legacy", "showTrashButton": false, "showCreateButton": true, "broadcastType": "private",
		"hookBeforeCreate": "@X", "featureFormDraft": false, "cacheTtl": int64(300),
	} {
		if got := ed.settings[name]; got != want {
			t.Errorf("%s: got %v, want %v", name, got, want)
		}
	}
	if len(ed.settings) != 54 {
		t.Errorf("got %d settings", len(ed.settings))
	}
	if got := edit(t, `{"crud": "Catalog/Product"}`).settings["permissionIdentifier"]; got != "pageProduct" {
		t.Errorf("identifier: %v", got)
	}
}

func TestEditorColumns(t *testing.T) {
	ed := edit(t, `{"cols": [{"colsNomeFisico": "a"}, {"colsNomeFisico": "id", "colsTipo": "action", "colsNomeLogico": "See"}, {"colsNomeFisico": "b"}]}`)
	names := func() string {
		var out []string
		for _, c := range ed.lists["columns"] {
			out = append(out, textAt(c, "colsNomeFisico"))
		}
		return strings.Join(out, " ")
	}
	for _, x := range []struct {
		action, form string
		index        int64
		order        []any
		want         string
	}{
		{"addField", `{}`, 0, nil, "a id b"},
		{"addField", `{"colsNomeFisico": "name", "colsTipo": "number"}`, 0, nil, "a id b name"},
		{"moveFieldUp", `{}`, 3, nil, "a id name b"},
		{"moveFieldDown", `{}`, 3, nil, "a id name b"},
		{"moveFieldUp", `{}`, 0, nil, "a id name b"},
		{"reorderFields", `{}`, 0, []any{int64(3), int64(2), int64(0)}, "b id name a"},
		{"reorderFields", `{}`, 0, []any{int64(0), int64(0), int64(2)}, "b id name a"},
		{"removeField", `{}`, 9, nil, "b id name a"},
		{"removeField", `{}`, 0, nil, "id name a"},
	} {
		ed.click(t, x.action, x.form, x.index, x.order...)
		if got := names(); got != x.want {
			t.Fatalf("%s %d: got %s, want %s", x.action, x.index, got, x.want)
		}
	}
	added := ed.lists["columns"][1]
	if textAt(added, "colsNomeLogico") != "Name" || textAt(added, "colsTipo") != "number" || textAt(added, "colsRendererCurrency") != "BRL" {
		t.Errorf("added: %v", added)
	}
	ed.click(t, "editField", `{}`, 2)
	if ed.editing != 2 || ed.form["colsNomeFisico"] != "a" {
		t.Errorf("editing %d %v", ed.editing, ed.form)
	}
	ed.click(t, "updateField", `{"colsNomeFisico": "z"}`, 0)
	if names() != "id name z" || ed.editing != -1 {
		t.Errorf("updated: %s, %d", names(), ed.editing)
	}
}

func TestEditorJoinsAndRules(t *testing.T) {
	ed := edit(t, `{}`)
	last := func(list string) any { return ed.lists[list][len(ed.lists[list])-1] }

	ed.click(t, "addAction", `{"colsNomeLogico": "Open", "actionValue": "/x/%id%", "actionIcon": "", "actionVisibleWhen": [{"field": "a"}]}`, 0)
	ed.click(t, "editAction", `{}`, 0)
	editorActions["addAction"].run(ed, 0, nil)
	same(t, "action", ed.lists["columns"], `[{"colsTipo":"action","actionIcon":"bx bx-link","actionType":"link","colsGravar":false,"actionColor":"primary",`+
		`"actionValue":"/x/%id%","colsRequired":false,"colsNomeFisico":"id","colsNomeLogico":"Open","actionPermission":"","colsIsFilterable":false,"actionVisibleWhen":[{"field":"a"}]}]`)

	ed.click(t, "addJoin", `{"table": "categories", "first": " products.category_id ", "second": "categories.id", "selectRaw": "categories.name:category_name\ncategories.code"}`, 0)
	same(t, "join", last("joins"), `{"type":"left","first":"products.category_id","table":"categories","second":"categories.id",`+
		`"select":[{"alias":"category_name","column":"categories.name"},{"alias":"categories_code","column":"categories.code"}],"distinct":false}`)
	ed.click(t, "addJoin", `{"table": "categories"}`, 0)
	if ed.joinProblem != "categories" || len(ed.lists["joins"]) != 1 {
		t.Errorf("a repeated join: %q", ed.joinProblem)
	}
	ed.click(t, "editJoin", `{}`, 0)
	if ed.form["selectRaw"] != "categories.name:category_name\ncategories.code:categories_code" {
		t.Errorf("editJoin: %v", ed.form)
	}

	for _, x := range [][3]string{
		{`{"colsNomeFisico": "category_name"}`, "category_name", "categories.name"},
		{`{"colsNomeFisico": "x", "colsSource": "category.name"}`, "x", "categories.name"},
		{`{"colsNomeFisico": "y", "colsSource": "item.category.name"}`, "category_name", "categories.name"},
		{`{"colsNomeFisico": "z", "colsSource": "brand.name"}`, "z", "brand.name"},
	} {
		ed.click(t, "addField", x[0], 0)
		c := last("columns")
		if textAt(c, "colsNomeFisico") != x[1] || textAt(c, "colsSource") != x[2] || at(c, "colsGravar") != (x[1] == "z") {
			t.Errorf("%s: got %v %v %v", x[0], at(c, "colsNomeFisico"), at(c, "colsSource"), at(c, "colsGravar"))
		}
	}

	ed.editing = -1
	ed.click(t, "addNotificationRule", `{"event": "created", "title": "  New %name% "}`, 0)
	if rule := last("notificationRules"); textAt(rule, "title") != "New %name%" || textAt(rule, "audience") != "user" {
		t.Errorf("rule: %v", rule)
	}
	ed.click(t, "addCustomFilter", `{"field": "status"}`, 0)
	ed.click(t, "addConditionStyle", `{"field": ""}`, 0)
	if len(ed.lists["customFilters"]) != 1 || len(ed.lists["conditionStyles"]) != 0 {
		t.Error("filters and styles")
	}
}

func TestEditorBuilds(t *testing.T) {
	existing := document(t, `{"crud": "Product", "custom": 1, "permissions": {"identifier": "x", "history": "h"},
		"exportConfig": {"asyncExport": {"enabled": true}, "chunkSize": 10},
		"totalizadores": {"columns": [{"field": "outside", "aggregate": "sum"}, {"field": "price", "aggregate": "sum"}]},
		"masterDetail": [{"model": "A", "foreignKey": "a"}, {"model": "B", "foreignKey": "b"}], "formDraft": {"exclude": ["x"]}}`)
	ed := newEditor("products", existing, false, true, false, true)
	ed.apply(document(t, `{"columns": [
			{"colsNomeFisico": "status", "colsTipo": "select", "colsSelect": "On;a;;Off;i", "totalizadorEnabled": false, "colsPermission": "  "},
			{"colsNomeFisico": "price", "totalizadorEnabled": true, "totalizadorType": "AVG"},
			{"colsNomeFisico": "sd", "colsTipo": "searchdropdown", "colsSDMode": "service", "colsSDService": "Breeds", "colsSDServiceMethod": "all"}],
		"settings": {"permissionCreate": "0", "detailModel": "C", "detailForeignKey": "c", "broadcastType": "hacker", "cacheTtl": "60", "displayName": null}}`))
	out := ed.build(existing)
	for path, want := range map[string]string{
		"custom": `1`, "crud": `"Product"`, "kanbanConfig": `null`, "displayName": `""`, "displayNameSingular": `null`,
		"cols": `[{"colsTipo":"select","colsSelect":{"On":"a","Off":"i"},"colsNomeFisico":"status","colsSelectOrder":["a","i"]},{"colsNomeFisico":"price"},` +
			`{"colsTipo":"searchdropdown","colsSDMode":"service","colsSDTipo":"service","colsSDModel":"Breeds\\all","colsSDService":"Breeds","colsNomeFisico":"sd","colsSDServiceMethod":"all"}]`,
		"totalizadores": `{"columns":[{"field":"price","aggregate":"avg"},{"field":"outside","aggregate":"sum"}],"enabled":true}`,
		"masterDetail":  `[{"model":"C","title":null,"foreignKey":"c"},{"model":"B","foreignKey":"b"}]`,
		"formDraft":     `{"exclude":["x"]}`,
		"cacheStrategy": `{"ttl":60,"tags":[],"enabled":true}`,
	} {
		same(t, path, out[path], want)
	}
	permissions, export := asMap(out["permissions"]), asMap(out["exportConfig"])
	if _, kept := permissions["identifier"]; kept || permissions["permissionIdentifier"] != "x" || permissions["history"] != "h" || permissions["create"] != nil {
		t.Errorf("permissions: %v", permissions)
	}
	same(t, "asyncExport", export["asyncExport"], `{"pdf":false,"excel":true,"enabled":true}`)
	if at(out, "broadcast", "type") != "public" || export["chunkSize"] != int64(500) {
		t.Errorf("got %v %v", out["broadcast"], export)
	}
	if problem, err := checkConfig(out, func(string) (bool, error) { return true, nil }); problem != nil || err != nil {
		t.Errorf("the config does not pass its own check: %v %v", problem, err)
	}
	if _, touched := existing["displayName"]; touched {
		t.Error("build changed the stored config")
	}
}

func TestEditorPreviewAndHints(t *testing.T) {
	ed := edit(t, `{"cols": [
		{"colsNomeFisico": "kind", "colsNomeLogico": "Kind", "colsGravar": true, "colsTipo": "select", "colsSelect": {"A": "a"}, "colsRequired": "S"},
		{"colsNomeFisico": "breed", "colsGravar": "1", "colsSDDependsOn": "kind", "colsSDInitWithData": false, "colsHelpText": "help"},
		{"colsNomeFisico": "x", "colsGravar": false}, {"colsNomeFisico": "secret", "colsPermission": "obj"},
		{"colsNomeFisico": "id", "colsTipo": "action", "colsGravar": true, "colsNomeLogico": "See"}]}`)
	fields := asList(ed.preview()["fields"])
	if len(fields) != 2 {
		t.Fatalf("got %d fields", len(fields))
	}
	same(t, "options", at(fields[0], "options"), `[{"label":"A","value":"a"}]`)
	if at(fields[0], "required") != true || at(fields[1], "dependsOnLabel") != "Kind" || at(fields[1], "lazy") != true || at(fields[1], "help") != "help" {
		t.Errorf("got %v", fields)
	}
	same(t, "hints", ed.hints(), `{"placeholders":["kind","breed","x","id"],"traitMissing":false}`)
}

func TestEditorRefuses(t *testing.T) {
	p := &Ptah{locale: "en"}
	wrong := p.checkDocument(document(t, `{"columns": {"a": 1}, "joins": [1], "settings": {"cacheTtl": "x", "uiCompactMode": "maybe", "displayName": 3}}`))
	if want := []string{"document.columns", "document.joins.0", "document.settings.displayName", "document.settings.uiCompactMode", "document.settings.cacheTtl"}; !slices.Equal(wrong.keys, want) {
		t.Errorf("got %v", wrong.keys)
	}
	if got := fmt.Sprint(wrong.values["document.settings.cacheTtl"]); got != "[The document.settings.cache ttl field must be an integer.]" {
		t.Error(got)
	}
	for _, x := range [][3]string{
		{`{"form": "x", "editing": -2}`, "index", "form editing index"}, {`{"order": [2, 0, 1]}`, "order", ""}, {`{"order": [-1]}`, "order", "order.0"},
		{`{"order": {"a": 1}}`, "order", "order"}, {`{"index": "2"}`, "index", ""}, {`{}`, "", ""},
	} {
		if got := strings.Join(p.checkEditorAction(document(t, x[0]), x[1]).keys, " "); got != x[2] {
			t.Errorf("%s: got %q, want %q", x[0], got, x[2])
		}
	}
}

func TestCheckConfig(t *testing.T) {
	for _, x := range [][3]string{
		{`{"cols": [{"colsNomeFisico": "a", "colsTipo": "nope"}]}`, "$.cols[0].colsTipo", `Invalid column type "nope" for field "a". Valid types: text`},
		{`{"cols": [{"colsTipo": "text"}]}`, "$.cols[0].colsNomeFisico", `Required field "colsNomeFisico" is missing in section "cols"`},
		{`{"cols": [{"colsTipo": "action"}]}`, "$.cols[0]", `Required field "colsNomeLogico" is missing in section "actions"`},
		{`{"cols": [{"colsNomeFisico": "a", "colsTipo": "select"}]}`, "$.cols[0].colsSelect", `Field "a" requires "colsSelect" to be configured`},
		{`{"cols": [{"colsNomeFisico": "a", "colsRenderer": "badge"}]}`, "$.cols[0].colsRendererBadges", `Renderer "badge" requires`},
		{`{"cols": [{"colsNomeFisico": "a", "colsMask": ["x"]}]}`, "$.cols[0].colsMask", `Field "colsMask" has invalid type array, expected string`},
		{`{"customFilters": [{"label": "x"}]}`, "$.customFilters[0].field", `Required field "field"`},
		{`{"joins": [{"table": "a", "first": "x"}]}`, "$.joins[0].second", `Required field "second"`},
		{`{"joins": [{"table": "a", "first": "x", "second": "y"}, {"table": "a", "first": "x", "second": "y"}]}`, "$.joins[1].table", `Duplicate configuration for "table"`},
		{`{"joins": [{"table": "none", "first": "x", "second": "y"}]}`, "$.joins[0].table", `Invalid JOIN configuration for table "none": Table does not exist`},
		{`{"exportConfig": {"maxRows": 0}}`, "", `Field "maxRows" has invalid type integer, expected positive integer`},
		{`{"exportConfig": {"formats": ["csv"]}}`, "", `Invalid column type "csv" for field "formats"`},
		{`{"general": {"cacheEnabled": 1}}`, "", `Field "cacheEnabled" has invalid type integer, expected boolean`},
	} {
		problem, err := checkConfig(document(t, x[0]), func(name string) (bool, error) { return name != "none", nil })
		if err != nil || problem == nil || problem.path != x[1] || !strings.HasPrefix(problem.message, x[2]) {
			t.Errorf("%s: got %+v", x[0], problem)
		}
	}
}
