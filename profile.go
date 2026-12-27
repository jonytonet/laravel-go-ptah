package ptah

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"

	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/date"
	"go.laravel.com/rate"
	"go.laravel.com/storage"
	"go.laravel.com/web"

	"github.com/jonytonet/laravel-go-ptah/internal/totp"
)

func ownFile(path string) bool {
	return path != "" && !strings.Contains(path, "://") && !strings.HasPrefix(path, "/")
}

// photoURL is the photo of a row of users, or nil.
func (p *Ptah) photoURL(ctx context.Context, row Record) any {
	path := textAt(row, "profile_photo_path")
	if !ownFile(path) {
		return emptyAsNil(path)
	}
	link, err := storage.Use(p.auth.PhotoDisk).URL(ctx, path)
	if err != nil {
		return nil
	}
	return link
}

func (p *Ptah) myAccount(r *web.Request) (account, error) { return accountOf(r, auth.ID(r)) }

func (p *Ptah) themeOf(ctx context.Context, a account) (object, error) {
	theme, err := p.storedAppearance(ctx, a.id)
	if theme == nil {
		theme = p.appearanceOf(nil)
	}
	return theme, err
}

func (p *Ptah) profilePayload(r *web.Request) (object, error) {
	a, err := p.myAccount(r)
	if err != nil {
		return nil, err
	}
	theme, err := p.themeOf(r, a)
	return object{
		"name": a.text("name"), "email": a.text("email"), "photo_url": p.photoURL(r, a.row),
		"two_factor":         object{"available": !p.auth.NoTwoFactor, "enabled": a.twoFactor(), "type": a.text("two_factor_type")},
		"sessions_available": !p.auth.NoSessions, "appearance": p.appearancePayload(theme),
	}, err
}

func (p *Ptah) showProfile(r *web.Request) *web.Response { return sendAdmin(p.profilePayload(r)) }

// profileOutcome is how a change in the profile ended.
type profileOutcome struct {
	error    string
	errors   object
	messages []any
}

func (o *profileOutcome) done(text string) { o.messages = append(o.messages, toast(text, "success")) }

func (p *Ptah) answerProfile(r *web.Request, o *profileOutcome, extra object) *web.Response {
	profile, err := p.profilePayload(r)
	if err != nil {
		return web.Fail(err)
	}
	return p.answer(o.error == "" && len(o.errors) == 0, merged(object{
		"error": emptyAsNil(o.error), "errors": merged(o.errors, nil), "messages": listed(o.messages), "profile": profile,
	}, extra))
}

func listed(items []any) []any {
	if items == nil {
		return []any{}
	}
	return items
}

// confirmed asks for the password before something sensitive.
func (p *Ptah) confirmed(r *web.Request, f *form, o *profileOutcome) bool {
	if password := f.text("current_password"); password != "" && auth.CheckPassword(r, password) {
		return true
	}
	o.errors = object{"current_password": p.t("profile_password_wrong")}
	return false
}

func (p *Ptah) updateProfile(r *web.Request) *web.Response {
	a, err := p.myAccount(r)
	if err != nil {
		return web.Fail(err)
	}
	f, o := p.form(r), &profileOutcome{}
	name, email := f.text("name"), f.text("email")
	f.required("name")
	if isLonger(name, 255) {
		f.refuse("name", "v_max", 255)
	}
	f.required("email").email("email")
	if isLonger(email, 255) {
		f.refuse("email", "v_max", 255)
	}
	if f.none() {
		taken, err := anyRow(r, frag("select 1 as hit from users where email = ? and id <> ? limit 1", email, a.id))
		if err != nil {
			return web.Fail(err)
		}
		if taken {
			f.refuse("email", "v_unique")
		}
	}
	if !f.none() {
		return f.answer()
	}
	if strings.EqualFold(strings.TrimSpace(email), a.text("email")) || p.confirmed(r, f, o) {
		if err := a.update(r, "name", name, "email", email); err != nil {
			return web.Fail(err)
		}
		o.done(p.t("profile_updated"))
	}
	return p.answerProfile(r, o, nil)
}

func (p *Ptah) updatePassword(r *web.Request) *web.Response {
	f, o := p.form(r), &profileOutcome{}
	if f.required("current_password", "password").newPassword(); !f.none() {
		return f.answer()
	}
	if !auth.CheckPassword(r, f.text("current_password")) {
		o.error = p.t("profile_password_wrong")
		return p.answerProfile(r, o, nil)
	}
	if err := auth.UpdatePassword(r, f.text("password")); err != nil {
		return web.Fail(err)
	}
	o.done(p.t("profile_password_updated"))
	return p.answerProfile(r, o, nil)
}

var photoTypes = []string{"image/jpeg", "image/png", "image/gif", "image/bmp", "image/webp"}

func (p *Ptah) uploadPhoto(r *web.Request) *web.Response {
	a, err := p.myAccount(r)
	if err != nil {
		return web.Fail(err)
	}
	in, err := r.Bind[struct {
		Photo *web.Upload `json:"photo"`
	}]()
	if err != nil {
		return web.Fail(err)
	}
	f, o := p.form(r), &profileOutcome{}
	switch {
	case in.Photo == nil:
		f.refuse("photo", "v_required")
	case !slices.Contains(photoTypes, in.Photo.ContentType()):
		f.refuse("photo", "v_image")
	case in.Photo.Size > 2048*1024:
		f.refuse("photo", "v_max_kb", 2048)
	}
	if !f.none() {
		return f.answer()
	}
	path, err := in.Photo.Store(r, storage.Use(p.auth.PhotoDisk), "profile-photos")
	if err == nil {
		err = a.update(r, "profile_photo_path", path)
	}
	if err == nil {
		err = p.dropPhoto(r, a)
	}
	if err != nil {
		return web.Fail(err)
	}
	o.done(p.t("profile_photo_updated"))
	return p.answerProfile(r, o, nil)
}

func (p *Ptah) dropPhoto(ctx context.Context, a account) error {
	if old := a.text("profile_photo_path"); ownFile(old) {
		return storage.Use(p.auth.PhotoDisk).Delete(ctx, old)
	}
	return nil
}

func (p *Ptah) removePhoto(r *web.Request) *web.Response {
	a, err := p.myAccount(r)
	if err == nil && a.text("profile_photo_path") != "" {
		if err = p.dropPhoto(r, a); err == nil {
			err = a.update(r, "profile_photo_path", nil)
		}
	}
	if err != nil {
		return web.Fail(err)
	}
	o := &profileOutcome{}
	o.done(p.t("profile_photo_removed"))
	return p.answerProfile(r, o, nil)
}

func (p *Ptah) saveAppearance(ctx context.Context, a account, theme object) error {
	return savePreference(ctx, a.id, "theme", "appearance", theme)
}

func (p *Ptah) updateThemeMode(r *web.Request) *web.Response {
	a, err := p.myAccount(r)
	if err != nil {
		return web.Fail(err)
	}
	f := p.form(r)
	mode := oneOf(f.text("mode"), []string{"light", "dark"})
	if mode == "" {
		return f.required("mode").refuse("mode", "v_selected").answer()
	}
	theme, err := p.themeOf(r, a)
	if err == nil {
		theme["mode"] = mode
		err = p.saveAppearance(r, a, theme)
	}
	if err != nil {
		return web.Fail(err)
	}
	return web.NoContent().WithCookie(appearanceCookieOf(theme))
}

func (p *Ptah) updateAppearance(r *web.Request) *web.Response {
	a, err := p.myAccount(r)
	if err != nil {
		return web.Fail(err)
	}
	theme, err := p.themeOf(r, a)
	if err != nil {
		return web.Fail(err)
	}
	f, o := p.form(r), &profileOutcome{}
	if f.flag("reset") {
		theme = merged(theme, p.defaultAppearance())
		o.done(p.t("profile_appearance_updated"))
	} else {
		for _, axis := range appearanceAxes {
			if value, _ := f.body[axis].(string); slices.Contains(p.choicesOf(axis), value) {
				theme[axis] = value
				o.done(p.t("profile_appearance_updated"))
			}
		}
	}
	if len(o.messages) > 0 {
		if err := p.saveAppearance(r, a, theme); err != nil {
			return web.Fail(err)
		}
	}
	return p.answerProfile(r, o, nil).WithCookie(appearanceCookieOf(theme))
}

// Two-factor authentication.

func (p *Ptah) startTOTP(r *web.Request) *web.Response {
	a, err := p.myAccount(r)
	if err != nil {
		return web.Fail(err)
	}
	f, o := p.form(r), &profileOutcome{}
	extra := object{"secret": nil, "qr": nil, "recovery_codes": []any{}}
	if !p.auth.NoTwoFactor && p.confirmed(r, f, o) {
		secret, codes := totp.Secret(), newRecoveryCodes()
		sealed, err := encryptPHP(r, string(encodeJSON(object{"secret": secret, "codes": listOf(codes)})))
		if err != nil {
			return web.Fail(err)
		}
		// Nothing changes in the account until a code proves the app has it.
		r.Session().Put(pendingTOTP, sealed)
		link := totp.URI(config.From(r).App.Name, firstFilled(a.text("email"), fmt.Sprint(a.id)), secret)
		extra = object{"secret": secret, "qr": totp.QR(link), "recovery_codes": listOf(codes)}
	}
	return p.answerProfile(r, o, extra)
}

func (p *Ptah) confirmTOTP(r *web.Request) *web.Response {
	a, err := p.myAccount(r)
	if err != nil {
		return web.Fail(err)
	}
	sealed, _ := r.Session().Value[string](pendingTOTP)
	pending, _ := decodeJSON([]byte(decryptPHP(r, sealed)))
	secret := textAt(pending, "secret")
	if secret == "" {
		return web.Fail(web.Errorf(409, "%s", p.t("auth_no_totp_setup")))
	}
	f, o := p.form(r), &profileOutcome{}
	if p.auth.NoTwoFactor {
		return p.answerProfile(r, o, nil)
	}
	switch code := f.text("code"); {
	case isBlank(code):
		return f.refuse("totp_code", "v_required").answer()
	case len([]rune(code)) != 6:
		return f.refuse("totp_code", "v_size", 6).answer()
	}
	valid, err := a.checkTOTP(r, secret, f.text("code"))
	if err != nil {
		return web.Fail(err)
	}
	if !valid {
		o.error = p.t("profile_totp_invalid")
		return p.answerProfile(r, o, nil)
	}
	stored, err := encryptPHP(r, secret)
	if err != nil {
		return web.Fail(err)
	}
	codes, err := encryptPHP(r, string(encodeJSON(at(pending, "codes"))))
	if err != nil {
		return web.Fail(err)
	}
	if err := a.update(r, "two_factor_secret", stored, "two_factor_type", "totp", "two_factor_confirmed_at", date.Now(r).UTC(),
		"two_factor_recovery_codes", codes); err != nil {
		return web.Fail(err)
	}
	r.Session().Forget(pendingTOTP)
	o.done(p.t("profile_totp_enabled"))
	return p.answerProfile(r, o, nil)
}

func (p *Ptah) useEmailCodes(r *web.Request) *web.Response {
	a, err := p.myAccount(r)
	if err != nil {
		return web.Fail(err)
	}
	f, o := p.form(r), &profileOutcome{}
	if p.auth.NoTwoFactor || !p.confirmed(r, f, o) {
		return p.answerProfile(r, o, nil)
	}
	limit := limiter{fmt.Sprintf("ptah-2fa-send|%d|%s", a.id, r.IP()), rate.PerMinute(3)}
	if o.error, err = p.blocked(r, "two_fa_email_rate_limited", limit); err != nil {
		return web.Fail(err)
	}
	if o.error == "" {
		if err := hitAll(r, limit); err != nil {
			return web.Fail(err)
		}
		if err := p.sendEmailCode(r, a); err != nil {
			return web.Fail(err)
		}
		o.done(p.t("profile_email_2fa_sent"))
	}
	return p.answerProfile(r, o, nil)
}

func (p *Ptah) disableTwoFactor(r *web.Request) *web.Response {
	a, err := p.myAccount(r)
	if err != nil {
		return web.Fail(err)
	}
	r.Session().Forget(pendingTOTP)
	f, o := p.form(r), &profileOutcome{}
	if p.confirmed(r, f, o) {
		if err := a.update(r, "two_factor_secret", nil, "two_factor_recovery_codes", nil, "two_factor_confirmed_at", nil, "two_factor_type", nil); err != nil {
			return web.Fail(err)
		}
		o.done(p.t("profile_2fa_disabled"))
	}
	return p.answerProfile(r, o, nil)
}

func (p *Ptah) showRecoveryCodes(r *web.Request) *web.Response {
	a, err := p.myAccount(r)
	if err != nil {
		return web.Fail(err)
	}
	f, o := p.form(r), &profileOutcome{}
	var codes []string
	renew := f.flag("regenerate")
	if !(renew && p.auth.NoTwoFactor) && p.confirmed(r, f, o) {
		codes = a.recoveryCodes(r)
		if renew {
			codes = newRecoveryCodes()
			if err := a.saveRecoveryCodes(r, codes); err != nil {
				return web.Fail(err)
			}
			o.done(p.t("profile_recovery_regen"))
		}
	}
	return p.answerProfile(r, o, object{"recovery_codes": listOf(codes)})
}

// The sessions: where the person is logged in. They need the database driver.

// publicID names a session without giving it away.
func publicID(session string) string {
	sum := sha256.Sum256([]byte(session))
	return hex.EncodeToString(sum[:20])
}

// parseAgent names the browser and the system of a user agent.
func (p *Ptah) parseAgent(agent string) (browser, platform string) {
	named := func(list [][2]string) string {
		for _, x := range list {
			if strings.Contains(agent, x[0]) {
				return x[1]
			}
		}
		return p.t("unknown")
	}
	return named([][2]string{{"Edg", "Edge"}, {"OPR", "Opera"}, {"Chrome", "Chrome"}, {"Firefox", "Firefox"}, {"Safari", "Safari"},
			{"MSIE", "Internet Explorer"}, {"Trident", "Internet Explorer"}}),
		named([][2]string{{"Windows NT", "Windows"}, {"Macintosh", "macOS"}, {"Linux", "Linux"}, {"Android", "Android"}, {"iPhone", "iPhone"}, {"iPad", "iPad"}})
}

func sessionsTable(ctx context.Context) string {
	return quote(firstFilled(config.From(ctx).Session.Table, "sessions"))
}

func (p *Ptah) sessionRows(r *web.Request) ([]Record, error) {
	if p.auth.NoSessions || config.From(r).Session.Driver != "database" {
		return nil, nil
	}
	user, _ := userKey(auth.ID(r))
	return selectRecords(r, frag("select id, ip_address, user_agent, last_activity from "+sessionsTable(r)+
		" where user_id = ? order by last_activity desc", user))
}

func (p *Ptah) sessionList(r *web.Request) ([]any, error) {
	rows, err := p.sessionRows(r)
	out, now := []any{}, date.Now(r)
	for _, row := range rows {
		browser, platform := p.parseAgent(textAt(row, "user_agent"))
		seconds := int64(0)
		if last, ok := parseDateTime(textAt(row, "last_activity")); ok {
			seconds = max(int64(now.Sub(last).Seconds()), 0)
		}
		out = append(out, object{
			"id": publicID(textAt(row, "id")), "ip_address": firstFilled(textAt(row, "ip_address"), p.t("unknown")), "user_agent": textAt(row, "user_agent"),
			"browser": browser, "platform": platform, "last_activity_human": p.ago(seconds), "is_current": textAt(row, "id") == r.Session().ID(),
		})
	}
	return out, err
}

func (p *Ptah) listSessions(r *web.Request) *web.Response {
	list, err := p.sessionList(r)
	return sendAdmin(object{"data": list}, err)
}

// endSessions ends sessions of the person, never the current one, and the
// remember cookies with them.
func (p *Ptah) endSessions(r *web.Request, ids []any) error {
	a, err := p.myAccount(r)
	if err != nil {
		return err
	}
	if len(ids) > 0 {
		where := allOf(frag("user_id = ?", a.id), inList("id", "character varying", ids, false))
		if _, err := execute(r, frag("delete from "+sessionsTable(r)+" where "+where.sql, where.args...)); err != nil {
			return err
		}
	}
	if _, has := a.row["remember_token"]; has {
		return a.update(r, "remember_token", randomText(60))
	}
	return nil
}

func (p *Ptah) endSession(r *web.Request) *web.Response {
	return p.revoke(r, func(id string) bool { return publicID(id) == r.PathValue("session") }, func(int) string { return p.t("profile_session_revoked") })
}

func (p *Ptah) endOtherSessions(r *web.Request) *web.Response {
	return p.revoke(r, func(string) bool { return true }, func(n int) string { return p.t("profile_sessions_revoked", "count", fmt.Sprint(n)) })
}

func (p *Ptah) revoke(r *web.Request, chosen func(id string) bool, message func(n int) string) *web.Response {
	o := &profileOutcome{}
	if !p.auth.NoSessions {
		rows, err := p.sessionRows(r)
		if err != nil {
			return web.Fail(err)
		}
		var ids []any
		for _, row := range rows {
			if id := textAt(row, "id"); id != r.Session().ID() && chosen(id) {
				ids = append(ids, id)
			}
		}
		if err := p.endSessions(r, ids); err != nil {
			return web.Fail(err)
		}
		o.done(message(len(ids)))
	}
	list, err := p.sessionList(r)
	if err != nil {
		return web.Fail(err)
	}
	return p.answerProfile(r, o, object{"sessions": list})
}
