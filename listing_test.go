package ptah_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/jonytonet/laravel-go-ptah"
)

func TestFilters(t *testing.T) {
	client := newApp(t, orders())
	for query, want := range map[string]string{
		"":                               "4,3,2,1",
		"sort=id&direction=asc":          "1,2,3,4",
		"sort=customer_id&direction=asc": "1,3,2,4",
		"sort=secret":                    "4,3,2,1",
		"sort=id;drop table orders":      "4,3,2,1",
		"per_page=3&page=9":              "1",
		"search=acme":                    "3,1",
		"search=100%25":                  "2",
		"search=a_b":                     "4",
		"filters[status]=paid":           "3,2",
		"filters[status][]=paid&filters[status][]=late":                                   "4,3,2",
		"filters[status][]=paid&operators[status]=!=":                                     "4,1",
		"filters[status]=__ptah_empty__":                                                  "",
		"filters[note]=__ptah_empty__":                                                    "3,2",
		"operators[note]=IS NOT NULL":                                                     "4,1",
		"filters[customer_id]=1":                                                          "3,1",
		"filters[customer_id]=brav":                                                       "2",
		"filters[customer_id][]=2&filters[customer_id][]=3":                               "4,2",
		"filters[total]=100&operators[total]=>":                                           "4,2",
		"filters[total][]=10,5&filters[total][]=1.500,00&operators[total]=BETWEEN":        "4,3,2,1",
		"filters[total][]=50&filters[total][]=&operators[total]=BETWEEN":                  "4,3,2",
		"filters[total]=abc&operators[total]==":                                           "",
		"filters[cents]=99,90":                                                            "3",
		"filters[cents]=200,00&operators[cents]=>=":                                       "4,2",
		"filters[paid]=1":                                                                 "3,2",
		"filters[due]=2026-12-05":                                                         "3",
		"date_ranges[ordered_at_start]=2026-11-01&date_ranges[ordered_at_end]=2026-11-20": "2,1",
		"date_ranges[due_start]=2026-11-20&date_operators[due_start]=>":                   "3",
		"date_ranges[due_start]=nonsense":                                                 "",
		"filters[code]=1111":                                                              "1",
		"filters[code]=1111&operators[code]==":                                            "",
		"filters[items]=5":                                                                "1",
		"filters[secret]=x":                                                               "4,3,2,1",
		"trashed=1":                                                                       "5",
		"advanced[0][field]=status&advanced[0][value]=late&advanced[0][logic]=OR&advanced[1][field]=note&advanced[1][operator]=LIKE&advanced[1][value]=fir&advanced[1][logic]=OR": "4,1",
		"f[status]=paid":                          "3,2",
		"f[status][op]=!=&f[status][val]=paid":    "4,1",
		"f[id][]=1&f[id][]=4":                     "4,1",
		"f[total][op]=BETWEEN&f[total][val]=5,99": "1",
		"f[secret]=x":                             "4,3,2,1",
	} {
		status, page := call(t, client, "GET", "orders?"+strings.ReplaceAll(query, " ", "%20"), nil)
		if got := ids(page); status != 200 || got != want || len(page["messages"].([]any)) > 0 {
			t.Errorf("%s: got %d %q %v, want %q", query, status, got, page["messages"], want)
		}
	}
}

func TestAPageHasCellsTotalsAndLinks(t *testing.T) {
	client := newApp(t, orders())
	when := "2026-11-01T10:00:00Z"
	if ptah.OnMySQL(client.Context()) {
		when = "2026-11-01T10:00:00" // a datetime has no time zone
	}
	_, page := call(t, client, "GET", "orders?sort=id&direction=asc", nil)
	for path, want := range map[string]any{
		"data.0.cells.customer_id.value": 1.0, "data.0.cells.customer_id.html": "Acme", "data.0.cells.customer_city.html": "Curitiba",
		"data.0.cells.status.html": "Open", "data.0.cells.total.value": "10.50", "data.0.cells.total.html": "R$ 10,50",
		"data.0.cells.cents.html": "R$ 10,50", "data.0.cells.due.value": "2026-11-01", "data.0.cells.due.html": "01/11/2026",
		"data.0.link": "/orders/1", "data.0.trashed": false,
		"data.0.cells.secret": nil, "meta.total": 4.0, "meta.last_page": 1.0, "totals.0.text": "R$ 1.810,40", "totals.1.value": 4.0,
		"totals.2": nil, "state.sort": "id", "data.0.cells.ordered_at.value": when,
	} {
		if got := dig(page, path); got != want {
			t.Errorf("%s: got %v, want %v", path, got, want)
		}
	}
}

// Each of these queries reads the whole table when it has many rows.
func TestAListingReadsTheTableTwice(t *testing.T) {
	client := newApp(t, orders())
	var seen []string
	listen := func(sql string) {
		// The types are only asked for inside the transaction of a test.
		if (strings.Contains(sql, `from "orders"`) || strings.Contains(sql, "from `orders`")) && !strings.Contains(sql, "pg_typeof") && !strings.HasSuffix(sql, "limit 0") {
			seen = append(seen, sql)
		}
	}
	onQuery.Store(&listen)
	defer onQuery.Store(nil)
	read := func(query string, reads int, total float64, operator string) {
		t.Helper()
		seen = nil
		_, page := call(t, client, "GET", "orders?"+query, nil)
		if len(seen) != reads || dig(page, "meta.total") != total || operator != "" && !strings.Contains(seen[0], operator) {
			t.Errorf("%q: total %v, %d reads: %s", query, dig(page, "meta.total"), len(seen), strings.Join(seen, "\n"))
		}
	}
	read("", 2, 4, "")
	read("search=ACME", 2, 2, "lower(")
	read("search=nothing", 1, 0, "lower(")
	// The search of one table can use an index; without totals, the rows are counted alone.
	configure(t, client, "orders", "", `{"cols": [{"colsNomeFisico": "status", "colsNomeLogico": "Status", "colsTipo": "text"}]}`)
	like := "ilike"
	if ptah.OnMySQL(client.Context()) {
		like = "like"
	}
	read("search=PAID", 2, 2, like)
	read("search=nothing", 1, 0, like)
}

func TestGroupsAndBreaks(t *testing.T) {
	client := newApp(t, orders())
	configure(t, client, "orders", "", `{"cols": [{"colsNomeFisico": "id"}, {"colsNomeFisico": "ordered_at"}, {"colsNomeFisico": "cents"}],
		"groupBreak": "ordered_at", "groupBreakPeriod": "month", "totalizadores": {"enabled": true, "columns": [{"field": "cents"}]}}`)
	_, page := call(t, client, "GET", "orders", nil)
	first := "breaks.0."
	if ptah.OnMySQL(client.Context()) {
		first = "breaks.1." // the empty values come first
	}
	if dig(page, first+"title") != "November 2026" || dig(page, first+"count") != 2.0 || dig(page, first+"subtotals.cents") != "21,050" {
		t.Errorf("breaks: %v", page["breaks"])
	}

	configure(t, client, "orders", "", `{"cols": [{"colsNomeFisico": "status"}, {"colsNomeFisico": "n"}, {"colsNomeFisico": "cents"}], "groupBy": "status",
		"groupByAggregates": [{"field": "*", "aggregate": "count", "alias": "n"}, {"field": "cents", "aggregate": "sum"}]}`)
	_, page = call(t, client, "GET", "orders?direction=asc", nil)
	if dig(page, "meta.total") != 3.0 || dig(page, "data.2.cells.status.value") != "paid" || dig(page, "data.2.cells.n.value") != 2.0 || dig(page, "data.2.cells.cents.value") != 29990.0 {
		t.Errorf("groups: %v", page["data"])
	}
}

func TestJoins(t *testing.T) {
	client := newApp(t, orders())
	configure(t, client, "orders", "", `{"cols": [{"colsNomeFisico": "id"}, {"colsNomeFisico": "customer_name", "colsSource": "customers.name", "colsIsFilterable": true}],
		"joins": [{"table": "customers", "first": "orders.customer_id", "second": "customers.id", "select": [{"column": "customers.name", "alias": "customer_name"}]},
			{"table": "missing", "first": "orders.id", "second": "missing.id"}]}`)
	_, page := call(t, client, "GET", "orders?sort=customer_name&direction=asc&filters[customer_name]=a", nil)
	if ids(page) != "1,3,2,4" || dig(page, "data.0.cells.customer_name.value") != "Acme" {
		t.Errorf("join: %v", page["data"])
	}
	status, answer := call(t, client, "POST", "orders/filters/by-cell", map[string]any{"field": "customer_name", "row": 4})
	if status != 200 || dig(answer, "state.filters.customer_name") != "Casa" {
		t.Errorf("by cell: %d %v", status, answer)
	}
}

func TestPreferencesAreSavedPerPerson(t *testing.T) {
	client := newApp(t, orders())
	call(t, client, "GET", "orders?remember=1&search=acme&sort=total&direction=asc&per_page=2", nil)
	if _, page := call(t, client, "GET", "orders?restore=1", nil); dig(page, "state.search") != "acme" || dig(page, "meta.per_page") != 2.0 || ids(page) != "1,3" {
		t.Errorf("restored: %v", page["state"])
	}
	chosen := `"filters":{"status":"open","note":"x","id":"1"}`
	person := client.ActingAs(&user{ID: 1})
	for _, query := range []string{"filters[status]=open&filters%5Bnote%5D=x&filters[id]=1&remember=1", "restore=1"} {
		if body := person.Get("/ptah/api/crud/orders?" + query).Body; !strings.Contains(body, chosen) {
			t.Errorf("the filters keep the order they were chosen (%s): %.900s", query, body)
		}
	}
	call(t, client, "GET", "orders?filters=&search=acme&remember=1", nil)
	if _, page := call(t, client, "GET", "orders", nil); dig(page, "state.search") != "" || dig(page, "state.sort") != "total" {
		t.Errorf("without restore: %v", page["state"])
	}
	for _, name := range []string{"Zebra", "Late ones"} {
		call(t, client, "POST", "orders/saved-filters", map[string]any{"name": name, "filters": map[string]any{"status": "late", "note": ""}})
	}
	as := client.ActingAs(&user{ID: 1})
	if body := as.Get("/ptah/api/crud/orders/preferences").Body; !strings.Contains(body, `"saved_filters":{"Zebra":{"status":"late"},"Late ones":`) {
		t.Errorf("saved filters keep the order they were created: %s", body)
	}
	_, prefs := call(t, client, "PUT", "orders/preferences", map[string]any{
		"columns": map[string]any{"note": false, "secret": true, "nope": true}, "column_order": []string{"total", "nope", "id"},
		"column_widths": map[string]any{"total": 10}, "view_mode": "cards", "view_density": "tiny",
	})
	if dig(prefs, "columns.note") != false || dig(prefs, "columns.secret") != nil || fmt.Sprint(prefs["column_order"]) != "[total id]" ||
		dig(prefs, "column_widths.total") != 60.0 || prefs["view_mode"] != "cards" || prefs["view_density"] != "global" {
		t.Errorf("preferences: %v", prefs)
	}
	if _, prefs := call(t, client, "PUT", "orders/preferences", map[string]any{"view_mode": "kanban"}); prefs["view_mode"] != "cards" {
		t.Errorf("a screen without a board: %v", prefs["view_mode"])
	}
	if status, _ := call(t, client, "POST", "orders/columns/reset", map[string]any{"field": "nope"}); status != 422 {
		t.Errorf("reset of an unknown column: %d", status)
	}
	if _, answer := call(t, client, "POST", "orders/columns/reset", nil); dig(answer, "preferences.columns.note") != true {
		t.Errorf("reset: %v", answer)
	}
}

func TestSchemaAndFilterPanel(t *testing.T) {
	client := newApp(t, orders())
	_, schema := call(t, client, "GET", "orders/schema", nil)
	for path, want := range map[string]any{
		"title": "Orders", "columns.0.field": "id", "columns.1.sortBy": "customer_id", "columns.2.sortBy": nil, "trash": true,
		"permissions.canDelete": true, "bulkActions.0.action": "bill", "form.0.field": "customer_id", "form.0.lookup.startList": "bottom",
		"form.4.type": "switch", "features.undoDelete": true, "export.enabled": false,
	} {
		if got := dig(schema, path); got != want {
			t.Errorf("schema %s: got %v, want %v", path, got, want)
		}
	}
	_, meta := call(t, client, "GET", "orders/filters/meta", nil)
	if dig(meta, "filters.1.kind") != "searchdropdown" || dig(meta, "filters.10.field") != "items" || dig(meta, "quick_dates.enabled") != true {
		t.Errorf("meta: %v", meta["filters"])
	}
	_, link := call(t, client, "GET", "orders/filters/url?f[status][op]=not%20in&f[status][val][]=paid&f[status][val][]=x&f[id]=3", nil)
	if dig(link, "data.0.value") != "except Paid, x" || dig(link, "data.1.field") != "id" {
		t.Errorf("link: %v", link)
	}
	status, _ := call(t, client, "PUT", "orders/filters/labels", map[string]any{"labels": map[string]any{"status": "x"}})
	_, saved := call(t, client, "PUT", "orders/filters/labels", map[string]any{"labels": map[string]any{"customer_id": map[string]any{"1": "Acme"}}})
	if status != 422 || dig(saved, "labels.customer_id.1") != "Acme" {
		t.Errorf("labels: %d %v", status, saved)
	}
}

func TestLookup(t *testing.T) {
	client := newApp(t, orders().LookupSource("Branches", func(_ context.Context, query, key string) ([]ptah.LookupItem, error) {
		return []ptah.LookupItem{{Value: 7, Label: key + query}}, nil
	}))
	_, answer := call(t, client, "GET", "orders/lookup/customer_id?q=100%25", nil)
	if dig(answer, "data.0.label") != "Bravo 100%" || dig(answer, "data.0.labelTwo") != "Recife" || dig(answer, "data.1") != nil {
		t.Errorf("model: %v", answer)
	}
	if _, answer := call(t, client, "GET", "orders/lookup/secret", nil); len(answer["data"].([]any)) != 0 {
		t.Errorf("a hidden column has no options: %v", answer)
	}
	configure(t, client, "orders", "", `{"cols": [{"colsNomeFisico": "customer_id", "colsTipo": "searchdropdown", "colsSDTipo": "service", "colsSDModel": "App\\Services\\Branches\\active"}]}`)
	if _, answer := call(t, client, "POST", "orders/lookup/customer_id", map[string]any{"q": "!"}); dig(answer, "data.0.label") != "active!" || dig(answer, "data.0.value") != 7.0 {
		t.Errorf("service: %v", answer)
	}
}

func TestBulkActions(t *testing.T) {
	var got string
	p := ptah.New().BulkHandler("Orders", func(_ context.Context, ids []any, screen, key string) error {
		got = fmt.Sprint(ids, " ", screen, " ", key)
		return nil
	}).Screens(ptah.NewScreen("orders", "orders").Hooks(ptah.Hooks{BeforeDelete: func(_ *ptah.HookContext, record ptah.Record) error {
		if record["status"] == "paid" {
			return ptah.Abort("already paid")
		}
		return nil
	}}))
	client := newApp(t, p)
	bulk := func(action string, ids ...any) (int, map[string]any) {
		return call(t, client, "POST", "orders/bulk", map[string]any{"action": action, "ids": ids})
	}
	if status, _ := bulk("bill", 1, "3", 5, "x"); status != 200 || got != "[1 3] orders now" {
		t.Errorf("custom: %d %q", status, got)
	}
	status, answer := bulk("delete", 1, 2)
	if status != 422 || fmt.Sprint(answer["remaining"]) != "[2]" || dig(answer, "messages.1.text") != "already paid" {
		t.Errorf("delete: %d %v", status, answer)
	}
	// Only what is in the trash is deleted for good.
	bulk("force-delete", 1, 4)
	client.AssertDatabaseCount("orders", 4)
	if status, _ := bulk("restore", 5); status != 200 {
		t.Errorf("restore: %d", status)
	}
	if _, page := call(t, client, "GET", "orders", nil); ids(page) != "5,4,3,2" {
		t.Errorf("after: %s", ids(page))
	}
}

func TestAGuestIsRefused(t *testing.T) {
	client := newApp(t, orders())
	client.WithHeader("Accept", "application/json").Get("/ptah/api/crud/orders").AssertStatus(401)
	if status, _ := call(t, client, "GET", "nope", nil); status != 404 {
		t.Errorf("unknown screen: %d", status)
	}
}

func TestTheGateDeniesReading(t *testing.T) {
	client := newApp(t, orders().Gate(denyGate{ptah.Read}))
	if status, _ := call(t, client, "GET", "orders", nil); status != 403 {
		t.Errorf("denied: %d", status)
	}
}

func TestTheGateDeniesDeleting(t *testing.T) {
	client := newApp(t, orders().Gate(denyGate{ptah.Delete}))
	if status, _ := call(t, client, "POST", "orders/bulk", map[string]any{"action": "delete", "ids": []int{1}}); status != 422 {
		t.Errorf("delete denied: %d", status)
	}
	client.AssertDatabaseHas("orders", map[string]any{"id": 1, "deleted_at": nil})
}
