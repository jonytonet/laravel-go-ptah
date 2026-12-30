// Package health watches the application: the database, the queue, the schedule,
// the disk, and more.
//
//	ptah.New().Plugins(health.New())
//
// It adds, for a MASTER, a screen with a card for each check and its last 24
// hours, and a card on the dashboard with how many have a problem. The schedule runs the checks every
// five minutes, and the MASTERs are notified once when one goes wrong and once
// when it is back.
//
// The command ptah:health runs them now, and exits with an error when there is
// a problem, for the monitoring of the server.
package health

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	laravel "go.laravel.com"
	"go.laravel.com/console"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/schedule"
	"go.laravel.com/schema"
	"go.laravel.com/web"

	"github.com/jonytonet/laravel-go-ptah"
)

const (
	checksTable  = "ptah_health_checks"
	historyTable = "ptah_health_history"
	eventsTable  = "ptah_health_events"
	messageSize  = 500
	// late is for how long the schedule may be silent, and a job may wait.
	late = 10 * time.Minute
)

// Plugin is the plugin. Create it with [New].
type Plugin struct {
	checks     []check
	skipped    []string
	helps      map[string]string
	portuguese bool
	err        error
}

// check is a thing to look at. Its error is the problem.
type check struct {
	name, label, icon string
	run               func(ctx context.Context) (answer, error)
}

// answer is what a check found: a value for the card, which may be empty, and a
// text that explains it.
type answer struct{ value, text string }

// Option changes a [Plugin].
type Option func(p *Plugin)

var checkName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,59}$`)

// Check adds a check. Its name has lower case letters, digits, - and _, and
// label is what the screen shows. An error is a problem, and its text appears
// on the screen, as does the text of a check that is well. ctx ends after 10
// seconds.
//
//	health.Check("erp", "ERP", func(ctx context.Context) (string, error) {
//		return "Connected.", erp.Ping(ctx)
//	})
func Check(name, label string, run func(ctx context.Context) (string, error)) Option {
	return func(p *Plugin) {
		if !checkName.MatchString(name) || label == "" || run == nil {
			p.err = errors.Join(p.err, fmt.Errorf("health: the check %q needs a name in lower case, a label, and a function", name))
		}
		p.checks = append(p.checks, check{name, label, "bx bx-plug", func(ctx context.Context) (answer, error) {
			text, err := run(ctx)
			return answer{text: text}, err
		}})
	}
}

// Skip turns off checks of the plugin: database, queue, schedule, disk,
// storage, cache, migrations, debug, certificate, and webhooks.
func Skip(names ...string) Option {
	return func(p *Plugin) { p.skipped = append(p.skipped, names...) }
}

// Help is what the detail of a check says to do about its problem. It is for the
// checks of the application, and also replaces the text of one of the plugin.
func Help(name, text string) Option {
	return func(p *Plugin) {
		if p.helps == nil {
			p.helps = map[string]string{}
		}
		p.helps[name] = text
	}
}

// New returns the plugin.
func New(options ...Option) *Plugin {
	p := &Plugin{}
	for _, change := range options {
		change(p)
	}
	return p
}

func (*Plugin) Name() string { return "health" }

// say picks the language of the application.
func (p *Plugin) say(english, portuguese string) string {
	if p.portuguese {
		return portuguese
	}
	return english
}

func (p *Plugin) Register(r *ptah.Registry) error {
	p.portuguese = r.Locale() == "pt_BR"
	known := []string{"schedule"}
	for _, c := range p.own() {
		known = append(known, c.name)
	}
	for _, name := range p.skipped {
		if !slices.Contains(known, name) {
			return fmt.Errorf("health: there is no check %q to skip", name)
		}
	}
	for _, c := range p.checks {
		if slices.Contains(known, c.name) {
			return fmt.Errorf("health: there are two checks named %q", c.name)
		}
		known = append(known, c.name)
	}
	for name := range p.helps {
		if !slices.Contains(known, name) {
			return fmt.Errorf("health: there is no check %q for a help", name)
		}
	}
	if p.err != nil {
		return p.err
	}

	app := r.App()
	app.Services(p)
	app.Migrations(migration, eventsMigration)
	app.Commands(&command{})
	app.Schedule(func(_ context.Context, s *schedule.Schedule) {
		s.Command("ptah:health", "--scheduled").EveryFiveMinutes()
	})
	r.Screens(ptah.NewScreen("ptah-health", checksTable).Page("/ptah-health").Label(p.title()).Icon("bx bx-pulse").
		Gate(administrators{p}).DefaultConfig(p.config()).
		Panel(ptah.Panel{
			Show: p.panel, Detail: p.detail, RunCard: p.runOne,
			Action: p.say("Check now", "Verificar agora"), Run: func(ctx context.Context) error { return p.store(ctx, p.all(ctx)) },
		}))
	r.Widgets(ptah.Widget{
		Label: p.say("Health: problems", "Saúde: problemas"), Link: "/ptah-health", Cache: -1, Gate: administrators{p}, Stat: p.problems,
	})
	return nil
}

func (p *Plugin) title() string { return p.say("Application health", "Saúde da aplicação") }

// administrators opens the screen to who manages the application, and looks at
// the schedule before it does: a schedule that stopped cannot tell.
type administrators struct{ plugin *Plugin }

func (a administrators) Allows(r *web.Request, screen string, action ptah.Action) (bool, error) {
	allowed, err := ptah.CanManageStructure(r)
	if !allowed || err != nil || action != ptah.Read {
		return allowed && action == ptah.Read, err
	}
	return true, a.plugin.silent(r)
}

var migration = db.Migration{Name: "2026_12_29_110000_create_ptah_health_checks_table", Run: func(ctx context.Context) error {
	if exists, err := schema.HasTable(ctx, historyTable); err != nil {
		return err
	} else if !exists {
		if err := schema.Create(ctx, historyTable, func(table *schema.Blueprint) {
			table.ID()
			table.String("name").Length(60)
			table.Timestamp("started_at").Index()
			table.Integer("runs").Default(0)
			table.Integer("problems").Default(0)
			table.Unique("name", "started_at")
		}); err != nil {
			return err
		}
	}
	if exists, err := schema.HasTable(ctx, checksTable); exists || err != nil {
		return err
	}
	return schema.Create(ctx, checksTable, func(table *schema.Blueprint) {
		table.ID()
		table.String("name").Length(60).Unique()
		table.String("label").Length(120)
		table.String("status").Length(20)
		table.String("value").Length(40).Default("")
		table.Text("message").Nullable()
		table.Timestamp("checked_at").Nullable()
		table.Timestamp("changed_at").Nullable()
	})
}}

var eventsMigration = db.Migration{Name: "2026_12_30_100000_create_ptah_health_events_table", Run: func(ctx context.Context) error {
	if exists, err := schema.HasTable(ctx, eventsTable); exists || err != nil {
		return err
	}
	return schema.Create(ctx, eventsTable, func(table *schema.Blueprint) {
		table.ID()
		table.String("name").Length(60)
		table.Timestamp("started_at")
		table.Timestamp("ended_at").Nullable().Index()
		table.Text("message").Nullable()
		table.Text("detail").Nullable()
		table.Unique("name", "started_at")
	})
}}

type object = map[string]any

func (p *Plugin) config() object {
	seen := func(field, label, kind string) object {
		return object{"colsNomeFisico": field, "colsNomeLogico": label, "colsTipo": kind, "colsReadonly": true, "colsIsFilterable": true}
	}
	status := seen("status", "Status", "select")
	status["colsSelect"] = object{"OK": "ok", p.say("Problem", "Problema"): "problem"}
	status["colsRenderer"] = "badge"
	status["colsRendererBadges"] = []any{object{"value": "ok", "color": "green"}, object{"value": "problem", "color": "red"}}
	checked, changed := seen("checked_at", p.say("Checked at", "Verificado em"), "datetime"), seen("changed_at", p.say("Since", "Desde"), "datetime")
	checked["colsRenderer"], changed["colsRenderer"] = "datetime", "datetime"
	return object{
		"displayName": p.title(), "displayNameSingular": p.say("Check", "Verificação"),
		"cols": []any{
			seen("label", p.say("Check", "Verificação"), "text"), status, seen("message", p.say("Message", "Mensagem"), "text"), checked, changed,
		},
		"uiPreferences": object{"defaultSort": "status", "defaultDirection": "DESC"},
		"permissions":   object{"showCreateButton": false, "showEditButton": false, "showDeleteButton": false, "showTrashButton": false},
	}
}

type row struct {
	ID        int64
	Name      string
	Status    string
	CheckedAt *time.Time
}

func (row) TableName() string { return checksTable }

// result is the answer of a check.
type result struct {
	name, label, value, message string
	// detail is the technical error, for the screen.
	detail  string
	problem bool
}

func (r result) status() string {
	if r.problem {
		return "problem"
	}
	return "ok"
}

// problem is an error in words for a person.
type problem string

func (e problem) Error() string { return string(e) }

// look runs a check. An unexpected error of the checks of the plugin goes to
// the log, and one of the application is its message.
func (p *Plugin) look(ctx context.Context, c check, own bool) (out result) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out = result{name: c.name, label: c.label}
	wrong := func(err error) {
		out.problem, out.message = true, safe(err.Error())
		if errors.Is(err, context.DeadlineExceeded) {
			out.message = p.say("It did not finish in 10 seconds.", "Não terminou em 10 segundos.")
			return
		}
		if _, known := errors.AsType[problem](err); own && !known {
			slog.WarnContext(ctx, "ptah: a health check failed", "check", c.name, "error", err)
			out.message = p.say("It could not be checked. The log says why.", "Não foi possível verificar. O motivo está no log.")
			out.detail = firstLine(err.Error())
		}
	}
	defer func() {
		if failure := recover(); failure != nil {
			wrong(fmt.Errorf("panic: %v", failure))
		}
		out.message = clip(out.message)
	}()
	found, err := c.run(ctx)
	if out.value, out.message = found.value, found.text; err != nil {
		wrong(err)
	}
	return out
}

func clip(text string) string {
	text = strings.TrimSpace(strings.ReplaceAll(strings.ToValidUTF8(text, ""), "\x00", ""))
	if utf8.RuneCountInString(text) > messageSize {
		text = string([]rune(text)[:messageSize])
	}
	return text
}

// all runs every check, in the order of the screen.
func (p *Plugin) all(ctx context.Context) []result {
	var out []result
	for _, c := range p.own() {
		if c.run != nil && !slices.Contains(p.skipped, c.name) {
			out = append(out, p.look(ctx, c, true))
		}
	}
	for _, c := range p.checks {
		out = append(out, p.look(ctx, c, false))
	}
	return out
}

func (p *Plugin) scheduleLabel() string { return p.say("Schedule", "Agendador") }

func (p *Plugin) watchesSchedule() bool { return !slices.Contains(p.skipped, "schedule") }

// silent marks a schedule that stopped, or that never ran.
func (p *Plugin) silent(ctx context.Context) error {
	if !p.watchesSchedule() {
		return nil
	}
	now := date.Now(ctx).UTC()
	found, err := db.Table(checksTable).WhereEq("name", "schedule").Get[row](ctx)
	if err != nil {
		return err
	}
	if len(found) == 0 {
		_, err := db.Table(checksTable).InsertOrIgnore(ctx, db.Values{
			"name": "schedule", "label": p.scheduleLabel(), "status": "problem", "changed_at": now,
			"message": p.say("It has not run yet: put schedule:run in the cron of the server.", "Ainda não rodou: coloque o schedule:run no cron do servidor."),
		})
		return err
	}
	if found[0].Status != "ok" || found[0].CheckedAt != nil && now.Sub(*found[0].CheckedAt) <= late {
		return nil
	}
	message := p.say("It has not run for more than 10 minutes.", "Não roda há mais de 10 minutos.")
	changed, err := db.Table(checksTable).WhereEq("name", "schedule").WhereEq("status", "ok").WhereLt("checked_at", now.Add(-late)).
		Update(ctx, db.Values{"status": "problem", "message": message, "changed_at": now})
	if err != nil || changed == 0 {
		return err
	}
	stopped := result{name: "schedule", label: p.scheduleLabel(), message: message, problem: true}
	p.tell(ctx, stopped)
	return p.note(ctx, stopped, now)
}

// problems is the number of the card.
func (p *Plugin) problems(ctx context.Context) (float64, string, error) {
	n, err := db.Table(checksTable).WhereEq("status", "problem").Count(ctx)
	if n > 0 {
		return float64(n), "danger", err
	}
	return 0, "success", err
}

// store keeps the last result of each check, and tells the MASTERs about the
// ones that changed.
func (p *Plugin) store(ctx context.Context, results []result) error {
	now := date.Now(ctx).UTC()
	stored, err := db.Table(checksTable).Get[row](ctx)
	if err != nil {
		return err
	}
	names := []string{"schedule"}
	if !p.watchesSchedule() {
		names = nil
	}
	for _, r := range results {
		if r.name != "schedule" {
			names = append(names, r.name)
		}
		if err := p.keep(ctx, r, stored, now); err != nil {
			return err
		}
	}
	if err := p.remember(ctx, results); err != nil {
		return err
	}
	// The checks that are gone.
	for _, s := range stored {
		if !slices.Contains(names, s.Name) {
			for _, table := range []string{checksTable, eventsTable} {
				if _, err := db.Table(table).WhereEq("name", s.Name).Delete(ctx); err != nil {
					return err
				}
			}
		}
	}
	_, err = db.Table(eventsTable).WhereLt("ended_at", now.AddDate(0, 0, -eventDays)).Delete(ctx)
	return err
}

// keep stores the result of a check.
func (p *Plugin) keep(ctx context.Context, r result, stored []row, now time.Time) error {
	values := db.Values{"label": r.label, "value": r.value, "message": r.message, "checked_at": now}
	i := slices.IndexFunc(stored, func(s row) bool { return s.Name == r.name })
	if i < 0 {
		added, err := db.Table(checksTable).InsertOrIgnore(ctx, db.Values{
			"name": r.name, "label": r.label, "status": r.status(), "value": r.value, "message": r.message, "checked_at": now, "changed_at": now,
		})
		if err != nil {
			return err
		}
		if added > 0 && r.problem {
			p.tell(ctx, r)
		}
		return p.note(ctx, r, now)
	}
	// Of two runs at the same time, only one sees the status change.
	changed, err := db.Table(checksTable).WhereEq("name", r.name).Where("status", "<>", r.status()).Update(ctx, db.Values{"status": r.status(), "changed_at": now})
	if err != nil {
		return err
	}
	if _, err := db.Table(checksTable).WhereEq("name", r.name).Update(ctx, values); err != nil {
		return err
	}
	// The first run of the schedule is not news.
	if changed > 0 && (r.problem || stored[i].CheckedAt != nil) {
		p.tell(ctx, r)
	}
	return p.note(ctx, r, now)
}

func (p *Plugin) tell(ctx context.Context, r result) {
	notice := ptah.Notification{
		Title: r.label + p.say(": back to normal", ": voltou ao normal"), Body: r.message, Type: "success", Category: "health", Icon: "bx bx-pulse",
		URL: "/ptah-health", ActionLabel: p.say("See the health", "Ver a saúde"),
	}
	if r.problem {
		notice.Title, notice.Type = r.label+p.say(": there is a problem", ": há um problema"), "danger"
	}
	if err := ptah.NotifyMasters(ctx, notice); err != nil {
		slog.WarnContext(ctx, "ptah: nobody was told about a health check", "check", r.name, "error", err)
	}
}

type command struct{ scheduled bool }

func (*command) Name() string { return "ptah:health" }
func (*command) Description() string {
	return "Check the application, and exit with an error when there is a problem"
}

func (x *command) Flags(flags *flag.FlagSet) {
	flags.BoolVar(&x.scheduled, "scheduled", false, "Run as the schedule does: note that it is alive, and do not exit with an error")
}

func (x *command) Run(ctx context.Context, c *console.Console) error {
	p := laravel.ServicesOf[*Plugin](ctx)
	results := p.all(ctx)
	if x.scheduled && p.watchesSchedule() {
		results = append(results, result{name: "schedule", label: p.scheduleLabel(), message: p.say("Running.", "Rodando.")})
	}
	err := p.store(ctx, results)
	if err == nil && !x.scheduled && p.watchesSchedule() {
		var alive result
		if alive, err = p.aliveNow(ctx); err == nil {
			results = append(results, alive)
		}
	}
	wrong := 0
	for _, r := range results {
		if r.problem {
			wrong++
			c.Error(r.label + ": " + r.message)
		} else {
			c.Success(r.label + ": " + r.message)
		}
	}
	if err != nil {
		slog.ErrorContext(ctx, "ptah: the results of the health checks were not stored", "error", err)
		c.Error("The results were not stored.")
		return console.Exit(1)
	}
	if wrong > 0 && !x.scheduled {
		return console.Exit(1)
	}
	return nil
}

// aliveNow is what the table says of the schedule.
func (p *Plugin) aliveNow(ctx context.Context) (result, error) {
	if err := p.silent(ctx); err != nil {
		return result{}, err
	}
	message, err := db.Table(checksTable).WhereEq("name", "schedule").Pluck[string](ctx, "message")
	if err != nil || len(message) == 0 {
		return result{}, err
	}
	status, err := db.Table(checksTable).WhereEq("name", "schedule").Pluck[string](ctx, "status")
	return result{name: "schedule", label: p.scheduleLabel(), message: message[0], problem: len(status) == 0 || status[0] != "ok"}, err
}
