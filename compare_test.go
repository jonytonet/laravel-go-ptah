package ptah_test

import (
	"strings"
	"testing"

	"github.com/jonytonet/laravel-go-ptah"
)

func TestCompareRecords(t *testing.T) {
	client := newApp(t, orders())
	with := func(extra string) {
		configure(t, client, "orders", "", strings.Replace(ordersConfig, `"bulkActions"`, extra+`"bulkActions"`, 1))
	}
	compare := func(ids any, state map[string]any) (int, any) {
		t.Helper()
		return call(t, client, "POST", "orders/compare", map[string]any{"ids": ids, "state": state})
	}
	schema := func() any { _, answer := call(t, client, "GET", "orders/schema", nil); return answer }

	with("")
	if status, _ := compare([]int{1, 2}, nil); status != 403 || dig(schema(), "features.compare") != nil {
		t.Errorf("off by default: %d", status)
	}
	with(`"compare": {"enabled": true}, "groupBy": "status", `)
	if status, _ := compare([]int{1, 2}, nil); status != 403 {
		t.Errorf("with groupBy a row is not a record: %d", status)
	}

	with(`"compare": {"enabled": true}, `)
	if dig(schema(), "features.compare") != true || dig(schema(), "selectable") != true {
		t.Error("the schema offers it")
	}
	status, answer := compare([]any{2, "1", 2, "x"}, nil)
	if status != 200 || dig(answer, "records.0.id") != 2.0 || dig(answer, "records.1.id") != 1.0 || dig(answer, "records.2") != nil {
		t.Fatalf("the order of the ids, once each: %d %v", status, dig(answer, "records"))
	}
	found := map[string]bool{}
	for _, field := range dig(answer, "fields").([]any) {
		cells := dig(field, "cells").([]any)
		if len(cells) != 2 || (cells[0] == cells[1]) != dig(field, "same") {
			t.Errorf("same says whether the cells are equal: %v", field)
		}
		found[dig(field, "field").(string)] = true
	}
	if !found["status"] || found["secret"] {
		t.Errorf("fields: %v", found)
	}
	for _, ids := range []any{nil, "x", []int{1}, []int{1, 1}, []int{1, 999}, []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11}} {
		if status, answer := compare(ids, nil); status != 422 || !strings.Contains(dig(answer, "message").(string), "2") {
			t.Errorf("%v: %d %v", ids, status, answer)
		}
	}
	if status, _ := compare([]int{1, 2}, map[string]any{"search": "first"}); status != 422 {
		t.Errorf("only records of the listing: %d", status)
	}
}

func TestCompareInTheEditor(t *testing.T) {
	client := newApp(t, ptah.New(func(cfg *ptah.Config) { cfg.ConfigEditor = true }).Screens(ptah.NewScreen("orders", "orders").Page("/orders")))
	configure(t, client, "orders", "", ordersConfig)
	for _, on := range []bool{true, false} {
		if status, answer := call(t, client, "PUT", "orders/config", map[string]any{"document": map[string]any{"settings": map[string]any{"featureCompare": on}}}); status != 200 {
			t.Fatal(status, answer)
		}
		_, schema := call(t, client, "GET", "orders/schema", nil)
		if got := dig(schema, "features.compare") == true; got != on {
			t.Errorf("compare: got %v, want %v", got, on)
		}
	}
}
