package ptah

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"

	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/web"
)

// hookFailure is the error of a hook.
type hookFailure struct {
	hook string
	err  error
}

func (f *hookFailure) Error() string { return f.err.Error() }
func (f *hookFailure) Unwrap() error { return f.err }

// valueProblems are the values the columns cannot hold, by field.
type valueProblems map[string]any

func (v valueProblems) Error() string {
	for _, field := range storedKeys(v) {
		return scalarText(v[field])
	}
	return ""
}

func (e *engine) hookContext(r *web.Request) *HookContext {
	return &HookContext{Request: r, Screen: e.screen.key, Table: e.cfg.table}
}

// put creates a record, or changes current, with everything a write of the
// form has: the hooks, the types of the columns, the company and the locks, and
// the history. stored reports whether the record reached the database; the
// error of an After hook comes after that.
func (e *engine) put(r *web.Request, data, current Record) (id any, redirect string, stored bool, err error) {
	return e.putChecked(r, data, current, nil)
}

// putChecked is put with a last look at the record, locked, before the write.
func (e *engine) putChecked(r *web.Request, data, current Record, check func(now Record, values *assignments) error) (id any, redirect string, stored bool, err error) {
	h, hooks := e.hookContext(r), e.screen.hooks
	if hooks == nil {
		hooks = &Hooks{}
	}
	if current == nil && hooks.BeforeCreate != nil {
		if err := hooks.BeforeCreate(h, data); err != nil {
			return nil, "", false, &hookFailure{"BeforeCreate", err}
		}
	} else if current != nil && hooks.BeforeUpdate != nil {
		if err := hooks.BeforeUpdate(h, data, current); err != nil {
			return nil, "", false, &hookFailure{"BeforeUpdate", err}
		}
	}
	values, problems := e.typed(data)
	if len(problems) > 0 {
		return nil, "", false, valueProblems(problems)
	}
	e.stamp(&values, current == nil)

	var before Record
	recorded, event := e.app.screens.recordsHistory(e.cfg.table), "created"
	if current != nil {
		event = "updated"
	}
	rules := e.app.rulesOf(r, e.cfg.table, event)
	if (recorded || rules != nil) && current != nil {
		if before, err = e.wholeRecord(r, current["id"]); err != nil {
			return nil, "", false, err
		}
	}
	write := func(ctx context.Context) error {
		if check != nil && current != nil {
			id, err = e.writeUnlessMoved(ctx, values, current, check)
		} else {
			id, err = e.write(ctx, values, current)
		}
		return err
	}
	var links ordered
	if slices.ContainsFunc(e.cfg.form(), (*column).isLinks) {
		// The record and its links are stored together, or none is.
		err = db.Transaction(r, func(ctx context.Context) error {
			if err := write(ctx); err != nil {
				return err
			}
			var err error
			links, err = e.saveLinks(ctx, id, data)
			return err
		})
	} else {
		err = write(r)
	}
	if err != nil {
		return nil, "", false, err
	}
	if recorded || rules != nil {
		after, err := e.wholeRecord(r, id)
		if err != nil {
			return id, "", true, err
		}
		changed := current == nil || len(e.changes(before, after).keys) > 0 || len(links.keys) > 0
		written := maps.Clone(after)
		if current == nil {
			maps.DeleteFunc(written, func(field string, _ any) bool { return !values.has(field) })
		}
		if recorded && changed {
			changes := e.changes(before, written)
			for _, field := range links.keys {
				if !e.cfg.isHidden(field) {
					changes.set(field, links.values[field])
				}
			}
			e.recordHistory(r, id, event, changes)
		}
		if changed {
			e.tell(r, rules, after)
		}
	}

	name, after := "AfterCreate", hooks.AfterCreate
	if current != nil {
		name, after = "AfterUpdate", hooks.AfterUpdate
	}
	if after == nil {
		return id, "", true, nil
	}
	record, err := e.record(r, scalarText(id))
	if err != nil {
		return id, "", true, err
	}
	if redirect, err = after(h, data, record); err != nil {
		return id, "", true, &hookFailure{name, err}
	}
	if !isSafeURL(redirect) {
		redirect = ""
	}
	return id, redirect, true, nil
}

func (e *engine) wholeRecord(ctx context.Context, id any) (Record, error) {
	where, ok := e.reachID(scalarText(id))
	if !ok {
		return nil, nil
	}
	return firstRecord(ctx, frag("select * from "+quote(e.cfg.table)+" where "+where.sql, where.args...))
}

// putMessage is why put failed, in one text. The error of the database, which
// has SQL and values, only shows in debug mode.
func (e *engine) putMessage(r *web.Request, err error) string {
	var hook *hookFailure
	var problems valueProblems
	switch {
	case errors.As(err, &hook):
		return hookMessage(e.hookContext(r), hook.hook, hook.err)
	case errors.As(err, &problems):
		return problems.Error()
	}
	slog.ErrorContext(r, "ptah: a write failed", "screen", e.screen.key, "error", err)
	if config.From(r).App.Debug {
		return e.app.t("crud_save_error", "message", err.Error())
	}
	return e.app.t("crud_save_error_generic")
}
