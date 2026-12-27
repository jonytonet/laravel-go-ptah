package ptah

import (
	"slices"
	"strings"
	"testing"
)

func orderColumns() []tableColumn {
	return []tableColumn{{name: "id", dataType: "bigint"}, {name: "customer_id", dataType: "bigint"}, {name: "status", dataType: "character varying"}, {name: "password", dataType: "character varying"}}
}

func stored(t *testing.T, text string) map[string]any {
	t.Helper()
	v, err := decodeJSON([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return asMap(v)
}

func labels(options []option) string {
	var out []string
	for _, o := range options {
		out = append(out, o.label+"="+o.value)
	}
	return strings.Join(out, "|")
}

func TestConfigKeepsRealColumnsRelationsAndAliases(t *testing.T) {
	cfg := buildConfig(nil, NewScreen("orders", "orders"), orderColumns(), stored(t, `{
		"cols": [
			{"colsNomeFisico": "id", "colsAlign": "text-end"},
			{"colsNomeFisico": "customer_id", "colsRelacao": "customer", "colsRelacaoExibe": "name", "colsIsFilterable": "S"},
			{"colsNomeFisico": "customer_city", "colsRelacaoNested": "customer.city.name"},
			{"colsNomeFisico": "supplier_name", "colsSource": "suppliers.name"},
			{"colsNomeFisico": "gigs"},
			{"colsNomeFisico": "nao_existe"},
			{"colsNomeFisico": "id", "colsTipo": "action", "actionValue": "/x/%id%"}
		],
		"groupByAggregates": [{"field": "*", "aggregate": "count", "alias": "gigs"}],
		"permissions": {"showTrashButton": "false", "edit": "orders.edit"},
		"uiPreferences": {"perPage": "500"}
	}`))
	var fields []string
	for _, c := range cfg.cols {
		fields = append(fields, c.field)
	}
	if !slices.Equal(fields, []string{"id", "customer_id", "customer_city", "supplier_name", "gigs"}) || len(cfg.actions) != 1 {
		t.Fatalf("fields %v, actions %d", fields, len(cfg.actions))
	}
	if cfg.cols[0].align != "right" || !cfg.cols[1].filterable || cfg.cols[2].real || cfg.cols[2].inForm() {
		t.Fatal("column details")
	}
	if cfg.direction != "DESC" || cfg.sort != "id" || cfg.perPage != 200 {
		t.Fatalf("defaults: %s %s %d", cfg.sort, cfg.direction, cfg.perPage)
	}
	if cfg.allows("restore") || !cfg.allows("delete") || cfg.permissionGate("update") != "orders.edit" {
		t.Fatal("permissions")
	}
}

func TestScreenWithoutConfigHasEveryColumn(t *testing.T) {
	list := screens{NewScreen("a", "orders").Hidden("status")}
	cfg := buildConfig(list, NewScreen("orders", "orders"), orderColumns(), nil)
	if len(cfg.cols) != 4 || !cfg.cols[0].filterable || cfg.title != "orders" {
		t.Fatal("a new screen lists and filters every column")
	}
	if !cfg.isHidden("status") || !cfg.isHidden("password") || cfg.isHidden("id") {
		t.Fatal("a column hidden by one screen is hidden in all screens of the table")
	}
}

func TestSelectOptionsKeepTheConfiguredOrder(t *testing.T) {
	animals := map[string]any{"Cachorro": "dog", "Ave": "bird", "Gato": "cat"}
	for _, c := range []struct {
		raw   any
		order []any
		want  string
	}{
		{animals, nil, "Ave=bird|Gato=cat|Cachorro=dog"},
		{animals, []any{"dog", "cat", "bird"}, "Cachorro=dog|Gato=cat|Ave=bird"},
		{animals, []any{"Gato"}, "Gato=cat|Ave=bird|Cachorro=dog"},
		{[]any{map[string]any{"label": "Z", "value": "z"}, map[string]any{"value": "in_progress"}}, nil, "Z=z|In Progress=in_progress"},
		{[]any{"open", int64(2)}, nil, "Open=open|2=2"},
		{"open:Aberto: urgente,closed", nil, "Aberto: urgente=open|Closed=closed"},
		{map[string]any{}, nil, ""},
	} {
		if got := labels(selectOptions(c.raw, c.order)); got != c.want {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
	badges := map[string]any{"colsRendererBadges": []any{map[string]any{"value": "pending"}, map[string]any{"value": "ready"}}}
	if got := optionOrder(badges); len(got) != 2 || got[0] != "pending" {
		t.Error("badges order the options")
	}
}

func TestScreensAreValidated(t *testing.T) {
	for name, list := range map[string]screens{
		"nil": {nil}, "dots": {NewScreen("a..1.0", "a")}, "slash": {NewScreen("a/b", "a")},
		"table": {NewScreen("a", "a;drop")}, "twice": {NewScreen("a", "a"), NewScreen("a", "b")},
	} {
		if list.validate() == nil {
			t.Errorf("%s must be refused", name)
		}
	}
	if NewScreen("sales", "sales").route() != "sales" || NewScreen("m", "sales").ConfigRoute("/vendas/minhas/").route() != "vendas/minhas" || NewScreen("x", "sales").ConfigRoute("").route() != "" {
		t.Error("config routes")
	}
}

func TestSQLFragments(t *testing.T) {
	where := allOf(frag(`"a" = ?`, 1), fragment{}, anyOf(frag(`"b" = '?'`), frag(`"c" = ?`, 2)))
	if got := numbered(where.sql); got != `("a" = $1) AND (("b" = '?') OR ("c" = $2))` || len(where.args) != 2 {
		t.Fatal(got, where.args)
	}
	if quote("sales.id") != `"sales"."id"` || isSafe("a.b.c") || isSafe(`a"b`) || isSafe("1a") {
		t.Fatal("identifiers")
	}
	defer func() {
		if recover() == nil {
			t.Fatal("quoting an unsafe identifier must panic")
		}
	}()
	quote("id; drop")
}
