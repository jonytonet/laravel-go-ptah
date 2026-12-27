package ptah

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"go.laravel.com/web"
)

// A detail screen lists the records that belong to one record, from the
// masterDetail of a config:
//
//	"masterDetail": [{"model": "TicketNote", "foreignKey": "ticket_id", "title": "Notes"}]
//
// Its key is parent..id.index. The client names only the record and the index;
// the table and the lock foreignKey = id come from the config of the parent, in
// the server, in every request. Whoever cannot open the parent, or the record,
// gets the answer the parent gives.

const maxDetailDepth = 4

type detail struct{ table, foreignKey, title string }

// parseDetailKey takes only canonical numbers, so a detail has one key.
func parseDetailKey(key string) (parent, id string, index int, ok bool) {
	i := strings.LastIndex(key, "..")
	if i <= 0 || strings.Count(key, "..") > maxDetailDepth {
		return "", "", 0, false
	}
	id, position, _ := strings.Cut(key[i+2:], ".")
	canonical := func(text string, limit int) bool {
		return text != "" && len(text) <= limit && keep(text, isDigit) == text && (text == "0" || text[0] != '0')
	}
	if !canonical(id, 18) || id == "0" || !canonical(position, 4) {
		return "", "", 0, false
	}
	index, _ = strconv.Atoi(position)
	return key[:i], id, index, true
}

func (cfg *screenConfig) detail(index int) (detail, bool) {
	entries := asList(cfg.raw["masterDetail"])
	if index >= len(entries) {
		return detail{}, false
	}
	text := func(key string) string {
		value, _ := at(entries[index], key).(string)
		return strings.TrimSpace(value)
	}
	d := detail{table: firstFilled(text("table"), text("model")), foreignKey: text("foreignKey"), title: text("title")}
	return d, d.table != "" && isPlain(d.foreignKey)
}

// screen finds a registered screen, or builds a detail screen; nil for none.
func (p *Ptah) screen(ctx context.Context, key string, openParent func(key string) (*engine, error)) (*Screen, error) {
	if s := p.screens.find(key); s != nil {
		return s, nil
	}
	parentKey, id, index, ok := parseDetailKey(key)
	if !ok {
		return nil, nil
	}
	parent, err := openParent(parentKey)
	if parent == nil || err != nil {
		return nil, err
	}
	d, ok := parent.cfg.detail(index)
	if !ok {
		return nil, nil
	}
	if ok, err := parent.reaches(ctx, id); !ok || err != nil {
		return nil, err
	}
	table, err := parent.scope.catalog.tableOf(ctx, d.table)
	if table == "" || err != nil {
		return nil, err
	}
	if ok, err := parent.scope.catalog.has(ctx, table, d.foreignKey); !ok || err != nil {
		return nil, err
	}

	// The gate and the hooks are those of the first screen of the same table.
	s := Screen{table: table}
	if registered := p.screens.byTable(table); registered != nil {
		s = *registered
	}
	route := parent.screen.route()
	s.key, s.page, s.configRoute, s.hiddenFromMenu = key, "", &route, true
	s.locked = []lockedFilter{{d.foreignKey, id}}
	return &s, nil
}

// reaches reports whether the screen has the record; in the trash too, when
// the screen shows the trash.
func (e *engine) reaches(ctx context.Context, id string) (bool, error) {
	where, ok := e.reachID(id)
	if !ok {
		return false, nil
	}
	if e.cfg.softDeletes() && !e.cfg.allows("restore") {
		where = allOf(where, frag(e.name("deleted_at")+" is null"))
	}
	found, err := firstRecord(ctx, frag("select 1 as found from "+quote(e.cfg.table)+" where "+where.sql+" limit 1", where.args...))
	return found != nil, err
}

// showDetails lists the detail screens of a record. One this person cannot
// open comes with available: false.
func (p *Ptah) showDetails(r *web.Request) *web.Response {
	e, err := p.prepare(r, Read, "")
	if err != nil {
		return web.Fail(err)
	}
	id := r.PathValue("id")
	if phpEmpty(e.cfg.raw["masterDetail"]) || !isRowID(id) || strings.Trim(id, "0") == "" {
		return web.Fail(notFound())
	}
	if ok, err := e.reaches(r, id); err != nil {
		return web.Fail(err)
	} else if !ok {
		return web.Fail(notFound())
	}
	out := []any{}
	for i := range asList(e.cfg.raw["masterDetail"]) {
		d, ok := e.cfg.detail(i)
		if !ok {
			continue
		}
		key := e.screen.key + ".." + strings.TrimLeft(id, "0") + "." + strconv.Itoa(i)
		child, err := p.prepareScreen(r, key, Read, "")
		if status := web.StatusOf(err); err != nil && (status < http.StatusBadRequest || status >= http.StatusInternalServerError) {
			return web.Fail(err)
		}
		title := d.title
		if title == "" && child != nil {
			title = child.cfg.title
		}
		out = append(out, object{"index": int64(i), "title": title, "screen": key, "available": child != nil})
	}
	return respond(object{"data": out})
}

// isRowID reports an id as the client may send it: digits only.
func isRowID(text string) bool { return text != "" && keep(text, isDigit) == text }
