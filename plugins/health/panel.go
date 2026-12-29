package health

import (
	"context"
	"fmt"
	"slices"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/db"

	"github.com/jonytonet/laravel-go-ptah"
)

// The history of a check is a line for each half hour: how many times it ran,
// and how many found a problem.
const (
	period = 30 * time.Minute
	// marks are 24 hours and the half hour that is going on.
	marks = 49
)

type past struct {
	Name           string
	StartedAt      time.Time
	Runs, Problems int
}

func (past) TableName() string { return historyTable }

// remember adds a run to the history, and drops what the screen no longer shows.
func (p *Plugin) remember(ctx context.Context, results []result) error {
	started := date.Now(ctx).UTC().Truncate(period)
	for _, r := range results {
		line := func() *db.Query { return db.Table(historyTable).WhereEq("name", r.name).WhereEq("started_at", started) }
		if _, err := db.Table(historyTable).InsertOrIgnore(ctx, db.Values{"name": r.name, "started_at": started}); err != nil {
			return err
		}
		if _, err := line().Increment(ctx, "runs", 1); err != nil {
			return err
		}
		if r.problem {
			if _, err := line().Increment(ctx, "problems", 1); err != nil {
				return err
			}
		}
	}
	_, err := db.Table(historyTable).WhereLt("started_at", started.Add(-marks*period)).Delete(ctx)
	return err
}

// history is the line of bars of a check.
func (p *Plugin) history(name string, lines []past, now time.Time) []ptah.PanelMark {
	out := make([]ptah.PanelMark, marks)
	for i := range out {
		from := now.Truncate(period).Add(time.Duration(i-marks+1) * period)
		mark := ptah.PanelMark{From: from, To: from.Add(period), Tone: ptah.ToneNone}
		if at := slices.IndexFunc(lines, func(l past) bool { return l.Name == name && l.StartedAt.Equal(from) }); at >= 0 && lines[at].Runs > 0 {
			mark.Tone, mark.Text = p.period(lines[at].Runs, lines[at].Problems)
		}
		out[i] = mark
	}
	return out
}

// period says what happened in half an hour.
func (p *Plugin) period(runs, problems int) (tone, text string) {
	text = fmt.Sprintf(p.say("%d checks", "%d verificações"), runs)
	if runs == 1 {
		text = p.say("1 check", "1 verificação")
	}
	switch {
	case problems == 0:
		return ptah.ToneSuccess, text
	case problems < runs:
		tone = ptah.ToneWarn
	default:
		tone = ptah.ToneDanger
	}
	return tone, text + fmt.Sprintf(p.say(", %d with a problem", ", %d com problema"), problems)
}

type stored struct {
	Name, Label, Status, Value string
	Message                    *string
	CheckedAt, ChangedAt       *time.Time
}

func (stored) TableName() string { return checksTable }

// panel is the screen.
func (p *Plugin) panel(ctx context.Context) (ptah.PanelView, error) {
	now := date.Now(ctx).UTC()
	found, err := db.Table(checksTable).OrderBy("id").Get[stored](ctx)
	if err != nil {
		return ptah.PanelView{}, err
	}
	lines, err := db.Table(historyTable).Where("started_at", ">", now.Truncate(period).Add(-marks*period)).Get[past](ctx)
	if err != nil {
		return ptah.PanelView{}, err
	}
	known := append(append(p.own(), p.checks...), check{name: "schedule", icon: "bx bx-time-five"})
	place := func(s stored) int { return slices.IndexFunc(known, func(c check) bool { return c.name == s.Name }) }
	slices.SortStableFunc(found, func(a, b stored) int { return place(a) - place(b) })

	view, wrong := ptah.PanelView{}, 0
	for _, s := range found {
		at := place(s)
		if at < 0 {
			continue // a check that is gone, until the next run
		}
		card := ptah.PanelCard{
			Key: s.Name, Label: s.Label, Tone: ptah.ToneSuccess, Icon: known[at].icon, Value: s.Value, Text: text(s.Message), Since: moment(s.ChangedAt),
			History: p.history(s.Name, lines, now),
		}
		if s.Status != "ok" {
			card.Tone, wrong = ptah.ToneDanger, wrong+1
		}
		if card.Value == "" && s.Status == "ok" {
			card.Value = "OK"
		} else if card.Value == "" {
			card.Value = p.say("Problem", "Problema")
		}
		if checked := moment(s.CheckedAt); checked.After(view.CheckedAt) {
			view.CheckedAt = checked
		}
		view.Cards = append(view.Cards, card)
	}
	view.Title, view.Tone = p.conclusion(wrong, !view.CheckedAt.IsZero())
	return view, nil
}

func (p *Plugin) conclusion(wrong int, checked bool) (title, tone string) {
	switch {
	case wrong == 1:
		return p.say("1 problem", "1 problema"), ptah.ToneDanger
	case wrong > 1:
		return fmt.Sprintf(p.say("%d problems", "%d problemas"), wrong), ptah.ToneDanger
	case !checked:
		return p.say("Nothing was checked yet", "Nada foi verificado ainda"), ptah.TonePrimary
	}
	return p.say("Everything is working", "Tudo funcionando"), ptah.ToneSuccess
}

func text(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func moment(at *time.Time) time.Time {
	if at == nil {
		return time.Time{}
	}
	return *at
}
