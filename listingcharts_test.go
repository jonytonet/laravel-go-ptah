package ptah_test

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"go.laravel.com/laraveltest"

	"github.com/jonytonet/laravel-go-ptah"
)

func withCharts(t *testing.T, client *laraveltest.Client, charts string) {
	t.Helper()
	client.TravelTo(time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC))
	configure(t, client, "orders", "", strings.Replace(ordersConfig, `"bulkActions"`, `"charts": `+charts+`, "bulkActions"`, 1))
}

// bars writes the bars of a chart as label=display>filter.
func bars(t *testing.T, client *laraveltest.Client, query, key string) string {
	t.Helper()
	status, answer := call(t, client, "GET", "orders/charts"+query, nil)
	if status != 200 {
		t.Fatalf("%s: %d %v", query, status, answer)
	}
	for _, item := range dig(answer, "data").([]any) {
		chart := item.(map[string]any)
		if chart["key"] != key {
			continue
		}
		if chart["error"] != nil {
			t.Errorf("%s: %v", key, chart["error"])
		}
		list, _ := chart["items"].([]any)
		if chart["type"] == "trend" {
			list, _ = chart["points"].([]any)
		}
		var out []string
		for _, bar := range list {
			filter, _ := dig(bar, "filter").(string)
			out = append(out, dig(bar, "label").(string)+"="+dig(bar, "display").(string)+">"+filter)
		}
		return strings.Join(out, " ") + " total " + chart["display_total"].(string)
	}
	return "no chart"
}

func TestListingCharts(t *testing.T) {
	client := newApp(t, orders())
	withCharts(t, client, `[
		{"key": "status", "type": "breakdown", "style": "donut", "label": " By status ", "group_by": "status", "limit": 2, "color": "warn"},
		{"key": "month", "type": "trend", "label": "Total", "aggregate": "sum", "field": "total", "format": "money", "date_field": "ordered_at", "group": "month", "days": 60},
		{"key": "week", "type": "trend", "label": "Due", "date_field": "due", "group": "week", "days": 21},
		{"key": "cents", "type": "breakdown", "label": "Cents", "aggregate": "sum", "field": "cents", "format": "money", "group_by": "customer.name"},
		{"key": "paid", "type": "breakdown", "label": "Paid", "group_by": "paid", "labels": {"1": "Yes!"}},
		{"key": "code", "type": "breakdown", "label": "Code", "group_by": "code"},
		{"key": "document", "type": "breakdown", "label": "Document", "group_by": "customer.document"},
		{"key": "at", "type": "breakdown", "label": "At", "group_by": "ordered_at", "limit": 1},
		{"key": "on", "type": "breakdown", "label": "On", "group_by": "due", "limit": 1},
		{"key": "secret", "type": "breakdown", "label": "Secret", "group_by": "secret"},
		{"key": "missing", "type": "breakdown", "label": "Missing", "group_by": "nope"},
		{"key": "items", "type": "breakdown", "label": "Items", "group_by": "items.qty"},
		{"key": "wrong", "type": "pie", "label": "Wrong", "group_by": "status"}
	]`)
	is := func(query, key, want string) {
		t.Helper()
		if got := bars(t, client, query, key); got != want {
			t.Errorf("%s %s:\n got %s\nwant %s", query, key, got, want)
		}
	}
	list := func(query string, want ...float64) map[string]any {
		t.Helper()
		status, answer := call(t, client, "GET", "orders"+query, nil)
		if status != 200 {
			t.Fatalf("%s: %d %v", query, status, answer)
		}
		ids := []float64{}
		for _, row := range dig(answer, "data").([]any) {
			ids = append(ids, dig(row, "id").(float64))
		}
		if want != nil && !reflect.DeepEqual(ids, want) {
			t.Errorf("%s: got %v, want %v", query, ids, want)
		}
		return answer
	}

	is("", "status", "Paid=2>=paid Late=1>=late Others=1> total 4")
	is("", "month", "11/2026=R$ 210,50>=2026-11-01 12/2026=R$ 99,90>=2026-12-01 total R$ 310,40")
	is("", "week", "16/11=1>=2026-11-16 23/11=0>=2026-11-23 30/11=1>=2026-11-30 total 2")
	is("", "cents", "Casa=R$ 1.500,00>=Casa Bravo 100%=R$ 200,00>=Bravo 100% Acme=R$ 110,40>=Acme total R$ 1.810,40")
	is("", "at", "01/11/2026 10:00=1>=2026-11-01 10:00:00 Others=3> total 4")
	is("", "on", "01/11/2026=1>=2026-11-01 Others=3> total 4")
	list("?charts[at]==2026-11-20%2023:59:59", 2)
	is("", "paid", "No=2>=0 Yes!=2>=1 total 4")
	is("?search=first", "status", "Open=1>=open total 1")
	is("?trashed=1", "status", "Open=1>=open total 1")
	for _, key := range []string{"secret", "missing", "items", "wrong"} {
		is("", key, "no chart")
	}

	// A bar filters the listing and the other charts, not its own.
	is("?charts[status]==paid", "status", "Paid=2>=paid Late=1>=late Others=1> total 4")
	if got := bars(t, client, "?charts[paid]==1", "document"); !strings.Contains(got, "=1>null total 2") {
		t.Errorf("the group without a value is not the last of the tie: %s", got)
	}
	is("?charts[status]==paid", "paid", "Yes!=2>=1 total 2")
	answer := list("?charts[status]==paid&charts[nope]==1", 3, 2)
	if got := dig(answer, "state.charts"); !reflect.DeepEqual(got, any(map[string]any{"status": "=paid"})) || dig(answer, "totals.1.value") != 2.0 {
		t.Errorf("state: %v, totals: %v", got, dig(answer, "totals"))
	}
	list("?charts[month]==2026-11-01", 2, 1)
	list("?charts[month]==2026-11-01&charts[status]==open", 1)
	list("?charts[week]==2026-11-16", 2)
	list("?charts[cents]==Acme", 3, 1)
	list("?charts[document]=null", 4, 2)
	list("?charts[paid]==0", 4, 1)
	list("?charts[code]=null", 4, 3, 2)
	list("?charts[code]==11111111-1111-1111-1111-111111111111", 1)
	list("?charts[code]==abc", []float64{}...)
	for _, wrong := range []string{"charts[month]==2026-02-31", "charts[month]=null", "charts[status]=open", "charts[status][]==open", "charts=x"} {
		list("?"+wrong, 4, 3, 2, 1)
	}
	_, answer = call(t, client, "GET", "orders/charts?charts[month]==2026-11-01&charts[status]==paid&charts[document]=null", nil)
	for path, want := range map[string]any{"data.0.selected.label": "Paid", "data.1.selected.label": "11/2026", "data.6.selected.label": "None", "data.2.selected": nil, "data.0.color": "warn", "data.0.style": "donut", "data.1.style": "bar", "data.0.label": "By status"} {
		if got := dig(answer, path); got != want && !(want == "None" && got != nil && got != "null") {
			t.Errorf("%s: %v", path, got)
		}
	}

	_, schema := call(t, client, "GET", "orders/schema", nil)
	if got := dig(schema, "charts.0"); !reflect.DeepEqual(got, any(map[string]any{"key": "status", "type": "breakdown", "style": "donut", "label": "By status"})) || dig(schema, "preferences.charts_hidden") != false {
		t.Errorf("schema: %v", got)
	}
	if _, answer := call(t, client, "PUT", "orders/preferences", map[string]any{"charts_hidden": true}); answer["charts_hidden"] != true {
		t.Errorf("hiding: %v", answer)
	}
	if _, answer := call(t, client, "GET", "orders/preferences", nil); answer["charts_hidden"] != true {
		t.Errorf("hidden: %v", answer)
	}
}

func TestWithoutCharts(t *testing.T) {
	client := newApp(t, orders())
	configure(t, client, "orders", "", ordersConfig)
	_, schema := call(t, client, "GET", "orders/schema", nil)
	_, answer := call(t, client, "GET", "orders?charts[status]==open", nil)
	if schema["charts"] != nil || dig(answer, "state.charts") != nil || dig(answer, "meta.total") != 4.0 {
		t.Error("without charts the answers have nothing new")
	}
	if _, has := dig(schema, "preferences").(map[string]any)["charts_hidden"]; has {
		t.Error("nothing to hide")
	}
	if status, _ := call(t, client, "GET", "orders/charts", nil); status != 404 {
		t.Errorf("no charts: %d", status)
	}
}

// A join that repeats the records, with distinct, still counts each one once.
func TestChartsOverADistinctListing(t *testing.T) {
	client := newApp(t, orders())
	withCharts(t, client, `[{"key": "status", "type": "breakdown", "label": "S", "group_by": "status"}, {"key": "customer", "type": "breakdown", "label": "C", "group_by": "customer.name"}],
		"joins": [{"type": "left", "table": "order_items", "first": "orders.id", "second": "order_items.order_id", "distinct": true}]`)
	if got := bars(t, client, "", "status"); got != "Paid=2>=paid Late=1>=late Open=1>=open total 4" {
		t.Error(got)
	}
	if got := bars(t, client, "", "customer"); got != "Acme=2>=Acme Bravo 100%=1>=Bravo 100% Casa=1>=Casa total 4" {
		t.Error(got)
	}
}

func TestChartCommand(t *testing.T) {
	client := newApp(t, orders())
	const month = "month:type=trend:label=Revenue: total:aggregate=sum:field=total:format=money:date_field=ordered_at:group=month:days=365:color=success"
	const status = "by_status:type=breakdown:label=By Status:group_by=status:limit=3:labels=late=Late!;open=Aberto"
	const donut = "donut:type=breakdown:style=donut:label=Donut:aggregate=sum:field=total:group_by=status"
	client.Command(`ptah:config orders --chart="` + donut + `"`).AssertSuccessful()
	client.Command(`ptah:config orders --chart="by_status:type=trend" --chart="` + month + `"`).AssertSuccessful()
	client.Command(`ptah:config orders --chart="by_status:type=breakdown:group_by=status:limit=3:labels=open=Aberto; late=Late!"`).AssertSuccessful()
	client.Command("ptah:config orders --list").AssertSuccessful().AssertOutputContains(month).AssertOutputContains(donut).AssertOutputContains(status)
	for _, wrong := range []string{"x", "x:type=pie:group_by=a", "x y:type=breakdown:group_by=a", "x:type=breakdown", "x:type=breakdown:group_by=a.b.c", "x:type=breakdown:group_by=a;b",
		"x:type=trend:aggregate=sum", "x:type=trend:aggregate=max:field=a", "x:type=trend:group=year", "x:type=trend:days=900", "x:type=trend:days=ten", "x:type=trend:date_field=a.b", "x:type=trend:format=hex", "x:type=trend:color=pink",
		"x:type=trend:style=donut", "x:type=breakdown:group_by=a:style=line", "x:type=breakdown:group_by=a:style=donut:aggregate=avg:field=b"} {
		client.Command(`ptah:config orders --chart="` + wrong + `"`).AssertFailed()
	}
	configure(t, client, "orders", "", strings.Replace(ordersConfig, `"bulkActions"`, `"charts": [{"key": "z"}], "bulkActions"`, 1))
	client.Command("ptah:config:doctor").AssertOutputContains("chart not shown").AssertOutputContains("it has no label")
}

func TestChartsInTheEditor(t *testing.T) {
	client := newApp(t, ptah.New(func(cfg *ptah.Config) { cfg.ConfigEditor = true }).Screens(ptah.NewScreen("orders", "orders").Page("/orders")))
	withCharts(t, client, `[{"key": "a", "type": "breakdown", "label": "A", "group_by": "status", "extra": 1}]`)
	text := func() any {
		t.Helper()
		_, answer := call(t, client, "GET", "orders/config", nil)
		return dig(answer, "document.settings.chartsText")
	}
	save := func(text string) (int, any) {
		t.Helper()
		return call(t, client, "PUT", "orders/config", map[string]any{"document": map[string]any{"settings": map[string]any{"chartsText": text}}})
	}
	if got := text(); got != "a:type=breakdown:label=A:group_by=status" {
		t.Fatalf("text: %v", got)
	}
	if status, answer := save("a:type=trend\na:type=trend"); status != 422 || dig(answer, "message") != `Chart 2 "a": another chart has the same key` {
		t.Errorf("twice: %d %v", status, answer)
	}
	if status, _ := save("b:type=trend:date_field=due:days=7"); status != 200 || text() != "b:type=trend:label=B:date_field=due:days=7" {
		t.Errorf("saved: %d %v", status, text())
	}
}

func TestDashboardBreakdownOfABoolean(t *testing.T) {
	p := orders().Widgets(ptah.Widget{Type: "breakdown", Label: "Paid", Table: "orders", GroupBy: "paid", Cache: -1})
	as(t, newApp(t, p), 1).want(200, "GET", "/ptah/api/dashboard", nil, "data.0.items.0.label: 0", "data.0.items.1.label: 1")
}
