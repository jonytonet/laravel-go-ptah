package health

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.laravel.com/config"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/schema"

	"github.com/jonytonet/laravel-go-ptah"
)

const (
	// eventDays is for how long a problem that is over stays in the detail.
	eventDays = 30
	// listed is how many events, and how many failures, the detail shows.
	listed   = 20
	lineSize = 300
	hidden   = "${1}***"
)

// What an error may carry and nobody should read, not even on this screen.
var (
	userOfURL  = regexp.MustCompile(`(://)[^\s/]*@`)
	authorizes = regexp.MustCompile(`(?i)(authorization["']?\s*[:=]\s*).+`)
	bearer     = regexp.MustCompile(`(?i)(\bbearer\s+)\S+`)
	secrets    = regexp.MustCompile(`(?i)([\w-]*(?:password|passwd|pwd|passphrase|secret|token|api[_-]?key|access[_-]?key|private[_-]?key|credential)[\w-]*["']?\s*[:=]\s*)(?:"[^"]*"|'[^']*'|[^\s,;&)}]+)`)
)

// safe hides passwords and tokens in the text of an error.
func safe(text string) string {
	text = userOfURL.ReplaceAllString(text, hidden+"@")
	for _, pattern := range []*regexp.Regexp{authorizes, bearer, secrets} {
		text = pattern.ReplaceAllString(text, hidden)
	}
	return text
}

// firstLine is the start of an error, without secrets.
func firstLine(text string) string {
	line, _, _ := strings.Cut(clip(text), "\n")
	letters := []rune(safe(strings.TrimSpace(line)))
	return string(letters[:min(len(letters), lineSize)])
}

type event struct {
	StartedAt       time.Time
	EndedAt         *time.Time
	Message, Detail *string
}

func (event) TableName() string { return eventsTable }

// note keeps the problems of a check, with the start, the end, and the last
// reason of each.
func (p *Plugin) note(ctx context.Context, r result, now time.Time) error {
	open := func() *db.Query { return db.Table(eventsTable).WhereEq("name", r.name).WhereNull("ended_at") }
	if !r.problem {
		_, err := open().Update(ctx, db.Values{"ended_at": now})
		return err
	}
	reason := db.Values{"message": r.message, "detail": r.detail}
	if n, err := open().Count(ctx); err != nil {
		return err
	} else if n > 0 {
		_, err := open().Update(ctx, reason)
		return err
	}
	since, err := db.Table(checksTable).WhereEq("name", r.name).Get[stored](ctx)
	if err != nil || len(since) == 0 {
		return err
	}
	started := now
	if since[0].ChangedAt != nil {
		started = *since[0].ChangedAt
	}
	added, err := db.Table(eventsTable).InsertOrIgnore(ctx, db.Values{"name": r.name, "started_at": started, "message": r.message, "detail": r.detail})
	if err != nil || added > 0 {
		return err
	}
	// It was over for less than a second, or another run was first.
	reason["ended_at"] = nil
	_, err = db.Table(eventsTable).WhereEq("name", r.name).WhereEq("started_at", started).Update(ctx, reason)
	return err
}

// find returns a check that runs, by its name.
func (p *Plugin) find(name string) (check, bool, bool) {
	own := p.own()
	if i := slices.IndexFunc(own, func(c check) bool { return c.name == name }); i >= 0 && !slices.Contains(p.skipped, name) {
		return own[i], true, true
	}
	if i := slices.IndexFunc(p.checks, func(c check) bool { return c.name == name }); i >= 0 {
		return p.checks[i], false, true
	}
	return check{}, false, false
}

// runOne runs a check from its detail.
func (p *Plugin) runOne(ctx context.Context, name string) error {
	c, own, found := p.find(name)
	if !found {
		return nil
	}
	now := date.Now(ctx).UTC()
	r := p.look(ctx, c, own)
	before, err := db.Table(checksTable).WhereEq("name", name).Get[row](ctx)
	if err != nil {
		return err
	}
	if err := p.keep(ctx, r, before, now); err != nil {
		return err
	}
	return p.remember(ctx, []result{r})
}

// detail is what a click on a card opens.
func (p *Plugin) detail(ctx context.Context, name string) (*ptah.PanelDetail, error) {
	view, err := p.panel(ctx)
	if err != nil {
		return nil, err
	}
	at := slices.IndexFunc(view.Cards, func(c ptah.PanelCard) bool { return c.Key == name })
	if at < 0 {
		return nil, nil
	}
	_, _, runs := p.find(name)
	out := &ptah.PanelDetail{Card: view.Cards[at], Help: p.help(name), Days: eventDays, Runs: runs}
	events, err := db.Table(eventsTable).WhereEq("name", name).OrderByDesc("started_at").Limit(listed).Get[event](ctx)
	if err != nil {
		return nil, err
	}
	for _, e := range events {
		out.Events = append(out.Events, ptah.PanelEvent{From: e.StartedAt, To: moment(e.EndedAt), Text: text(e.Message), Detail: text(e.Detail)})
	}
	var list *ptah.PanelList
	switch name {
	case "queue":
		list, err = p.failedJobs(ctx)
	case "webhooks":
		list, err = p.failedDeliveries(ctx)
	}
	if err != nil {
		// The rest of the detail still helps.
		slog.WarnContext(ctx, "ptah: the failures of a health check did not load", "check", name, "error", err)
	} else if list != nil && len(list.Items) > 0 {
		out.Lists = append(out.Lists, *list)
	}
	return out, nil
}

type failedJob struct {
	Queue, Payload, Error string
	FailedAt              time.Time
}

func (p *Plugin) failedJobs(ctx context.Context) (*ptah.PanelList, error) {
	failed := config.From(ctx).Queue.Failed
	if failed.Discard {
		return nil, nil
	}
	at := ctx
	if failed.Connection != "" {
		at = db.Connection(ctx, failed.Connection)
	}
	table := orDefault(failed.Table, "failed_jobs")
	if exists, err := schema.HasTable(at, table); err != nil || !exists {
		return nil, err
	}
	rows, err := db.Table(table).Select("queue", "payload", "error", "failed_at").Where("failed_at", ">=", date.Now(ctx).UTC().Add(-24*time.Hour)).
		OrderByDesc("id").Limit(listed).Get[failedJob](at)
	if err != nil {
		return nil, err
	}
	list := &ptah.PanelList{Title: p.say("Jobs that failed", "Tarefas que falharam")}
	for _, row := range rows {
		var payload struct{ Job string }
		_ = json.Unmarshal([]byte(row.Payload), &payload)
		list.Items = append(list.Items, ptah.PanelItem{Title: orDefault(payload.Job, row.Queue), Detail: firstLine(row.Error), At: row.FailedAt})
	}
	return list, nil
}

type failedDelivery struct {
	Event, Screen, RecordID string
	ResponseCode            *int
	Response                *string
	UpdatedAt               time.Time
}

func (p *Plugin) failedDeliveries(ctx context.Context) (*ptah.PanelList, error) {
	if exists, err := schema.HasTable(ctx, webhooksTable); err != nil || !exists {
		return nil, err
	}
	rows, err := db.Table(webhooksTable).Select("event", "screen", "record_id", "response_code", "response", "updated_at").WhereEq("status", "failed").
		Where("updated_at", ">=", date.Now(ctx).UTC().Add(-24*time.Hour)).OrderByDesc("id").Limit(listed).Get[failedDelivery](ctx)
	if err != nil {
		return nil, err
	}
	list := &ptah.PanelList{Title: p.say("Deliveries that failed", "Entregas que falharam")}
	for _, row := range rows {
		answer := firstLine(text(row.Response))
		if row.ResponseCode != nil {
			answer = strings.TrimSpace(fmt.Sprintf("HTTP %d %s", *row.ResponseCode, answer))
		}
		list.Items = append(list.Items, ptah.PanelItem{Title: fmt.Sprintf("%s #%s: %s", row.Screen, row.RecordID, row.Event), Detail: answer, At: row.UpdatedAt})
	}
	return list, nil
}

// help is what to do about the problem of a check.
func (p *Plugin) help(name string) string {
	if text, found := p.helps[name]; found {
		return text
	}
	switch name {
	case "database":
		return p.say("Look at the slow queries of that time, and at the load of the database server.", "Veja as consultas demoradas do horário e o uso do servidor do banco.")
	case "queue":
		return p.say("If jobs are waiting, start the worker: queue:work. If they failed, fix the cause and send them again: queue:retry.", "Se há tarefas esperando, ligue o worker: queue:work. Se falharam, corrija a causa e mande rodar de novo: queue:retry.")
	case "schedule":
		return p.say("The cron of the server must call schedule:run every minute.", "O cron do servidor precisa chamar schedule:run a cada minuto.")
	case "disk":
		return p.say("Delete old logs and exports, or make the disk larger.", "Apague logs e exportações antigas ou aumente o disco.")
	case "storage":
		return p.say("See whether the application may write in the folder storage, or the credentials of the disk in use.", "Confira se a aplicação pode gravar na pasta storage, ou as credenciais do disco em uso.")
	case "cache":
		return p.say("See whether the cache service is on, and CACHE_STORE.", "Confira se o serviço de cache está ligado e o CACHE_STORE.")
	case "migrations":
		return p.say("Run the command migrate after each deploy.", "Rode o comando migrate depois de cada publicação.")
	case "debug":
		return p.say("In production, set APP_DEBUG=false.", "Em produção, use APP_DEBUG=false.")
	case "certificate":
		return p.say("Renew the certificate, and see whether the server opens the address of APP_URL.", "Renove o certificado e confira se o servidor abre o endereço de APP_URL.")
	case "webhooks":
		return p.say("Open the screen of the deliveries to see each answer and send it again.", "Abra a tela de entregas para ver cada resposta e enviar de novo.")
	}
	return ""
}
