package ptah_test

import (
	"fmt"
	"testing"

	"go.laravel.com/webtest"

	"github.com/jonytonet/laravel-go-ptah"
)

const formConfig = `{"displayName": "Orders", "displayNameSingular": "Order", "cols": [
	{"colsNomeFisico": "id"},
	{"colsNomeFisico": "customer_id", "colsNomeLogico": "Customer", "colsTipo": "searchdropdown", "colsRelacao": "customer", "colsRelacaoExibe": "name",
		"colsSDModel": "Customer", "colsSDFilters": {"city_id": 1}},
	{"colsNomeFisico": "status", "colsNomeLogico": "Status", "colsTipo": "select", "colsSelect": {"Open": "open", "Paid": "paid"}, "colsRequired": true, "colsDefaultValue": "open"},
	{"colsNomeFisico": "total", "colsNomeLogico": "Total", "colsTipo": "number", "colsValidations": ["min:1"]},
	{"colsNomeFisico": "cents", "colsNomeLogico": "Cents", "colsTipo": "number", "colsOnChange": "merge(data, {'total': value / 100})"},
	{"colsNomeFisico": "paid", "colsNomeLogico": "Paid", "colsTipo": "boolean"},
	{"colsNomeFisico": "due", "colsNomeLogico": "Due", "colsTipo": "date"},
	{"colsNomeFisico": "ordered_at", "colsNomeLogico": "Ordered", "colsTipo": "datetime"},
	{"colsNomeFisico": "code", "colsNomeLogico": "Code", "colsValidations": ["unique:orders,code"]},
	{"colsNomeFisico": "secret", "colsNomeLogico": "Secret", "colsTipo": "password"},
	{"colsNomeFisico": "note", "colsNomeLogico": "Note", "colsTipo": "image", "colsUploadAllowedTypes": "png"}
]}`

func save(data map[string]any) map[string]any { return map[string]any{"data": data} }

func TestTheFormOpens(t *testing.T) {
	client := newApp(t, orders())
	configure(t, client, "orders", "", formConfig)
	_, form := call(t, client, "GET", "orders/create", nil)
	if form["title"] != "New Order" || dig(form, "data.status") != "open" || dig(form, "data.paid") != false {
		t.Errorf("new: %v", form)
	}
	_, form = call(t, client, "GET", "orders/1", nil)
	for path, want := range map[string]any{
		"title": "Edit Order", "data.id": 1.0, "data.total": "10.50", "data.due": "2026-11-01", "data.ordered_at": "2026-11-01T10:00", "data.secret": "",
		"labels.customer_id": "Acme", "previews.note": "http://example.com/storage/first",
	} {
		if got := dig(form, path); got != want {
			t.Errorf("%s: got %v, want %v", path, got, want)
		}
	}
	if _, form = call(t, client, "POST", "orders/1/duplicate", nil); dig(form, "data.id") != nil || dig(form, "data.note") != nil || dig(form, "data.total") != "10.50" {
		t.Errorf("duplicate: %v", form)
	}
	for _, id := range []string{"5", "99", "x"} {
		if status, _ := call(t, client, "GET", "orders/"+id, nil); status != 404 {
			t.Errorf("record %s: %d", id, status)
		}
	}
	_, change := call(t, client, "POST", "orders/form/change", map[string]any{"field": "cents", "id": 1, "data": map[string]any{"cents": 550}})
	if dig(change, "data.total") != 5.5 || len(change["data"].(map[string]any)) != 1 {
		t.Errorf("change: %v", change)
	}
	if status, _ := call(t, client, "POST", "orders/form/change", map[string]any{"field": "nope"}); status != 422 {
		t.Errorf("change of an unknown field: %d", status)
	}
}

func TestARecordIsCreatedAndChanged(t *testing.T) {
	client := newApp(t, orders())
	configure(t, client, "orders", "", formConfig)
	status, answer := call(t, client, "POST", "orders", save(map[string]any{
		"status": "nope", "total": "0,5", "customer_id": 2, "code": "11111111-1111-1111-1111-111111111111", "due": "x",
	}))
	for field, want := range map[string]string{
		"status": "Choose an option from the list.", "customer_id": "Choose an option from the list.", "code": "Code is already in use.",
	} {
		if got := dig(answer, "errors."+field); got != want {
			t.Errorf("%s: got %v, want %s", field, got, want)
		}
	}
	if status != 422 || dig(answer, "errors.total") == nil {
		t.Errorf("invalid: %d %v", status, answer)
	}

	status, answer = call(t, client, "POST", "orders", save(map[string]any{
		"status": "paid", "total": "1.234,56", "customer_id": 3, "due": "02/12/2026", "ordered_at": "2026-12-02T10:30", "secret": "open sesame", "paid": nil, "forged": 1,
	}))
	id := fmt.Sprint(answer["id"])
	if status != 201 || answer["ok"] != true {
		t.Fatalf("create: %d %v", status, answer)
	}
	_, form := call(t, client, "GET", "orders/"+id, nil)
	if dig(form, "data.total") != "1234.56" || dig(form, "data.due") != "2026-12-02" || dig(form, "data.ordered_at") != "2026-12-02T10:30" {
		t.Errorf("created: %v", form)
	}
	client.AssertDatabaseMissing("orders", map[string]any{"secret": "open sesame"})
	client.AssertDatabaseMissing("orders", map[string]any{"id": answer["id"], "secret": nil})

	// An edit keeps what it does not send, and a password left empty.
	status, _ = call(t, client, "PUT", "orders/"+id, save(map[string]any{"status": "open", "secret": "", "due": ""}))
	client.AssertDatabaseHas("orders", map[string]any{"id": answer["id"], "status": "open", "total": "1234.56", "due": nil})
	client.AssertDatabaseMissing("orders", map[string]any{"id": answer["id"], "secret": nil})
	if status != 200 {
		t.Errorf("update: %d", status)
	}
	if status, answer := call(t, client, "PUT", "orders/"+id, save(map[string]any{"due": "x"})); status != 422 || dig(answer, "errors.due") == nil {
		t.Errorf("a date that is not one: %d %v", status, answer)
	}

	_, answer = call(t, client, "DELETE", "orders/"+id, nil)
	if fmt.Sprint(dig(answer, "messages.0.undo")) != id {
		t.Errorf("delete: %v", answer)
	}
	if status, _ := call(t, client, "POST", "orders/"+id+"/restore", nil); status != 200 {
		t.Errorf("restore: %d", status)
	}
}

func TestHooks(t *testing.T) {
	client := newApp(t, ptah.New().Screens(ptah.NewScreen("orders", "orders").Hooks(ptah.Hooks{
		BeforeCreate: func(h *ptah.HookContext, data ptah.Record) error {
			switch data["total"] {
			case "1":
				return ptah.Abort("no ones")
			case "2":
				return ptah.FieldErrors{"total": "no twos", "other": "general"}
			}
			data["note"], data["id"] = "from the hook of "+h.Screen, 77
			return nil
		},
		AfterCreate: func(_ *ptah.HookContext, _, record ptah.Record) (string, error) {
			if record["total"] == "4.00" {
				return "", ptah.Abort("too late")
			}
			return "/orders?new=" + fmt.Sprint(record["total"]), nil
		},
		DeletionBlocked: func(*ptah.HookContext, ptah.Record) (string, error) { return "keep it", nil },
	})))
	configure(t, client, "orders", "", formConfig)
	create := func(total string) (int, map[string]any) {
		return call(t, client, "POST", "orders", save(map[string]any{"status": "open", "total": total}))
	}
	if status, answer := create("1"); status != 422 || dig(answer, "errors._general") != "Operation cancelled: no ones" {
		t.Errorf("abort: %d %v", status, answer)
	}
	if _, answer := create("2"); dig(answer, "errors.total") != "no twos" || dig(answer, "errors._general") != "general" {
		t.Errorf("fields: %v", answer)
	}
	if status, answer := create("3"); status != 201 || answer["redirect"] != "/orders?new=3.00" || answer["id"] == 77.0 {
		t.Errorf("created: %d %v", status, answer)
	}
	client.AssertDatabaseHas("orders", map[string]any{"total": "3.00", "note": "from the hook of orders"})
	if status, _ := create("4"); status != 422 {
		t.Errorf("after: %d", status)
	}
	if status, answer := call(t, client, "DELETE", "orders/1", nil); status != 422 || dig(answer, "messages.0.text") != "keep it" {
		t.Errorf("delete: %d %v", status, answer)
	}
}

func TestUploads(t *testing.T) {
	client := newApp(t, orders())
	disk := client.Disk("public")
	configure(t, client, "orders", "", formConfig)
	png := "\x89PNG\r\n\x1a\n" + "0000000000000000"
	upload := func(path, content string) *webtest.Response {
		return client.ActingAs(&user{ID: 1}).WithHeader("Accept", "application/json").Upload("/ptah/api/crud/"+path,
			map[string][]string{"data": {`{"status": "open"}`}}, webtest.File{Field: "files[note]", Name: "a.png", Content: []byte(content)})
	}
	upload("orders", "<svg></svg>").AssertStatus(422)
	res := upload("orders", png)
	if res.Status != 201 {
		t.Fatalf("upload: %d %s", res.Status, res.Body)
	}
	_, page := call(t, client, "GET", "orders", nil)
	id, first := fmt.Sprint(dig(page, "data.0.id")), fmt.Sprint(dig(page, "data.0.cells.note.value"))
	disk.AssertExists(first)
	upload("orders/"+id, png).AssertStatus(200)
	disk.AssertMissing(first)
}
