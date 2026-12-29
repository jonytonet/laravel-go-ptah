package ptah

import (
	"cmp"
	"context"
	"slices"
	"time"

	"go.laravel.com/web"
)

// Panel is what a screen shows in place of its listing: cards with what is
// going on now, such as the health of the application. Whoever reads the screen
// sees it. See [Screen.Panel].
type Panel struct {
	// Show returns the panel as it is now.
	Show func(ctx context.Context) (PanelView, error)
	// Action is the text of a button that calls Run and shows the panel again.
	// Without one of the two there is no button. Whoever reads the screen may
	// use it, and ctx does not end when the person leaves the page.
	Action string
	Run    func(ctx context.Context) error
	// Refresh is how often an open page asks again: every minute by default, and
	// never when it is negative.
	Refresh time.Duration
}

// The tones of a panel and of its cards.
const (
	ToneSuccess = "success"
	ToneWarn    = "warn"
	ToneDanger  = "danger"
	TonePrimary = "primary"
	// ToneNone is for a mark without an answer.
	ToneNone = "none"
)

// PanelView is a panel at a moment.
type PanelView struct {
	// Title is the conclusion, such as "2 problems", and Tone its color.
	Title, Tone string
	// CheckedAt is when somebody looked. Zero is never.
	CheckedAt time.Time
	Cards     []PanelCard
}

// PanelCard is a card. The ones in the tones danger and warn come first, and
// larger.
type PanelCard struct {
	// Key is unique in the panel.
	Key, Label string
	Tone       string
	// Icon is a class of Boxicons, such as "bx bx-hdd".
	Icon string
	// Value is what matters, large: "12 GB". Text explains it.
	Value, Text string
	// Since is when it got this tone.
	Since time.Time
	// History is drawn as bars, from the oldest.
	History []PanelMark
}

// PanelMark is a period of the history of a card.
type PanelMark struct {
	From, To   time.Time
	Tone, Text string
}

// Panel makes the screen a panel, drawn by the page Ptah/Panel that ptah:install
// publishes. The table, the gate, and the menu of the screen stay as they are.
func (s *Screen) Panel(panel Panel) *Screen {
	s.panel = &panel
	return s.Component("Ptah/Panel")
}

func panelTime(at time.Time) any {
	if at.IsZero() {
		return nil
	}
	return at.UTC().Format(time.RFC3339)
}

func (x *Panel) runs() bool { return x.Run != nil && x.Action != "" }

// payload is the panel as the kit reads it.
func (x *Panel) payload(view PanelView) object {
	cards := []any{}
	for _, c := range view.Cards {
		marks := []any{}
		for _, m := range c.History {
			marks = append(marks, object{"from": panelTime(m.From), "to": panelTime(m.To), "tone": m.Tone, "text": m.Text})
		}
		cards = append(cards, object{
			"key": c.Key, "label": c.Label, "tone": c.Tone, "icon": c.Icon, "value": c.Value, "text": c.Text, "since": panelTime(c.Since), "history": marks,
		})
	}
	out := object{"title": view.Title, "tone": view.Tone, "checked_at": panelTime(view.CheckedAt), "poll_ms": nil, "action": nil, "cards": cards}
	if x.Refresh >= 0 {
		out["poll_ms"] = cmp.Or(x.Refresh, time.Minute).Milliseconds()
	}
	if x.runs() {
		out["action"] = x.Action
	}
	return object{"data": out}
}

// readPanel is the panel of the address, for who may read its screen.
func (p *Ptah) readPanel(r *web.Request) (*Panel, error) {
	s := p.screens.find(r.PathValue("screen"))
	if s == nil || s.panel == nil || s.panel.Show == nil {
		return nil, notFound()
	}
	return s.panel, p.authorize(r, s, Read)
}

func (p *Ptah) showPanel(r *web.Request) *web.Response {
	panel, err := p.readPanel(r)
	if err != nil {
		return web.Fail(err)
	}
	view, err := panel.Show(r)
	return sendAdmin(panel.payload(view), err)
}

func (p *Ptah) runPanel(r *web.Request) *web.Response {
	panel, err := p.readPanel(r)
	if err == nil && !panel.runs() {
		err = notFound()
	}
	if err == nil {
		err = panel.Run(context.WithoutCancel(r))
	}
	if err != nil {
		return web.Fail(err)
	}
	return p.showPanel(r)
}

func (p *Ptah) hasPanels() bool {
	return slices.ContainsFunc(p.screens, func(s *Screen) bool { return s.panel != nil })
}
