package ptah

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"go.laravel.com/auth"
	"go.laravel.com/web"
)

// Entering as another user, to see what they see and help them. The session is
// the only state: who is really there, and the company to come back to.

const (
	impersonationSession = "ptah.impersonation"
	impersonationObject  = "ptah.impersonate"
	impersonationPath    = "/ptah-impersonation"
	// historyBy is the key of the second person in the changes of a history
	// entry, with their ID and name.
	historyBy    = "@by"
	reasonLength = 500
)

// Impersonator is who is really there while somebody is inside the account of
// another person.
type Impersonator struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	// UserID and UserName are the person whose account it is.
	UserID   int64  `json:"user_id"`
	UserName string `json:"user_name"`
	// Company is the active company to come back to.
	Company int64 `json:"company"`
}

// ImpersonatorOf is who is really behind a request, or nil. The logins of both
// ways dispatch auth.LoggedIn: a listener that keeps the last login asks here
// first.
func ImpersonatorOf(r *web.Request) *Impersonator {
	if !r.HasSession() {
		return nil
	}
	state, ok := r.Session().Value[Impersonator](impersonationSession)
	// Only while the session still belongs to the account that was entered.
	if user, known := userKey(auth.ID(r)); !ok || !known || user != state.UserID {
		return nil
	}
	return &state
}

func (p *Ptah) impersonationOn() bool {
	return p.cfg.Impersonation && p.cfg.Permissions && p.accounts != nil
}

// mayImpersonate reports whether the person may enter as somebody else: a
// MASTER, or who can read ptah.impersonate.
func (p *Ptah) mayImpersonate(r *web.Request) (bool, error) {
	if !p.impersonationOn() || ImpersonatorOf(r) != nil {
		return false, nil
	}
	if master, err := p.isMaster(r); master || err != nil {
		return master, err
	}
	return p.canDo(r, impersonationObject, Read)
}

// mayEnter reports whether this account is one that may be entered: never
// one's own, and never a MASTER.
func (p *Ptah) mayEnter(r *web.Request, user int64) (bool, error) {
	if me, known := userKey(auth.ID(r)); !known || me == user {
		return false, nil
	}
	master, err := p.userIsMaster(r, user)
	return !master, err
}

func (p *Ptah) startImpersonation(r *web.Request) *web.Response {
	allowed, err := p.mayImpersonate(r)
	if err != nil {
		return web.Fail(err)
	}
	if !allowed {
		return web.Fail(web.Errorf(http.StatusForbidden, "%s", p.t("permission_denied")))
	}
	body := requestBody(r)
	target, err := firstRecord(r, frag("select id, name from users where id = ?", wholeAt(body, "user_id")))
	if err == nil && target == nil {
		err = notFound()
	}
	if err != nil {
		return web.Fail(err)
	}
	refuse := func(message string) *web.Response {
		return unprocessable(object{"ok": false, "message": message, "errors": object{"reason": []any{message}}})
	}
	reason := strings.TrimSpace(plainText(body, "reason"))
	if reason == "" || isLonger(reason, reasonLength) {
		return refuse(p.t("impersonate_reason_required", "max", strconv.Itoa(reasonLength)))
	}
	me, err := p.myAccount(r)
	if err != nil {
		return web.Fail(err)
	}
	state := Impersonator{ID: me.id, Name: me.text("name"), UserID: intValue(target["id"]), UserName: textAt(target, "name"), Company: p.sessionCompany(r)}
	free, err := p.mayEnter(r, state.UserID)
	if err != nil {
		return web.Fail(err)
	}
	if !free {
		if err := p.auditImpersonation(r, state, "impersonate_start", reason, "denied"); err != nil {
			return web.Fail(err)
		}
		return refuse(p.t("impersonate_refused"))
	}
	if err := p.auditImpersonation(r, state, "impersonate_start", reason, "granted"); err != nil {
		return web.Fail(err)
	}
	if err := p.switchTo(r, state.UserID, &state); err != nil {
		return web.Fail(err)
	}
	return respond(object{"ok": true, "redirect": p.home()})
}

func (p *Ptah) stopImpersonation(r *web.Request) *web.Response {
	if state := ImpersonatorOf(r); state != nil {
		if err := p.endImpersonation(r); err != nil {
			return web.Fail(err)
		}
		exists, err := anyRow(r, frag("select 1 as hit from users where id = ?", state.ID))
		if err != nil {
			return web.Fail(err)
		}
		if !exists {
			if err := auth.LogoutCurrentDevice(r); err != nil {
				return web.Fail(err)
			}
			return respond(object{"ok": true, "redirect": "/login"})
		}
		if err := p.switchTo(r, state.ID, nil); err != nil {
			return web.Fail(err)
		}
		if state.Company > 0 {
			r.Session().Put(p.cfg.CompanySessionKey, state.Company)
		}
	}
	master, err := p.isMaster(r)
	if err != nil {
		return web.Fail(err)
	}
	redirect := p.home()
	if master {
		redirect = "/ptah-users-acl"
	}
	return respond(object{"ok": true, "redirect": redirect})
}

// switchTo puts another person in the session. What belongs to the one before
// does not come along.
func (p *Ptah) switchTo(r *web.Request, user int64, state *Impersonator) error {
	session := r.Session()
	session.Forget(impersonationSession, p.cfg.CompanySessionKey, "url.intended", pendingUser, pendingNotice, pendingTOTP)
	if state != nil {
		// Before the login: its listeners can tell it from a login of the person.
		session.Put(impersonationSession, *state)
	}
	forgetNotes(r, "")
	return p.accounts.loginAs(r, strconv.FormatInt(user, 10))
}

// endImpersonation closes the audit, also when the person signs out from
// inside the other account.
func (p *Ptah) endImpersonation(r *web.Request) error {
	state := ImpersonatorOf(r)
	if state == nil {
		return nil
	}
	if err := p.auditImpersonation(r, *state, "impersonate_stop", "", "granted"); err != nil {
		return err
	}
	r.Session().Forget(impersonationSession)
	return nil
}

// leave signs out. Inside another account it is only of this browser: a full
// logout also ends the remember cookies of the person whose account it is.
func (p *Ptah) leave(r *web.Request) error {
	if ImpersonatorOf(r) == nil {
		return auth.Logout(r)
	}
	if err := p.endImpersonation(r); err != nil {
		return err
	}
	return auth.LogoutCurrentDevice(r)
}

// auditImpersonation is not optional: without this row nobody enters.
func (p *Ptah) auditImpersonation(r *web.Request, state Impersonator, action, reason, result string) error {
	company, err := p.currentCompany(r)
	if err != nil {
		return err
	}
	about := object{"user_id": state.UserID, "user_name": state.UserName}
	if reason != "" {
		about["reason"] = reason
	}
	return insertAudit(r, state.ID, company, impersonationObject, action, result, about)
}

// impersonationDetail is what the audit screen says of one of these entries:
// "Maria (#5): the reason". It is empty for the others.
func impersonationDetail(row Record) string {
	about := asMap(row["context"])
	if text, ok := row["context"].(string); ok {
		decoded, _ := decodeJSON([]byte(text))
		about = asMap(decoded)
	}
	if textAt(row, "resource_key") != impersonationObject || about["user_id"] == nil {
		return ""
	}
	out := strings.TrimSpace(textAt(about, "user_name") + " (#" + scalarText(about["user_id"]) + ")")
	if about["reason"] != nil {
		out += ": " + scalarText(about["reason"])
	}
	return out
}

// RequireOwnAccount refuses a route while somebody is inside the account of
// another person. Use it in the sensitive pages of the application, such as
// API tokens and payments; the profile of the package is locked already.
func RequireOwnAccount() web.Middleware {
	return web.MiddlewareFunc(func(r *web.Request, next web.Next) *web.Response {
		if ImpersonatorOf(r) == nil {
			return next(r)
		}
		message := servicesOf(r).t("impersonate_locked")
		if !r.WantsJSON() {
			return web.Fail(web.Errorf(http.StatusForbidden, "%s", message))
		}
		return respond(object{"message": message, "error": "impersonating"}).WithStatus(http.StatusForbidden)
	})
}

// own locks a change of the profile while somebody is inside the account.
// extra is what the answer has besides the profile.
func (p *Ptah) own(handler web.Handler, extra func(r *web.Request) (object, error)) web.Handler {
	return func(r *web.Request) *web.Response {
		if ImpersonatorOf(r) == nil {
			return handler(r)
		}
		more, err := extra(r)
		if err != nil {
			return web.Fail(err)
		}
		message := p.t("impersonate_locked")
		return p.answerProfile(r, &profileOutcome{error: message, messages: []any{toast(message, "danger")}}, more)
	}
}

func nothingElse(*web.Request) (object, error) { return nil, nil }

func noSetup(*web.Request) (object, error) {
	return object{"secret": nil, "qr": nil, "recovery_codes": []any{}}, nil
}

func noCodes(*web.Request) (object, error) { return object{"recovery_codes": []any{}}, nil }

// setupStarted keeps the 409 of a code nobody asked for.
func (p *Ptah) setupStarted(r *web.Request) (object, error) {
	if sealed, _ := r.Session().Value[string](pendingTOTP); sealed == "" {
		return nil, web.Errorf(409, "%s", p.t("auth_no_totp_setup"))
	}
	return nil, nil
}

func (p *Ptah) theSessions(r *web.Request) (object, error) {
	list, err := p.sessionList(r)
	return object{"sessions": list}, err
}

// byWhom names the second person of a history entry, if there was one.
func (p *Ptah) byWhom(stored any) string {
	pair := asList(asMap(stored)[historyBy])
	if len(pair) < 2 {
		return ""
	}
	return " " + p.t("history_by", "name", firstFilled(scalarText(pair[1]), "#"+scalarText(pair[0])))
}

// impersonatorIn is who is really behind a context, when it is a request.
func impersonatorIn(ctx context.Context) *Impersonator {
	if r, ok := ctx.(*web.Request); ok {
		return ImpersonatorOf(r)
	}
	return nil
}
