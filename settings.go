package ptah

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"go.laravel.com/auth"
	"go.laravel.com/cache"
	"go.laravel.com/web"
)

// The settings of the system: what an administrator changes at /ptah-settings
// without a deploy, for every company or for one.

// SettingDef declares a setting.
type SettingDef struct {
	// Key is what [Setting] receives.
	Key string
	// Type is text, textarea, integer, decimal, boolean, email, url, date, or
	// select.
	Type string
	// Label and Help are what the administrator reads, and Group the card the
	// field is in.
	Label, Help, Group string
	// Default is the value until someone saves another one.
	Default any
	// Rules validate the value, as in "required|min:1|max:50".
	Rules string
	// Options are the choices of a select.
	Options []Option
	// Secret never sends the saved value to the browser.
	Secret bool
}

// Option is a choice: what is saved, and what is shown.
type Option struct{ Value, Label string }

const (
	settingsTable      = "ptah_settings"
	settingsGeneration = "ptah.settings.generation"
	manyYears          = 3650 * 24 * time.Hour

	fromCompany = "company"
	fromGlobal  = "global"
	fromDefault = "default"
)

var settingTypes = []string{"text", "textarea", "integer", "decimal", "boolean", "email", "url", "date", "select"}

// Settings declares settings. A key declared twice keeps the last one.
func (p *Ptah) Settings(defs ...SettingDef) *Ptah {
	for _, def := range defs {
		if def.Key == "" || !slices.Contains(settingTypes, def.Type) {
			slog.Warn("ptah: a setting was ignored: it needs a key and a known type", "key", def.Key, "type", def.Type)
			continue
		}
		if i := slices.IndexFunc(p.settings, func(d SettingDef) bool { return d.Key == def.Key }); i >= 0 {
			p.settings[i] = def
		} else {
			p.settings = append(p.settings, def)
		}
	}
	return p
}

func (p *Ptah) settingDef(key string) *SettingDef {
	if i := slices.IndexFunc(p.settings, func(d SettingDef) bool { return d.Key == key }); i >= 0 {
		return &p.settings[i]
	}
	return nil
}

// cast is the value in the type of the setting.
func (d *SettingDef) cast(value any) any {
	if value == nil || value == "" {
		if d.Type == "boolean" {
			return false
		}
		return nil
	}
	switch d.Type {
	case "integer":
		return int64(floatOf(value))
	case "decimal":
		return floatOf(strings.ReplaceAll(phpString(value), ",", "."))
	case "boolean":
		return value == true || value == int64(1) || oneOf(scalarText(value), []string{"1", "true", "on", "yes"}) != "" && !isBool(value)
	}
	return phpString(value)
}

func settingsInstalled(ctx context.Context) (bool, error) {
	return newCatalog("", nil).hasTable(ctx, settingsTable)
}

// settingRows are the saved values of a company; of all of them, with zero.
func settingRows(ctx context.Context, company int64) (map[string]any, error) {
	out := map[string]any{}
	if installed, err := settingsInstalled(ctx); !installed || err != nil {
		return out, err
	}
	rows, err := selectRecords(ctx, frag("select key, value from "+settingsTable+" where company_id = ?", company))
	for _, row := range rows {
		out[textAt(row, "key")], _ = decodeJSON([]byte(textAt(row, "value")))
	}
	return out, err
}

func settingsKey(ctx context.Context, company int64) string {
	generation, _, _ := cache.Get[int64](ctx, settingsGeneration)
	return fmt.Sprintf("ptah.settings.%d.%d", generation, company)
}

func forgetSettings(ctx context.Context, company int64) {
	_ = cache.Forget(ctx, settingsKey(ctx, company))
	if company != 0 {
		return
	}
	// The values of every company include the global ones.
	if _, ok, err := cache.Increment(ctx, settingsGeneration, 1); err != nil || !ok {
		_ = cache.Put(ctx, settingsGeneration, int64(1), manyYears)
	}
}

// Setting is the value of a setting in the active company: the one of the
// company, the global one, or the default of the declaration. An unknown key is
// nil.
func Setting(ctx context.Context, key string) (any, error) {
	p := servicesOf(ctx)
	company := int64(0)
	if r, ok := ctx.(*web.Request); ok {
		var err error
		if company, err = p.settingsCompany(r); err != nil {
			return nil, err
		}
	}
	return p.setting(ctx, key, company)
}

// SettingIn is the value of a setting in a company, for jobs and commands; zero
// is the global one.
func SettingIn(ctx context.Context, company int64, key string) (any, error) {
	p := servicesOf(ctx)
	if !p.cfg.SettingsPerCompany {
		company = 0
	}
	return p.setting(ctx, key, max(company, 0))
}

func (p *Ptah) setting(ctx context.Context, key string, company int64) (any, error) {
	def := p.settingDef(key)
	if def == nil {
		return nil, nil
	}
	values, err := cachedJSON(ctx, settingsKey(ctx, company), manyYears, func() (any, error) {
		out, err := settingRows(ctx, 0)
		if err != nil || company == 0 {
			return out, err
		}
		own, err := settingRows(ctx, company)
		return map[string]any(merged(out, own)), err
	})
	if err != nil {
		return nil, err
	}
	if value, saved := asMap(values)[key]; saved {
		return value, nil
	}
	return roundTrip(def.Default), nil
}

// SetSetting saves a setting for a company, or for all of them with zero.
func SetSetting(ctx context.Context, company int64, key string, value any) error {
	p := servicesOf(ctx)
	if !p.cfg.SettingsPerCompany {
		company = 0
	}
	user, _ := userKey(auth.ID(ctx))
	return p.setSetting(ctx, key, roundTrip(value), max(company, 0), user)
}

func (p *Ptah) setSetting(ctx context.Context, key string, value any, company, user int64) error {
	def := p.settingDef(key)
	if def == nil {
		return fmt.Errorf("ptah: the setting %q is not declared", key)
	}
	_, err := execute(ctx, frag(`insert into `+settingsTable+` (key, company_id, value, updated_by, created_at, updated_at)
		values (?, ?, ?, nullif(?::bigint, 0), current_timestamp, current_timestamp)
		on conflict (key, company_id) do update set value = excluded.value, updated_by = excluded.updated_by, updated_at = excluded.updated_at`,
		key, company, string(encodeJSON(def.cast(value))), user))
	if err != nil {
		return failed("saving a setting", err)
	}
	forgetSettings(ctx, company)
	return nil
}

func (p *Ptah) settingsCompany(r *web.Request) (int64, error) {
	if !p.cfg.SettingsPerCompany {
		return 0, nil
	}
	company, err := p.currentCompany(r)
	return max(company, 0), err
}

// The screen.

type settingsScreen struct {
	global          bool
	company         int64
	values, sources map[string]any
}

func (s *settingsScreen) scope() int64 {
	if s.global {
		return 0
	}
	return s.company
}

func (p *Ptah) structureOnly(r *web.Request) error {
	allowed, err := p.canManageStructure(r)
	if err == nil && !allowed {
		err = p.forbidden()
	}
	return err
}

func (p *Ptah) editsGlobal(r *web.Request) (bool, error) {
	if !p.cfg.Permissions {
		return true, nil
	}
	return p.isMaster(r)
}

func (p *Ptah) loadSettings(ctx context.Context, s *settingsScreen) error {
	own := map[string]any{}
	global, err := settingRows(ctx, 0)
	if err == nil && s.scope() > 0 {
		own, err = settingRows(ctx, s.company)
	}
	s.values, s.sources = map[string]any{}, map[string]any{}
	for _, def := range p.settings {
		value, source := roundTrip(def.Default), fromDefault
		if saved, ok := own[def.Key]; ok {
			value, source = saved, fromCompany
		} else if saved, ok := global[def.Key]; ok {
			value, source = saved, fromGlobal
		}
		if def.Secret {
			value = ""
		}
		s.values[def.Key], s.sources[def.Key] = value, source
	}
	return err
}

// settingsFor is the screen in the scope the browser asked for; the answer is
// not nil when it was refused.
func (p *Ptah) settingsFor(r *web.Request) (*settingsScreen, *web.Response) {
	if err := p.structureOnly(r); err != nil {
		return nil, web.Fail(err)
	}
	asked, has := asMap(requestBody(r))["scope"]
	if !has {
		asked = asMap(requestQuery(r))["scope"]
	}
	scope := phpString(asked)
	if !slices.Contains([]string{"", fromCompany, fromGlobal}, scope) {
		return nil, unprocessable(outcome([]any{}, ordered{[]string{"scope"}, object{"scope": p.t("settings_scope_invalid")}}, nil, true))
	}
	company, err := p.settingsCompany(r)
	if err != nil {
		return nil, web.Fail(err)
	}
	s := &settingsScreen{company: company, global: company == 0 || scope == fromGlobal}
	if scope == fromGlobal && company != 0 {
		if allowed, err := p.editsGlobal(r); err != nil {
			return nil, web.Fail(err)
		} else if !allowed {
			return nil, web.Fail(p.forbidden())
		}
	}
	if err := p.loadSettings(r, s); err != nil {
		return nil, web.Fail(err)
	}
	return s, nil
}

func (p *Ptah) settingsPayload(r *web.Request, s *settingsScreen) (object, error) {
	installed, err := settingsInstalled(r)
	if err != nil {
		return nil, err
	}
	global, err := p.editsGlobal(r)
	if err != nil {
		return nil, err
	}
	var names []string
	fields := map[string][]any{}
	for _, def := range p.settings {
		group := firstFilled(def.Group, p.t("settings_group_general"))
		if !slices.Contains(names, group) {
			names = append(names, group)
		}
		options := []any{}
		for _, o := range def.Options {
			options = append(options, object{"value": o.Value, "label": o.Label})
		}
		fields[group] = append(fields[group], object{
			"key": def.Key, "label": firstFilled(def.Label, def.Key), "type": def.Type, "help": emptyAsNil(def.Help), "secret": def.Secret,
			"options": options, "value": s.values[def.Key], "source": s.sources[def.Key],
		})
	}
	groups := []any{}
	for _, name := range names {
		groups = append(groups, object{"name": name, "fields": fields[name]})
	}
	scope := fromCompany
	if s.global {
		scope = fromGlobal
	}
	return object{
		"installed": installed, "scope": scope, "per_company": p.cfg.SettingsPerCompany && s.company > 0, "can_edit_global": global, "groups": groups,
	}, nil
}

func (p *Ptah) showSettings(r *web.Request) *web.Response {
	s, refused := p.settingsFor(r)
	if refused != nil {
		return refused
	}
	return sendAdmin(p.settingsPayload(r, s))
}

func (p *Ptah) settingsMissing() *web.Response {
	return respond(object{"ok": false, "installed": false, "error": p.t("settings_not_installed")}).WithStatus(409)
}

func (p *Ptah) saveSettings(r *web.Request) *web.Response {
	s, refused := p.settingsFor(r)
	if refused != nil {
		return refused
	}
	if installed, err := settingsInstalled(r); err != nil {
		return web.Fail(err)
	} else if !installed {
		return p.settingsMissing()
	}
	loaded := s.values
	s.values = merged(loaded, asMap(asMap(requestBody(r))["values"]))
	errs, given := object{}, []*SettingDef{}
	for i := range p.settings {
		def := &p.settings[i]
		if def.Secret && phpString(s.values[def.Key]) == "" {
			continue // an empty secret keeps the saved one
		}
		given = append(given, def)
		if message := p.settingProblem(def, s.values[def.Key]); message != "" {
			errs[def.Key] = message
		}
	}
	if len(errs) > 0 {
		screen, err := p.settingsPayload(r, s)
		if err != nil {
			return web.Fail(err)
		}
		return unprocessable(object{"ok": false, "errors": errs, "messages": []any{}, "settings": screen})
	}
	own, user := fromCompany, int64(0)
	if s.global {
		own = fromGlobal
	}
	user, _ = userKey(auth.ID(r))
	for _, def := range given {
		value := s.values[def.Key]
		// What nobody touched keeps following the global value or the default.
		if s.sources[def.Key] != own && def.cast(loaded[def.Key]) == def.cast(value) {
			continue
		}
		if err := p.setSetting(r, def.Key, value, s.scope(), user); err != nil {
			return web.Fail(err)
		}
	}
	return p.answerSettings(r, s, object{"ok": true, "errors": object{}, "messages": []any{toast(p.t("settings_saved"), "success")}})
}

func (p *Ptah) answerSettings(r *web.Request, s *settingsScreen, out object) *web.Response {
	err := p.loadSettings(r, s)
	if err == nil {
		out["settings"], err = p.settingsPayload(r, s)
	}
	return sendAdmin(out, err)
}

var settingKey = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

// resetSetting makes a company follow the global value again.
func (p *Ptah) resetSetting(r *web.Request) *web.Response {
	key := r.PathValue("key")
	if !settingKey.MatchString(key) {
		return web.Fail(notFound())
	}
	s, refused := p.settingsFor(r)
	if refused != nil {
		return refused
	}
	if installed, err := settingsInstalled(r); err != nil {
		return web.Fail(err)
	} else if !installed {
		return p.settingsMissing()
	}
	if !s.global && p.settingDef(key) != nil {
		if _, err := execute(r, frag("delete from "+settingsTable+" where key = ? and company_id = ?", key, s.company)); err != nil {
			return web.Fail(err)
		}
		forgetSettings(r, s.company)
	}
	return p.answerSettings(r, s, object{"ok": true, "messages": []any{}})
}

func (d *SettingDef) rules() []string {
	var out []string
	switch d.Type {
	case "decimal":
		out = []string{"numeric"}
	case "integer", "boolean", "email", "url", "date":
		out = []string{d.Type}
	case "select":
		var values []string
		for _, o := range d.Options {
			values = append(values, o.Value)
		}
		out = []string{"in:" + strings.Join(values, ",")}
	case "textarea":
		out = []string{"string", "max:10000"}
	default:
		out = []string{"string", "max:1000"}
	}
	for _, rule := range strings.Split(d.Rules, "|") {
		if rule = strings.TrimSpace(rule); rule != "" {
			out = append(out, rule)
		}
	}
	return out
}

// settingProblem is the first rule a value breaks, or empty.
func (p *Ptah) settingProblem(def *SettingDef, value any) string {
	rules := def.rules()
	text := phpString(value)
	if written, isText := value.(string); value == nil || isText && isBlank(written) {
		if slices.Contains(rules, "required") {
			return p.t("v_required", "attribute", def.Label)
		}
		return ""
	}
	numeric := slices.Contains(rules, "integer") || slices.Contains(rules, "numeric")
	size, suffix := float64(len([]rune(text))), ""
	if numeric {
		suffix = "_number"
		if isNumeric(strings.TrimSpace(text)) {
			size = floatOf(strings.TrimSpace(text))
		}
	}
	for _, rule := range rules {
		name, param, _ := strings.Cut(rule, ":")
		options, param := strings.Split(param, ","), strings.TrimSpace(param)
		key, args, broken := "v_"+name, []string{"attribute", def.Label}, false
		switch name {
		case "string":
			_, isText := value.(string)
			broken = !isText
		case "integer":
			broken = !looksInteger(value)
		case "numeric":
			broken = isBool(value) || !isNumeric(strings.TrimSpace(text))
		case "boolean":
			broken = !isBool(value) && text != "0" && text != "1"
		case "email":
			_, domain, _ := strings.Cut(text, "@")
			broken = !looksLikeEmail(text) || !strings.Contains(domain, ".")
		case "url":
			broken = !looksLikeURL(text)
		case "date":
			_, valid := parseDateTime(strings.TrimSpace(text))
			broken = !valid || isNumeric(strings.TrimSpace(text))
		case "in":
			key, broken = "v_selected", !slices.Contains(options, text)
		case "not_in":
			key, broken = "v_selected", slices.Contains(options, text)
		case "max", "min":
			limit, err := strconv.ParseFloat(param, 64)
			key, args = key+suffix, append(args, "n", param)
			broken = err == nil && (name == "max" && size > limit || name == "min" && size < limit)
		case "between":
			low, high, two := strings.Cut(param, ",")
			if !two {
				high = low
			}
			low, high = strings.TrimSpace(low), strings.TrimSpace(high)
			least, err := strconv.ParseFloat(low, 64)
			most, err2 := strconv.ParseFloat(high, 64)
			key, args = key+suffix, append(args, "min", low, "max", high)
			broken = err == nil && err2 == nil && (size < least || size > most)
		case "digits":
			n, err := strconv.Atoi(param)
			args = append(args, "n", param)
			broken = err != nil || len(text) != n || strings.Trim(text, "0123456789") != ""
		case "regex":
			broken = !matchesPHP(param, text)
		}
		if broken {
			return p.t(key, args...)
		}
	}
	return ""
}

func looksInteger(value any) bool {
	switch v := value.(type) {
	case int64:
		return true
	case bool:
		return v
	case float64:
		return v == float64(int64(v))
	case string:
		digits := strings.TrimSpace(v)
		if digits != "" && (digits[0] == '-' || digits[0] == '+') {
			digits = digits[1:]
		}
		return digits != "" && strings.Trim(digits, "0123456789") == ""
	}
	return false
}

func looksLikeURL(text string) bool {
	link, err := url.Parse(text)
	return err == nil && link.Scheme != "" && link.Host != "" && !strings.ContainsFunc(text, unicode.IsSpace)
}

// matchesPHP runs a pattern with the delimiters and flags of PHP.
func matchesPHP(pattern, text string) bool {
	if len(pattern) > 1 && !unicode.IsLetter(rune(pattern[0])) && !unicode.IsDigit(rune(pattern[0])) && pattern[0] != '\\' {
		if end := strings.LastIndexByte(pattern, pattern[0]); end > 0 {
			body, flags := pattern[1:end], pattern[end+1:]
			if strings.Contains(flags, "i") {
				body = "(?i)" + body
			}
			pattern = body
		}
	}
	re, err := regexp.Compile(pattern)
	return err == nil && re.MatchString(text)
}
