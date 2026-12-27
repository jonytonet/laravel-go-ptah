package ptah_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"go.laravel.com/laraveltest"
	"go.laravel.com/webtest"

	"github.com/jonytonet/laravel-go-ptah/internal/sheet"
)

func exportApp(t *testing.T, export string, with ...laraveltest.Option) *laraveltest.Client {
	client := newApp(t, orders(), with...)
	configure(t, client, "orders", "", strings.Replace(ordersConfig, `"displayName"`, `"exportConfig": `+export+`, "displayName"`, 1))
	return client
}

// follow opens the link of an export as a user.
func follow(client *laraveltest.Client, id int64, answer map[string]any) *webtest.Response {
	return client.ActingAs(&user{ID: id}).Get(fmt.Sprint(answer["url"]))
}

func TestExportSheet(t *testing.T) {
	client := exportApp(t, `{"enabled": true, "formats": ["pdf", "excel"], "maxRows": 2}`)
	status, answer := call(t, client, "POST", "orders/export", map[string]any{"format": "excel", "ids": []any{3, 1, 99}})
	if status != 200 || len(answer["messages"].([]any)) != 0 {
		t.Fatalf("got %d %v", status, answer)
	}
	res := follow(client, 1, answer)
	rows, err := sheet.Read([]byte(res.Body), "xlsx")
	if err != nil || len(rows) != 3 {
		t.Fatalf("%d, %d rows, %v", res.Status, len(rows), err)
	}
	got := fmt.Sprint(rows[0][:7], rows[1][:9])
	want := "[ID Customer City Status Total Cents Paid] [3 Acme Curitiba Paid 99.9 99.9 Yes 05/12/2026 05/12/2026 08:30:00]"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if strings.Contains(fmt.Sprint(rows[0]), "Secret") {
		t.Error("the file has a hidden column")
	}
	if again := follow(client, 1, answer); again.Status != 404 {
		t.Errorf("the link worked twice: %d", again.Status)
	}

	_, answer = call(t, client, "POST", "orders/export", nil)
	if dig(answer, "messages.0.level") != "warn" {
		t.Errorf("no warning about the limit: %v", answer)
	}
	if res := follow(client, 2, answer); res.Status != 403 {
		t.Errorf("another person got the file: %d", res.Status)
	}
	if status, answer = call(t, client, "POST", "orders/export", map[string]any{"state": map[string]any{"search": "nothing at all"}}); status != 422 || answer["ok"] != false {
		t.Errorf("an empty export: %d %v", status, answer)
	}
}

func TestExportPDFAndPrint(t *testing.T) {
	client := exportApp(t, `{"enabled": true, "formats": ["pdf"]}`)
	_, answer := call(t, client, "POST", "orders/export", map[string]any{"format": "pdf"})
	if res := follow(client, 1, answer); res.Status != 200 || res.Header.Get("Content-Type") != "application/pdf" || !strings.HasPrefix(res.Body, "%PDF-") {
		t.Errorf("pdf: %d %v", res.Status, res.Header)
	}

	run(t, client, `update orders set note = '<script>' where id = 1`)
	_, answer = call(t, client, "POST", "orders/export", map[string]any{"format": "print", "state": map[string]any{"filters": map[string]any{"status": "open"}}})
	res := follow(client, 1, answer)
	for _, want := range []string{"<b>Status:</b> Open", "&lt;script&gt;", `<th class="text-start">Customer</th>`, "<tfoot>", "Acme"} {
		if !strings.Contains(res.Body, want) {
			t.Errorf("the page does not have %s", want)
		}
	}
	if res.Status != 200 || strings.Contains(res.Body, "<script></td>") || strings.Contains(res.Body, "Bravo") {
		t.Errorf("print: %d", res.Status)
	}
}

func TestExportNeedsPermission(t *testing.T) {
	client := exportApp(t, `{"enabled": false}`)
	if status, answer := call(t, client, "POST", "orders/export", nil); status != 422 || answer["ok"] != false {
		t.Errorf("export off: %d %v", status, answer)
	}
	if status, _ := call(t, client, "POST", "nope/export", nil); status != 404 {
		t.Errorf("no screen: %d", status)
	}
}

func TestQueuedExport(t *testing.T) {
	client := exportApp(t, `{"enabled": true, "asyncThreshold": 1, "asyncExport": {"enabled": true}}`, laraveltest.Queue("database"))
	panel := func(id int64) (page map[string]any) {
		body := client.ActingAs(&user{ID: id}).Get("/ptah/api/exports").Body
		if err := json.Unmarshal([]byte(body), &page); err != nil {
			t.Fatal(body)
		}
		return page
	}

	_, answer := call(t, client, "POST", "orders/export", map[string]any{"state": map[string]any{"filters": map[string]any{"status": "paid"}}})
	expect(t, "queued", answer, map[string]any{"ok": true, "url": nil, "messages.0.level": "success"})
	expect(t, "waiting", panel(1), map[string]any{"has_pending": true, "poll_ms": 5000.0, "data.0.status": "queued", "data.0.model": "Orders", "data.0.download_url": nil})

	client.Command("queue:work --stop-when-empty").AssertSuccessful()
	page := panel(1)
	expect(t, "ready", page, map[string]any{"has_pending": false, "poll_ms": nil, "data.0.status": "done", "data.0.rows": 2.0, "data.0.expired": false})
	if page := panel(2); len(page["data"].([]any)) != 0 {
		t.Errorf("another person sees the export: %v", page)
	}
	link := map[string]any{"url": dig(page, "data.0.download_url")}
	res := follow(client, 1, link)
	if rows, err := sheet.Read([]byte(res.Body), "xlsx"); res.Status != 200 || err != nil || len(rows) != 3 {
		t.Errorf("file: %d, %d rows, %v", res.Status, len(rows), err)
	}
	if res := follow(client, 2, link); res.Status != 403 {
		t.Errorf("another person got the file: %d", res.Status)
	}

	run(t, client, "update ptah_exports set expires_at = current_timestamp - interval '1 hour'")
	if res := follow(client, 1, link); res.Status != 410 {
		t.Errorf("an expired file: %d", res.Status)
	}
	client.Command("ptah:export-prune").AssertSuccessful()
	client.AssertDatabaseCount("ptah_exports", 0)
}
