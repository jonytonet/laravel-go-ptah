package ptah

import (
	"strings"
	"testing"
)

// holds checks some keys of an object against their JSON.
func holds(t *testing.T, name string, got map[string]any, want map[string]string) {
	t.Helper()
	for key, text := range want {
		if have := string(encodeJSON(got[key])); have != text {
			t.Errorf("%s: %s is %s, want %s", name, key, have, text)
		}
	}
}

func TestParseColumn(t *testing.T) {
	for definition, want := range map[string]map[string]string{
		"price:number:renderer=money:sortable:decimals=2:cents=true": {
			"colsNomeFisico": `"price"`, "colsNomeLogico": `"Price"`, "colsTipo": `"number"`, "colsRenderer": `"money"`, "colsOrderBy": `"price"`,
			"colsRendererDecimals": `2`, "colsRendererCents": `true`,
		},
		"situacao":                    {"colsNomeLogico": `"Situação"`, "colsTipo": `"text"`},
		"customer_id:searchdropdown:": {"colsNomeLogico": `"Customer"`},
		"status:select:options=open:Open,paid:Paid now:renderer=badge": {
			"colsSelect": `{"Open":"open","Paid now":"paid"}`, "colsSelectOrder": `["open","paid"]`, "colsRenderer": `"badge"`,
		},
		"status:select:badges=on|green|Active,off|red": {
			"colsSelect": `{"Off":"off","Active":"on"}`, "colsSelectOrder": `["on","off"]`,
			"colsRendererBadges": `[{"color":"green","label":"Active","value":"on"},{"color":"red","label":"Off","value":"off"}]`,
		},
		"total:number:totalizer=sum:validation=required|min:0": {
			"totalizadorEnabled": `true`, "totalizadorType": `"sum"`, "colsValidations": `["required","min:0"]`,
		},
		"file:file:upload_allowed_types=pdf, png:hidden:readonly": {"colsUploadAllowedTypes": `["pdf","png"]`, "colsVisibleList": `false`, "colsGravar": `false`},
	} {
		holds(t, definition, parseColumn(definition).column, want)
	}

	parsed := parseColumn("qty:number:sortable=true:min_widht=10px:nullable")
	if got := strings.Join(parsed.unknown, " "); got != "sortable min_widht" {
		t.Errorf("unknown options: %s", got)
	}
	// nullable is the default, and still changes a column that exists.
	if got := strings.Join(parsed.set, " "); got != "colsNomeFisico colsTipo sortable min_widht colsRequired" {
		t.Errorf("keys set: %s", got)
	}
}

func TestSuggestions(t *testing.T) {
	for name, want := range map[string]string{"sortable": ":sortable", "min_widht": "min_width=", "uploadPath": "upload_path=", "searchable": "", "rendererr": "renderer="} {
		if got := suggestOption(name); got != want {
			t.Errorf("suggestOption(%s) = %q, want %q", name, got, want)
		}
	}
	if got := closestColumnKey("colsNomeFisco"); got != "colsNomeFisico" {
		t.Errorf("closest key: %q", got)
	}
	if got := closestColumnKey("colsSomethingElseEntirely"); got != "" {
		t.Errorf("closest key of a strange one: %q", got)
	}
}

func TestParseActionFilterStyleAndJoin(t *testing.T) {
	check := func(name string, got map[string]any, err error, want map[string]string) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		holds(t, name, got, want)
	}
	action, err := parseAction(`pay:link:https://x.com/%id%:confirm_message=Sure?:visible_when=@App\CanPay`)
	check("action", action, err, map[string]string{"actionValue": `"https://x.com/%id%"`, "actionConfirmMessage": `"Sure?"`, "actionVisibleWhen": `"@App\\CanPay"`})
	check("action column", actionColumn(action), nil, map[string]string{"colsTipo": `"action"`, "colsNomeFisico": `"id"`, "actionIcon": `"bx bx-link"`, "colsGravar": `false`})

	check("filter", parseFilter("status:select:label=State:operator==:options=b:B,a:A"), nil, map[string]string{
		"operator": `"="`, "label": `"State"`, "type": `"select"`, "colsSelect": `{"A":"a","B":"b"}`, "colsSelectOrder": `["b","a"]`,
	})
	if got := strings.Join(strayFilterParts("price:number:>=:label=Price"), " "); got != ">=" {
		t.Errorf("stray parts: %s", got)
	}

	style, err := parseStyle("active:==:0:background:#FEF2F2;color:red;")
	check("style", style, err, map[string]string{"style": `"background:#FEF2F2;color:red;"`, "value": `"0"`})
	style, err = parseStyle("at:eq:10:30:style=color:red")
	check("marked style", style, err, map[string]string{"condition": `"=="`, "value": `"10:30"`, "style": `"color:red"`})

	join, err := parseJoin("left:suppliers:products.supplier_id=suppliers.id:select=suppliers.name:supplier_name,suppliers.city as town, suppliers.zip:distinct")
	check("join", join, err, map[string]string{
		"first": `"products.supplier_id"`, "second": `"suppliers.id"`, "distinct": `true`,
		"select": `[{"alias":"supplier_name","column":"suppliers.name"},{"alias":"town","column":"suppliers.city"},{"alias":"zip","column":"suppliers.zip"}]`,
	})

	for name, parse := range map[string]func() error{
		"name:type:value":              func() error { _, err := parseAction("x:link"); return err },
		"Invalid style condition: ~":   func() error { _, err := parseStyle("a:~:1:color:red"); return err },
		"type:table:first=second":      func() error { _, err := parseJoin("left:x"); return err },
		`option "where" is not suppor`: func() error { _, err := parseJoin("left:x:p.a=x.b:where=1"); return err },
	} {
		if err := parse(); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("want an error with %q, got %v", name, err)
		}
	}
}

func TestDraft(t *testing.T) {
	draft := &configDraft{config: stored(t, `{"cols": [
		{"colsNomeFisico": "id", "colsNomeLogico": "Open", "colsTipo": "action"},
		{"colsNomeFisico": "status", "colsNomeLogico": "State of the order", "colsTipo": "text", "colsRequired": true}], "permissions": []}`)}
	put := func(definition, want string) {
		parsed := parseColumn(definition)
		if got := draft.putColumn(parsed.column, parsed.set); got != want {
			t.Errorf("%s: %s, want %s", definition, got, want)
		}
	}
	put("status:select:options=b:B,a:A:nullable", "updated")
	put("id:number", "added")
	put("total:number:totalizer=SUM:totalizer_label=x", "added")
	status := asMap(asList(draft.config["cols"])[1])
	holds(t, "status", status, map[string]string{"colsNomeLogico": `"State of the order"`, "colsTipo": `"select"`, "colsSelectOrder": `["b","a"]`, "colsRequired": "false"})
	holds(t, "config", draft.config, map[string]string{"totalizadores": `{"columns":[{"field":"total","aggregate":"sum"}],"enabled":true}`})
	if len(draft.warnings) != 1 || !strings.Contains(draft.warnings[0], "totalizadorLabel has no effect") {
		t.Errorf("warnings: %q", draft.warnings)
	}
	action, _ := parseAction("Open:link:/x/%id%")
	if got := draft.putAction(action); got != "updated" {
		t.Errorf("action: %s", got)
	}
	setAt(draft.config, "permissions.create", "x")
	setAt(draft.config, settingPath("itemsPerPage"), settingValue("uiPreferences.perPage", "50"))
	setAt(draft.config, "exportConfig.formats", settingValue("exportConfig.formats", "excel, pdf,"))
	holds(t, "settings", draft.config, map[string]string{"permissions": `{"create":"x"}`, "uiPreferences": `{"perPage":50}`, "exportConfig": `{"formats":["excel","pdf"]}`})
	if settingPath("cacheTtl") != "" {
		t.Error("cacheTtl is not read")
	}
}

func TestSectionsAndNames(t *testing.T) {
	if got, _ := chosenSections([]string{"actions,columns"}, nil); strings.Join(got, " ") != "columns actions" {
		t.Errorf("only: %s", got)
	}
	if got, _ := chosenSections(nil, []string{"general", "permissions"}); len(got) != 6 {
		t.Errorf("skip: %s", got)
	}
	if got, _ := chosenSections(nil, nil); len(got) != 8 {
		t.Errorf("all: %s", got)
	}
	if _, err := chosenSections([]string{"bogus"}, nil); err == nil || !strings.HasPrefix(err.Error(), "Unknown section(s): bogus.") {
		t.Errorf("unknown section: %v", err)
	}
	if got := tableOfModel(`App\Models\OrderItem`) + " " + tableOfModel("Shop/Category"); got != "order_items categories" {
		t.Errorf("tables: %s", got)
	}
	if got := exportedName("Catalog/Product", "admin/products"); got != "Catalog.Product__admin.products.json" {
		t.Errorf("file name: %s", got)
	}
	if got := exportedModel(storedConfig{table: "x", config: object{"crud": `App\Models\Catalog\Product`}}); got != "Catalog/Product" {
		t.Errorf("model: %s", got)
	}
}

func TestConfigFileKeepsTheOrderOfTheOptions(t *testing.T) {
	file, err := readConfigFile([]byte("\ufeff" + `{"model": "Order", "route": "x", "config": {"cols": [{"colsNomeFisico": "s"}, {"colsSelect": {"Zed": "z", "A": "a", "Mid": 1}}]}}`))
	if err != nil || !file.exported || file.route != "x" {
		t.Fatalf("%+v %v", file, err)
	}
	holds(t, "column", asMap(asList(file.config["cols"])[1]), map[string]string{"colsSelectOrder": `["z","a","1"]`})
	for _, text := range []string{"{x", "[1]", "3"} {
		if _, err := readConfigFile([]byte(text)); err == nil {
			t.Errorf("%s was accepted", text)
		}
	}
}

func TestRelabel(t *testing.T) {
	config := stored(t, `{"cols": [{"colsNomeFisico": "descricao", "colsNomeLogico": "Descricao"}, {"colsNomeFisico": "preco", "colsNomeLogico": "Price"},
		{"colsNomeFisico": "nome", "colsNomeLogico": "Nome"}, {"colsNomeFisico": "id", "colsTipo": "action", "colsNomeLogico": "Go"}]}`)
	if got := relabel(config, false); len(got) != 1 || strings.Join(got[0], " ") != "descricao Descricao Descrição" {
		t.Errorf("only accents: %q", got)
	}
	if got := relabel(config, true); len(got) != 1 || strings.Join(got[0], " ") != "preco Price Preço" {
		t.Errorf("all: %q", got)
	}
}
