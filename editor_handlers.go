package ptah

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"

	"go.laravel.com/web"
)

// editorChoices are the options of the selects of the editor.
var editorChoices = func() object {
	out := object{}
	for name, values := range map[string][]string{
		"fieldTypes":            {"text", "number", "date", "datetime", "select", "searchdropdown", "manytomany", "boolean", "textarea", "richtext", "repeater"},
		"aligns":                {"text-start", "text-center", "text-end"},
		"renderers":             {"", "badge", "pill", "boolean", "money", "date", "datetime", "link", "image", "truncate", "number", "filesize", "duration", "code", "color", "progress", "rating", "qrcode"},
		"badgeColors":           {"green", "yellow", "red", "blue", "indigo", "purple", "pink", "gray"},
		"currencies":            {"BRL", "USD", "EUR"},
		"progressColors":        {"indigo", "green", "blue", "yellow", "red", "purple"},
		"durationUnits":         {"minutes", "seconds"},
		"masks":                 {"", "money_brl", "money_usd", "percent", "cpf", "cnpj", "rg", "pis", "ncm", "ean13", "phone", "cep", "plate", "credit_card", "date", "datetime", "time", "integer", "uppercase"},
		"maskTransforms":        {"", "money_to_float", "digits_only", "plate_clean", "date_br_to_iso", "date_iso_to_br", "uppercase", "lowercase", "trim"},
		"validationRules":       {"email", "url", "integer", "numeric", "cpf", "cnpj", "phone", "alpha", "alphanum", "ncm"},
		"validationParams":      {"min", "max", "minLength", "maxLength", "regex", "digits", "digitsBetween", "after", "before", "dateFormat", "confirmed", "unique", "in", "notIn"},
		"sdModes":               {"model", "service"},
		"sdStartList":           {"bottom", "top"},
		"sdMasks":               {"defaultMask", "cnpj", "cpf", "money", "phone", "date"},
		"totalizerFunctions":    {"sum", "avg", "count", "min", "max"},
		"actionTypes":           configActions,
		"actionColors":          {"primary", "success", "danger", "warning", "info", "secondary"},
		"filterTypes":           {"text", "number", "date", "select"},
		"filterOperators":       {"=", "LIKE", ">", "<", ">=", "<="},
		"aggregates":            {"", "SUM", "COUNT", "AVG", "MAX", "MIN"},
		"styleOperators":        {"==", "!=", ">", "<", ">=", "<="},
		"joinTypes":             {"left", "inner"},
		"genders":               {"m", "f"},
		"groupBreakPeriods":     append([]string{""}, breakPeriods...),
		"exportOrientations":    {"landscape", "portrait"},
		"broadcastTypes":        {"private", "presence", "public"},
		"importModes":           {"create", "upsert"},
		"notificationEvents":    {"created", "updated", "deleted"},
		"notificationTypes":     {"info", "success", "warning", "danger"},
		"notificationAudiences": {"user", "role", "staff"},
	} {
		out[name] = listOf(values)
	}
	return out
}()

// editorChoices are the choices with the types and the masks of the plugins.
func (p *Ptah) editorChoices() object {
	if len(p.types) == 0 {
		return editorChoices
	}
	out := maps.Clone(editorChoices)
	for _, name := range p.kindNames() {
		out["fieldTypes"] = append(slices.Clone(asList(out["fieldTypes"])), name)
	}
	return out
}

// broadcastPrefixes are the kinds of a channel and how Livewire names them.
var broadcastPrefixes = map[string]any{"public": "echo", "private": "echo-private", "presence": "echo-presence"}

// problems are the errors of a request, by field.
type problems struct{ ordered }

func (p *problems) add(field, message string) {
	p.set(field, append(asList(p.values[field]), message))
}

func (p *problems) none() bool { return len(p.keys) == 0 }

// respond is the 422 of the validator of Laravel.
func (p *problems) respond() *web.Response {
	return unprocessable(object{"message": asList(p.values[p.keys[0]])[0], "errors": p.ordered})
}

func isWholeNumber(v any) bool {
	switch x := v.(type) {
	case int64:
		return true
	case float64:
		return x == float64(int64(x))
	case string:
		digits := strings.TrimPrefix(x, "-")
		if digits == x {
			digits = strings.TrimPrefix(x, "+")
		}
		return isRowID(digits)
	}
	return false
}

func isFlag(v any) bool {
	return isBool(v) || v == int64(0) || v == int64(1) || v == "0" || v == "1"
}

func (p *Ptah) checkDocument(document any) *problems {
	out := &problems{}
	refuse := func(path, key string) {
		out.add(path, p.t(key, "attribute", strings.ReplaceAll(snake(path), "_", " ")))
	}
	if !isCollection(document) {
		refuse("document", "v_array")
		return out
	}
	doc := asMap(document)
	settings, given := doc["settings"]
	if given && !isCollection(settings) {
		refuse("document.settings", "v_array")
	}
	for _, name := range editorLists {
		value, given := doc[name]
		path := "document." + name
		switch x := value.(type) {
		case []any:
			for i, item := range x {
				if !isCollection(item) {
					refuse(path+"."+strconv.Itoa(i), "v_array")
				}
			}
		case map[string]any:
			refuse(path, "v_list")
		default:
			if given {
				refuse(path, "v_array")
			}
		}
	}
	for _, s := range editorSettings {
		value, given := asMap(settings)[s.name]
		if !given {
			continue
		}
		path := "document.settings." + s.name
		switch s.value.(type) {
		case bool:
			if !isFlag(value) {
				refuse(path, "v_boolean")
			}
		case int64:
			if !isWholeNumber(value) {
				refuse(path, "v_integer")
			}
		default:
			if _, ok := value.(string); !ok && value != nil {
				refuse(path, "v_string")
			}
		}
	}
	return out
}

func (p *Ptah) checkEditorAction(body map[string]any, argument string) *problems {
	out := &problems{}
	number := func(path string, value any, least int64) {
		if !isWholeNumber(value) {
			out.add(path, p.t("v_integer", "attribute", path))
		} else if intValue(value) < least {
			out.add(path, p.t("v_min_number", "attribute", path, "n", strconv.FormatInt(least, 10)))
		}
	}
	if form := body["form"]; form != nil && !isCollection(form) {
		out.add("form", p.t("v_array", "attribute", "form"))
	}
	if body["editing"] != nil {
		number("editing", body["editing"], -1)
	}
	value := body[argument]
	switch {
	case argument == "":
	case value == nil || value == "" && argument == "index":
		out.add(argument, p.t("v_required", "attribute", argument))
	case argument == "index":
		number("index", value, 0)
	case asMap(value) != nil:
		out.add("order", p.t("v_list", "attribute", "order"))
	case asList(value) == nil:
		out.add("order", p.t("v_array", "attribute", "order"))
	case len(asList(value)) == 0:
		out.add("order", p.t("v_required", "attribute", "order"))
	default:
		for i, item := range asList(value) {
			number("order."+strconv.Itoa(i), item, 0)
		}
	}
	return out
}

// openEditor asks the gate of the screen, and then the one of the editor.
func (p *Ptah) openEditor(r *web.Request) (*Screen, *editor, error) {
	s, err := p.screenFor(r, r.PathValue("screen"))
	if err != nil {
		return nil, nil, err
	}
	allowed, err := p.canManageConfig(r)
	if err == nil && !allowed {
		err = web.Errorf(403, "%s", p.t("permission_denied"))
	}
	if err != nil {
		return nil, nil, err
	}
	ed, err := p.editorOf(r, s)
	return s, ed, err
}

// screenFor is a screen this person may read. It does not need the config.
func (p *Ptah) screenFor(r *web.Request, key string) (*Screen, error) {
	s, err := p.screen(r, key, func(parent string) (*engine, error) { return p.prepareScreen(r, parent, Read, "") })
	if err != nil {
		return nil, err
	}
	if s == nil {
		return nil, notFound()
	}
	allowed, err := p.can(r, s, Read)
	if err == nil && !allowed {
		err = web.Errorf(403, "%s", p.t("permission_denied"))
	}
	return s, err
}

func (p *Ptah) editorOf(ctx context.Context, s *Screen) (*editor, error) {
	hasID, err := newCatalog("", nil).has(ctx, s.table, "id")
	if err != nil {
		return nil, err
	}
	stored, err := findStoredConfig(ctx, s.table, s.route())
	if err == nil {
		stored, err = s.orDefault(stored)
	}
	if err != nil {
		return nil, failed("reading the config of "+s.key, err)
	}
	ed := newEditor(s.table, stored, p.cfg.FormDraft, p.cfg.ConflictCheck, p.cfg.Compare, hasID)
	ed.yes, ed.no = p.t("bool_yes"), p.t("bool_no")
	return ed, nil
}

func (p *Ptah) canEditConfig(r *web.Request) *web.Response {
	allowed := false
	_, err := p.screenFor(r, r.PathValue("screen"))
	if err == nil {
		allowed, err = p.canManageConfig(r)
	}
	if err != nil && web.StatusOf(err) >= 500 {
		return web.Fail(err)
	}
	return respond(object{"can": allowed})
}

func (p *Ptah) showConfig(r *web.Request) *web.Response {
	s, ed, err := p.openEditor(r)
	if err != nil {
		return web.Fail(err)
	}
	base := ed.entity[strings.LastIndexAny(ed.entity, `\/`)+1:]
	company, err := p.currentCompany(r)
	if err != nil {
		return web.Fail(err)
	}
	keys, err := p.permissionKeys(r)
	if err != nil {
		return web.Fail(err)
	}
	return respond(object{
		"can": true, "screen": s.key, "model": s.table, "route": s.route(), "document": ed.document(), "choices": p.editorChoices(), "hints": ed.hints(),
		"options": object{
			"permissionsModule": p.cfg.Permissions, "permissionKeys": keys, "notificationsEnabled": p.cfg.Notifications.Enabled,
			"broadcast": object{
				"base": base, "defaultChannel": "page-" + strings.ReplaceAll(snake(base), "_", "-") + "-observer", "defaultEvent": ".page" + base + "Observer",
				"companyId": max(company, 1), "prefixes": broadcastPrefixes,
			},
		},
	})
}

// permissionKeys are the objects a config may name; one that two pages have
// needs its page.
func (p *Ptah) permissionKeys(ctx context.Context) ([]any, error) {
	out := []any{}
	if !p.cfg.Permissions {
		return out, nil
	}
	rows, err := selectRecords(ctx, frag(`select o.obj_key, o.obj_label, p.slug, count(*) over (partition by o.obj_key) as pages
		from ptah_page_objects o join ptah_pages p on p.id = o.page_id where o.is_active and p.is_active order by o.obj_key, p.slug`))
	for _, row := range rows {
		key, slug := textAt(row, "obj_key"), textAt(row, "slug")
		value := key
		if intValue(row["pages"]) > 1 {
			value = slug + "::" + key
		}
		out = append(out, object{"value": value, "label": key + " — " + textAt(row, "obj_label") + " (" + slug + ")"})
	}
	return out, err
}

// editDocument opens the editor with the document of the request over the
// stored config.
func (p *Ptah) editDocument(r *web.Request, body map[string]any) (*Screen, *editor, *problems, error) {
	s, ed, err := p.openEditor(r)
	if err != nil || body["document"] == nil {
		return s, ed, &problems{}, err
	}
	wrong := p.checkDocument(body["document"])
	if wrong.none() {
		ed.apply(asMap(body["document"]))
	}
	return s, ed, wrong, nil
}

func (p *Ptah) runEditorAction(r *web.Request) *web.Response {
	action, known := editorActions[r.PathValue("action")]
	if !known {
		return web.Fail(notFound())
	}
	body := requestBody(r)
	if wrong := p.checkEditorAction(body, action.argument); !wrong.none() {
		return wrong.respond()
	}
	_, ed, wrong, err := p.editDocument(r, body)
	if err != nil {
		return web.Fail(err)
	}
	if !wrong.none() {
		return wrong.respond()
	}
	ed.form = merged(asMap(body["form"]), nil)
	if action.indexed && body["editing"] != nil {
		ed.editing = intValue(body["editing"])
	}
	state := func() []byte { return encodeJSON([]any{ed.form, ed.editing, ed.document()}) }
	before := state()
	action.run(ed, intValue(body["index"]), asList(body["order"]))
	if ed.joinProblem != "" {
		wrong.add("table", p.t("cfg_join_exists", "table", ed.joinProblem))
		return wrong.respond()
	}
	return respond(object{
		"document": ed.document(), "form": ed.form, "editing": ed.editing, "applied": !bytes.Equal(before, state()), "hints": ed.hints(),
	})
}

func (p *Ptah) previewConfig(r *web.Request) *web.Response {
	_, ed, wrong, err := p.editDocument(r, requestBody(r))
	if err != nil {
		return web.Fail(err)
	}
	if !wrong.none() {
		return wrong.respond()
	}
	return respond(ed.preview())
}

func (p *Ptah) updateConfig(r *web.Request) *web.Response {
	body := requestBody(r)
	wrong := &problems{}
	document := body["document"]
	if list, ok := document.([]any); document == nil || ok && len(list) == 0 {
		wrong.add("document", p.t("v_required", "attribute", "document"))
	} else if !isCollection(document) {
		wrong.add("document", p.t("v_array", "attribute", "document"))
	}
	if !wrong.none() {
		return wrong.respond()
	}
	s, ed, wrong, err := p.editDocument(r, body)
	if err != nil {
		return web.Fail(err)
	}
	if !wrong.none() {
		return wrong.respond()
	}
	existing, err := findStoredConfig(r, s.table, s.route())
	if err == nil {
		existing, err = s.orDefault(existing)
	}
	if err != nil {
		return web.Fail(err)
	}
	if err := saveConfig(r, s.table, s.route(), ed.build(existing)); err != nil {
		if refused, ok := errors.AsType[*configError](err); ok {
			return unprocessable(object{"message": refused.message, "errors": object{"config": []any{refused.message}}, "path": emptyAsNil(refused.path)})
		}
		return web.Fail(err)
	}
	// What was saved, as the next person to open the editor sees it.
	fresh, err := p.editorOf(r, s)
	if err != nil {
		return web.Fail(err)
	}
	return respond(object{
		"ok": true, "message": p.t("cfg_saved_success"), "event": "ptah:crud-config-updated", "document": fresh.document(), "hints": fresh.hints(),
	})
}

// countAudience estimates how many people a notification rule reaches.
func (p *Ptah) countAudience(r *web.Request) *web.Response {
	form := requestBody(r)["form"]
	if form != nil && !isCollection(form) {
		wrong := &problems{}
		wrong.add("form", p.t("v_array", "attribute", "form"))
		return wrong.respond()
	}
	if _, _, err := p.openEditor(r); err != nil {
		return web.Fail(err)
	}
	count := int64(0)
	value := strings.TrimSpace(plainText(asMap(form), "audienceValue"))
	switch audience := textAt(form, "audience"); {
	case audience == "user" && value != "":
		count = 1
	case audience == "role" && value != "", audience == "staff":
		role := value
		if audience == "staff" {
			role = ""
		}
		var err error
		if count, err = countRoleUsers(r, role); err != nil {
			return web.Fail(err)
		}
	}
	return respond(object{"count": count})
}

// countRoleUsers counts the people with an active role, or with any when role
// is empty.
func countRoleUsers(ctx context.Context, role string) (int64, error) {
	c := newCatalog("", nil)
	for _, table := range []string{"ptah_user_roles", "ptah_roles"} {
		if exists, err := c.hasTable(ctx, table); err != nil || !exists {
			return 0, err
		}
	}
	row, err := firstRecord(ctx, frag(`select count(distinct ur.user_id) as n from ptah_user_roles ur join ptah_roles r on r.id = ur.role_id
		where ur.is_active and ur.deleted_at is null and r.is_active and r.deleted_at is null and (?::text = '' or lower(trim(r.name)) = ?::text)`,
		role, strings.ToLower(role)))
	n, _ := intOf(row["n"])
	return n, err
}
