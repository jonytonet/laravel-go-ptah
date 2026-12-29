package webhooks

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/console"
	"go.laravel.com/crypt"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/httpclient"
	"go.laravel.com/queue"

	"github.com/jonytonet/laravel-go-ptah"
)

const (
	answerTimeout = 10 * time.Second
	// answerSize is how much of an answer is read, and answerKept how many
	// letters of it are stored.
	answerSize = 64 << 10
	answerKept = 500
	// lost is for how long a delivery may be "sending" before the process that
	// sent it is taken for dead.
	lost = 5 * time.Minute
	// round is for how long the command sends before it leaves the rest to the
	// next minute.
	round = 50 * time.Second
)

// waits are the times between the attempts: five attempts in all.
var waits = []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour}

type delivery struct {
	ID        int64
	WebhookID int64
	CompanyID *int64
	Event     string
	Body      string
	Attempts  int
}

func (delivery) TableName() string { return deliveriesTable }

// Sign is the value of X-Ptah-Signature.
func Sign(secret, timestamp string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp + "."))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// Verify reports whether a delivery came from who has the secret, in the last
// five minutes. header has the headers of the request, and body its bytes.
func Verify(secret string, header http.Header, body []byte) bool {
	timestamp := header.Get("X-Ptah-Timestamp")
	seconds, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil || time.Since(time.Unix(seconds, 0)).Abs() > 5*time.Minute {
		return false
	}
	return hmac.Equal([]byte(Sign(secret, timestamp, body)), []byte(header.Get("X-Ptah-Signature")))
}

// enqueue sends the deliveries in the queue. What does not get there waits for
// the schedule.
func enqueue(ctx context.Context, ids []int64) {
	for _, id := range ids {
		if _, err := queue.Dispatch(ctx, send{id}); err != nil {
			slog.WarnContext(ctx, "ptah: a webhook delivery did not go to the queue, and waits for the schedule", "delivery", id, "error", err)
		}
	}
}

func (j send) Handle(ctx context.Context) error {
	_, err := laravel.ServicesOf[*Plugin](ctx).deliver(ctx, j.DeliveryID)
	return err
}

// deliver makes an attempt, and reports whether the receiver accepted it. Of
// the ones that try the same delivery at the same time, only one sends it.
func (p *Plugin) deliver(ctx context.Context, id int64) (bool, error) {
	now := date.Now(ctx).UTC()
	claimed, err := db.Table(deliveriesTable).WhereEq("id", id).WhereEq("status", "waiting").WhereLe("next_attempt_at", now).
		Update(ctx, db.Values{"status": "sending", "attempts": db.Raw("attempts + 1"), "updated_at": now})
	if err != nil || claimed == 0 {
		return false, err
	}
	d, err := db.Table(deliveriesTable).Find[delivery](ctx, id)
	if err != nil {
		return false, err
	}
	hooks, err := db.Table(hooksTable).WhereEq("id", d.WebhookID).WhereNull("deleted_at").Get[webhook](ctx)
	if err != nil {
		return false, err
	}
	if len(hooks) == 0 || !hooks[0].IsActive {
		return false, p.finish(ctx, d, "failed", nil, p.say("The webhook is off or was deleted.", "O webhook está desligado ou foi excluído."), 0)
	}

	code, answer := p.post(ctx, d, hooks[0])
	var status any
	if code > 0 {
		status = code
	}
	if code >= 200 && code < 300 {
		return true, p.finish(ctx, d, "sent", status, answer, 0)
	}
	if d.Attempts <= len(waits) {
		return false, p.finish(ctx, d, "waiting", status, answer, waits[d.Attempts-1])
	}
	if err := p.finish(ctx, d, "failed", status, answer, 0); err != nil {
		return false, err
	}
	p.warn(ctx, d, hooks[0])
	return false, nil
}

func (p *Plugin) finish(ctx context.Context, d delivery, status string, code any, answer string, wait time.Duration) error {
	now := date.Now(ctx).UTC()
	var next any
	if wait > 0 {
		next = now.Add(wait)
	}
	_, err := db.Table(deliveriesTable).WhereEq("id", d.ID).
		Update(ctx, db.Values{"status": status, "response_code": code, "response": stored(answer), "next_attempt_at": next, "updated_at": now})
	return err
}

// stored is the start of an answer, as a column of text accepts it.
func stored(answer string) string {
	letters := []rune(strings.ReplaceAll(strings.ToValidUTF8(answer, ""), "\x00", ""))
	return strings.TrimSpace(string(letters[:min(len(letters), answerKept)]))
}

// warn tells the MASTERs, once a day for each webhook.
func (p *Plugin) warn(ctx context.Context, d delivery, w webhook) {
	host := w.URL
	if at, err := url.Parse(w.URL); err == nil {
		host = at.Hostname()
	}
	notice := ptah.Notification{
		Type: "danger", Category: "webhooks", Icon: "bx bx-broadcast", URL: "/ptah-webhook-deliveries",
		Title:       p.say("A webhook delivery failed", "Uma entrega de webhook falhou"),
		Body:        p.say(host+" did not accept it after 5 attempts.", host+" não aceitou depois de 5 tentativas."),
		ActionLabel: p.say("See the deliveries", "Ver as entregas"),
		DedupeKey:   "webhooks:" + strconv.FormatInt(d.WebhookID, 10) + ":" + date.Now(ctx).UTC().Format("2006-01-02"),
	}
	if w.CompanyID != nil {
		notice.Company = *w.CompanyID
	}
	if err := ptah.NotifyMasters(ctx, notice); err != nil {
		slog.WarnContext(ctx, "ptah: nobody was told about a webhook that failed", "webhook", d.WebhookID, "error", err)
	}
}

var errInternal = errors.New("the address is in the internal network")

// guard refuses the internal network, and remembers that it did: the error of the
// client does not say why a connection failed.
type guard struct{ refused atomic.Bool }

// post sends the delivery. The code is zero when nobody answered.
func (p *Plugin) post(ctx context.Context, d delivery, w webhook) (int, string) {
	if why := p.refusal(ctx, w.URL); why != "" {
		return 0, why
	}
	secret, err := crypt.DecryptString(ctx, w.Secret)
	if err != nil {
		return 0, p.say("The secret cannot be read: APP_KEY changed. Type it again.", "O segredo não pode ser lido: a APP_KEY mudou. Digite-o de novo.")
	}
	at, _ := url.Parse(w.URL)
	timestamp := strconv.FormatInt(date.Now(ctx).Unix(), 10)
	var watch *guard
	if !p.open(ctx, at.Hostname()) {
		watch = &guard{}
	}
	// Not with ConnectTimeout: it replaces the transport, and the guard with it.
	res, err := httpclient.Transport(transport(watch)).
		CheckRedirect(func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }).
		Timeout(answerTimeout).UserAgent("ptah-webhooks").
		Headers(map[string]string{
			"X-Ptah-Event": d.Event, "X-Ptah-Delivery": strconv.FormatInt(d.ID, 10), "X-Ptah-Timestamp": timestamp,
			"X-Ptah-Signature": Sign(secret, timestamp, []byte(d.Body)),
		}).
		Body([]byte(d.Body), "application/json").Post(ctx, w.URL)
	switch {
	case err != nil && watch != nil && watch.refused.Load():
		return 0, p.say("Refused: the address is in the internal network.", "Recusado: o endereço é da rede interna.")
	case err != nil:
		slog.InfoContext(ctx, "ptah: a webhook did not answer", "delivery", d.ID, "error", err)
		return 0, p.say("No answer from the address.", "O endereço não respondeu.")
	}
	return res.Status, res.Text()
}

// transport connects without a proxy, which would hide the address, and reads
// only the start of an answer. Without a guard, any address is good.
func transport(watch *guard) http.RoundTripper {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	if watch != nil {
		// Control sees the address after the name was resolved, so a name that
		// changes of address between a check and the connection does not pass.
		dialer.Control = func(_, address string, _ syscall.RawConn) error {
			if at, err := netip.ParseAddrPort(address); err != nil || !isPublic(at.Addr()) {
				watch.refused.Store(true)
				return errInternal
			}
			return nil
		}
	}
	return shortAnswers{&http.Transport{DialContext: dialer.DialContext, TLSHandshakeTimeout: 5 * time.Second, DisableKeepAlives: true}}
}

type shortAnswers struct{ next http.RoundTripper }

func (s shortAnswers) RoundTrip(req *http.Request) (*http.Response, error) {
	res, err := s.next.RoundTrip(req)
	if err == nil {
		res.Body = struct {
			io.Reader
			io.Closer
		}{io.LimitReader(res.Body, answerSize), res.Body}
		res.ContentLength = -1
	}
	return res, err
}

var (
	reservedV4 = prefixes("0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12", "192.0.0.0/24", "192.0.2.0/24",
		"192.88.99.0/24", "192.168.0.0/16", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/3")
	// The internet uses 2000::/3. These parts of it carry an IPv4 address
	// inside, or are not for use.
	publicV6   = netip.MustParsePrefix("2000::/3")
	reservedV6 = prefixes("2001::/23", "2001:db8::/32", "2002::/16", "3fff::/20")
)

func prefixes(list ...string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(list))
	for _, text := range list {
		out = append(out, netip.MustParsePrefix(text))
	}
	return out
}

// isPublic reports an address of the internet.
func isPublic(address netip.Addr) bool {
	address = address.Unmap().WithZone("")
	reserved := reservedV4
	if address.Is6() {
		if !publicV6.Contains(address) {
			return false
		}
		reserved = reservedV6
	}
	for _, prefix := range reserved {
		if prefix.Contains(address) {
			return false
		}
	}
	return address.IsValid()
}

type sendWaiting struct{}

func (*sendWaiting) Name() string { return "ptah:webhooks-send" }
func (*sendWaiting) Description() string {
	return "Send the webhook deliveries that are waiting, and try again the ones that failed"
}

func (*sendWaiting) Run(ctx context.Context, c *console.Console) error {
	p, started, now := laravel.ServicesOf[*Plugin](ctx), time.Now(), date.Now(ctx).UTC()
	if _, err := db.Table(deliveriesTable).WhereEq("status", "sending").WhereLt("updated_at", now.Add(-lost)).
		Update(ctx, db.Values{"status": "waiting", "next_attempt_at": now, "updated_at": now}); err != nil {
		return err
	}
	due, err := db.Table(deliveriesTable).WhereEq("status", "waiting").WhereLe("next_attempt_at", now).OrderBy("next_attempt_at").OrderBy("id").
		Limit(1000).Get[delivery](ctx)
	if err != nil {
		return err
	}
	sent, tried := 0, 0
	for _, d := range due {
		if time.Since(started) > round {
			break
		}
		accepted, err := p.deliver(ctx, d.ID)
		if err != nil {
			return err
		}
		tried++
		if accepted {
			sent++
		}
	}
	c.Successf("%d deliveries sent, %d not accepted.", sent, tried-sent)
	return nil
}

type prune struct{ days int }

func (*prune) Name() string { return "ptah:webhooks-prune" }
func (*prune) Description() string {
	return "Delete the old webhook deliveries that were sent or failed"
}

func (x *prune) Flags(flags *flag.FlagSet) {
	flags.IntVar(&x.days, "days", 0, "Delete the deliveries of more than this many `days` ago (default: what the plugin keeps)")
}

func (x *prune) Run(ctx context.Context, c *console.Console) error {
	keep := laravel.ServicesOf[*Plugin](ctx).keep
	if x.days > 0 {
		keep = time.Duration(x.days) * 24 * time.Hour
	}
	deleted, err := db.Table(deliveriesTable).WhereIn("status", []string{"sent", "failed"}).WhereLt("created_at", date.Now(ctx).UTC().Add(-keep)).Delete(ctx)
	if err != nil {
		return err
	}
	c.Successf("Deleted %d webhook deliveries.", deleted)
	return nil
}
