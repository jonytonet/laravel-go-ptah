package ptah_test

import (
	"maps"
	"strings"
	"testing"

	"go.laravel.com/db"

	"github.com/jonytonet/laravel-go-ptah"
)

func opened(t *testing.T, answer any) (data, base map[string]any) {
	t.Helper()
	data, _ = dig(answer, "data").(map[string]any)
	base, _ = dig(answer, "base").(map[string]any)
	return data, base
}

func with(data map[string]any, changes map[string]any) map[string]any {
	out := maps.Clone(data)
	maps.Copy(out, changes)
	return out
}

// Two people open the same order; the other one saves first.
func TestConflict(t *testing.T) {
	client := featuresApp(t)
	_, form := call(t, client, "GET", "orders/1", nil)
	data, base := opened(t, form)
	if len(base) != 6 || base["id"] != nil {
		t.Fatalf("the fingerprints of the form: %v", base)
	}
	if status, answer := call(t, client, "PUT", "orders/1", map[string]any{"data": map[string]any{"note": "theirs", "total": 77.5}}); status != 200 {
		t.Fatalf("the other person: %d %v", status, answer)
	}

	// Another field: both stay.
	status, answer := call(t, client, "PUT", "orders/1", map[string]any{"data": with(data, map[string]any{"due": "2026-12-25"}), "base": base})
	if message, _ := dig(answer, "messages.1.text").(string); status != 200 || !strings.Contains(message, "Total, Note") {
		t.Errorf("other fields: %d %v", status, answer)
	}
	client.AssertDatabaseHas("orders", map[string]any{"id": 1, "note": "theirs", "total": 77.5, "due": "2026-12-25"})

	// The same field: nothing is saved, and the answer has what the form asks.
	status, answer = call(t, client, "PUT", "orders/1", map[string]any{"data": with(data, map[string]any{"note": "mine", "due": "2026-12-26"}), "base": base})
	if status != 409 {
		t.Fatalf("the same field: %d %v", status, answer)
	}
	expect(t, "conflict", answer, map[string]any{
		"ok": false, "conflicts.0.field": "due", "conflicts.0.theirs": "25/12/2026", "conflicts.0.mine": "26/12/2026", "conflicts.0.value": "2026-12-25",
		"conflicts.1.field": "note", "conflicts.1.label": "Note", "conflicts.1.theirs": "theirs", "conflicts.1.mine": "mine", "merged.0.field": "total", "merged.0.value": "77.50", "messages.0.level": "info",
	})
	client.AssertDatabaseHas("orders", map[string]any{"id": 1, "note": "theirs"})

	// The person keeps their note, and takes the rest.
	next := maps.Clone(base)
	for _, path := range []string{"conflicts.0", "conflicts.1", "merged.0"} {
		next[dig(answer, path+".field").(string)] = dig(answer, path+".base")
	}
	chosen := with(data, map[string]any{"note": "mine", "due": "2026-12-25", "total": 77.5})
	if status, answer := call(t, client, "PUT", "orders/1", map[string]any{"data": chosen, "base": next}); status != 200 || dig(answer, "messages.1") != nil {
		t.Errorf("after the choice: %d %v", status, answer)
	}
	client.AssertDatabaseHas("orders", map[string]any{"id": 1, "note": "mine", "total": 77.5})

	// A client that sends no base is not checked.
	if status, _ := call(t, client, "PUT", "orders/1", map[string]any{"data": data}); status != 200 {
		t.Errorf("without a base: %d", status)
	}

	if status, answer := call(t, client, "PUT", "orders/999", map[string]any{"data": data, "base": base}); status != 404 || dig(answer, "errors._general") == nil {
		t.Errorf("a record that went away: %d %v", status, answer)
	}
	if status, answer := call(t, client, "PUT", "orders/999", map[string]any{"data": data}); status != 404 || dig(answer, "errors") != nil {
		t.Errorf("a record that is not there: %d %v", status, answer)
	}
}

// Somebody saves while the hooks of this save run.
func TestConflictDuringTheHooks(t *testing.T) {
	late := map[string]any{}
	client := newApp(t, ptah.New().Screens(ptah.NewScreen("orders", "orders").Hooks(ptah.Hooks{
		BeforeUpdate: func(h *ptah.HookContext, data, current ptah.Record) error {
			for column, value := range late {
				if _, err := db.Table("orders").Where("id", "=", 1).Update(h.Request, map[string]any{column: value}); err != nil {
					return err
				}
			}
			return nil
		},
	})))
	configure(t, client, "orders", "", featuresConfig)

	_, form := call(t, client, "GET", "orders/1", nil)
	data, base := opened(t, form)
	late["note"] = "late"
	if status, answer := call(t, client, "PUT", "orders/1", map[string]any{"data": with(data, map[string]any{"total": 5}), "base": base}); status != 200 || dig(answer, "messages.1.text") == nil {
		t.Errorf("another field: %d %v", status, answer)
	}
	client.AssertDatabaseHas("orders", map[string]any{"id": 1, "note": "late", "total": 5})

	_, form = call(t, client, "GET", "orders/1", nil)
	data, base = opened(t, form)
	late["note"] = "later"
	if status, answer := call(t, client, "PUT", "orders/1", map[string]any{"data": with(data, map[string]any{"note": "mine"}), "base": base}); status != 409 {
		t.Errorf("the same field: %d %v", status, answer)
	}
	client.AssertDatabaseHas("orders", map[string]any{"id": 1, "note": "later"})
}

func TestConflictCheckOff(t *testing.T) {
	client := featuresApp(t)
	configure(t, client, "orders", "", strings.Replace(featuresConfig, `"formDraft"`, `"conflictCheck": {"enabled": false}, "formDraft"`, 1))
	if _, form := call(t, client, "GET", "orders/1", nil); dig(form, "base") != nil {
		t.Errorf("the screen turned it off: %v", form)
	}
}

func TestKanbanCardAlreadyMoved(t *testing.T) {
	client := featuresApp(t)
	status, answer := call(t, client, "POST", "orders/1/move", map[string]any{"value": "paid", "from": "done"})
	if message, _ := dig(answer, "messages.0.text").(string); status != 422 || !strings.Contains(message, "already moved") {
		t.Errorf("%d %v", status, answer)
	}
	if status, answer := call(t, client, "POST", "orders/1/move", map[string]any{"value": "paid", "from": "open"}); status != 200 {
		t.Errorf("%d %v", status, answer)
	}
}
