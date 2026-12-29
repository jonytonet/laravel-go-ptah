package ptah

import (
	"context"
	"html"
	"log/slog"
	"slices"
	"strings"

	"go.laravel.com/web"
)

// The search of the top bar (Ctrl+K). The browser already has the screens of
// the menu; this finds the records of the screens that opt in. Each screen
// answers through its own gate, company, and search.

const (
	globalSearchPath    = "/ptah/search"
	globalSearchMin     = 2
	globalSearchLongest = 100
	globalSearchLimit   = 5
)

func (p *Ptah) showGlobalSearch(r *web.Request) *web.Response {
	if !p.cfg.Menus.GlobalSearch {
		return web.Fail(notFound())
	}
	groups := []any{}
	term := []rune(strings.TrimSpace(textAt(requestQuery(r), "q")))
	if len(term) < globalSearchMin {
		return respond(object{"data": groups})
	}
	for _, s := range p.screens {
		if !s.globalSearch || s.page == "" {
			continue
		}
		group, err := p.searchScreen(r, s, string(term[:min(len(term), globalSearchLongest)]))
		if status := web.StatusOf(err); err != nil && status >= 400 && status < 500 {
			continue
		}
		if err != nil {
			// One broken screen does not take the others with it.
			slog.ErrorContext(r, "ptah: the global search failed", "screen", s.key, "error", err)
			continue
		}
		if group != nil {
			groups = append(groups, group)
		}
	}
	return respond(object{"data": groups})
}

// searchScreen is nil when the screen has nothing to show.
func (p *Ptah) searchScreen(r *web.Request, s *Screen, term string) (object, error) {
	e, err := p.openScreen(r, s.key, false)
	if err != nil {
		return nil, err
	}
	hits, err := e.searchHits(r, term)
	if len(hits) == 0 || err != nil {
		return nil, err
	}
	return object{"screen": s.key, "title": e.cfg.title, "url": s.page, "items": hits}, nil
}

func (e *engine) searchHits(ctx context.Context, term string) ([]any, error) {
	e.search = term
	q, err := e.listingQuery(ctx)
	if err != nil {
		return nil, err
	}
	q.orderBy = []string{e.name("id") + " desc"}
	rows, err := selectRecords(ctx, q.fragment(globalSearchLimit, 0))
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		e.strip(row)
	}
	cols := slices.DeleteFunc(e.comparable(), func(c *column) bool {
		return c.field == "id" || slices.Contains([]string{"boolean", "image", "file"}, c.kind) || c.renderer == "boolean" || c.renderer == "image"
	})
	shown, err := e.relationValues(ctx, cols, rows)
	if err != nil {
		return nil, err
	}
	hits := []any{}
	for i, row := range rows {
		id := scalarText(row["id"])
		var texts []string
		for _, c := range cols {
			if text := plainCell(e.app.cell(c, shown.at(c, i, row[c.field]), row)); text != "" && text != "—" && text != "-" {
				texts = append(texts, text)
			}
			if len(texts) == 3 {
				break
			}
		}
		if len(texts) == 0 {
			texts = []string{"#" + id}
		}
		hits = append(hits, object{"id": row["id"], "title": texts[0], "detail": strings.Join(texts[1:], " · "), "url": e.screen.page + "?f[id]=" + id})
	}
	return hits, nil
}

// plainCell is the text of a cell, without its markup.
func plainCell(markup string) string {
	// Bold, italic, and underline may be in the middle of a word.
	markup = strings.NewReplacer("<strong>", "", "</strong>", "", "<em>", "", "</em>", "", "<u>", "", "</u>", "").Replace(markup)
	text := []rune(strings.Join(strings.Fields(html.UnescapeString(markupInText.ReplaceAllString(markup, " "))), " "))
	return string(text[:min(len(text), 120)])
}
