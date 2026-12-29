package webhooks

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/postgres"
	"go.laravel.com/httpclienttest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/schema"

	"github.com/jonytonet/laravel-go-ptah"
)

type user struct {
	ID       int64
	Name     string
	Password string
}

func (u user) AuthIdentifier() string  { return fmt.Sprint(u.ID) }
func (u user) AuthPassword() string    { return u.Password }
func (user) TableName() string         { return "users" }
func (user) AuthRememberToken() string { return "" }

const secret = "a secret of the shop"

func newApp(t *testing.T, plugin *Plugin, vars map[string]string) *laraveltest.Client {
	t.Helper()
	env := map[string]string{
		"APP_ENV": "testing", "SESSION_DRIVER": "memory", "CACHE_STORE": "memory", "QUEUE_CONNECTION": "sync", "PTAH_LOCALE": "en",
		"PTAH_MODULE_PERMISSIONS": "true", "PTAH_MODULE_COMPANY": "true", "PTAH_MODULE_NOTIFICATIONS": "true",
	}
	for name, value := range vars {
		env[name] = value
	}
	client := laraveltest.New(t, laravel.Options{
		Drivers: []db.Driver{postgres.Driver, mysql.Driver},
		Packages: []laravel.Package{ptah.New().Plugins(plugin).Screens(
			ptah.NewScreen("orders", "orders").Hidden("cost"), ptah.NewScreen("places", "places"))},
		Middleware: func(m *laravel.Middleware, _ *config.Config) { m.Web.Append(auth.Session[user]{}) },
		Migrations: []db.Migration{{Name: "2026_01_01_000000_shop", Run: func(ctx context.Context) error {
			for name, define := range map[string]func(*schema.Blueprint){
				"users": func(table *schema.Blueprint) { table.String("name"); table.String("password").Default("") },
				"orders": func(table *schema.Blueprint) {
					table.String("note")
					table.String("cost").Nullable()
					table.SoftDeletes()
				},
				"places": func(table *schema.Blueprint) { table.String("name"); table.BigInteger("company_id").Nullable() },
			} {
				if err := schema.Create(ctx, name, func(table *schema.Blueprint) { table.ID(); define(table) }); err != nil {
					return err
				}
			}
			return nil
		}}},
	}, laraveltest.Env(env), laraveltest.RefreshDatabase)
	insert := func(table string, rows ...db.Values) {
		if err := db.Table(table).Insert(client.Context(), rows...); err != nil {
			t.Fatal(err)
		}
	}
	insert("users", db.Values{"id": 1, "name": "Ana"}, db.Values{"id": 2, "name": "Bia"})
	insert("ptah_companies", db.Values{"id": 1, "name": "North", "slug": "north", "is_default": true}, db.Values{"id": 2, "name": "South", "slug": "south", "is_default": false})
	insert("ptah_roles", db.Values{"id": 1, "name": "Root", "is_master": true}, db.Values{"id": 2, "name": "Clerk", "is_master": false})
	insert("ptah_user_roles", db.Values{"user_id": 1, "role_id": 1}, db.Values{"user_id": 2, "role_id": 2})
	return client
}

func call(t *testing.T, client *laraveltest.Client, person int64, method, path string, body any) (int, map[string]any) {
	t.Helper()
	as := client.ActingAs(&user{ID: person}).WithHeader("Accept", "application/json")
	path = "/ptah/api/crud/" + path
	var status int
	var text string
	switch method {
	case "GET":
		r := as.Get(path)
		status, text = r.Status, r.Body
	case "PUT":
		r := as.PutJSON(path, body)
		status, text = r.Status, r.Body
	case "DELETE":
		r := as.DeleteJSON(path, body)
		status, text = r.Status, r.Body
	default:
		r := as.PostJSON(path, body)
		status, text = r.Status, r.Body
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("%s %s: %d %.400s", method, path, status, text)
	}
	return status, out
}

func data(pairs ...any) map[string]any {
	fields := map[string]any{}
	for i := 0; i < len(pairs); i += 2 {
		fields[pairs[i].(string)] = pairs[i+1]
	}
	return map[string]any{"data": fields}
}

func addHook(t *testing.T, client *laraveltest.Client, address string, more ...any) {
	t.Helper()
	fields := append([]any{"name", "Shop", "url", address, "secret", secret, "on_created", true, "on_updated", true, "on_deleted", true, "is_active", true}, more...)
	if status, answer := call(t, client, 1, "POST", "ptah-webhooks", data(fields...)); status != 201 {
		t.Fatalf("a webhook: %d %v", status, answer)
	}
}

// firstID is the lowest id of a table: the tests share its sequence.
func firstID(t *testing.T, client *laraveltest.Client, table string) int64 {
	t.Helper()
	id, err := db.Table(table).Min[int64](client.Context(), "id")
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// deliveries are "event status attempts code", oldest first.
func deliveries(t *testing.T, client *laraveltest.Client) string {
	t.Helper()
	type row struct {
		Event, Status string
		Attempts      int
		ResponseCode  *int
	}
	rows, err := db.Table(deliveriesTable).OrderBy("id").Get[row](client.Context())
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range rows {
		code := 0
		if r.ResponseCode != nil {
			code = *r.ResponseCode
		}
		out = append(out, fmt.Sprintf("%s %s %d %d", r.Event, r.Status, r.Attempts, code))
	}
	return strings.Join(out, "; ")
}

func TestDelivery(t *testing.T) {
	client := newApp(t, New(), nil)
	type received struct {
		header http.Header
		body   []byte
	}
	var got []received
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = append(got, received{r.Header, body})
		fmt.Fprint(w, "thanks\x00")
	}))
	defer server.Close()
	addHook(t, client, server.URL, "screens", " orders ,, orders")

	// The secret is encrypted, and never comes back.
	var kept string
	if rows, err := db.Table(hooksTable).Get[webhook](client.Context()); err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	} else if kept = rows[0].Secret; kept == "" || strings.Contains(kept, secret) || *rows[0].Screens != "orders" {
		t.Errorf("stored: %+v", rows[0])
	}
	_, listing := call(t, client, 1, "GET", "ptah-webhooks", nil)
	if text, _ := json.Marshal(listing); strings.Contains(string(text), kept) || strings.Contains(string(text), secret) {
		t.Error("the listing has the secret")
	}

	call(t, client, 1, "POST", "orders", data("note", "new", "cost", "9"))
	order := fmt.Sprint("orders/", firstID(t, client, "orders"))
	call(t, client, 1, "PUT", order, data("note", "changed"))
	call(t, client, 1, "DELETE", order, nil)
	call(t, client, 1, "POST", order+"/restore", nil)
	call(t, client, 1, "POST", "places", data("name", "not asked for"))
	if want := "created sent 1 200; updated sent 1 200; deleted sent 1 200; restored sent 1 200"; deliveries(t, client) != want {
		t.Errorf("deliveries: %s", deliveries(t, client))
	}
	if len(got) != 4 {
		t.Fatalf("%d requests", len(got))
	}
	second := got[1]
	if !Verify(secret, second.header, second.body) || Verify("another", second.header, second.body) || Verify(secret, second.header, append(second.body, ' ')) {
		t.Error("the signature")
	}
	if second.header.Get("X-Ptah-Event") != "updated" || second.header.Get("Content-Type") != "application/json" || second.header.Get("X-Ptah-Delivery") == "" {
		t.Errorf("headers: %v", second.header)
	}
	var body map[string]any
	json.Unmarshal(second.body, &body)
	if body["screen"] != "orders" || "orders/"+fmt.Sprint(body["record_id"]) != order || body["user_id"] != "1" || fmt.Sprint(body["changes"]) != "map[note:[new changed]]" {
		t.Errorf("body: %s", second.body)
	}
	if strings.Contains(string(got[0].body), "cost") {
		t.Error("a hidden column was sent")
	}

	// Editing without a secret keeps it.
	call(t, client, 1, "PUT", fmt.Sprint("ptah-webhooks/", firstID(t, client, hooksTable)), data("name", "Store", "secret", ""))
	if rows, _ := db.Table(hooksTable).Get[webhook](client.Context()); rows[0].Secret != kept {
		t.Error("the secret changed")
	}

	_, listing = call(t, client, 1, "GET", "ptah-webhook-deliveries", nil)
	if text, _ := json.Marshal(listing); !strings.Contains(string(text), `"html":"Store"`) {
		t.Errorf("the listing shows the name of the webhook: %.600s", text)
	}

	// Send again repeats the same body.
	if status, answer := call(t, client, 1, "POST", "ptah-webhook-deliveries/bulk", map[string]any{"action": "send-again", "ids": []int64{firstID(t, client, deliveriesTable) + 1}}); status != 200 {
		t.Fatalf("send again: %d %v", status, answer)
	}
	if len(got) != 5 || string(got[4].body) != string(second.body) {
		t.Errorf("sent again: %d requests", len(got))
	}
}

func TestAttempts(t *testing.T) {
	client := newApp(t, New(), nil)
	httpclienttest.New(client).Respond("shop.test/*", httpclienttest.Status(500).WithBody([]byte("broken")))
	addHook(t, client, "https://shop.test/hook")
	call(t, client, 1, "POST", "orders", data("note", "new"))
	expect := func(want string) {
		t.Helper()
		if got := deliveries(t, client); got != want {
			t.Errorf("deliveries: %s, want %s", got, want)
		}
	}
	expect("created waiting 1 500")
	client.Command("ptah:webhooks-send")
	expect("created waiting 1 500")
	for i, wait := range waits {
		client.Travel(wait + time.Second)
		client.Command("ptah:webhooks-send").AssertSuccessful()
		status := "waiting"
		if i == len(waits)-1 {
			status = "failed"
		}
		expect(fmt.Sprintf("created %s %d 500", status, i+2))
	}
	client.AssertDatabaseHas("ptah_notifications", map[string]any{"user_id": 1, "category": "webhooks", "type": "danger"})
	client.AssertDatabaseMissing("ptah_notifications", map[string]any{"user_id": 2})

	// A process that died while it sent leaves the delivery to the next one.
	run := func(values db.Values) {
		if _, err := db.Table(deliveriesTable).Update(client.Context(), values); err != nil {
			t.Fatal(err)
		}
	}
	run(db.Values{"status": "sending", "attempts": 1})
	client.Command("ptah:webhooks-send")
	expect("created sending 1 500")
	client.Travel(lost + time.Second)
	client.Command("ptah:webhooks-send")
	expect("created waiting 2 500")

	client.Command("ptah:webhooks-prune --days 1").AssertErrorOutputContains("Deleted 0")
	run(db.Values{"status": "failed"})
	client.Travel(31 * 24 * time.Hour)
	client.Command("ptah:webhooks-prune").AssertErrorOutputContains("Deleted 1")
}

func TestWebhookOff(t *testing.T) {
	client := newApp(t, New(), nil)
	httpclienttest.New(client).Respond("shop.test/*", httpclienttest.Status(500))
	addHook(t, client, "https://shop.test/hook")
	call(t, client, 1, "POST", "orders", data("note", "a"))
	call(t, client, 1, "PUT", fmt.Sprint("ptah-webhooks/", firstID(t, client, hooksTable)), data("is_active", false))
	call(t, client, 1, "POST", "orders", data("note", "b"))
	client.Travel(time.Hour)
	client.Command("ptah:webhooks-send")
	if got := deliveries(t, client); got != "created failed 2 0" {
		t.Errorf("deliveries: %s", got)
	}
}

func TestCompanies(t *testing.T) {
	client := newApp(t, New(), nil)
	httpclienttest.New(client).Respond("*", httpclienttest.Status(204))
	addHook(t, client, "https://north.test")
	if _, err := db.Table(hooksTable).Update(client.Context(), db.Values{"company_id": 2}); err != nil {
		t.Fatal(err)
	}
	call(t, client, 1, "POST", "places", data("name", "of North"))
	if got := deliveries(t, client); got != "" {
		t.Errorf("a record of another company was sent: %s", got)
	}
	if _, err := db.Table(hooksTable).Update(client.Context(), db.Values{"company_id": 1}); err != nil {
		t.Fatal(err)
	}
	call(t, client, 1, "POST", "places", data("name", "of North"))
	if got := deliveries(t, client); got != "created sent 1 204" {
		t.Errorf("deliveries: %s", got)
	}
}

func TestScreens(t *testing.T) {
	client := newApp(t, New(), nil)
	for _, screen := range []string{"ptah-webhooks", "ptah-webhook-deliveries"} {
		if status, answer := call(t, client, 1, "GET", screen, nil); status != 200 {
			t.Errorf("%s for a MASTER: %d %v", screen, status, answer)
		}
		if status, _ := call(t, client, 2, "GET", screen, nil); status != 403 {
			t.Errorf("%s for a clerk: %d", screen, status)
		}
	}
	if status, _ := call(t, client, 1, "POST", "ptah-webhook-deliveries", data("event", "x")); status != 403 {
		t.Errorf("nobody writes a delivery: %d", status)
	}
	for _, x := range []struct{ field, value string }{
		{"url", "ftp://shop.test"}, {"url", "https://me:pass@shop.test"}, {"url", ""}, {"screens", "orders, nope"}, {"secret", "short"}, {"secret", ""},
	} {
		body := data("name", "Shop", "url", "https://shop.test", "secret", secret)
		body["data"].(map[string]any)[x.field] = x.value
		status, answer := call(t, client, 1, "POST", "ptah-webhooks", body)
		if errors, _ := answer["errors"].(map[string]any); status != 422 || errors[x.field] == nil {
			t.Errorf("%s = %q: %d %v", x.field, x.value, status, answer)
		}
	}
}

func TestInternalNetwork(t *testing.T) {
	for address, want := range map[string]bool{
		"8.8.8.8": true, "2606:4700::1111": true, "127.0.0.1": false, "10.1.2.3": false, "172.20.0.1": false, "192.168.1.1": false,
		"169.254.169.254": false, "100.64.0.1": false, "0.0.0.0": false, "224.0.0.1": false, "255.255.255.255": false, "::1": false, "::": false,
		"fe80::1": false, "fc00::1": false, "::ffff:10.0.0.1": false, "64:ff9b::a00:1": false, "2002:a00:1::": false, "2001::1": false,
	} {
		if got := isPublic(netip.MustParseAddr(address)); got != want {
			t.Errorf("isPublic(%s) = %v", address, got)
		}
	}
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	get := func(watch *guard, address string) error {
		client := http.Client{Transport: transport(watch)}
		res, err := client.Get(address)
		if err == nil {
			res.Body.Close()
		}
		return err
	}
	if err := get(nil, server.URL); err != nil {
		t.Error(err)
	}
	for _, address := range []string{server.URL, strings.Replace(server.URL, "127.0.0.1", "localhost", 1)} {
		if err := get(&guard{}, address); err == nil || !strings.Contains(err.Error(), errInternal.Error()) {
			t.Errorf("%s: %v", address, err)
		}
	}
}

func TestProductionRefusesTheInternalNetwork(t *testing.T) {
	client := newApp(t, New(Allow("ERP.internal")), map[string]string{"APP_ENV": "production", "APP_URL": "http://example.com"})
	addHook(t, client, "https://localhost:1/hook", "name", "internal")
	addHook(t, client, "http://erp.internal/hook")
	body := data("name", "Shop", "url", "http://shop.test", "secret", secret)
	if status, _ := call(t, client, 1, "POST", "ptah-webhooks", body); status != 422 {
		t.Errorf("http in production: %d", status)
	}
	call(t, client, 1, "POST", "orders", data("note", "new"))
	type row struct{ Response string }
	rows, err := db.Table(deliveriesTable).OrderBy("id").Get[row](client.Context())
	if err != nil || len(rows) != 2 || !strings.HasPrefix(rows[0].Response, "Refused") || !strings.HasPrefix(rows[1].Response, "No answer") {
		t.Errorf("%v %v", rows, err)
	}
}

func TestRedirectsAreNotFollowed(t *testing.T) {
	client := newApp(t, New(), nil)
	asked := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	addHook(t, client, server.URL)
	call(t, client, 1, "POST", "orders", data("note", "new"))
	if got := deliveries(t, client); got != "created waiting 1 307" || asked != 1 {
		t.Errorf("deliveries: %s, %d requests", got, asked)
	}
}
