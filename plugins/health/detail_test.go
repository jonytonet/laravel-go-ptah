package health

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"go.laravel.com/db"
)

func TestSafe(t *testing.T) {
	for text, want := range map[string]string{
		"dial postgres://ana:s3cret@db:5432/x failed":         "dial postgres://***@db:5432/x failed",
		`login: password=s3cret host=db`:                      "login: password=*** host=db",
		`{"api_key": "s3cret", "id": 7}`:                      `{"api_key": ***, "id": 7}`,
		"GET /x?access_token=s3cret&page=2":                   "GET /x?access_token=***&page=2",
		"Authorization: Basic s3cret==":                       "Authorization: ***",
		"sent with Bearer s3cret.s3cret":                      "sent with Bearer ***",
		"open storage/app/ptah-health.txt: permission denied": "open storage/app/ptah-health.txt: permission denied",
		`column "sales.region" does not exist`:                `column "sales.region" does not exist`,
	} {
		if got := safe(text); got != want {
			t.Errorf("%s: %s", text, got)
		}
	}
	if got := firstLine("\n first \nsecond"); got != "first" {
		t.Errorf("the first line: %q", got)
	}
	if got := firstLine(strings.Repeat("é", 400)); len([]rune(got)) != lineSize {
		t.Errorf("a long line: %d", len([]rune(got)))
	}
}

func TestDetail(t *testing.T) {
	var erp error
	p := New(Skip("disk"), Check("erp", "ERP", func(context.Context) (string, error) { return "Connected.", erp }), Help("erp", "Call the ERP team."))
	client := newApp(t, p, nil)
	ctx := client.Context()
	run := func() {
		t.Helper()
		if err := p.store(ctx, p.all(ctx)); err != nil {
			t.Fatal(err)
		}
	}
	const cards = "/ptah/api/panels/ptah-health/cards/"

	run()
	if _, body := get(t, client, 1, "/ptah/api/panels/ptah-health"); !strings.Contains(body, `"details":true`) {
		t.Errorf("the panel: %s", body)
	}
	status, body := get(t, client, 1, cards+"erp")
	if status != 200 || !strings.Contains(body, `"help":"Call the ERP team."`) || !strings.Contains(body, `"events":[]`) || !strings.Contains(body, `"days":30`) || !strings.Contains(body, `"runs":true`) || !strings.Contains(body, `"text":"Connected."`) {
		t.Errorf("a check that is well: %d %s", status, body)
	}

	// A problem is one event, with the last reason and no password.
	erp = errors.New("refused")
	run()
	erp = errors.New("refused: password=s3cret")
	run()
	events := func() []event {
		t.Helper()
		found, err := db.Table(eventsTable).WhereEq("name", "erp").OrderBy("id").Get[event](ctx)
		if err != nil {
			t.Fatal(err)
		}
		return found
	}
	if found := events(); len(found) != 1 || found[0].EndedAt != nil || text(found[0].Message) != "refused: password=***" {
		t.Errorf("a problem: %+v", found)
	}
	if _, body = get(t, client, 1, cards+"erp"); strings.Contains(body, "s3cret") || !strings.Contains(body, `"to":null`) || !strings.Contains(body, `"text":"refused: password=***"`) {
		t.Errorf("a check with a problem: %s", body)
	}

	// The button of the detail runs only that check, and ends the event.
	erp = nil
	if r := client.ActingAs(&user{ID: 1}).WithHeader("Accept", "application/json").PostJSON(cards+"erp/run", nil); r.Status != 200 || !strings.Contains(r.Body, `"tone":"success"`) || strings.Contains(r.Body, `"to":null`) {
		t.Errorf("run one: %d %s", r.Status, r.Body)
	}
	if found := events(); len(found) != 1 || found[0].EndedAt == nil || state(t, client, "database") != "ok" {
		t.Errorf("after one ran: %+v", found)
	}

	// It opens again, also in the same second, and the old ones go away.
	erp = errors.New("again")
	run()
	if found := events(); found[len(found)-1].EndedAt != nil || text(found[len(found)-1].Message) != "again" {
		t.Errorf("a second problem: %+v", found)
	}
	old := time.Now().UTC().AddDate(0, 0, -31)
	if err := db.Table(eventsTable).Insert(ctx, db.Values{"name": "erp", "started_at": old, "ended_at": old.Add(time.Hour), "message": "old"}); err != nil {
		t.Fatal(err)
	}
	run()
	for _, e := range events() {
		if text(e.Message) == "old" {
			t.Error("an event of 31 days ago is still there")
		}
	}

	// Who may not read the screen does not read a card, and there is nothing else to open.
	for path, want := range map[string]int{cards + "erp": 403, cards + "erp/run": 403} {
		got := client.ActingAs(&user{ID: 2}).WithHeader("Accept", "application/json").Get(path).Status
		if strings.HasSuffix(path, "run") {
			got = client.ActingAs(&user{ID: 2}).PostJSON(path, nil).Status
		}
		if got != want {
			t.Errorf("a clerk, %s: %d", path, got)
		}
	}
	if status, _ = get(t, client, 1, cards+"other"); status != 404 {
		t.Errorf("a card that does not exist: %d", status)
	}
	// The schedule cannot run from the screen.
	if _, body = get(t, client, 1, cards+"schedule"); !strings.Contains(body, `"runs":false`) {
		t.Errorf("the schedule: %s", body)
	}
	if got := client.ActingAs(&user{ID: 1}).PostJSON(cards+"schedule/run", nil).Status; got != 404 {
		t.Errorf("run the schedule: %d", got)
	}

	// A check that is gone takes its events with it.
	p.checks = nil
	run()
	if found := events(); len(found) != 0 {
		t.Errorf("the events of a check that is gone: %+v", found)
	}
}

func TestFailures(t *testing.T) {
	p := New(Skip("disk"))
	client := newApp(t, p, nil)
	ctx, now := client.Context(), time.Now().UTC()
	for _, job := range []db.Values{
		{"job_id": "a", "payload": `{"job":"SendInvoice"}`, "error": "smtp://ana:s3cret@mail refused\nstack", "failed_at": now.Add(-time.Hour)},
		{"job_id": "b", "payload": "?", "error": "x", "failed_at": now.Add(-2 * time.Hour)},
		{"job_id": "c", "payload": `{"job":"Old"}`, "error": "x", "failed_at": now.Add(-25 * time.Hour)},
	} {
		job["connection"], job["queue"] = "database", "mail"
		if err := db.Table("failed_jobs").Insert(ctx, job); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.store(ctx, p.all(ctx)); err != nil {
		t.Fatal(err)
	}
	found, err := p.detail(ctx, "queue")
	if err != nil || len(found.Lists) != 1 || len(found.Lists[0].Items) != 2 {
		t.Fatalf("the jobs: %+v %v", found, err)
	}
	if items := found.Lists[0].Items; items[0].Title != "mail" || items[1].Title != "SendInvoice" || items[1].Detail != "smtp://***@mail refused" {
		t.Errorf("the jobs: %+v", items)
	}
	if found, err = p.detail(ctx, "webhooks"); err != nil || len(found.Lists) != 0 {
		t.Errorf("without the plugin of webhooks: %+v %v", found, err)
	}
}
