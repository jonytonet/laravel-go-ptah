package ptah

import (
	"cmp"
	"context"
	"log/slog"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/auth"
	"go.laravel.com/broadcast"
	"go.laravel.com/config"
	"go.laravel.com/event"
	"go.laravel.com/queue"
	"go.laravel.com/web"
)

// The notifications: the bell in the top bar, what the application sends to it,
// and the rules in the config of a screen.

// NotificationsConfig are the settings of the notifications module.
type NotificationsConfig struct {
	// Enabled turns the module on. PTAH_MODULE_NOTIFICATIONS sets it.
	Enabled bool
	// Poll is how often the bell asks for news; zero for never.
	// PTAH_NOTIFICATIONS_POLL sets it, as in 60s.
	Poll time.Duration
	// Limit is how many the bell shows. PTAH_NOTIFICATIONS_DROPDOWN_LIMIT sets it.
	Limit int
	// Days is how long a read notification is kept.
	// PTAH_NOTIFICATIONS_RETENTION_DAYS sets it.
	Days int
	// Broadcast tells the bell at once that something arrived.
	// PTAH_NOTIFICATIONS_BROADCAST sets it.
	Broadcast bool
	// Queue is the queue connection that delivers the rules of the screens.
	// PTAH_NOTIFICATIONS_QUEUE_CONNECTION sets it.
	Queue string
	// Bell is none to hide the bell of the top bar. PTAH_NAVBAR_NOTIFICATIONS
	// sets it.
	Bell string
}

func notificationsFrom(env *config.Env) NotificationsConfig {
	poll, err := time.ParseDuration(strings.TrimSpace(env.String("PTAH_NOTIFICATIONS_POLL", "60s")))
	if err != nil {
		poll = 0
	}
	return NotificationsConfig{
		Enabled:   env.Bool("PTAH_MODULE_NOTIFICATIONS", false),
		Poll:      max(poll, 0),
		Limit:     env.Int("PTAH_NOTIFICATIONS_DROPDOWN_LIMIT", 20),
		Days:      env.Int("PTAH_NOTIFICATIONS_RETENTION_DAYS", 30),
		Broadcast: env.Bool("PTAH_NOTIFICATIONS_BROADCAST", false),
		Queue:     strings.TrimSpace(env.String("PTAH_NOTIFICATIONS_QUEUE_CONNECTION", "")),
		Bell:      strings.ToLower(strings.TrimSpace(env.String("PTAH_NAVBAR_NOTIFICATIONS", ""))),
	}
}

func (n *NotificationsConfig) bellHidden() bool {
	return slices.Contains([]string{"none", "off", "hidden", "false", "0"}, n.Bell)
}

// Notification is what a person receives in the bell.
type Notification struct {
	Title, Body string
	// Type is info, success, warning, or danger. The default is info.
	Type string
	// Category groups notifications of one subject.
	Category string
	// Icon is a Boxicons class.
	Icon string
	// URL is where a click leads, and ActionLabel the text of that link.
	URL, ActionLabel string
	// DedupeKey replaces the notification with the same key instead of adding
	// another one.
	DedupeKey string
	// Company shows it only in that company; zero in all of them.
	Company int64
}

// clip cuts a text to what its column holds.
func clip(text string, width int) string {
	if letters := []rune(text); len(letters) > width {
		return strings.TrimRight(string(letters[:width]), " ")
	}
	return text
}

func (n Notification) fitted() Notification {
	n.Type, n.Category, n.Title = clip(n.Type, 20), clip(n.Category, 60), clip(n.Title, 180)
	n.Icon, n.ActionLabel, n.DedupeKey = clip(n.Icon, 60), clip(n.ActionLabel, 60), clip(n.DedupeKey, 191)
	if isLonger(n.URL, 500) {
		slog.Warn("ptah: the URL of a notification has more than 500 characters, and was left out", "length", len(n.URL))
		n.URL = ""
	}
	return n
}

// Notify sends a notification to a person. Without the module it does nothing.
func Notify(ctx context.Context, user int64, n Notification) error {
	return servicesOf(ctx).notify(ctx, user, n)
}

func (p *Ptah) notify(ctx context.Context, user int64, n Notification) error {
	if !p.cfg.Notifications.Enabled || user <= 0 {
		return nil
	}
	n = n.fitted()
	// Null keys never conflict, so only a key replaces.
	row, err := firstRecord(ctx, frag(`insert into ptah_notifications
			(user_id, company_id, type, category, title, body, icon, url, action_label, dedupe_key, created_at, updated_at)
		values (?, nullif(?::bigint, 0), ?, ?::text, ?, ?::text, ?::text, ?::text, ?::text, ?::text, current_timestamp, current_timestamp)
		on conflict (user_id, dedupe_key) do update set company_id = excluded.company_id, type = excluded.type, category = excluded.category,
			title = excluded.title, body = excluded.body, icon = excluded.icon, url = excluded.url, action_label = excluded.action_label,
			updated_at = excluded.updated_at
		returning id`,
		user, n.Company, cmp.Or(n.Type, "info"), emptyAsNil(n.Category), n.Title, emptyAsNil(n.Body), emptyAsNil(n.Icon), emptyAsNil(n.URL),
		emptyAsNil(n.ActionLabel), emptyAsNil(n.DedupeKey)))
	if err != nil {
		return failed("sending a notification", err)
	}
	if p.cfg.Notifications.Broadcast {
		if err := event.Dispatch(ctx, notificationCreated{intValue(row["id"]), user}); err != nil {
			slog.WarnContext(ctx, "ptah: a notification was not broadcast", "id", row["id"], "error", err)
		}
	}
	return nil
}

func (p *Ptah) notifyMany(ctx context.Context, users []int64, n Notification, except int64) error {
	for _, user := range users {
		if user == except {
			continue
		}
		if err := p.notify(ctx, user, n); err != nil {
			return err
		}
	}
	return nil
}

// NotifyRole sends a notification to who has a role in the company of the
// notification, or in all of them.
func NotifyRole(ctx context.Context, role string, n Notification) error {
	return servicesOf(ctx).notifyRole(ctx, role, n, n.Company, 0)
}

func (p *Ptah) notifyRole(ctx context.Context, role string, n Notification, company, except int64) error {
	if !p.cfg.Notifications.Enabled || isBlank(role) {
		return nil
	}
	users, err := roleHolders(ctx, role, company)
	if err != nil {
		return err
	}
	return p.notifyMany(ctx, users, n, except)
}

// NotifyStaff sends a notification to everyone with a role in the company of
// the notification, or in all of them.
func NotifyStaff(ctx context.Context, n Notification) error {
	return servicesOf(ctx).notifyStaff(ctx, n, n.Company, 0)
}

func (p *Ptah) notifyStaff(ctx context.Context, n Notification, company, except int64) error {
	if !p.cfg.Notifications.Enabled {
		return nil
	}
	users, err := roleHolders(ctx, "", company)
	if err != nil {
		return err
	}
	return p.notifyMany(ctx, users, n, except)
}

// NotifyMasters sends a notification to everyone with a MASTER role.
func NotifyMasters(ctx context.Context, n Notification) error {
	p := servicesOf(ctx)
	if exists, err := newCatalog("", nil).hasTable(ctx, "ptah_user_roles"); !exists || err != nil || !p.cfg.Notifications.Enabled {
		return err
	}
	rows, err := selectRecords(ctx, frag(`select distinct ur.user_id from ptah_user_roles ur `+activeRole+`
		where ur.is_active and ur.deleted_at is null and r.is_master order by ur.user_id`))
	if err != nil {
		return failed("reading the MASTERs", err)
	}
	var users []int64
	for _, row := range rows {
		users = append(users, intValue(row["user_id"]))
	}
	return p.notifyMany(ctx, users, n, 0)
}

// NotifyAll sends a notification to every person of the application.
func NotifyAll(ctx context.Context, n Notification) error {
	p := servicesOf(ctx)
	if !p.cfg.Notifications.Enabled {
		return nil
	}
	for last := int64(0); ; {
		rows, err := selectRecords(ctx, frag("select id from users where id > ? order by id limit 500", last))
		if err != nil || len(rows) == 0 {
			return err
		}
		var users []int64
		for _, row := range rows {
			last = intValue(row["id"])
			users = append(users, last)
		}
		if err := p.notifyMany(ctx, users, n, 0); err != nil {
			return err
		}
	}
}

// roleHolders are the people with a role; with any, when role is empty.
func roleHolders(ctx context.Context, role string, company int64) ([]int64, error) {
	if exists, err := newCatalog("", nil).hasTable(ctx, "ptah_user_roles"); !exists || err != nil {
		return nil, err
	}
	rows, err := selectRecords(ctx, frag(`select distinct ur.user_id from ptah_user_roles ur `+activeRole+`
		where ur.is_active and ur.deleted_at is null and (ur.company_id = ? or ur.company_id is null)
			and (?::text = '' or lower(trim(r.name)) = lower(?::text)) order by ur.user_id`, company, role, strings.TrimSpace(role)))
	var users []int64
	for _, row := range rows {
		users = append(users, intValue(row["user_id"]))
	}
	return users, err
}

// notificationCreated only carries the id: the bell asks for the rest.
type notificationCreated struct{ id, user int64 }

const (
	notificationChannel = "ptah.notifications."
	notificationEvent   = "ptah.notification.created"
)

func (n notificationCreated) BroadcastOn() []broadcast.Channel {
	return []broadcast.Channel{broadcast.Private(notificationChannel + strconv.FormatInt(n.user, 10))}
}

func (n notificationCreated) BroadcastWith() any { return map[string]any{"id": n.id} }
func (notificationCreated) BroadcastAs() string  { return notificationEvent }

// ownsNotifications authorizes the channel of a person.
func (p *Ptah) ownsNotifications(r *web.Request) (bool, error) {
	id, known := userKey(auth.ID(r))
	settings := p.cfg.Notifications
	return settings.Enabled && settings.Broadcast && known && strings.TrimSpace(r.PathValue("user")) == strconv.FormatInt(id, 10), nil
}

// The bell.

// bellCompany is the active company, without choosing one.
func (p *Ptah) bellCompany(r *web.Request) int64 {
	if !p.cfg.MultiCompany {
		return 0
	}
	return p.sessionCompany(r)
}

const mine = "user_id = ? and (company_id = ? or company_id is null) and dismissed_at is null"

func (p *Ptah) notificationsOf(ctx context.Context, user, company int64) ([]Record, error) {
	return selectRecords(ctx, frag(`select id, type, title, body, icon, url, action_label, read_at, created_at,
			extract(epoch from (localtimestamp - created_at))::bigint as age
		from ptah_notifications where `+mine+" order by created_at desc, id desc limit ?", user, company, max(p.cfg.Notifications.Limit, 0)))
}

func safeLink(link string) any {
	if link == "" || !isSafeURL(link) {
		return nil
	}
	return link
}

// ago is how long ago something happened, as in "3 minutes ago".
func (p *Ptah) ago(seconds int64) string {
	size, unit := int64(1), "second"
	for _, x := range []struct {
		size int64
		unit string
	}{{365 * 86400, "year"}, {30 * 86400, "month"}, {7 * 86400, "week"}, {86400, "day"}, {3600, "hour"}, {60, "minute"}} {
		if seconds >= x.size {
			size, unit = x.size, x.unit
			break
		}
	}
	n := max(seconds/size, 1)
	one, many, _ := strings.Cut(p.t("unit_"+unit), "|")
	if n != 1 {
		one = many
	}
	return p.t("ago", "time", strconv.FormatInt(n, 10)+" "+one)
}

func (p *Ptah) bell(r *web.Request, items bool) (object, error) {
	settings := p.cfg.Notifications
	out := object{"enabled": true, "unread": int64(0), "poll_ms": nil, "broadcast": nil, "items": nil, "view_all_url": nil}
	if settings.Poll > 0 {
		out["poll_ms"] = settings.Poll.Milliseconds()
	}
	if items {
		out["items"] = []any{}
	}
	user, known := userKey(auth.ID(r))
	if !known {
		return out, nil
	}
	if settings.Broadcast {
		out["broadcast"] = object{"type": "private", "channel": notificationChannel + strconv.FormatInt(user, 10), "event": "." + notificationEvent}
	}
	company := p.bellCompany(r)
	unread, err := firstRecord(r, frag("select count(*) as n from ptah_notifications where "+mine+" and read_at is null", user, company))
	if err != nil {
		return nil, err
	}
	out["unread"] = unread["n"]
	if !items {
		return out, nil
	}
	rows, err := p.notificationsOf(r, user, company)
	list := []any{}
	for _, row := range rows {
		item := object{
			"id": row["id"], "type": row["type"], "title": textAt(row, "title"), "body": row["body"], "icon": row["icon"], "url": safeLink(textAt(row, "url")),
			"action_label": emptyAsNil(textAt(row, "action_label")), "read": row["read_at"] != nil, "created_at": nil, "created_at_human": nil,
		}
		if at, ok := parseDateTime(textAt(row, "created_at")); ok {
			item["created_at"], item["created_at_human"] = at.Format("2006-01-02T15:04:05")+"+00:00", p.ago(max(intValue(row["age"]), 0))
		}
		list = append(list, item)
	}
	out["items"] = list
	return out, err
}

func (p *Ptah) answerBell(r *web.Request, items bool, extra object) *web.Response {
	out, err := p.bell(r, items)
	return sendAdmin(merged(extra, out), err)
}

func (p *Ptah) showNotifications(r *web.Request) *web.Response {
	if !p.cfg.Notifications.Enabled {
		return respond(object{"enabled": false, "unread": int64(0), "poll_ms": nil, "items": nil, "view_all_url": nil})
	}
	return p.answerBell(r, adminFlag(requestQuery(r), "items", false), nil)
}

// myNotification is the id in the path, and who asks.
func (p *Ptah) myNotification(r *web.Request) (id, user int64, err error) {
	id = pathID(r, "id")
	user, known := userKey(auth.ID(r))
	if !p.cfg.Notifications.Enabled || !known || id == 0 {
		return 0, 0, notFound()
	}
	return id, user, nil
}

func (p *Ptah) openNotification(r *web.Request) *web.Response {
	id, user, err := p.myNotification(r)
	if err != nil {
		return web.Fail(err)
	}
	rows, err := p.notificationsOf(r, user, p.bellCompany(r))
	if err != nil {
		return web.Fail(err)
	}
	i := slices.IndexFunc(rows, func(row Record) bool { return row["id"] == id })
	if i < 0 {
		return web.Fail(notFound())
	}
	if _, err := execute(r, frag("update ptah_notifications set read_at = current_timestamp where id = ? and user_id = ?", id, user)); err != nil {
		return web.Fail(err)
	}
	return p.answerBell(r, true, object{"ok": true, "redirect": safeLink(textAt(rows[i], "url"))})
}

func (p *Ptah) readNotifications(r *web.Request) *web.Response {
	user, _ := userKey(auth.ID(r))
	if !p.cfg.Notifications.Enabled {
		return web.Fail(notFound())
	}
	read, err := execute(r, frag(`update ptah_notifications set read_at = current_timestamp
		where user_id = ? and (company_id = ? or company_id is null) and read_at is null`, user, p.bellCompany(r)))
	if err != nil {
		return web.Fail(err)
	}
	message := toast(p.t("notif_none_unread"), "primary")
	if read > 0 {
		message = toast(p.choice("notif_marked_read", read), "success")
	}
	return p.answerBell(r, true, object{"ok": true, "messages": []any{message}})
}

func (p *Ptah) dismissNotification(r *web.Request) *web.Response {
	id, user, err := p.myNotification(r)
	if err != nil {
		return web.Fail(err)
	}
	if _, err := execute(r, frag("update ptah_notifications set dismissed_at = current_timestamp where id = ? and user_id = ?", id, user)); err != nil {
		return web.Fail(err)
	}
	return p.answerBell(r, true, object{"ok": true})
}

// choice picks the form of a text for a count: "{1} one|[2,*] :count of them".
func (p *Ptah) choice(key string, count int64) string {
	forms, want := strings.Split(p.t(key), "|"), "[2,*]"
	if count == 1 {
		want = "{1}"
	}
	chosen := forms[len(forms)-1]
	for _, form := range forms {
		if rest, ok := strings.CutPrefix(strings.TrimLeft(form, " "), want); ok {
			chosen = strings.TrimLeft(rest, " ")
			break
		}
	}
	return strings.ReplaceAll(chosen, ":count", strconv.FormatInt(count, 10))
}

// The rules of a screen: notifications.rules in its config says who to notify
// when a record is created, updated, or deleted.

type notificationRules struct {
	rules []any
	// allow are the columns a text may show: none that needs a permission, since
	// the rule does not know who reads it.
	allow []string
}

func (p *Ptah) rulesOf(ctx context.Context, table, event string) *notificationRules {
	if !p.cfg.Notifications.Enabled {
		return nil
	}
	rows, err := selectRecords(ctx, frag("select config from crud_configs where model = ? order by route", table))
	if err != nil {
		slog.WarnContext(ctx, "ptah: the notification rules were not read", "table", table, "error", err)
		return nil
	}
	for _, row := range rows {
		rules := asList(at(row["config"], "notifications", "rules"))
		if len(rules) == 0 {
			continue
		}
		out := &notificationRules{}
		for _, rule := range rules {
			if textAt(rule, "event") == event {
				out.rules = append(out.rules, rule)
			}
		}
		if len(out.rules) == 0 {
			return nil
		}
		restricted := false
		for _, c := range asList(at(row["config"], "cols")) {
			name := textAt(c, "colsNomeFisico")
			if phpEmpty(asMap(c)["colsPermission"]) {
				out.allow = append(out.allow, name)
			} else {
				restricted = restricted || name == "id"
			}
		}
		if !restricted {
			out.allow = append(out.allow, "id")
		}
		return out
	}
	return nil
}

// tell queues the notifications of an event of a record.
func (e *engine) tell(r *web.Request, rules *notificationRules, row Record) {
	if rules == nil {
		return
	}
	settings := e.app.cfg.Notifications
	company := e.app.bellCompany(r)
	if value, has := row["company_id"]; has {
		company = intValue(value)
	}
	actor, _ := userKey(e.user)
	for _, rule := range rules.rules {
		job, ok := rules.job(asMap(rule), row, actor, company)
		if !ok {
			continue
		}
		var err error
		if settings.Queue != "" {
			_, err = queue.OnConnection(settings.Queue).Dispatch(r, job)
		} else {
			_, err = queue.Dispatch(r, job)
		}
		if err != nil {
			slog.WarnContext(r, "ptah: a notification was not queued", "table", e.cfg.table, "error", err)
		}
	}
}

func (n *notificationRules) job(rule map[string]any, row Record, actor, company int64) (sendNotification, bool) {
	text := func(key string) string { return n.fill(phpString(rule[key]), row) }
	out := sendNotification{
		Audience: phpString(orElse(rule["audience"], "user")), Value: phpString(rule["audienceValue"]), Company: company,
		Notification: Notification{
			Title: text("title"), Body: text("body"), URL: text("url"), Type: phpString(orElse(rule["type"], "info")), Category: phpString(rule["category"]),
			Icon: phpString(rule["icon"]), ActionLabel: phpString(rule["actionLabel"]), Company: company,
		}.fitted(),
	}
	if phpEmpty(rule["notifySelf"]) {
		out.Except = actor
	}
	return out, out.Notification.Title != ""
}

var placeholder = regexp.MustCompile(`%(\w+)%`)

func (n *notificationRules) fill(template string, row Record) string {
	return placeholder.ReplaceAllStringFunc(template, func(match string) string {
		name := match[1 : len(match)-1]
		if !slices.Contains(n.allow, name) {
			return ""
		}
		text := phpString(row[name])
		if at, err := time.Parse("2006-01-02T15:04:05.999999", text); err == nil {
			return at.Format(time.DateTime)
		}
		return text
	})
}

type sendNotification struct {
	Audience, Value string
	Notification    Notification
	Company, Except int64
}

func (sendNotification) JobName() string { return "ptah.notification" }

func (sendNotification) JobOptions() queue.Options {
	return queue.Options{Tries: 2, Backoff: []time.Duration{30 * time.Second}}
}

// Handle never fails the job: a retry would send again to who already got it.
func (j sendNotification) Handle(ctx context.Context) error {
	p := servicesOf(ctx)
	var err error
	switch j.Audience {
	case "user":
		if user, valid := userKey(strings.TrimSpace(j.Value)); valid && user != j.Except {
			err = p.notify(ctx, user, j.Notification)
		}
	case "role":
		err = p.notifyRole(ctx, j.Value, j.Notification, j.Company, j.Except)
	case "staff":
		err = p.notifyStaff(ctx, j.Notification, j.Company, j.Except)
	}
	if err != nil {
		slog.WarnContext(ctx, "ptah: a notification of a screen was not delivered", "audience", j.Audience, "error", err)
	}
	return nil
}
