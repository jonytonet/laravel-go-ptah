package ptah

import (
	"strconv"
	"strings"

	"go.laravel.com/auth"
	"go.laravel.com/broadcast"
	"go.laravel.com/event"
	"go.laravel.com/routing"
	"go.laravel.com/web"
)

// A screen with broadcast in its config reloads when its event arrives:
//
//	"broadcast": {"enabled": true, "type": "private", "perCompany": true}
//
// The engine sends nothing by itself. The application says that something
// changed with ScreenChanged, in a hook or in a job.

// modelName is broadcast.model or, without it, the table: order_items is
// OrderItem.
func (cfg *screenConfig) modelName() string {
	if model := textAt(cfg.raw["broadcast"], "model"); model != "" {
		return model[strings.LastIndexAny(model, `\/`)+1:]
	}
	return modelOfTable(cfg.table)
}

func (cfg *screenConfig) defaultChannel() string {
	return "page-" + strings.ReplaceAll(snake(cfg.modelName()), "_", "-") + "-observer"
}

func broadcastKind(settings map[string]any) string {
	kind := textAt(settings, "type")
	if kind == "" && !phpEmpty(settings["private"]) {
		kind = "private"
	}
	if kind != "private" && kind != "presence" {
		kind = "public"
	}
	return kind
}

// listener is what the client listens to; nil when broadcast is off.
func (e *engine) listener() any {
	settings := objectAt(e.cfg.raw, "broadcast")
	if phpEmpty(settings["enabled"]) {
		return nil
	}
	kind := broadcastKind(settings)
	channel := firstFilled(textAt(settings, "channel"), e.cfg.defaultChannel())
	if e.company > 0 && !phpEmpty(settings["perCompany"]) {
		channel += "." + strconv.FormatInt(e.company, 10)
	}
	if strings.Contains(channel, ",") {
		return nil
	}
	return object{
		"type": kind, "channel": strings.TrimSpace(channel),
		"event": strings.TrimSpace(firstFilled(textAt(settings, "event"), ".page"+e.cfg.modelName()+"Observer")),
	}
}

// screenChanged has an empty payload: whoever receives it reloads the listing
// with their own permissions.
type screenChanged struct{ kind, channel, name string }

func (s screenChanged) BroadcastOn() []broadcast.Channel {
	switch s.kind {
	case "private":
		return []broadcast.Channel{broadcast.Private(s.channel)}
	case "presence":
		return []broadcast.Channel{broadcast.Presence(s.channel)}
	}
	return []broadcast.Channel{broadcast.Public(s.channel)}
}

func (s screenChanged) BroadcastWith() any  { return map[string]any{} }
func (s screenChanged) BroadcastAs() string { return s.name }

// ScreenChanged tells the browsers that show a screen to reload it. It does
// nothing when broadcast is off in the config of the screen.
func ScreenChanged(r *web.Request, screen string) error {
	e, err := servicesOf(r).load(r, screen)
	if e == nil || err != nil {
		return err
	}
	listener := e.listener()
	if listener == nil {
		return nil
	}
	return event.Dispatch(r, screenChanged{textAt(listener, "type"), textAt(listener, "channel"), strings.TrimPrefix(textAt(listener, "event"), ".")})
}

// channels authorizes the default private channels: whoever reads a screen
// listens to it, in the active company only.
func (p *Ptah) channels(channel *routing.Channels) {
	channel.PrivateRequest(notificationChannel+"{user}", p.ownsNotifications)
	seen := map[string]bool{}
	for _, s := range p.screens {
		name := (&screenConfig{table: s.table}).defaultChannel()
		if seen[name] {
			continue
		}
		seen[name] = true
		allows := func(r *web.Request) (bool, error) {
			if auth.ID(r) == "" {
				return false, nil
			}
			e, err := p.load(r, s.key)
			if e == nil || err != nil {
				return false, err
			}
			if company := r.PathValue("company"); company != "" && (e.company == 0 || company != strconv.FormatInt(e.company, 10)) {
				return false, nil
			}
			return p.can(r, s, Read)
		}
		channel.PrivateRequest(name, allows)
		channel.PrivateRequest(name+".{company}", allows)
	}
}
