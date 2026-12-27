package ptah

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/auth"
	"go.laravel.com/cache"
	"go.laravel.com/config"
	"go.laravel.com/crypt"
	"go.laravel.com/date"
	"go.laravel.com/rate"
	"go.laravel.com/web"

	"github.com/jonytonet/laravel-go-ptah/internal/totp"
)

// AuthConfig is the login, the profile, and the sessions of the package.
type AuthConfig struct {
	// Home is where a person lands after the login. The default is /dashboard.
	Home string
	// Dashboard is where the application has its own dashboard; the package
	// then has none.
	Dashboard string
	// NoRememberMe, NoTwoFactor, and NoSessions turn off a part of it.
	NoRememberMe, NoTwoFactor, NoSessions bool
	// PhotoDisk stores the photos of the profile. The default is public.
	PhotoDisk string
}

// accounts is the guard of the application, whatever its user type is.
type accounts interface {
	validate(r *web.Request, email, password string) (func(remember bool) error, string, error)
	loginAs(r *web.Request, id string) error
	sendResetLink(r *web.Request, email string) error
	validReset(r *web.Request, email, token string) (bool, error)
	resetPassword(r *web.Request, email, token, password string) error
}

type guard[U auth.Authenticatable] struct{}

func (guard[U]) validate(r *web.Request, email, password string) (func(remember bool) error, string, error) {
	user, err := auth.Validate[U](r, email, password)
	if user == nil || err != nil {
		return nil, "", err
	}
	return func(remember bool) error { return auth.Login(r, user, remember) }, (*user).AuthIdentifier(), nil
}

func (guard[U]) loginAs(r *web.Request, id string) error {
	user, err := auth.Found(auth.ModelUsers[U]{}.Find(r, id))
	if err != nil {
		return err
	}
	if user == nil {
		return notFound()
	}
	return auth.Login(r, user, false)
}

func (guard[U]) sendResetLink(r *web.Request, email string) error {
	return auth.SendResetLinkWith(r, email, func(ctx context.Context, _ *U, link string) error {
		return servicesOf(ctx).mailResetLink(ctx, email, link)
	})
}

func (guard[U]) validReset(r *web.Request, email, token string) (bool, error) {
	user, err := auth.ValidateResetToken[U](r, email, token)
	return user != nil, err
}

func (guard[U]) resetPassword(r *web.Request, email, token, password string) error {
	_, err := auth.ResetPassword[U](r, email, token, password)
	return err
}

// Auth turns on the login, two-factor authentication, the profile, and the
// sessions, for the user model of the application:
//
//	ptah.Auth[models.User](ptah.New(), ptah.AuthConfig{Home: "/products"})
func Auth[U auth.Authenticatable](p *Ptah, cfg AuthConfig) *Ptah {
	cfg.Home, cfg.PhotoDisk = firstFilled(cfg.Home, "/dashboard"), firstFilled(cfg.PhotoDisk, "public")
	p.auth, p.accounts = cfg, guard[U]{}
	return p
}

// What the session keeps between the password and the code.
const (
	pendingUser   = "ptah.2fa.user_id"
	pendingNotice = "ptah.2fa.notice"
	pendingTOTP   = "ptah.2fa.pending_setup"
)

const emailCodeTTL = 10 * time.Minute

// account is the row of a person in the users table.
type account struct {
	id  int64
	row Record
}

func (a account) text(column string) string { return textAt(a.row, column) }
func (a account) twoFactor() bool           { return a.row["two_factor_confirmed_at"] != nil }

func accountOf(ctx context.Context, id any) (account, error) {
	key, _ := userKey(scalarText(id))
	row, err := firstRecord(ctx, frag("select * from users where id = ?", key))
	if err == nil && row == nil {
		err = notFound()
	}
	return account{key, row}, err
}

func (a account) update(ctx context.Context, pairs ...any) error {
	set, args := "", []any{}
	for i := 0; i < len(pairs); i += 2 {
		set += pairs[i].(string) + " = ?, "
		args = append(args, pairs[i+1])
	}
	if _, has := a.row["updated_at"]; has {
		set += "updated_at = current_timestamp, "
	}
	_, err := execute(ctx, frag("update users set "+strings.TrimSuffix(set, ", ")+" where id = ?", append(args, a.id)...))
	return err
}

// PHP serializes what it encrypts; the same row then works in both.
func encryptPHP(ctx context.Context, plain string) (string, error) {
	return crypt.EncryptString(ctx, fmt.Sprintf(`s:%d:"%s";`, len(plain), plain))
}

func decryptPHP(ctx context.Context, sealed string) string {
	raw, err := crypt.DecryptString(ctx, sealed)
	if err != nil {
		return ""
	}
	if head, body, ok := strings.Cut(raw, `:"`); ok && strings.HasPrefix(head, "s:") && strings.HasSuffix(body, `";`) {
		if inner := body[:len(body)-2]; strconv.Itoa(len(inner)) == head[2:] {
			return inner
		}
	}
	return raw
}

const alphanumeric = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"

func randomNumber(below int64) int64 {
	n, _ := rand.Int(rand.Reader, big.NewInt(below)) // crypto/rand never fails
	return n.Int64()
}

func randomText(length int) string {
	out := make([]byte, length)
	for i := range out {
		out[i] = alphanumeric[randomNumber(int64(len(alphanumeric)))]
	}
	return string(out)
}

func newRecoveryCodes() []string {
	out := make([]string, 8)
	for i := range out {
		out[i] = randomText(10) + "-" + randomText(10)
	}
	return out
}

func (a account) recoveryCodes(ctx context.Context) []string {
	list, _ := decodeJSON([]byte(decryptPHP(ctx, a.text("two_factor_recovery_codes"))))
	var out []string
	for _, code := range asList(list) {
		out = append(out, scalarText(code))
	}
	return out
}

func (a account) saveRecoveryCodes(ctx context.Context, codes []string) error {
	sealed, err := encryptPHP(ctx, string(encodeJSON(listOf(codes))))
	if err != nil {
		return err
	}
	return a.update(ctx, "two_factor_recovery_codes", sealed)
}

// useRecoveryCode spends a code: each one works once.
func (a account) useRecoveryCode(ctx context.Context, code string) (bool, error) {
	codes, wanted := a.recoveryCodes(ctx), sha256.Sum256([]byte(strings.TrimSpace(code)))
	found := -1
	for i, candidate := range codes {
		sum := sha256.Sum256([]byte(candidate))
		if subtle.ConstantTimeCompare(sum[:], wanted[:]) == 1 {
			found = i
		}
	}
	if found < 0 || isBlank(code) {
		return false, nil
	}
	return true, a.saveRecoveryCodes(ctx, slices.Delete(codes, found, found+1))
}

// checkTOTP accepts each code of the app once.
func (a account) checkTOTP(ctx context.Context, secret, code string) (bool, error) {
	step, valid := totp.Verify(secret, code, date.Now(ctx).Unix())
	if !valid {
		return false, nil
	}
	sum := sha256.Sum256([]byte(secret))
	key := fmt.Sprintf("ptah_2fa_totp_step_%d_%s", a.id, hex.EncodeToString(sum[:8]))
	if last, seen, err := cache.Get[int64](ctx, key); err != nil || seen && step <= last {
		return false, err
	}
	return true, cache.Put(ctx, key, step, 3*time.Minute)
}

type emailCode struct {
	Salt string `json:"salt"`
	Hash string `json:"hash"`
}

func (a account) codeKey() string { return fmt.Sprintf("ptah_2fa_email_%d", a.id) }

func hashCode(salt, code string) string {
	sum := sha256.Sum256([]byte(salt + "|" + strings.TrimSpace(code)))
	return hex.EncodeToString(sum[:])
}

func (p *Ptah) sendEmailCode(ctx context.Context, a account) error {
	code, salt := strconv.FormatInt(100_000+randomNumber(900_000), 10), randomText(16)
	if err := cache.Put(ctx, a.codeKey(), emailCode{salt, hashCode(salt, code)}, emailCodeTTL); err != nil {
		return err
	}
	if err := p.mailCode(ctx, a.text("email"), code); err != nil {
		_ = cache.Forget(ctx, a.codeKey())
		return err
	}
	if a.text("two_factor_type") != "" {
		return nil
	}
	return a.update(ctx, "two_factor_type", "email", "two_factor_confirmed_at", date.Now(ctx).UTC())
}

func (a account) checkEmailCode(ctx context.Context, code string) (bool, error) {
	stored, found, err := cache.Get[emailCode](ctx, a.codeKey())
	if !found || err != nil || subtle.ConstantTimeCompare([]byte(hashCode(stored.Salt, code)), []byte(stored.Hash)) != 1 {
		return false, err
	}
	err = cache.Forget(ctx, a.codeKey())
	return true, err
}

// The answers.

func (p *Ptah) answer(ok bool, body object) *web.Response {
	body["ok"] = ok
	if ok {
		return respond(body)
	}
	return unprocessable(body)
}

// form is the body of a request, and what is wrong in it.
type form struct {
	p    *Ptah
	body map[string]any
	problems
}

func (p *Ptah) form(r *web.Request) *form { return &form{p: p, body: asMap(requestBody(r))} }

func (f *form) text(field string) string {
	if isScalar(f.body[field]) {
		return phpString(f.body[field])
	}
	return ""
}

func (f *form) flag(field string) bool { return adminFlag(f.body, field, false) }

func (f *form) refuse(field, key string, n ...int64) *form {
	if _, has := f.values[field]; !has {
		name := f.p.t("attr_" + field)
		if name == "attr_"+field {
			name = strings.ReplaceAll(field, "_", " ")
		}
		f.add(field, f.p.rule(key, name, n...))
	}
	return f
}

func (f *form) required(fields ...string) *form {
	for _, field := range fields {
		if isBlank(f.text(field)) {
			f.refuse(field, "v_required")
		}
	}
	return f
}

func (f *form) email(field string) *form {
	if text := f.text(field); !isBlank(text) && !looksLikeEmail(text) {
		f.refuse(field, "v_email")
	}
	return f
}

// newPassword has the rules of a password someone is choosing.
func (f *form) newPassword() *form {
	password := f.text("password")
	switch {
	case password == "":
	case len([]rune(password)) < 8:
		f.refuse("password", "v_min", 8)
	case len(password) > 72: // what bcrypt reads
		f.refuse("password", "v_max", 72)
	case password != f.text("password_confirmation"):
		f.refuse("password", "v_confirmed")
	}
	return f
}

// answer is the 422 of the validator, which counts the other errors.
func (f *form) answer() *web.Response {
	message := scalarText(asList(f.values[f.keys[0]])[0])
	switch n := len(f.keys); {
	case n == 2:
		message += " " + f.p.t("v_more_one")
	case n > 2:
		message += " " + f.p.t("v_more_many", "n", strconv.Itoa(n-1))
	}
	return unprocessable(object{"message": message, "errors": f.ordered})
}

// tooMany is the text of a limit that was reached, or empty for another error.
func (p *Ptah) tooMany(key string, err error) string {
	var limited *rate.TooManyAttemptsError
	seconds := int64(60)
	if errors.As(err, &limited) {
		seconds = int64(limited.RetryAfter / time.Second)
	} else if err == nil || web.StatusOf(err) != 429 {
		return ""
	}
	return p.t(key, "seconds", strconv.FormatInt(max(seconds, 1), 10))
}

type limiter struct {
	key   string
	limit rate.Limit
}

// blocked is the first limit that was reached, without counting an attempt.
func (p *Ptah) blocked(ctx context.Context, message string, limits ...limiter) (string, error) {
	for _, l := range limits {
		if _, err := rate.Check(ctx, l.key, l.limit); err != nil {
			if text := p.tooMany(message, err); text != "" {
				return text, nil
			}
			return "", err
		}
	}
	return "", nil
}

func hitAll(ctx context.Context, limits ...limiter) error {
	var err error
	for _, l := range limits {
		err = cmp.Or(err, rate.Hit(ctx, l.key, l.limit))
	}
	return err
}

func clearAll(ctx context.Context, limits ...limiter) error {
	var err error
	for _, l := range limits {
		err = cmp.Or(err, rate.Clear(ctx, l.key))
	}
	return err
}

// Before the login.

func (p *Ptah) authConfig(r *web.Request) (object, error) {
	session := r.Session()
	pending, _ := session.Value[string](pendingUser)
	var method any
	if pending != "" {
		a, err := accountOf(r, pending)
		if err != nil {
			return nil, err
		}
		if method = "totp"; a.text("two_factor_type") == "email" {
			method = "email"
		}
	}
	var notice any
	if saved, ok := session.Pull[string](pendingNotice); ok {
		notice, _ = decodeJSON([]byte(saved))
	}
	status, _ := session.Value[string]("status")
	logo, dark := p.cfg.Brand.logos()
	return object{
		"app": config.From(r).App.Name, "logo": logo, "logo_dark": dark, "locale": p.locale, "remember_me": !p.auth.NoRememberMe, "home": p.home(),
		"urls":      object{"login": "/login", "forgot": "/forgot-password", "two_factor": "/two-factor-challenge"},
		"signed_in": auth.Check(r), "two_factor_pending": pending != "", "two_factor_method": method, "two_factor_notice": notice,
		"status": emptyAsNil(status),
	}, nil
}

func (p *Ptah) showAuthConfig(r *web.Request) *web.Response { return sendAdmin(p.authConfig(r)) }

func (p *Ptah) landing(r *web.Request) string {
	intended, _ := r.Session().Pull[string]("url.intended")
	return firstFilled(intended, p.home())
}

// welcome logs the browser in, in the appearance of the person.
func (p *Ptah) welcome(r *web.Request, id string, body object) *web.Response {
	out := p.answer(true, merged(body, object{"redirect": p.landing(r), "error": nil}))
	if user, known := userKey(id); known {
		if theme, err := p.storedAppearance(r, user); err == nil && theme != nil {
			return out.WithCookie(appearanceCookieOf(theme))
		}
	}
	return out
}

func (p *Ptah) login(r *web.Request) *web.Response {
	f := p.form(r)
	if f.required("email").email("email").required("password"); !f.none() {
		return f.answer()
	}
	refuse := func(message string) *web.Response {
		return p.answer(false, object{"two_factor": false, "redirect": nil, "error": message})
	}
	limit := limiter{"ptah-login|" + strings.ToLower(f.text("email")) + "|" + r.IP(), rate.PerMinute(5)}
	if message, err := p.blocked(r, "auth_too_many_attempts", limit); err != nil {
		return web.Fail(err)
	} else if message != "" {
		return refuse(message)
	}
	enter, id, err := p.accounts.validate(r, f.text("email"), f.text("password"))
	if message := p.tooMany("auth_too_many_attempts", err); message != "" {
		return refuse(message)
	}
	if err != nil {
		return web.Fail(err)
	}
	if enter == nil {
		if err := hitAll(r, limit); err != nil {
			return web.Fail(err)
		}
		return refuse(p.t("auth_invalid_credentials"))
	}
	if err := clearAll(r, limit); err != nil {
		return web.Fail(err)
	}
	a, err := accountOf(r, id)
	if err != nil {
		return web.Fail(err)
	}
	session := r.Session()
	if !a.twoFactor() {
		session.Forget(pendingUser)
		if err := enter(f.flag("remember") && !p.auth.NoRememberMe); err != nil {
			return web.Fail(err)
		}
		return p.welcome(r, id, object{"two_factor": false})
	}
	session.Regenerate()
	session.Put(pendingUser, id)
	session.Forget(pendingNotice)
	if a.text("two_factor_type") == "email" {
		notice := object{"ok": true, "text": p.t("two_fa_email_sent", "email", a.text("email"))}
		if err := p.sendEmailCode(r, a); err != nil {
			r.Report(err)
			notice = object{"ok": false, "text": p.t("two_fa_email_send_failed")}
		}
		session.Put(pendingNotice, string(encodeJSON(notice)))
	}
	return p.answer(true, object{"two_factor": true, "redirect": "/two-factor-challenge", "error": nil})
}

// pendingAccount is who typed the password and still owes the code.
func (p *Ptah) pendingAccount(r *web.Request) (string, error) {
	id, _ := r.Session().Value[string](pendingUser)
	if id == "" {
		return "", web.Errorf(409, "%s", p.t("auth_no_pending_code"))
	}
	return id, nil
}

func (p *Ptah) challenge(r *web.Request) *web.Response {
	id, err := p.pendingAccount(r)
	if err != nil {
		return web.Fail(err)
	}
	f := p.form(r)
	if f.required("code"); !f.none() {
		return f.answer()
	}
	here := limiter{"ptah-2fa|" + id + "|" + r.IP(), rate.PerMinute(5)}
	anywhere := limiter{"ptah-2fa-user|" + id, rate.Per(10, 15*time.Minute)}
	if message, err := p.blocked(r, "auth_too_many_attempts", here, anywhere); err != nil {
		return web.Fail(err)
	} else if message != "" {
		return p.answer(false, object{"redirect": nil, "error": message})
	}
	a, err := accountOf(r, id)
	if err != nil {
		return web.Fail(err)
	}
	valid, byEmail, code := false, a.text("two_factor_type") == "email", f.text("code")
	switch {
	case f.flag("recovery"):
		valid, err = a.useRecoveryCode(r, code)
	case byEmail:
		valid, err = a.checkEmailCode(r, code)
	default:
		valid, err = a.checkTOTP(r, decryptPHP(r, a.text("two_factor_secret")), code)
	}
	if err != nil {
		return web.Fail(err)
	}
	if !valid {
		if err := hitAll(r, here, anywhere); err != nil {
			return web.Fail(err)
		}
		// Half of the guesses are gone: the code that was sent stops working.
		if quota, err := rate.Check(r, anywhere.key, anywhere.limit); byEmail && (err != nil || quota.Remaining <= 5) {
			_ = cache.Forget(r, a.codeKey())
		}
		return p.answer(false, object{"redirect": nil, "error": p.t("two_fa_code_invalid")})
	}
	if err := clearAll(r, here, anywhere); err != nil {
		return web.Fail(err)
	}
	r.Session().Forget(pendingUser)
	r.Session().Forget(pendingNotice)
	if err := p.accounts.loginAs(r, id); err != nil {
		return web.Fail(err)
	}
	return p.welcome(r, id, object{})
}

func (p *Ptah) resendCode(r *web.Request) *web.Response {
	id, err := p.pendingAccount(r)
	if err != nil {
		return web.Fail(err)
	}
	limit := limiter{"ptah-2fa-send|" + id + "|" + r.IP(), rate.PerMinute(3)}
	message, err := p.blocked(r, "two_fa_email_rate_limited", limit)
	if err != nil {
		return web.Fail(err)
	}
	if message != "" {
		return p.answer(false, object{"message": nil, "error": message})
	}
	a, err := accountOf(r, id)
	if err == nil {
		err = hitAll(r, limit)
	}
	if err == nil {
		err = p.sendEmailCode(r, a)
	}
	if err != nil {
		return web.Fail(err)
	}
	return p.answer(true, object{"message": p.t("two_fa_email_sent", "email", a.text("email")), "error": nil})
}

// forgotPassword answers the same for an unknown email.
func (p *Ptah) forgotPassword(r *web.Request) *web.Response {
	f := p.form(r)
	if f.required("email").email("email"); !f.none() {
		return f.answer()
	}
	email := f.text("email")
	limits := []limiter{
		{"ptah-forgot|" + strings.ToLower(email) + "|" + r.IP(), rate.Per(3, 5*time.Minute)}, {"ptah-forgot-ip|" + r.IP(), rate.Per(10, 5*time.Minute)},
	}
	message, err := p.blocked(r, "auth_too_many_attempts", limits...)
	if err != nil {
		return web.Fail(err)
	}
	if message != "" {
		return p.answer(false, object{"message": nil, "error": message})
	}
	if err := hitAll(r, limits...); err != nil {
		return web.Fail(err)
	}
	if err := p.accounts.sendResetLink(r, email); err != nil {
		r.Report(err)
	}
	return p.answer(true, object{"message": p.t("auth_link_sent"), "error": nil})
}

func (p *Ptah) resetPassword(r *web.Request) *web.Response {
	f := p.form(r)
	if f.required("email").email("email").required("password").newPassword().required("password_confirmation"); !f.none() {
		return f.answer()
	}
	token, email := f.text("token"), f.text("email")
	valid := false
	if token != "" {
		var err error
		if valid, err = p.accounts.validReset(r, email, token); err != nil {
			return web.Fail(err)
		}
	}
	if valid {
		if err := p.accounts.resetPassword(r, email, token, f.text("password")); err != nil {
			r.Report(err)
			valid = false
		}
	}
	if !valid {
		return p.answer(false, object{"redirect": nil, "message": nil, "error": p.t("passwords_token")})
	}
	r.Session().Flash("status", p.t("auth_password_reset_ok"))
	return p.answer(true, object{"redirect": "/login", "message": p.t("auth_password_reset_ok"), "error": nil})
}

func (p *Ptah) logout(r *web.Request) *web.Response {
	if err := auth.Logout(r); err != nil {
		return web.Fail(err)
	}
	return respond(object{"ok": true, "redirect": "/login"})
}

func (p *Ptah) logoutPage(r *web.Request) *web.Response {
	if err := auth.Logout(r); err != nil {
		return web.Fail(err)
	}
	return web.Redirect("/login")
}

// The pages.

func (p *Ptah) guestPage(component string) web.Handler {
	return func(r *web.Request) *web.Response {
		cfg, err := p.authConfig(r)
		if err != nil {
			return web.Fail(err)
		}
		props := object{"answers": object{"/auth/config": cfg}}
		if token := r.PathValue("token"); token != "" {
			props["token"], props["email"] = token, plainText(requestQuery(r), "email")
		}
		return p.barePage(component, props)
	}
}

func (p *Ptah) profilePage(r *web.Request) *web.Response { return p.page(r, "Ptah/Profile", object{}) }

func (p *Ptah) dashboardPage(r *web.Request) *web.Response {
	return p.page(r, "Ptah/Dashboard", object{"title": p.t("dashboard")})
}
