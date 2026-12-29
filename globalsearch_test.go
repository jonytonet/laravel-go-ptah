package ptah_test

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/jonytonet/laravel-go-ptah"
)

func TestGlobalSearch(t *testing.T) {
	find := func(t *testing.T, on bool, closed, path string) (int, any) {
		t.Helper()
		client := newApp(t, ptah.New(func(cfg *ptah.Config) { cfg.Menus.GlobalSearch = on }).Gate(closedScreen(closed)).Screens(
			ptah.NewScreen("orders", "orders").Page("/orders").GlobalSearch(),
			ptah.NewScreen("customers", "customers").Page("/customers"),
			ptah.NewScreen("no-page", "orders").GlobalSearch(),
		))
		configure(t, client, "orders", "", ordersConfig)
		res := client.ActingAs(&user{ID: 1}).WithHeader("Accept", "application/json").Get(path)
		var out any
		if err := json.Unmarshal([]byte(res.Body), &out); err != nil {
			t.Fatalf("%s: %d %s", path, res.Status, res.Body)
		}
		return res.Status, out
	}
	t.Run("finds", func(t *testing.T) {
		status, answer := find(t, true, "", "/ptah/search?q=%20first")
		if status != 200 || dig(answer, "data.0.screen") != "orders" || dig(answer, "data.0.url") != "/orders" || dig(answer, "data.1") != nil {
			t.Fatalf("%d %v", status, answer)
		}
		if id, url := dig(answer, "data.0.items.0.id"), dig(answer, "data.0.items.0.url"); id != 1.0 || url != "/orders?f[id]=1" || dig(answer, "data.0.items.1") != nil {
			t.Errorf("the record: %v", answer)
		}
		if title, _ := dig(answer, "data.0.items.0.title").(string); title == "" {
			t.Error("a record has a title")
		}
	})
	for name, path := range map[string]string{"short": "/ptah/search?q=f", "none": "/ptah/search", "list": "/ptah/search?q[]=first", "nothing": "/ptah/search?q=zzzz"} {
		t.Run(name, func(t *testing.T) {
			if status, answer := find(t, true, "", path); status != 200 || !reflect.DeepEqual(answer, any(map[string]any{"data": []any{}})) {
				t.Errorf("%d %v", status, answer)
			}
		})
	}
	t.Run("closed", func(t *testing.T) {
		if status, answer := find(t, true, "orders", "/ptah/search?q=first"); status != 200 || dig(answer, "data.0") != nil {
			t.Errorf("a person who may not read orders: %d %v", status, answer)
		}
	})
	t.Run("off", func(t *testing.T) {
		if status, _ := find(t, false, "", "/ptah/search?q=first"); status != 404 {
			t.Errorf("off by default: %d", status)
		}
	})
	t.Run("off in the menu", func(t *testing.T) {
		if status, answer := find(t, false, "", "/ptah/api/menu"); status != 200 || dig(answer, "search") != nil {
			t.Errorf("the menu says nothing about it: %d %v", status, dig(answer, "search"))
		}
	})
}
