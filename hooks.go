package ptah

import (
	"errors"
	"log/slog"

	"go.laravel.com/web"
)

// Hooks run around the writes of a screen. Set only the ones you need.
//
// A Before hook may change the data that goes to the database, already
// validated. Its error cancels the write: return [Abort] for a message, or
// [FieldErrors] for errors in the form. An After hook receives the record as
// it was stored, and may return a URL to send the person to.
type Hooks struct {
	BeforeCreate func(h *HookContext, data Record) error
	AfterCreate  func(h *HookContext, data, record Record) (redirect string, err error)
	// BeforeUpdate receives the record before the change.
	BeforeUpdate func(h *HookContext, data, record Record) error
	AfterUpdate  func(h *HookContext, data, record Record) (redirect string, err error)
	// BeforeDelete runs for each record; its error keeps that record.
	BeforeDelete func(h *HookContext, record Record) error
	// DeletionBlocked returns why a record cannot be deleted now, or "".
	DeletionBlocked func(h *HookContext, record Record) (reason string, err error)
}

// HookContext is the request that writes. It is a context.Context, so queries
// join the transaction of the write.
type HookContext struct {
	*web.Request
	Screen, Table string
}

type abortError string

func (e abortError) Error() string { return string(e) }

// Abort stops an operation with a message for the person.
func Abort(message string) error { return abortError(message) }

// FieldErrors stops a write with an error per field.
type FieldErrors map[string]string

func (e FieldErrors) Error() string {
	for _, field := range storedKeys(e) {
		return e[field]
	}
	return ""
}

// hookMessage is what the person reads. A failure the hook did not ask for is
// also logged.
func hookMessage(h *HookContext, hook string, err error) string {
	var abort abortError
	var fields FieldErrors
	if !errors.As(err, &abort) && !errors.As(err, &fields) {
		slog.ErrorContext(h, "ptah: a hook failed", "screen", h.Screen, "hook", hook, "error", err)
	}
	return err.Error()
}

// deletionRefusal is why a record cannot be deleted; empty when it can.
func (hooks *Hooks) deletionRefusal(h *HookContext, record Record) string {
	if hooks == nil {
		return ""
	}
	if hooks.DeletionBlocked != nil {
		reason, err := hooks.DeletionBlocked(h, record)
		if err != nil {
			return hookMessage(h, "DeletionBlocked", err)
		}
		if reason != "" {
			return reason
		}
	}
	if hooks.BeforeDelete != nil {
		if err := hooks.BeforeDelete(h, record); err != nil {
			return hookMessage(h, "BeforeDelete", err)
		}
	}
	return ""
}
