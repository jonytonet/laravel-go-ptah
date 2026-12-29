package ptah

import (
	"context"
	"log/slog"
	"slices"
	"strconv"
	"strings"

	"go.laravel.com/web"
)

// BulkHandler runs a bulk action of a config. A config names it in method, as
// "Orders@bill": Orders is the name of the handler, and key is what follows
// the @. ids are only the ones the person can reach in the screen.
type BulkHandler func(ctx context.Context, ids []any, screen, key string) error

// bulkActions are the ones the person may run now; the trash has none.
func (e *engine) bulkActions() []map[string]any {
	var out []map[string]any
	for _, item := range asList(e.cfg.raw["bulkActions"]) {
		action := asMap(item)
		permission := strings.TrimSpace(textAt(action, "permission"))
		allowed := e.ability(permission)
		if permission == "" {
			allowed = e.perms.update
		}
		if textAt(action, "action") != "" && allowed && !e.trashed {
			out = append(out, action)
		}
	}
	return out
}

// matchingIDs are the ids of the whole filtered listing, up to a limit.
func (e *engine) matchingIDs(ctx context.Context) ([]any, error) {
	q, err := e.listingQuery(ctx)
	if err != nil {
		return nil, err
	}
	q.columns, q.orderBy = []string{e.name("id") + ` as "id"`}, []string{e.name("id") + " asc"}
	return idsOf(selectRecords(ctx, q.fragment(selectAllMax, 0)))
}

func idsOf(records []Record, err error) ([]any, error) {
	ids := []any{}
	for _, r := range records {
		ids = append(ids, r["id"])
	}
	return ids, err
}

// runAction runs delete, restore, force-delete, or a configured action. It
// returns the ids it did not process.
func (e *engine) runAction(r *web.Request, name string, ids []any) (ok bool, remaining []string, err error) {
	for _, id := range ids {
		if isScalar(id) && !isBool(id) {
			remaining = append(remaining, scalarText(id))
		}
	}
	if len(remaining) == 0 {
		return false, nil, nil
	}
	soft := e.cfg.softDeletes()
	inTrash, alive := frag(e.name("deleted_at")+" is not null"), frag(e.name("deleted_at")+" is null")
	table := quote(e.cfg.table)

	switch name {
	case "delete", "force-delete":
		if !e.perms.delete {
			return false, remaining, nil
		}
		force := name == "force-delete"
		blocked, reason, err := e.blockedRows(r, remaining)
		if err != nil {
			return false, nil, err
		}
		doomed := slices.DeleteFunc(slices.Clone(remaining), func(id string) bool { return slices.Contains(blocked, id) })
		where := e.reachIDs(doomed)
		statement := "delete from " + table
		switch {
		case soft && !force:
			statement = "update " + table + ` set "deleted_at" = current_timestamp`
			where = allOf(where, alive)
		case soft:
			// Only what is already in the trash goes for good.
			where = allOf(where, inTrash)
		}
		leaving, err := e.historyIDs(r, where)
		if err != nil {
			return false, nil, err
		}
		event := "deleted"
		if soft && force {
			event = "force_deleted"
		}
		var done int64
		err = e.app.together(r, func(ctx context.Context) error {
			rows, err := e.leavingRows(ctx, where)
			if err != nil {
				return err
			}
			if done, err = execute(ctx, frag(statement+" where "+where.sql, where.args...)); err != nil {
				return err
			}
			for _, row := range rows {
				if err := e.announce(ctx, r, event, row["id"], row, nil, ordered{}); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return false, nil, failed("deleting records of "+e.cfg.table, err)
		}
		for _, id := range leaving {
			e.recordHistory(r, id, "deleted", ordered{})
		}
		if done > 0 && force {
			e.say("danger", e.app.t("bulk_toast_force_deleted", "n", strconv.FormatInt(done, 10)))
		} else if done > 0 {
			e.say("warn", e.app.t("bulk_toast_deleted", "n", strconv.FormatInt(done, 10)))
		}
		if reason != "" {
			e.say("danger", reason)
		}
		return len(blocked) == 0, blocked, nil

	case "restore":
		if !e.perms.restore {
			return false, remaining, nil
		}
		if soft {
			where := allOf(e.reachIDs(remaining), inTrash)
			returning, err := e.historyIDs(r, where)
			if err != nil {
				return false, nil, err
			}
			err = e.app.together(r, func(ctx context.Context) error {
				rows, err := e.leavingRows(ctx, where)
				if err != nil {
					return err
				}
				if _, err := execute(ctx, frag("update "+table+` set "deleted_at" = null where `+where.sql, where.args...)); err != nil {
					return err
				}
				for _, row := range rows {
					row["deleted_at"] = nil
					if err := e.announce(ctx, r, "restored", row["id"], nil, row, ordered{}); err != nil {
						return err
					}
				}
				return nil
			})
			if err != nil {
				return false, nil, failed("restoring records of "+e.cfg.table, err)
			}
			for _, id := range returning {
				e.recordHistory(r, id, "restored", ordered{})
			}
		}
		e.say("success", e.app.t("bulk_toast_restored", "n", strconv.Itoa(len(remaining))))
		return true, nil, nil
	}

	for _, action := range e.bulkActions() {
		if textAt(action, "action") != name {
			continue
		}
		where := e.reachIDs(remaining)
		if soft {
			where = allOf(where, alive)
		}
		reached, err := idsOf(selectRecords(r, frag("select "+e.name("id")+` as "id" from `+table+" where "+where.sql+" order by 1", where.args...)))
		if err != nil || len(reached) == 0 {
			return false, remaining, err
		}
		class, key, _ := strings.Cut(textAt(action, "method"), "@")
		handler := e.app.bulk[class]
		if handler == nil {
			handler = e.app.bulk[class[strings.LastIndexAny(class, `\/`)+1:]]
		}
		if handler == nil {
			slog.WarnContext(r, "ptah: a bulk action has no registered handler", "action", name, "method", class)
		} else if err := handler(r, reached, e.screen.key, key); err != nil {
			slog.ErrorContext(r, "ptah: a bulk action failed", "action", name, "error", err)
		}
		return true, nil, nil
	}
	return false, remaining, nil
}

// reachIDs matches ids sent by the client, inside what the screen reaches.
func (e *engine) reachIDs(ids []string) fragment {
	return allOf(append(e.reach(), inList(e.name("id"), e.idKind(), listOf(ids), false))...)
}

func (e *engine) idKind() string {
	if c := e.cfg.tableColumn("id"); c != nil {
		return c.dataType
	}
	return "bigint"
}

// blockedRows are the ids the hooks keep, and the first reason.
func (e *engine) blockedRows(r *web.Request, ids []string) (blocked []string, reason string, err error) {
	if e.screen.hooks == nil {
		return nil, "", nil
	}
	where := e.reachIDs(ids)
	rows, err := selectRecords(r, frag("select * from "+quote(e.cfg.table)+" where "+where.sql, where.args...))
	if err != nil {
		return nil, "", err
	}
	h := e.hookContext(r)
	for _, row := range rows {
		if refusal := e.screen.hooks.deletionRefusal(h, row); refusal != "" {
			blocked = append(blocked, scalarText(row["id"]))
			reason = firstFilled(reason, refusal)
		}
	}
	return blocked, reason, nil
}

// historyIDs are the records a bulk action is about to change, when the table
// has a history.
func (e *engine) historyIDs(ctx context.Context, where fragment) ([]any, error) {
	if !e.app.screens.recordsHistory(e.cfg.table) {
		return nil, nil
	}
	return idsOf(selectRecords(ctx, frag("select "+e.name("id")+` as "id" from `+quote(e.cfg.table)+" where "+where.sql, where.args...)))
}
