package ptah_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/httpclienttest"

	"github.com/jonytonet/laravel-go-ptah"
	"github.com/jonytonet/laravel-go-ptah/plugins/br"
)

// spy is a plugin that keeps the events, and refuses the ones refuse names.
type spy struct {
	name     string
	events   []*ptah.RecordEvent
	refuse   string
	inside   bool
	register func(r *ptah.Registry)
}

func (s *spy) Name() string { return s.name }

func (s *spy) Register(r *ptah.Registry) error {
	if s.register != nil {
		s.register(r)
	}
	r.OnRecord(func(ctx context.Context, ev *ptah.RecordEvent) error {
		s.events, s.inside = append(s.events, ev), db.From(ctx).InTransaction()
		if ev.Name == s.refuse {
			return errors.New("no")
		}
		return nil
	})
	return nil
}

// seen are the events since the last call, as "updated 1 note".
func (s *spy) seen() string {
	var out []string
	for _, ev := range s.events {
		var fields []string
		for field := range ev.Changes {
			fields = append(fields, field)
		}
		slices.Sort(fields)
		out = append(out, strings.TrimSpace(ev.Name+" "+ev.ID+" "+strings.Join(fields, ",")))
	}
	s.events = nil
	return strings.Join(out, "; ")
}

func TestRecordEvents(t *testing.T) {
	watcher := &spy{name: "spy"}
	p := ptah.New().Plugins(watcher).Screens(ptah.NewScreen("orders", "orders").Page("/orders").Hidden("secret"))
	client := newApp(t, p)
	configure(t, client, "orders", "", ordersConfig)
	expect := func(what, want string) {
		t.Helper()
		if got := watcher.seen(); got != want {
			t.Errorf("%s: %q, want %q", what, got, want)
		}
	}

	status, answer := call(t, client, "POST", "orders", map[string]any{"data": map[string]any{"status": "open", "note": "new", "total": 5, "paid": false}})
	if status != 201 {
		t.Fatalf("create: %d %v", status, answer)
	}
	created := watcher.events[0]
	if created.Name != "created" || created.Before != nil || created.After["note"] != "new" || created.UserID != "1" || created.Table != "orders" || !watcher.inside {
		t.Errorf("created: %+v", created)
	}
	if _, leaked := created.After["secret"]; leaked {
		t.Error("a hidden column is in the event")
	}
	watcher.events = nil

	call(t, client, "PUT", "orders/1", map[string]any{"data": map[string]any{"note": "changed", "secret": "s"}})
	if ev := watcher.events[0]; ev.Changes["note"] != [2]any{"first", "changed"} {
		t.Errorf("changes: %v", ev.Changes)
	}
	expect("update", "updated 1 note")
	call(t, client, "PUT", "orders/1", map[string]any{"data": map[string]any{"note": "changed"}})
	expect("nothing changed", "")
	call(t, client, "DELETE", "orders/1", nil)
	expect("delete", "deleted 1")
	call(t, client, "POST", "orders/1/restore", nil)
	expect("restore", "restored 1")
	call(t, client, "POST", "orders/bulk", map[string]any{"action": "delete", "ids": []int{2, 3}})
	expect("bulk delete", "deleted 2; deleted 3")
	call(t, client, "POST", "orders/bulk", map[string]any{"action": "restore", "ids": []int{2}, "state": map[string]any{"trashed": true}})
	expect("bulk restore", "restored 2")
	call(t, client, "POST", "orders/bulk", map[string]any{"action": "force-delete", "ids": []int{3}, "state": map[string]any{"trashed": true}})
	expect("bulk force delete", "force_deleted 3")

	// A listener that fails undoes the write.
	watcher.refuse = "updated"
	if status, _ := call(t, client, "PUT", "orders/1", map[string]any{"data": map[string]any{"note": "lost"}}); status != 500 {
		t.Errorf("a refused write: %d", status)
	}
	watcher.refuse = "deleted"
	if status, _ := call(t, client, "DELETE", "orders/1", nil); status != 422 {
		t.Errorf("a refused deletion: %d", status)
	}
	asks(t, client, "select count(*) from orders where id = 1 and note = 'changed' and deleted_at is null", 1)
}

func TestWritesWithoutListenersDoNotChange(t *testing.T) {
	client := newApp(t, orders())
	configure(t, client, "orders", "", ordersConfig)
	var statements []string
	listen := func(sql string) { statements = append(statements, sql) }
	call(t, client, "PUT", "orders/1", map[string]any{"data": map[string]any{"note": "a"}})
	onQuery.Store(&listen)
	defer onQuery.Store(nil)
	call(t, client, "PUT", "orders/1", map[string]any{"data": map[string]any{"note": "b"}})
	whole := 0
	for _, sql := range statements {
		if strings.HasPrefix(sql, "select *") {
			whole++
		}
	}
	if whole != 1 {
		t.Errorf("the record is read once:\n%s", strings.Join(statements, "\n"))
	}
}

func TestPluginNames(t *testing.T) {
	start := func(p *ptah.Ptah) (message string) {
		return fmt.Sprint(ptah.InstallPluginsForTest(p))
	}
	mask := func(name string) func(r *ptah.Registry) {
		return func(r *ptah.Registry) { r.Mask(name, ptah.Mask{Store: "digits"}) }
	}
	for _, x := range []struct {
		p    *ptah.Ptah
		want string
	}{
		{ptah.New().Plugins(&spy{name: "a", register: mask("x")}, &spy{name: "b", register: mask("X")}), `the plugins "a" and "b" both register the mask "x"`},
		{ptah.New().Plugins(&spy{name: "a"}, &spy{name: "a"}), `the plugin "a" is registered twice`},
		{ptah.New().Plugins(&spy{name: "A b"}), `must have only lower case`},
		{ptah.New().Plugins(nil), `a registered plugin is nil`},
		{ptah.New().Plugins(&spy{name: "a", register: func(r *ptah.Registry) { r.FieldType("br.cep", ptah.FieldType{}) }}), `must be a.something`},
		{ptah.New().Mask("x", ptah.Mask{Store: "upper"}).Plugins(&spy{name: "a", register: mask("x")}), "<nil>"},
	} {
		if got := start(x.p); !strings.Contains(got, x.want) {
			t.Errorf("%q, want %q", got, x.want)
		}
	}
}

const peopleConfig = `{"cols": [
	{"colsNomeFisico": "name", "colsTipo": "text"},
	{"colsNomeFisico": "document", "colsNomeLogico": "Zip", "colsTipo": "br.cep", "colsIsFilterable": true, "colsFill": {"street": "name", "number": "city_id", "city": "nope"}}
]}`

func people(plugins ...ptah.Plugin) *ptah.Ptah {
	return ptah.New().Plugins(plugins...).Screens(ptah.NewScreen("customers", "customers").Page("/customers"))
}

func TestFieldTypes(t *testing.T) {
	client := newApp(t, people(br.New()))
	configure(t, client, "customers", "", peopleConfig)
	run(t, client, "insert into customers (id, name) select 1000 + id, name from customers")
	run(t, client, "select setval('customers_id_seq', 2000)")
	fake := httpclienttest.New(client).PreventStrayRequests().
		Respond("brasilapi.com.br/api/cep/v2/01001000", httpclienttest.JSON(map[string]any{"cep": "01001000", "state": "SP", "city": "São Paulo", "neighborhood": "Sé", "street": "Praça da Sé"})).
		Respond("brasilapi.com.br/api/cep/v2/80010000", httpclienttest.Status(500)).
		Respond("viacep.com.br/ws/80010000/json/", httpclienttest.JSON(map[string]any{"logradouro": "Rua XV", "bairro": "Centro", "localidade": "Curitiba", "uf": "PR"})).
		Respond("brasilapi.com.br/api/cep/v2/99999999", httpclienttest.Status(404)).
		Respond("viacep.com.br/ws/99999999/json/", httpclienttest.JSON(map[string]any{"erro": "true"}))
	_ = fake

	_, schema := call(t, client, "GET", "customers/schema", nil)
	field := dig(schema, "form.fields.1")
	if field == nil {
		field = dig(schema, "form.1")
	}
	if dig(field, "type") != "text" || dig(field, "maskPatterns.0") != "00000-000" || dig(field, "readonly") != false {
		t.Errorf("the browser sees a text with a mask: %v", field)
	}
	if _, answer := call(t, client, "GET", "customers/form/triggers", nil); fmt.Sprint(dig(answer, "fields")) != "[document]" {
		t.Errorf("triggers: %v", answer)
	}
	change := func(name any, zip string) any {
		t.Helper()
		status, answer := call(t, client, "POST", "customers/form/change", map[string]any{"field": "document", "data": map[string]any{"name": name, "document": zip}})
		if status != 200 {
			t.Fatalf("%d %v", status, answer)
		}
		return dig(answer, "data.name")
	}
	for _, x := range []struct {
		name, zip string
		want      any
	}{
		{"", "01001-000", "Praça da Sé"},
		{"Praça da Sé", "80010-000", "Rua XV"},
		{"Typed by hand", "01001-000", nil},
		{"", "99999-999", nil},
		{"", "123", nil},
	} {
		if got := change(x.name, x.zip); got != x.want {
			t.Errorf("%q %s: %v, want %v", x.name, x.zip, got, x.want)
		}
	}

	status, answer := call(t, client, "POST", "customers", map[string]any{"data": map[string]any{"name": "Z", "document": "123"}})
	if status != 422 || !strings.Contains(fmt.Sprint(dig(answer, "errors.document")), "Zip must have 8 digits") {
		t.Errorf("an invalid CEP: %d %v", status, answer)
	}
	call(t, client, "POST", "customers", map[string]any{"data": map[string]any{"name": "Z", "document": "01001-000"}})
	asks(t, client, "select count(*) from customers where document = '01001000'", 1)
	if _, page := call(t, client, "GET", "customers?search=01001-000", nil); !strings.Contains(fmt.Sprint(page), "01001-000") {
		t.Errorf("the listing shows it with the mask: %v", page)
	}
	if _, page := call(t, client, "GET", "customers?search=52998224725", nil); !strings.Contains(fmt.Sprint(page), "html:52998224725") {
		t.Errorf("a value that is not valid stays as it is: %v", page)
	}
}

func TestFieldTypeWithoutItsPlugin(t *testing.T) {
	client := newApp(t, people())
	configure(t, client, "customers", "", peopleConfig)
	status, answer := call(t, client, "PUT", "customers/1", map[string]any{"data": map[string]any{"name": "Kept", "document": "x"}})
	if status != 200 {
		t.Fatalf("%d %v", status, answer)
	}
	asks(t, client, "select count(*) from customers where id = 1 and name = 'Kept' and document = '52998224725'", 1)
	out := client.Command("ptah:config:doctor")
	if text := fmt.Sprint(out); !strings.Contains(text, `the type 'br.cep' is of the plugin 'br', which is not installed`) {
		t.Errorf("doctor: %v", text)
	}
}

func TestDefaultConfig(t *testing.T) {
	screen := ptah.NewScreen("orders", "orders").DefaultConfig(map[string]any{
		"displayName": "From the plugin", "permissions": map[string]any{"showDeleteButton": false},
		"cols": []any{map[string]any{"colsNomeFisico": "note", "colsNomeLogico": "Remark"}},
	})
	client := newApp(t, ptah.New().Screens(screen), modules(map[string]string{"PTAH_CONFIG_EDITOR": "true"}))
	run(t, client, "delete from crud_configs where model = 'orders'")
	me := as(t, client, 1)
	const schema, editor = "/ptah/api/crud/orders/schema", "/ptah/api/crud/orders/config"
	me.want(200, "GET", schema, nil, "columns.0.label: Remark", "permissions.canDelete: false")
	opened := me.want(200, "GET", editor, nil)
	if text := fmt.Sprint(opened); !strings.Contains(text, "From the plugin") || !strings.Contains(text, "Remark") {
		t.Errorf("the editor opens the default config: %.400s", text)
	}
	configure(t, client, "orders", "", `{"cols": [{"colsNomeFisico": "note", "colsNomeLogico": "Mine"}]}`)
	me.want(200, "GET", schema, nil, "columns.0.label: Mine", "permissions.canDelete: true")
}
