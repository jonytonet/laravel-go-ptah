package ptah_test

import (
	"strings"
	"testing"

	"go.laravel.com/web"

	"github.com/jonytonet/laravel-go-ptah"
)

type closedScreen string

func (g closedScreen) Allows(_ *web.Request, screen string, _ ptah.Action) (bool, error) {
	return screen != string(g), nil
}

func TestRelationLink(t *testing.T) {
	linked := strings.Replace(ordersConfig, `"colsRelacaoExibe": "name"`, `"colsRelacaoExibe": "name", "colsRelacaoLink": "customers"`, 1)
	cell := func(t *testing.T, closed string) string {
		t.Helper()
		client := newApp(t, ptah.New().Gate(closedScreen(closed)).Screens(ptah.NewScreen("orders", "orders").Page("/orders"), ptah.NewScreen("customers", "customers").Page("/customers")))
		configure(t, client, "orders", "", linked)
		status, answer := call(t, client, "GET", "orders?f[id]=1", nil)
		if status != 200 || dig(answer, "meta.total") != float64(1) || dig(answer, "data.0.id") != float64(1) {
			t.Fatalf("the link opens the record: %d %v", status, dig(answer, "meta"))
		}
		html, _ := dig(answer, "data.0.cells.customer_id.html").(string)
		return html
	}
	t.Run("open", func(t *testing.T) {
		if got := cell(t, ""); !strings.HasPrefix(got, `<a href="/customers?f[id]=1" class="ptah-rel-link"`) {
			t.Errorf("got %s", got)
		}
	})
	t.Run("closed", func(t *testing.T) {
		if got := cell(t, "customers"); got == "" || strings.Contains(got, "<a ") {
			t.Errorf("a person who may not open customers: %s", got)
		}
	})
}
