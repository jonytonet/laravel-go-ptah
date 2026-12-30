package health

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/console"
	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/postgres"
	"go.laravel.com/laraveltest"
	"go.laravel.com/queue"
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

func newApp(t *testing.T, plugin *Plugin, vars map[string]string) *laraveltest.Client {
	t.Helper()
	env := map[string]string{
		"APP_ENV": "testing", "APP_URL": "http://localhost", "SESSION_DRIVER": "memory", "CACHE_STORE": "memory", "QUEUE_CONNECTION": "database", "PTAH_LOCALE": "en",
		"PTAH_MODULE_PERMISSIONS": "true", "PTAH_MODULE_COMPANY": "true", "PTAH_MODULE_NOTIFICATIONS": "true",
	}
	for name, value := range vars {
		env[name] = value
	}
	client := laraveltest.New(t, laravel.Options{
		Drivers:    []db.Driver{postgres.Driver, mysql.Driver},
		Packages:   []laravel.Package{ptah.New().Plugins(plugin)},
		Middleware: func(m *laravel.Middleware, _ *config.Config) { m.Web.Append(auth.Session[user]{}) },
		Migrations: []db.Migration{{Name: "2026_01_01_000000_app", Run: func(ctx context.Context) error {
			if err := schema.Create(ctx, "users", func(table *schema.Blueprint) {
				table.ID()
				table.String("name")
				table.String("password").Default("")
			}); err != nil {
				return err
			}
			return queue.CreateTables(ctx)
		}}},
	}, laraveltest.Env(env), laraveltest.RefreshDatabase, laraveltest.FakeDisk("local"))
	for _, seed := range []struct {
		table string
		rows  []db.Values
	}{
		{"users", []db.Values{{"id": 1, "name": "Ana"}, {"id": 2, "name": "Bia"}}},
		{"ptah_companies", []db.Values{{"id": 1, "name": "North", "slug": "north", "is_default": true}}},
		{"ptah_roles", []db.Values{{"id": 1, "name": "Root", "is_master": true}, {"id": 2, "name": "Clerk", "is_master": false}}},
		{"ptah_user_roles", []db.Values{{"user_id": 1, "role_id": 1}, {"user_id": 2, "role_id": 2}}},
	} {
		if err := db.Table(seed.table).Insert(client.Context(), seed.rows...); err != nil {
			t.Fatal(err)
		}
	}
	return client
}

func get(t *testing.T, client *laraveltest.Client, person int64, path string) (int, string) {
	t.Helper()
	r := client.ActingAs(&user{ID: person}).WithHeader("Accept", "application/json").Get(path)
	return r.Status, r.Body
}

func state(t *testing.T, client *laraveltest.Client, name string) string {
	t.Helper()
	status, err := db.Table(checksTable).WhereEq("name", name).Pluck[string](client.Context(), "status")
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(status, ",")
}

func notices(t *testing.T, client *laraveltest.Client) string {
	t.Helper()
	titles, err := db.Table("ptah_notifications").WhereEq("user_id", 1).OrderBy("id").Pluck[string](client.Context(), "title")
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(titles, "|")
}

// runCommand runs the command, and returns what it prints and its error.
func runCommand(t *testing.T, client *laraveltest.Client, p *Plugin, scheduled bool) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := (&command{scheduled}).Run(client.Context(), console.New(strings.NewReader(""), &out, &out))
	return out.String(), err
}

func TestHealth(t *testing.T) {
	var erp error
	p := New(Skip("disk"), Check("erp", "ERP", func(context.Context) (string, error) { return "Connected.", erp }))
	client := newApp(t, p, nil)

	// Nobody ran anything: the schedule is the only problem, and no news.
	status, body := get(t, client, 1, "/ptah/api/dashboard")
	if status != 200 || !strings.Contains(body, `"label":"Health: problems"`) || !strings.Contains(body, `"raw":1`) || !strings.Contains(body, `"color":"danger"`) {
		t.Fatalf("the card before the first run: %d %s", status, body)
	}
	if status, body = get(t, client, 1, "/ptah/api/crud/ptah-health"); status != 200 || !strings.Contains(body, "It has not run yet") {
		t.Fatalf("the screen before the first run: %d %s", status, body)
	}

	// The schedule runs, and everything is well.
	out, err := runCommand(t, client, p, true)
	if err != nil || strings.Contains(out, "problem") || !strings.Contains(out, "ERP: Connected.") || !strings.Contains(out, "Schedule: Running.") {
		t.Fatalf("a scheduled run: %v\n%s", err, out)
	}
	for _, name := range []string{"database", "queue", "storage", "cache", "migrations", "debug", "certificate", "webhooks", "erp", "schedule"} {
		if got := state(t, client, name); got != "ok" {
			t.Errorf("%s is %q\n%s", name, got, out)
		}
	}
	if got := notices(t, client); got != "" {
		t.Errorf("no news: %q", got)
	}
	if _, body = get(t, client, 1, "/ptah/api/dashboard"); !strings.Contains(body, `"raw":0`) || !strings.Contains(body, `"color":"success"`) {
		t.Errorf("the card without problems: %s", body)
	}
	if out, err = runCommand(t, client, p, false); err != nil {
		t.Errorf("the command, all well: %v\n%s", err, out)
	}

	// A check goes wrong: one notice, however many runs, and one when it is back.
	erp = errors.New("connection refused")
	for range 2 {
		if out, err = runCommand(t, client, p, true); err != nil || !strings.Contains(out, "ERP: connection refused") {
			t.Errorf("a scheduled run never fails: %v\n%s", err, out)
		}
	}
	var exit *console.ExitError
	if _, err = runCommand(t, client, p, false); !errors.As(err, &exit) || exit.Code != 1 {
		t.Errorf("the command with a problem: %v", err)
	}
	erp = nil
	if _, err = runCommand(t, client, p, false); err != nil {
		t.Errorf("the command, back to normal: %v", err)
	}
	if got := notices(t, client); got != "ERP: there is a problem|ERP: back to normal" {
		t.Errorf("notices: %q", got)
	}

	// The panel: the card of each check, in order, and its last 24 hours.
	if _, body = get(t, client, 1, "/ptah/api/panels/ptah-health"); !strings.Contains(body, `"title":"Everything is working"`) || strings.Count(body, `"key"`) != 10 {
		t.Errorf("the panel: %s", body)
	}
	if first, last := strings.Index(body, `"database"`), strings.Index(body, `"schedule"`); first < 0 || last < first || !strings.Contains(body, "with a problem") {
		t.Errorf("the cards and the history: %s", body)
	}
	remembered := func() string {
		// The runs may fall in two periods.
		lines, err := db.Table(historyTable).WhereEq("name", "erp").Get[past](client.Context())
		if err != nil {
			t.Fatal(err)
		}
		var sum past
		for _, l := range lines {
			sum.Runs, sum.Problems = sum.Runs+l.Runs, sum.Problems+l.Problems
		}
		return fmt.Sprint(sum.Runs, sum.Problems)
	}
	if got := remembered(); got != "6 3" {
		t.Errorf("the history: %s", got)
	}
	erp = errors.New("connection refused")
	r := client.ActingAs(&user{ID: 1}).WithHeader("Accept", "application/json").PostJSON("/ptah/api/panels/ptah-health/run", nil)
	if r.Status != 200 || !strings.Contains(r.Body, `"title":"1 problem"`) || !strings.Contains(r.Body, `"value":"Problem"`) || remembered() != "7 4" {
		t.Errorf("a run of the panel: %d %s", r.Status, r.Body)
	}
	erp = nil
	if _, err = runCommand(t, client, p, false); err != nil {
		t.Error(err)
	}
	for _, status := range []int{
		client.ActingAs(&user{ID: 2}).PostJSON("/ptah/api/panels/ptah-health/run", nil).Status,
		client.ActingAs(&user{ID: 2}).WithHeader("Accept", "application/json").Get("/ptah/api/panels/ptah-health").Status,
	} {
		if status != 403 {
			t.Errorf("a clerk and the panel: %d", status)
		}
	}
	if status, _ = get(t, client, 1, "/ptah/api/panels/ptah-other"); status != 404 {
		t.Errorf("a panel that does not exist: %d", status)
	}
	// What is older than the screen shows goes away with the next run.
	if err := db.Table(historyTable).Insert(client.Context(), db.Values{"name": "database", "started_at": time.Now().UTC().Add(-26 * time.Hour), "runs": 1}); err != nil {
		t.Fatal(err)
	}
	if _, err = runCommand(t, client, p, true); err != nil {
		t.Error(err)
	}
	if n, err := db.Table(historyTable).WhereLt("started_at", time.Now().UTC().Add(-25*time.Hour)).Count(client.Context()); err != nil || n != 0 {
		t.Errorf("old history: %d %v", n, err)
	}

	// The schedule stops: the screen says so when it opens, once.
	old := time.Now().UTC().Add(-11 * time.Minute)
	if _, err := db.Table(checksTable).WhereEq("name", "schedule").Update(client.Context(), db.Values{"checked_at": old}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, body = get(t, client, 1, "/ptah/api/crud/ptah-health"); !strings.Contains(body, "It has not run for more than 10 minutes.") {
			t.Errorf("a schedule that stopped: %s", body)
		}
	}
	if out, err = runCommand(t, client, p, false); err == nil || !strings.Contains(out, "Schedule: It has not run") {
		t.Errorf("the command does not bring the schedule back: %v\n%s", err, out)
	}
	if got := notices(t, client); !strings.HasSuffix(got, "|Schedule: there is a problem") || strings.Count(got, "|") != 4 {
		t.Errorf("notices: %q", got)
	}

	// Only a MASTER, and nobody writes.
	if status, body = get(t, client, 2, "/ptah/api/crud/ptah-health"); status != 403 {
		t.Errorf("a clerk opens the screen: %d %s", status, body)
	}
	if _, body = get(t, client, 2, "/ptah/api/dashboard"); strings.Contains(body, "Health") {
		t.Errorf("a clerk sees the card: %s", body)
	}
	for _, r := range []int{
		client.ActingAs(&user{ID: 1}).PostJSON("/ptah/api/crud/ptah-health", map[string]any{"data": map[string]any{"label": "x"}}).Status,
		client.ActingAs(&user{ID: 1}).DeleteJSON("/ptah/api/crud/ptah-health/1", nil).Status,
	} {
		if r != 403 {
			t.Errorf("a write: %d", r)
		}
	}

	// A check that is gone leaves the screen.
	if err := (&Plugin{checks: nil}).store(client.Context(), nil); err != nil || state(t, client, "erp") != "" || state(t, client, "schedule") == "" {
		t.Errorf("a check that is gone: %v", err)
	}
}

func TestQueueAndWebhooks(t *testing.T) {
	p := New()
	client := newApp(t, p, nil)
	ctx, now := client.Context(), time.Now().UTC()
	job := func(available time.Time) {
		if err := db.Table("jobs").Insert(ctx, db.Values{"queue": "mail", "payload": "{}", "attempts": 0, "available_at": available, "created_at": now.Add(-time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	job(now) // delayed: sent an hour ago, for now
	if text, err := p.queue(ctx); err != nil || text != (answer{"0", "No job is late."}) {
		t.Errorf("a delayed job: %v %v", text, err)
	}
	job(now.Add(-11 * time.Minute))
	fail := func(id string, at time.Time) {
		if err := db.Table("failed_jobs").Insert(ctx, db.Values{"job_id": id, "connection": "database", "queue": "mail", "payload": "{}", "error": "x", "failed_at": at}); err != nil {
			t.Fatal(err)
		}
	}
	fail("a", now.Add(-25*time.Hour))
	if _, err := p.queue(ctx); fmt.Sprint(err) != "1 waiting for more than 10 minutes: is the worker on?" {
		t.Errorf("a late job: %v", err)
	}
	fail("b", now.Add(-time.Hour))
	if _, err := p.queue(ctx); fmt.Sprint(err) != "1 waiting for more than 10 minutes: is the worker on? 1 failed in the last 24 hours." {
		t.Errorf("a failed job: %v", err)
	}
}

func TestDebugAndDatabaseDown(t *testing.T) {
	p := New()
	client := newApp(t, p, map[string]string{"APP_ENV": "production", "APP_DEBUG": "true", "APP_KEY": "base64:MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTIzNDU2Nzg5MDE="})
	if _, err := p.debug(client.Context()); err == nil || !strings.Contains(err.Error(), "APP_DEBUG") {
		t.Errorf("debug in production: %v", err)
	}
	// What is unexpected goes to the log, not to the screen.
	r := p.look(client.Context(), check{"x", "X", "", func(context.Context) (answer, error) { return answer{}, errors.New("password=secret") }}, true)
	if !r.problem || strings.Contains(r.message, "secret") {
		t.Errorf("an unexpected error: %+v", r)
	}
	if r = p.look(client.Context(), check{"x", "X", "", func(context.Context) (answer, error) { panic("boom") }}, false); !r.problem || r.message != "panic: boom" {
		t.Errorf("a panic: %+v", r)
	}
}

func TestTexts(t *testing.T) {
	p, now := New(), time.Now()
	for _, c := range []struct {
		free, total uint64
		want        string
		wrong       bool
	}{{50 << 30, 100 << 30, "50 GB free, 50% of the disk.", false}, {9 << 30, 100 << 30, "9 GB free, 9% of the disk.", true}, {10 << 30, 100 << 30, "10 GB free, 10% of the disk.", false}} {
		text, err := p.room(c.free, c.total)
		if (err != nil) != c.wrong || text.text+textOf(err) != c.want {
			t.Errorf("%d of %d: %v %v", c.free, c.total, text, err)
		}
	}
	if text, err := p.expires(now.Add(15*24*time.Hour+time.Minute), now); err != nil || text != (answer{"15 days", "It expires in 15 days."}) {
		t.Errorf("15 days: %v %v", text, err)
	}
	if _, err := p.expires(now.Add(15*24*time.Hour-time.Minute), now); textOf(err) != "It expires in 14 days." {
		t.Errorf("14 days: %v", err)
	}
	if _, err := p.pending([]string{"a", "b", "c", "d"}); textOf(err) != "4 to run: a, b, c..." {
		t.Errorf("pending: %v", err)
	}
	for want, runs := range map[string][2]int{"success 1 check": {1, 0}, "warn 6 checks, 2 with a problem": {6, 2}, "danger 6 checks, 6 with a problem": {6, 6}} {
		if tone, text := p.period(runs[0], runs[1]); tone+" "+text != want {
			t.Errorf("a period: %s %s, want %s", tone, text, want)
		}
	}
	bars := p.history("x", []past{{Name: "y", StartedAt: now.UTC().Truncate(period), Runs: 1}}, now.UTC())
	if len(bars) != marks || bars[marks-1].Tone != ptah.ToneNone || now.Sub(bars[0].From) < 24*time.Hour || now.Before(bars[marks-1].From) || !now.Before(bars[marks-1].To) {
		t.Errorf("the bars: %+v", bars)
	}
	if free, total, err := space(t.TempDir()); err != nil || free == 0 || total < free {
		t.Errorf("the disk: %d %d %v", free, total, err)
	}
}

func textOf(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestMistakes(t *testing.T) {
	run := func(context.Context) (string, error) { return "", nil }
	for want, p := range map[string]*Plugin{
		`there is no check "disc" to skip`:      New(Skip("disc")),
		`no check "disc" for a help`:            New(Help("disc", "x")),
		`there are two checks named "queue"`:    New(Check("queue", "Queue", run)),
		`the check "My ERP" needs a name`:       New(Check("My ERP", "ERP", run)),
		`the check "erp" needs a name in lower`: New(Check("erp", "ERP", nil)),
	} {
		_, err := laravel.New(laravel.Options{Packages: []laravel.Package{ptah.New().Plugins(p)}})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q: %v", want, err)
		}
	}
	if _, err := json.Marshal(New().config()); err != nil {
		t.Error(err)
	}
}
