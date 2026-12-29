package ptah_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/postgres"
	"go.laravel.com/inertia"
	"go.laravel.com/laraveltest"
	"go.laravel.com/queue"
	"go.laravel.com/web"
	"go.laravel.com/webtest"

	"github.com/jonytonet/laravel-go-ptah"
)

type user struct {
	ID            int64
	Name          string
	Email         string
	Password      string
	RememberToken *string
}

func (u user) AuthIdentifier() string { return fmt.Sprint(u.ID) }
func (u user) AuthPassword() string   { return u.Password }
func (user) TableName() string        { return "users" }
func (u user) AuthRememberToken() string {
	if u.RememberToken == nil {
		return ""
	}
	return *u.RememberToken
}

// The tables of a small shop: orders belong to customers, who live in cities.
const shop = `
create table users (id bigserial primary key, name text, email varchar(255) unique, password varchar(255) not null default '',
	remember_token varchar(100), created_at timestamp(6), updated_at timestamp(6));
create table cities (id bigserial primary key, name varchar(80) not null);
create table customers (id bigserial primary key, name varchar(80) not null, city_id bigint, document varchar(20));
create table orders (
	id bigserial primary key, customer_id bigint, status varchar(20) not null, total numeric(12,2) not null default 0, cents bigint,
	paid boolean not null default false, due date, ordered_at timestamptz, code uuid, secret text, note text, deleted_at timestamptz);
create table order_items (id bigserial primary key, order_id bigint not null, qty integer not null);`

const rows = `
insert into users (id, name) values (1, 'Ana'), (2, 'Bia');
insert into cities (id, name) values (1, 'Curitiba'), (2, 'Recife');
insert into customers (id, name, city_id, document) values (1, 'Acme', 1, '52998224725'), (2, 'Bravo 100%', 2, null), (3, 'Casa', 1, null);
insert into orders (id, customer_id, status, total, cents, paid, due, ordered_at, code, secret, note, deleted_at) values
	(1, 1, 'open', 10.50, 1050, false, '2026-11-01', '2026-11-01 10:00+00', '11111111-1111-1111-1111-111111111111', 'x', 'first', null),
	(2, 2, 'paid', 200, 20000, true, '2026-11-20', '2026-11-20 23:59:59+00', null, 'y', '', null),
	(3, 1, 'paid', 99.90, 9990, true, '2026-12-05', '2026-12-05 08:30+00', null, 'z', null, null),
	(4, 3, 'late', 1500, 150000, false, null, null, null, null, 'a_b', null),
	(5, 2, 'open', 7, 700, false, '2026-12-05', '2026-12-05 09:00+00', null, null, 'gone', '2026-12-06 00:00+00');
insert into order_items (order_id, qty) values (1, 2), (1, 3), (2, 1);
select setval('users_id_seq', greatest((select last_value from users_id_seq), 1000));
select setval('orders_id_seq', greatest((select last_value from orders_id_seq), 1000));`

const ordersConfig = `{
	"displayName": "Orders", "displayNameSingular": "Order", "configLinkLinha": "/orders/%id%",
	"cols": [
		{"colsNomeFisico": "id", "colsNomeLogico": "ID", "colsIsFilterable": true, "colsTipo": "number"},
		{"colsNomeFisico": "customer_id", "colsNomeLogico": "Customer", "colsTipo": "searchdropdown", "colsIsFilterable": true, "colsRelacao": "customer",
			"colsRelacaoExibe": "name", "colsSDModel": "Customer", "colsSDLabel": "name", "colsSDLabelTwo": "city.name", "colsFilterMultiple": true},
		{"colsNomeFisico": "customer_city", "colsNomeLogico": "City", "colsRelacaoNested": "customer.city.name"},
		{"colsNomeFisico": "status", "colsNomeLogico": "Status", "colsTipo": "select", "colsIsFilterable": true, "colsFilterMultiple": true,
			"colsSelect": {"Open": "open", "Paid": "paid", "Late": "late"}},
		{"colsNomeFisico": "total", "colsNomeLogico": "Total", "colsTipo": "number", "colsIsFilterable": true, "colsRenderer": "money"},
		{"colsNomeFisico": "cents", "colsNomeLogico": "Cents", "colsTipo": "number", "colsIsFilterable": true, "colsRenderer": "money", "colsRendererCents": true},
		{"colsNomeFisico": "paid", "colsNomeLogico": "Paid", "colsTipo": "boolean", "colsIsFilterable": true, "colsRenderer": "boolean"},
		{"colsNomeFisico": "due", "colsNomeLogico": "Due", "colsTipo": "date", "colsIsFilterable": true, "colsRenderer": "date"},
		{"colsNomeFisico": "ordered_at", "colsNomeLogico": "Ordered", "colsTipo": "datetime", "colsIsFilterable": true},
		{"colsNomeFisico": "code", "colsNomeLogico": "Code", "colsIsFilterable": true},
		{"colsNomeFisico": "secret", "colsNomeLogico": "Secret", "colsIsFilterable": true},
		{"colsNomeFisico": "note", "colsNomeLogico": "Note", "colsIsFilterable": true}
	],
	"customFilters": [{"field": "items", "label": "Items", "type": "number", "whereHas": "items", "colRelation": "qty", "aggregate": "sum", "operator": ">="}],
	"totalizadores": {"enabled": true, "columns": [{"field": "cents", "aggregate": "sum"}, {"field": "id", "aggregate": "count"}, {"field": "secret", "aggregate": "max"}]},
	"bulkActions": [{"action": "bill", "method": "App\\Orders@now", "label": "Bill"}]
}`

// onQuery sees the queries, when a test sets it.
var onQuery atomic.Pointer[func(sql string)]

func newApp(t testing.TB, p *ptah.Ptah, with ...laraveltest.Option) *laraveltest.Client {
	t.Helper()
	client := laraveltest.New(t, laravel.Options{
		Drivers:  []db.Driver{postgres.Driver, mysql.Driver},
		Packages: []laravel.Package{p},
		QueryListener: func(_ context.Context, q db.ExecutedQuery) {
			if listen := onQuery.Load(); listen != nil {
				(*listen)(q.SQL)
			}
		},
		Views: fstest.MapFS{"errors/404.html": {Data: []byte(`{{template "ptah::errors.layout" .}}`)}},
		Middleware: func(m *laravel.Middleware, _ *config.Config) {
			m.Web.Append(auth.Session[user]{}, inertia.Middleware{})
		},
		Migrations: []db.Migration{{Name: "2026_01_01_000000_shop", Run: func(ctx context.Context) error {
			for _, statement := range ptah.ForDatabase(ctx, shop) {
				if _, err := db.From(ctx).ExecContext(ctx, statement); err != nil {
					return err
				}
			}
			return queue.CreateTables(ctx)
		}}},
	}, append([]laraveltest.Option{laraveltest.Env(map[string]string{
		"APP_ENV": "testing", "SESSION_DRIVER": "memory", "CACHE_STORE": "memory", "QUEUE_CONNECTION": "sync", "PTAH_LOCALE": "en",
	}), laraveltest.RefreshDatabase, laraveltest.FakeDisk("public", "local")}, with...)...)
	run(t, client, rows)
	configure(t, client, "orders", "", ordersConfig)
	return client
}

// asks compares a number the database answers.
func asks(t testing.TB, client *laraveltest.Client, sql string, want int64) {
	t.Helper()
	var got int64
	for _, statement := range ptah.ForDatabase(client.Context(), sql) {
		if err := db.From(client.Context()).QueryRowContext(client.Context(), statement).Scan(&got); err != nil {
			t.Fatal(err)
		}
	}
	if got != want {
		t.Errorf("%s: %d, want %d", sql, got, want)
	}
}

func run(t testing.TB, client *laraveltest.Client, sql string, args ...any) {
	t.Helper()
	for _, statement := range ptah.ForDatabase(client.Context(), sql) {
		if _, err := db.From(client.Context()).ExecContext(client.Context(), statement, args...); err != nil {
			t.Fatal(err)
		}
		if ptah.EndsTransaction(client.Context(), statement) {
			if _, err := db.From(client.Context()).ExecContext(client.Context(), "start transaction"); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func configure(t testing.TB, client *laraveltest.Client, table, route, config string) {
	t.Helper()
	run(t, client, `insert into crud_configs (model, route, config) values ($1, $2, $3::jsonb)
		on conflict (model, route) do update set config = excluded.config`, table, route, config)
}

func orders() *ptah.Ptah {
	return ptah.New().Screens(ptah.NewScreen("orders", "orders").Page("/orders").Hidden("secret"))
}

// call sends a request as the first user, and decodes the answer.
func call(t testing.TB, client *laraveltest.Client, method, path string, body any) (int, map[string]any) {
	t.Helper()
	as := client.ActingAs(&user{ID: 1}).WithHeader("Accept", "application/json")
	path = "/ptah/api/crud/" + path
	var res *webtest.Response
	switch method {
	case "GET":
		res = as.Get(path)
	case "POST":
		res = as.PostJSON(path, body)
	case "PUT":
		res = as.PutJSON(path, body)
	case "DELETE":
		res = as.DeleteJSON(path, body)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(res.Body), &out); err != nil {
		t.Fatalf("%s %s: %d %s", method, path, res.Status, res.Body)
	}
	return res.Status, out
}

// dig reads data.0.cells and the like.
func dig(v any, path string) any {
	for part := range strings.SplitSeq(path, ".") {
		switch x := v.(type) {
		case map[string]any:
			v = x[part]
		case []any:
			i := 0
			if _, err := fmt.Sscan(part, &i); err != nil || i >= len(x) {
				return nil
			}
			v = x[i]
		default:
			return nil
		}
	}
	return v
}

// ids are the ids of a page, as "3,2,1".
func ids(page map[string]any) string {
	var out []string
	list, _ := page["data"].([]any)
	for _, row := range list {
		out = append(out, fmt.Sprint(dig(row, "id")))
	}
	return strings.Join(out, ",")
}

type denyGate struct{ denied ptah.Action }

func (g denyGate) Allows(_ *web.Request, _ string, action ptah.Action) (bool, error) {
	return action != g.denied, nil
}

func decode(body string) any {
	var out any
	if json.Unmarshal([]byte(body), &out) != nil {
		return map[string]any{}
	}
	return out
}
