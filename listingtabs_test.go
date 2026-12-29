package ptah_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/jonytonet/laravel-go-ptah"
)

func TestListingTabs(t *testing.T) {
	client := newApp(t, orders())
	withTabs := func(tabs string) {
		configure(t, client, "orders", "", strings.Replace(ordersConfig, `"bulkActions"`, `"tabs": `+tabs+`, "bulkActions"`, 1))
	}
	list := func(path string) any {
		t.Helper()
		status, answer := call(t, client, "GET", path, nil)
		if status != 200 {
			t.Fatalf("%s: %d %v", path, status, answer)
		}
		return answer
	}
	counts := func(path string, want map[string]any) {
		t.Helper()
		if got := dig(list(path), "tabCounts"); !reflect.DeepEqual(got, any(want)) {
			t.Errorf("%s: got %v, want %v", path, got, want)
		}
	}

	if answer := list("orders?tab=open"); dig(answer, "tabCounts") != nil || dig(answer, "state.tab") != nil || dig(list("orders/schema"), "tabs") != nil {
		t.Error("without tabs the answers have nothing new")
	}

	withTabs(`[
		{"key": "open", "label": "Open", "color": "warning", "filters": [{"field": "status", "value": "open"}]},
		{"key": "closed", "label": "Closed", "icon": "bx-check", "filters": [{"field": "status", "operator": "in", "value": "paid, late"}, {"field": "total", "operator": ">", "value": 100}]},
		{"key": "paid", "label": "Paid", "filters": [{"field": "paid", "value": true}]},
		{"key": "overdue", "label": "Overdue", "filters": [{"field": "due", "operator": "<", "value": "{today-1}"}]},
		{"key": "mine", "label": "Mine", "filters": [{"field": "customer_id", "value": "{user}"}]},
		{"key": "undated", "label": "Undated", "filters": [{"field": "due", "operator": "is null"}]},
		{"key": "secret", "label": "Secret", "filters": [{"field": "secret", "value": "x"}]},
		{"key": "missing", "label": "Missing", "filters": [{"field": "nope", "value": "x"}]},
		{"key": "like", "label": "Like", "filters": [{"field": "status", "operator": "LIKE", "value": "x"}]},
		{"key": "half", "label": "Half", "filters": [{"field": "status", "value": "open"}, {"field": "1=1", "value": "x"}]}
	]`)
	every := map[string]any{"": 4.0, "open": 1.0, "closed": 2.0, "paid": 2.0, "overdue": 3.0, "mine": 2.0, "undated": 1.0}
	counts("orders", every)
	counts("orders?tab=closed", every)
	counts("orders?search=first", map[string]any{"": 1.0, "open": 1.0, "closed": 0.0, "paid": 0.0, "overdue": 1.0, "mine": 1.0, "undated": 0.0})
	if answer := list("orders?tab=closed"); dig(answer, "meta.total") != 2.0 || dig(answer, "state.tab") != "closed" || dig(answer, "totals.1.value") != 2.0 {
		t.Errorf("the listing and the totals follow the tab: %v %v %v", dig(answer, "meta"), dig(answer, "state"), dig(answer, "totals"))
	}
	if answer := list("orders?tab=nope"); dig(answer, "meta.total") != 4.0 || dig(answer, "state.tab") != "" {
		t.Errorf("an unknown tab is all: %v", dig(answer, "meta"))
	}
	schema := list("orders/schema")
	if got := dig(schema, "tabs.1"); !reflect.DeepEqual(got, any(map[string]any{"key": "closed", "label": "Closed", "icon": "bx bx-check", "color": nil})) {
		t.Errorf("schema: %v", got)
	}
}

func TestTabCommand(t *testing.T) {
	client := newApp(t, orders())
	const line = "late:label=Late: now:color=danger:where=due < {today};status NOT IN open,draft;paid = true;note IS NULL"
	client.Command(`ptah:config orders --tab="open:where=status = open" --tab="` + line + `"`).AssertSuccessful()
	client.Command(`ptah:config orders --tab="open:label=Abertos:where=status=open"`).AssertSuccessful()
	client.Command("ptah:config orders --list").AssertSuccessful().AssertOutputContains(line).AssertOutputContains("open:label=Abertos:where=status = open")
	for _, wrong := range []string{"x", "x:where=", "x:where=status", "x:where=a=1;nonsense", "a b:where=a=1", "x:where=a LIKE b"} {
		client.Command(`ptah:config orders --tab="` + wrong + `"`).AssertFailed()
	}

	_, answer := call(t, client, "GET", "orders", nil)
	if got := dig(answer, "tabCounts"); !reflect.DeepEqual(got, any(map[string]any{"": 4.0, "open": 1.0, "late": 1.0})) {
		t.Errorf("counts: %v", got)
	}
}

func TestTabsInTheEditor(t *testing.T) {
	client := newApp(t, ptah.New(func(cfg *ptah.Config) { cfg.ConfigEditor = true }).Screens(ptah.NewScreen("orders", "orders").Page("/orders")))
	stored := `[{"key": "open", "label": "Open", "filters": [{"field": "status", "value": "a;b"}]}]`
	configure(t, client, "orders", "", strings.Replace(ordersConfig, `"bulkActions"`, `"tabs": `+stored+`, "bulkActions"`, 1))
	save := func(text string) (int, any) {
		t.Helper()
		return call(t, client, "PUT", "orders/config", map[string]any{"document": map[string]any{"settings": map[string]any{"tabsText": text}}})
	}
	text := func() any {
		t.Helper()
		_, answer := call(t, client, "GET", "orders/config", nil)
		return dig(answer, "document.settings.tabsText")
	}
	keys := func() any {
		t.Helper()
		_, answer := call(t, client, "GET", "orders", nil)
		return dig(answer, "tabCounts")
	}

	if got := text(); got != "open:label=Open:where=status = a;b" {
		t.Fatalf("text: %v", got)
	}
	// Nobody touched it: what the text cannot say stays.
	if status, answer := save("open:label=Open:where=status = a;b"); status != 200 || !reflect.DeepEqual(keys(), any(map[string]any{"": 4.0, "open": 0.0})) {
		t.Errorf("untouched: %d %v %v", status, answer, keys())
	}
	if status, answer := save("a:where=status = open\na:where=status = late"); status != 422 || dig(answer, "message") != `Tab 2 "a": another tab has the same key` {
		t.Errorf("twice: %d %v", status, dig(answer, "message"))
	}
	if status, _ := save("a:where=status = open\r\n\r\nb:where=status IN paid,late"); status != 200 || !reflect.DeepEqual(keys(), any(map[string]any{"": 4.0, "a": 1.0, "b": 3.0})) {
		t.Errorf("saved: %d %v", status, keys())
	}
	if status, _ := save(""); status != 200 || keys() != nil {
		t.Errorf("cleared: %d %v", status, keys())
	}
}
