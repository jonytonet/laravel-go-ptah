package ptah_test

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"go.laravel.com/laraveltest"
	"go.laravel.com/webtest"

	"github.com/jonytonet/laravel-go-ptah"
)

const featuresConfig = `{"displayName": "Orders", "displayNameSingular": "Order", "cols": [
	{"colsNomeFisico": "id"},
	{"colsNomeFisico": "customer_id", "colsNomeLogico": "Customer", "colsTipo": "searchdropdown", "colsSDModel": "Customer"},
	{"colsNomeFisico": "status", "colsNomeLogico": "Status", "colsTipo": "select", "colsSelect": {"Open": "open", "Paid": "paid", "Done": "done"}, "colsRequired": true},
	{"colsNomeFisico": "total", "colsNomeLogico": "Total", "colsTipo": "number"},
	{"colsNomeFisico": "paid", "colsNomeLogico": "Paid", "colsTipo": "boolean"},
	{"colsNomeFisico": "due", "colsNomeLogico": "Due", "colsTipo": "date"},
	{"colsNomeFisico": "note", "colsNomeLogico": "Note"}
],
"kanbanConfig": {"field": "status", "title": "customer.name", "with": ["customer"], "limit": 1, "locked": ["done"], "columns": ["Paid"], "transitions": {"open": ["paid"]}, "lockedMessage": "locked"},
"calendarConfig": {"start": "due", "title": "note"},
"importConfig": {"enabled": true, "mode": "upsert", "key": "note", "maxRows": 3},
"formDraft": {"enabled": true, "exclude": ["due"]},
"broadcast": {"enabled": true, "private": true},
"contitionStyles": [{"field": "status", "condition": "==", "value": "paid", "style": "background: green"}],
"masterDetail": [{"model": "App\\Models\\OrderItem", "foreignKey": "order_id", "title": "Items"}, {"model": "Nope", "foreignKey": "order_id"}]}`

func featuresApp(t *testing.T) *laraveltest.Client {
	client := newApp(t, ptah.New().Screens(ptah.NewScreen("orders", "orders").History().Attachments().Hidden("secret")))
	configure(t, client, "orders", "", featuresConfig)
	return client
}

func expect(t *testing.T, name string, answer any, want map[string]any) {
	t.Helper()
	for path, value := range want {
		if got := dig(answer, path); got != value {
			t.Errorf("%s, %s: got %v, want %v", name, path, got, value)
		}
	}
}

func TestKanban(t *testing.T) {
	client := featuresApp(t)
	if _, prefs := call(t, client, "PUT", "orders/preferences", map[string]any{"view_mode": "kanban"}); prefs["view_mode"] != "kanban" {
		t.Errorf("the board is a view to remember: %v", prefs["view_mode"])
	}
	_, board := call(t, client, "GET", "orders/kanban", nil)
	expect(t, "board", board, map[string]any{
		"columns.0.value": "paid", "columns.0.total": 2.0, "columns.0.cards.0.id": 3.0, "columns.0.cards.0.title": "Acme", "columns.0.cards.0.style": "background: green",
		"columns.0.cards.1": nil, "columns.2.value": "open", "columns.2.total": 1.0, "columns.1.locked": true, "columns.3.value": "__ptah_other__", "columns.3.total": 1.0,
		"targets.open.0": "paid", "targets.__ptah_other__.1": "open", "can_move": true,
	})
	for _, x := range []struct {
		id      int
		value   any
		status  int
		message string
	}{{1, "paid", 200, "Record saved"}, {1, "open", 422, "locked"}, {2, "nope", 422, "This card cannot move to that column."}, {99, "paid", 404, ""}} {
		status, answer := call(t, client, "POST", fmt.Sprintf("orders/%d/move", x.id), map[string]any{"value": x.value})
		if message := fmt.Sprint(dig(answer, "messages.0.text")); status != x.status || x.message != "" && !strings.HasPrefix(message, x.message) {
			t.Errorf("move %d to %v: %d %v", x.id, x.value, status, answer)
		}
	}
	client.AssertDatabaseHas("orders", map[string]any{"id": 1, "status": "paid"})
	if _, filtered := call(t, client, "GET", "orders/kanban?search=first", nil); dig(filtered, "columns.0.total") != 1.0 {
		t.Errorf("search: %v", filtered)
	}
}

func TestCalendar(t *testing.T) {
	client := featuresApp(t)
	_, month := call(t, client, "GET", "orders/calendar?month=2026-11", nil)
	expect(t, "november", month, map[string]any{
		"month": "2026-11", "weeks.0.0.date": "2026-11-01", "weeks.0.0.items.0.title": "first", "weeks.2.5.items.0.id": 2.0, "weeks.4.6.date": "2026-12-05",
		"weeks.4.6.in_month": false, "weeks.4.6.items.0.id": 3.0, "empty": false, "nearest": nil,
	})
	_, month = call(t, client, "GET", "orders/calendar?month=2026-11&shift=3", nil)
	expect(t, "february", month, map[string]any{"month": "2027-02", "empty": true, "nearest": "2026-12"})
}

func TestDetailScreens(t *testing.T) {
	client := featuresApp(t)
	_, details := call(t, client, "GET", "orders/1/details", nil)
	expect(t, "details", details, map[string]any{
		"data.0.screen": "orders..1.0", "data.0.title": "Items", "data.0.available": true, "data.1.available": false,
	})
	_, items := call(t, client, "GET", "orders..1.0", nil)
	if dig(items, "meta.total") != 2.0 {
		t.Errorf("items: %v", items)
	}
	// The lock wins over what the form sends.
	status, created := call(t, client, "POST", "orders..1.0", save(map[string]any{"qty": 9, "order_id": 2}))
	if status != 201 {
		t.Fatalf("create: %d %v", status, created)
	}
	client.AssertDatabaseHas("order_items", map[string]any{"id": created["id"], "order_id": 1, "qty": 9})
	for _, key := range []string{"orders..99.0", "orders..1.1", "orders..1.7", "orders..01.0", "orders..1", "nope..1.0"} {
		if status, _ := call(t, client, "GET", key, nil); status != 404 {
			t.Errorf("%s: %d", key, status)
		}
	}
	if status, _ := call(t, client, "GET", "orders..1.0/3", nil); status != 404 {
		t.Errorf("an item of another order: %d", status)
	}
}

func TestHistory(t *testing.T) {
	client := featuresApp(t)
	call(t, client, "PUT", "orders/1", save(map[string]any{"status": "paid", "total": "12.5", "paid": true, "note": strings.Repeat("é", 600)}))
	call(t, client, "PUT", "orders/1", save(map[string]any{"status": "paid"}))
	call(t, client, "DELETE", "orders/1", nil)
	call(t, client, "POST", "orders/1/restore", nil)
	call(t, client, "POST", "orders/bulk", map[string]any{"action": "delete", "ids": []int{1}})
	call(t, client, "POST", "orders/bulk", map[string]any{"action": "restore", "ids": []int{1}})
	_, history := call(t, client, "GET", "orders/1/history", nil)
	expect(t, "history", history, map[string]any{
		"data.0.event": "restored", "data.1.event": "deleted", "data.2.event": "restored", "data.3.event": "deleted", "data.4.event": "updated", "data.5": nil,
		"data.4.who": "Ana", "data.4.hidden": 0.0, "data.4.changes.0.label": "Status", "data.4.changes.0.old": "Open", "data.4.changes.0.new": "Paid",
		"data.4.changes.1.new": "12.50", "data.4.changes.2.old": "No", "data.4.changes.3.new": strings.Repeat("é", 500) + "…",
	})
}

func TestAttachments(t *testing.T) {
	client := featuresApp(t)
	as := client.ActingAs(&user{ID: 1}).WithHeader("Accept", "application/json")
	upload := func(name, content string) *webtest.Response {
		return as.Upload("/ptah/api/crud/orders/1/attachments", nil, webtest.File{Field: "files[]", Name: name, Content: []byte(content)})
	}
	upload("x.exe", "MZ").AssertStatus(422).AssertSee("x.exe")
	upload("x.pdf", "MZ\x90\x00\x03").AssertStatus(422)
	upload("a note.txt", "hello").AssertStatus(201)
	_, list := call(t, client, "GET", "orders/1/attachments", nil)
	expect(t, "list", list, map[string]any{"count": 1.0, "data.0.name": "a note.txt", "data.0.size": "1 KB"})
	link := fmt.Sprint(dig(list, "data.0.url"))
	if res := as.Get(link); res.Status != 200 || res.Body != "hello" || !strings.Contains(res.Header.Get("Content-Disposition"), "attachment") {
		t.Errorf("download: %d %q %v", res.Status, res.Body, res.Header)
	}
	as.Get(strings.Replace(link, "orders/1/", "orders/2/", 1)).AssertStatus(404)
	_, counts := call(t, client, "GET", "orders/attachments/counts?ids[]=1&ids[]=2&ids[]=x", nil)
	expect(t, "counts", counts, map[string]any{"counts.1": 1.0, "counts.2": 0.0, "counts.x": nil})
	_, gone := call(t, client, "DELETE", strings.TrimSuffix(strings.TrimPrefix(link, "/ptah/api/crud/"), "/download"), nil)
	expect(t, "remove", gone, map[string]any{"ok": true, "count": 0.0})
	as.Get(link).AssertStatus(404)
}

func TestDrafts(t *testing.T) {
	client := featuresApp(t)
	_, opened := call(t, client, "POST", "orders/form/draft", map[string]any{"id": 1})
	fields := fmt.Sprint(opened["fields"])
	if fields != "[customer_id status total paid note]" || dig(opened, "original.total") != "10.50" || opened["ttlDays"] != 7.0 {
		t.Errorf("draft: %v", opened)
	}
	version := opened["version"]
	draft := map[string]any{"version": version, "values": map[string]any{"customer_id": 2, "due": "2030-01-01", "note": "typed"}}
	_, restored := call(t, client, "POST", "orders/form/draft", map[string]any{"id": 1, "draft": draft})
	expect(t, "restored", restored, map[string]any{"restored": true, "data.note": "typed", "data.due": nil, "labels.customer_id": "Bravo 100%"})
	call(t, client, "PUT", "orders/1", save(map[string]any{"note": "changed"}))
	_, stale := call(t, client, "POST", "orders/form/draft", map[string]any{"id": 1, "draft": draft})
	expect(t, "stale", stale, map[string]any{"restored": false, "discarded": true})
	if status, _ := call(t, client, "POST", "orders/form/draft", map[string]any{"id": "1 or 1=1"}); status != 422 {
		t.Errorf("a forged id: %d", status)
	}
}

func TestImport(t *testing.T) {
	client := featuresApp(t)
	as := client.ActingAs(&user{ID: 1}).WithHeader("Accept", "application/json")
	upload := func(name, content string) map[string]any {
		res := as.Upload("/ptah/api/crud/orders/import", nil, webtest.File{Field: "file", Name: name, Content: []byte(content)})
		out, _ := decode(res.Body).(map[string]any)
		out["status"] = float64(res.Status)
		return out
	}
	_, info := call(t, client, "GET", "orders/import", nil)
	expect(t, "info", info, map[string]any{"max_rows": 3.0, "extensions.2": "xlsx", "fields.1.field": "status", "fields.1.required": true})

	file := upload("orders.csv", "Status;TOTAL;Customer;Paid;Due;note\nPaid;1.234,56;Acme;sim;46000;first\nopen;5;3;não;;new\n")
	expect(t, "upload", file, map[string]any{"ok": true, "mapping.0": "status", "mapping.1": "total", "mapping.5": "note"})
	body := map[string]any{"token": file["token"], "mapping": file["mapping"]}
	_, preview := call(t, client, "POST", "orders/import/preview", body)
	expect(t, "preview", preview, map[string]any{"preview.total": 2.0, "preview.valid": 2.0, "preview.errors.0": nil})
	_, result := call(t, client, "POST", "orders/import/run", body)
	expect(t, "run", result, map[string]any{"ok": true, "result.created": 1.0, "result.updated": 1.0})
	client.AssertDatabaseHas("orders", map[string]any{"id": 1, "total": "1234.56", "customer_id": 1, "status": "paid", "paid": true})
	client.AssertDatabaseHas("orders", map[string]any{"note": "new", "customer_id": 3, "total": "5.00"})
	if status, _ := call(t, client, "POST", "orders/import/run", body); status != 404 {
		t.Errorf("a used token: %d", status)
	}

	// Nothing is stored when one line is refused.
	file = upload("orders.csv", "status,total,customer_id,paid\nopen,1,Nobody,x\nlate,2,Acme,maybe\n")
	body = map[string]any{"token": file["token"], "mapping": file["mapping"]}
	status, refused := call(t, client, "POST", "orders/import/run", body)
	expect(t, "refused", refused, map[string]any{
		"preview.errors.0.line": 2.0, "preview.errors.0.message": `Customer "Nobody" not found`, "preview.errors.1.field": "status", "preview.errors.2.message": `"maybe" is not yes/no for Paid`,
	})
	if status != 422 {
		t.Errorf("refused: %d", status)
	}
	file = upload("orders.csv", "status,total\nopen,1\nopen,99999999999999\n")
	status, failed := call(t, client, "POST", "orders/import/run", map[string]any{"token": file["token"], "mapping": file["mapping"]})
	if text := fmt.Sprint(dig(failed, "result.error")); status != 422 || !strings.HasPrefix(text, "Nothing was imported — line 3") {
		t.Errorf("failed: %d %v", status, failed)
	}
	client.AssertDatabaseMissing("orders", map[string]any{"total": "1.00"})

	for name, content := range map[string]string{"a.pdf": "%PDF-1.4", "a.xlsx": "PK\x03\x04", "a.csv": "status\n", "b.csv": "status\na\nb\nc\nd\n"} {
		if out := upload(name, content); out["status"] != 422.0 || dig(out, "errors.file") == nil {
			t.Errorf("%s: %v", name, out)
		}
	}
	book, err := os.ReadFile("internal/sheet/testdata/book.xls")
	if err != nil {
		t.Fatal(err)
	}
	if out := upload("book.xls", string(book)); !strings.Contains(fmt.Sprint(dig(out, "errors.file")), "1503 rows") {
		t.Errorf("an XLS over the limit: %v", out)
	}
}

func TestBroadcast(t *testing.T) {
	client := featuresApp(t)
	_, schema := call(t, client, "GET", "orders/schema", nil)
	expect(t, "schema", schema, map[string]any{
		"broadcast.type": "private", "broadcast.channel": "page-order-observer", "broadcast.event": ".pageOrderObserver",
		"features.history": true, "features.attachmentsWrite": true, "features.import": true, "features.kanban": true, "features.calendar": true, "features.formDraft": true, "features.masterDetail": true,
	})
}

func TestConfigEditor(t *testing.T) {
	client := newApp(t, orders())
	if status, answer := call(t, client, "GET", "orders/config/can", nil); status != 200 || answer["can"] != false {
		t.Errorf("closed by default: %d %v", status, answer)
	}
	if status, _ := call(t, client, "GET", "orders/config", nil); status != 403 {
		t.Errorf("closed by default: %d", status)
	}
}

func TestConfigEditorSaves(t *testing.T) {
	p := ptah.New(func(cfg *ptah.Config) { cfg.ConfigEditor = true }).Screens(ptah.NewScreen("orders", "orders").Page("/orders").ConfigRoute("desk"))
	client := newApp(t, p)
	_, shown := call(t, client, "GET", "orders/config", nil)
	expect(t, "show", shown, map[string]any{"route": "desk", "model": "orders", "document.settings.displayName": "Orders", "document.columns.3.colsSelect": "Late;late;;Open;open;;Paid;paid"})

	document := shown["document"].(map[string]any)
	_, clicked := call(t, client, "POST", "orders/config/actions/removeField", map[string]any{"document": document, "index": 0})
	expect(t, "click", clicked, map[string]any{"applied": true, "editing": -1.0, "document.columns.0.colsNomeFisico": "customer_id"})

	document["settings"].(map[string]any)["displayName"] = "Desk"
	status, saved := call(t, client, "PUT", "orders/config", map[string]any{"document": document})
	if status != 200 || dig(saved, "document.settings.displayName") != "Desk" {
		t.Fatalf("save: %d %v", status, saved)
	}
	// The global config keeps its title; the screen reads the one of its route.
	client.AssertDatabaseCount("crud_configs", 2)
	_, schema := call(t, client, "GET", "orders/schema", nil)
	expect(t, "schema", schema, map[string]any{"title": "Desk"})

	document["columns"] = []any{map[string]any{"colsNomeFisico": "a", "colsTipo": "nope"}}
	status, refused := call(t, client, "PUT", "orders/config", map[string]any{"document": document})
	if status != 422 || refused["path"] != "$.cols[0].colsTipo" {
		t.Errorf("an invalid config: %d %v", status, refused)
	}
	if status, _ := call(t, client, "POST", "orders/config/actions/dropTable", nil); status != 404 {
		t.Errorf("an unknown action: %d", status)
	}
}
