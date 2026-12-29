// Package webhooks sends the records that ptah writes to other systems.
//
//	ptah.New().Plugins(webhooks.New())
//
// It adds two screens, for a MASTER: Webhooks, with the addresses that receive
// the events, and Deliveries, with what was sent to each one.
//
// A delivery is stored in the transaction of the record, and a job of the queue
// sends it. The command ptah:webhooks-send, which the schedule runs every
// minute, sends what is still waiting and tries again what failed.
//
// Each delivery is a POST with a JSON body and these headers:
//
//	X-Ptah-Event: updated
//	X-Ptah-Delivery: 42
//	X-Ptah-Timestamp: 1798560000
//	X-Ptah-Signature: sha256=...
//
// The signature is the HMAC-SHA256, with the secret of the webhook, of the
// timestamp, a dot, and the body. [Verify] checks it.
package webhooks

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"go.laravel.com/config"
	"go.laravel.com/crypt"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/queue"
	"go.laravel.com/schedule"
	"go.laravel.com/schema"
	"go.laravel.com/web"

	"github.com/jonytonet/laravel-go-ptah"
)

const (
	hooksTable      = "ptah_webhooks"
	deliveriesTable = "ptah_webhook_deliveries"
	secretLength    = 16
)

// Plugin is the plugin. Create it with [New].
type Plugin struct {
	hosts      []string
	keep       time.Duration
	portuguese bool
}

// Option changes a [Plugin].
type Option func(p *Plugin)

// Allow accepts these hosts of the internal network, such as "erp.internal",
// and http for them. The others need https and an address of the internet,
// except in the local and testing environments.
func Allow(hosts ...string) Option {
	return func(p *Plugin) {
		for _, host := range hosts {
			p.hosts = append(p.hosts, strings.ToLower(strings.TrimSpace(host)))
		}
	}
}

// Keep sets for how many days the finished deliveries stay. The default is 30.
func Keep(days int) Option {
	return func(p *Plugin) { p.keep = time.Duration(max(days, 1)) * 24 * time.Hour }
}

// New returns the plugin.
func New(options ...Option) *Plugin {
	p := &Plugin{keep: 30 * 24 * time.Hour}
	for _, change := range options {
		change(p)
	}
	return p
}

func (*Plugin) Name() string { return "webhooks" }

// say picks the language of the application.
func (p *Plugin) say(english, portuguese string) string {
	if p.portuguese {
		return portuguese
	}
	return english
}

func (p *Plugin) Register(r *ptah.Registry) error {
	p.portuguese = r.Locale() == "pt_BR"
	app := r.App()
	app.Services(p)
	app.Migrations(migrations...)
	app.Jobs(send{})
	app.Commands(&sendWaiting{}, &prune{})
	app.Schedule(func(_ context.Context, s *schedule.Schedule) {
		s.Command("ptah:webhooks-send").EveryMinute()
		s.Command("ptah:webhooks-prune").Daily()
	})
	r.Screens(
		ptah.NewScreen("ptah-webhooks", hooksTable).Page("/ptah-webhooks").Label("Webhooks").Icon("bx bx-broadcast").
			Hidden("secret").PasswordWithoutHash("secret").Gate(administrators{}).DefaultConfig(p.hooksConfig()).
			Hooks(ptah.Hooks{BeforeCreate: p.beforeCreate, BeforeUpdate: p.beforeUpdate}),
		ptah.NewScreen("ptah-webhook-deliveries", deliveriesTable).Page("/ptah-webhook-deliveries").
			Label(p.say("Webhook deliveries", "Entregas de webhooks")).Icon("bx bx-paper-plane").
			Gate(administrators{}).DefaultConfig(p.deliveriesConfig()),
	)
	r.BulkHandler("WebhookDeliveries", p.sendAgain)
	r.OnRecord(p.written)
	return nil
}

// administrators opens the screens to who manages the application.
type administrators struct{}

func (administrators) Allows(r *web.Request, _ string, _ ptah.Action) (bool, error) {
	return ptah.CanManageStructure(r)
}

var migrations = []db.Migration{
	{Name: "2026_12_29_100000_create_ptah_webhooks_table", Run: func(ctx context.Context) error {
		if exists, err := schema.HasTable(ctx, hooksTable); exists || err != nil {
			return err
		}
		return schema.Create(ctx, hooksTable, func(table *schema.Blueprint) {
			table.ID()
			table.BigInteger("company_id").Nullable().Index()
			table.String("name").Length(120)
			table.String("url").Length(500)
			table.Text("screens").Nullable()
			table.Boolean("on_created").Default(true)
			table.Boolean("on_updated").Default(true)
			table.Boolean("on_deleted").Default(true)
			table.Text("secret")
			table.Boolean("is_active").Default(true)
			table.Timestamps()
			table.SoftDeletes()
		})
	}},
	{Name: "2026_12_29_100001_create_ptah_webhook_deliveries_table", Run: func(ctx context.Context) error {
		if exists, err := schema.HasTable(ctx, deliveriesTable); exists || err != nil {
			return err
		}
		return schema.Create(ctx, deliveriesTable, func(table *schema.Blueprint) {
			table.ID()
			table.BigInteger("webhook_id").Index()
			table.BigInteger("company_id").Nullable().Index()
			table.String("event").Length(20)
			table.String("screen").Length(120)
			table.String("record_id").Length(64)
			table.LongText("body")
			table.String("status").Length(20).Default("waiting")
			table.Integer("attempts").Default(0)
			table.Integer("response_code").Nullable()
			table.Text("response").Nullable()
			table.Timestamp("next_attempt_at").Nullable()
			table.Timestamps()
			table.Index("status", "next_attempt_at")
		})
	}},
}

type object = map[string]any

func (p *Plugin) hooksConfig() object {
	yes := func(field, label string) object {
		return object{"colsNomeFisico": field, "colsNomeLogico": label, "colsTipo": "boolean", "colsRenderer": "boolean", "colsDefaultValue": "1", "colsIsFilterable": true}
	}
	return object{
		"displayName": "Webhooks", "displayNameSingular": "Webhook",
		"cols": []any{
			object{"colsNomeFisico": "name", "colsNomeLogico": p.say("Name", "Nome"), "colsRequired": true, "colsIsFilterable": true, "colsValidations": []any{"maxLength:120"}},
			object{"colsNomeFisico": "url", "colsNomeLogico": p.say("Address", "Endereço"), "colsRequired": true, "colsIsFilterable": true,
				"colsPlaceholder": "https://", "colsValidations": []any{"url", "maxLength:500"}},
			object{"colsNomeFisico": "screens", "colsNomeLogico": p.say("Screens", "Telas"), "colsIsFilterable": true,
				"colsHelpText": p.say("The keys of the screens, with commas. Empty: every screen.", "As chaves das telas, com vírgulas. Vazio: todas as telas.")},
			yes("on_created", p.say("Created", "Criação")),
			yes("on_updated", p.say("Updated", "Alteração")),
			yes("on_deleted", p.say("Deleted or restored", "Exclusão ou restauração")),
			object{"colsNomeFisico": "secret", "colsNomeLogico": p.say("Secret", "Segredo"), "colsTipo": "password", "colsVisibleList": false,
				"colsHelpText": p.say("Signs each delivery: 16 characters or more. Keep a copy: it is not shown again. In an edit, empty keeps the current one.",
					"Assina cada entrega: 16 caracteres ou mais. Guarde uma cópia: ele não aparece de novo. Na edição, vazio mantém o atual.")},
			yes("is_active", p.say("Active", "Ativo")),
		},
	}
}

func (p *Plugin) deliveriesConfig() object {
	seen := func(field, label, kind string) object {
		return object{"colsNomeFisico": field, "colsNomeLogico": label, "colsTipo": kind, "colsReadonly": true, "colsIsFilterable": true}
	}
	with := func(column object, key string, value any) object { column[key] = value; return column }
	event := with(seen("event", p.say("Event", "Evento"), "select"), "colsSelect", object{
		p.say("Created", "Criado"): "created", p.say("Updated", "Alterado"): "updated", p.say("Deleted", "Excluído"): "deleted",
		p.say("Restored", "Restaurado"): "restored", p.say("Deleted for good", "Excluído de vez"): "force_deleted",
	})
	event["colsSelectOrder"] = []any{"created", "updated", "deleted", "restored", "force_deleted"}
	status := with(seen("status", "Status", "select"), "colsSelect", object{
		p.say("Waiting", "Esperando"): "waiting", p.say("Sending", "Enviando"): "sending", p.say("Sent", "Enviada"): "sent", p.say("Failed", "Falhou"): "failed",
	})
	status["colsRenderer"] = "badge"
	status["colsRendererBadges"] = []any{
		object{"value": "waiting", "color": "yellow"}, object{"value": "sending", "color": "blue"},
		object{"value": "sent", "color": "green"}, object{"value": "failed", "color": "red"},
	}
	webhook := seen("webhook_id", "Webhook", "searchdropdown")
	webhook["colsRelacao"], webhook["colsRelacaoExibe"], webhook["colsSDModel"], webhook["colsSDLabel"] = "webhook", "name", hooksTable, "name"
	moment := func(field, label string) object {
		return with(seen(field, label, "datetime"), "colsRenderer", "datetime")
	}
	long := func(field, label string) object {
		return with(seen(field, label, "textarea"), "colsVisibleList", false)
	}
	return object{
		"displayName": p.say("Webhook deliveries", "Entregas de webhooks"), "displayNameSingular": p.say("Delivery", "Entrega"),
		"cols": []any{
			seen("id", "ID", "number"), webhook, event,
			seen("screen", p.say("Screen", "Tela"), "text"), seen("record_id", p.say("Record", "Registro"), "text"), status,
			seen("attempts", p.say("Attempts", "Tentativas"), "number"), seen("response_code", p.say("Answer", "Resposta"), "number"),
			moment("next_attempt_at", p.say("Next attempt", "Próxima tentativa")), moment("created_at", p.say("Created at", "Criada em")),
			long("response", p.say("Text of the answer", "Texto da resposta")), long("body", p.say("Body", "Corpo")),
		},
		"relations":   object{"webhook": object{"table": hooksTable, "foreignKey": "webhook_id"}},
		"permissions": object{"showCreateButton": false, "showDeleteButton": false, "showTrashButton": false},
		"bulkActions": []any{object{"action": "send-again", "method": "WebhookDeliveries@send-again", "label": p.say("Send again", "Enviar de novo"), "icon": "bx bx-refresh"}},
	}
}

func (p *Plugin) beforeCreate(h *ptah.HookContext, data ptah.Record) error {
	if text, _ := data["secret"].(string); text == "" {
		return ptah.FieldErrors{"secret": p.shortSecret()}
	}
	return p.check(h, data)
}

func (p *Plugin) beforeUpdate(h *ptah.HookContext, data, _ ptah.Record) error {
	return p.check(h, data)
}

func (p *Plugin) shortSecret() string {
	n := strconv.Itoa(secretLength)
	return p.say("Type a secret with at least "+n+" characters.", "Digite um segredo com pelo menos "+n+" caracteres.")
}

// check validates what the form cannot, and encrypts the secret.
func (p *Plugin) check(ctx context.Context, data ptah.Record) error {
	wrong := ptah.FieldErrors{}
	if address, given := data["url"].(string); given {
		if why := p.refusal(ctx, address); why != "" {
			wrong["url"] = why
		}
	}
	if text, given := data["screens"].(string); given {
		known, keys := ptah.ScreenKeys(ctx), splitKeys(text)
		for _, key := range keys {
			if !slices.Contains(known, key) {
				wrong["screens"] = fmt.Sprintf(p.say("There is no screen %q.", "Não existe a tela %q."), key)
				break
			}
		}
		data["screens"] = strings.Join(keys, ", ")
	}
	secret, given := data["secret"].(string)
	if given && secret != "" && utf8.RuneCountInString(secret) < secretLength {
		wrong["secret"] = p.shortSecret()
	}
	if len(wrong) > 0 {
		return wrong
	}
	if given && secret != "" {
		hidden, err := crypt.EncryptString(ctx, secret)
		if err != nil {
			return err
		}
		data["secret"] = hidden
	}
	return nil
}

func splitKeys(text string) []string {
	var keys []string
	for key := range strings.SplitSeq(text, ",") {
		if key = strings.TrimSpace(key); key != "" && !slices.Contains(keys, key) {
			keys = append(keys, key)
		}
	}
	return keys
}

// open reports a host that may be in the internal network, and use http.
func (p *Plugin) open(ctx context.Context, host string) bool {
	env := config.From(ctx).App.Env
	return env == config.Local || env == config.Testing || slices.Contains(p.hosts, strings.ToLower(host))
}

// refusal is why an address cannot receive deliveries, or "".
func (p *Plugin) refusal(ctx context.Context, address string) string {
	at, err := url.Parse(address)
	switch {
	case err != nil || at.Hostname() == "" || at.Scheme != "https" && at.Scheme != "http":
		return p.say("The address is invalid.", "O endereço é inválido.")
	case at.User != nil:
		return p.say("The address cannot have a user and a password.", "O endereço não pode ter usuário e senha.")
	case at.Scheme != "https" && !p.open(ctx, at.Hostname()):
		return p.say("The address must start with https://.", "O endereço deve começar com https://.")
	}
	return ""
}

type webhook struct {
	ID        int64
	CompanyID *int64
	URL       string
	Screens   *string
	Secret    string
	IsActive  bool
}

func (webhook) TableName() string { return hooksTable }

var columnOf = map[string]string{
	"created": "on_created", "updated": "on_updated", "deleted": "on_deleted", "restored": "on_deleted", "force_deleted": "on_deleted",
}

// written stores a delivery for each webhook that wants the event. ctx is in
// the transaction of the record.
func (p *Plugin) written(ctx context.Context, ev *ptah.RecordEvent) error {
	column := columnOf[ev.Name]
	if column == "" || ev.Table == hooksTable || ev.Table == deliveriesTable {
		return nil
	}
	hooks, err := db.Table(hooksTable).WhereEq("is_active", true).WhereEq(column, true).WhereNull("deleted_at").OrderBy("id").Get[webhook](ctx)
	if err != nil {
		return err
	}
	company := companyOf(ev)
	hooks = slices.DeleteFunc(hooks, func(w webhook) bool {
		return w.CompanyID != nil && *w.CompanyID != company || w.Screens != nil && len(splitKeys(*w.Screens)) > 0 && !slices.Contains(splitKeys(*w.Screens), ev.Screen)
	})
	if len(hooks) == 0 {
		return nil
	}
	now := date.Now(ctx).UTC()
	body, err := json.Marshal(object{
		"event": ev.Name, "screen": ev.Screen, "record_id": ev.ID, "company_id": orNil(company), "user_id": orNil(ev.UserID),
		"before": ev.Before, "after": ev.After, "changes": ev.Changes, "occurred_at": now.Format("2006-01-02T15:04:05Z"),
	})
	if err != nil {
		return err
	}
	var ids []int64
	for _, w := range hooks {
		id, err := db.Table(deliveriesTable).InsertGetID(ctx, db.Values{
			"webhook_id": w.ID, "company_id": w.CompanyID, "event": ev.Name, "screen": ev.Screen, "record_id": ev.ID, "body": string(body),
			"status": "waiting", "attempts": 0, "next_attempt_at": now, "created_at": now, "updated_at": now,
		})
		if err != nil {
			return err
		}
		ids = append(ids, id)
	}
	return db.AfterCommit(ctx, func(ctx context.Context) error { enqueue(ctx, ids); return nil })
}

// companyOf is the company of the record and, without one, the active company.
func companyOf(ev *ptah.RecordEvent) int64 {
	record := ev.After
	if record == nil {
		record = ev.Before
	}
	if value := record["company_id"]; value != nil {
		if id, err := strconv.ParseInt(fmt.Sprint(value), 10, 64); err == nil {
			return id
		}
	}
	return ev.Company
}

func orNil[T comparable](value T) any {
	var zero T
	if value == zero {
		return nil
	}
	return value
}

// sendAgain puts the chosen deliveries back in the queue.
func (p *Plugin) sendAgain(ctx context.Context, ids []any, _, _ string) error {
	now := date.Now(ctx).UTC()
	var again []int64
	for _, value := range ids {
		id, err := strconv.ParseInt(fmt.Sprint(value), 10, 64)
		if err != nil {
			continue
		}
		changed, err := db.Table(deliveriesTable).WhereEq("id", id).WhereIn("status", []string{"sent", "failed"}).
			Update(ctx, db.Values{"status": "waiting", "attempts": 0, "next_attempt_at": now, "updated_at": now})
		if err != nil {
			return err
		}
		if changed > 0 {
			again = append(again, id)
		}
	}
	return db.AfterCommit(ctx, func(ctx context.Context) error { enqueue(ctx, again); return nil })
}

// send is the job of a delivery. It never fails: the delivery keeps its own
// attempts, and the schedule makes the next one.
type send struct{ DeliveryID int64 }

func (send) JobName() string { return "ptah.webhook" }

func (send) JobOptions() queue.Options { return queue.Options{Tries: 1, Timeout: time.Minute} }
