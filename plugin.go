package ptah

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/cache"
	"go.laravel.com/db"
	"go.laravel.com/web"
)

// Plugin adds screens, field types, listeners, and the rest of what an
// application registers, from a package of its own:
//
//	ptah.New().Plugins(br.New())
//
// The contract of the plugins is experimental: a minor release may change it.
type Plugin interface {
	// Name is unique among the plugins of an application, such as "br".
	Name() string
	// Register runs when the application starts. The framework may start it more
	// than once in a process: keep nothing between two calls.
	Register(r *Registry) error
}

// Plugins adds plugins. What the application registers itself, by the same
// name, replaces what a plugin brings.
func (p *Ptah) Plugins(list ...Plugin) *Ptah { p.plugins = append(p.plugins, list...); return p }

// Registry is what a plugin registers with.
type Registry struct {
	p      *Ptah
	app    *laravel.Registrar
	plugin string
	err    error
}

// installed is a plugin and the names of what it registered, by kind.
type installed struct {
	name  string
	items ordered
}

// App gives the migrations, jobs, commands, routes, and schedule of the
// framework.
func (r *Registry) App() *laravel.Registrar { return r.app }

// Locale is the language of the texts: pt_BR or en.
func (r *Registry) Locale() string { return r.p.locale }

// claim reports whether the plugin may register name: not when the application
// did, and it is a mistake when another plugin did.
func (r *Registry) claim(kind, name string, taken bool) bool {
	key := kind + " " + name
	if owner := r.p.owners[key]; owner != "" {
		if r.err == nil {
			r.err = fmt.Errorf("ptah: the plugins %q and %q both register the %s %q", owner, r.plugin, kind, name)
		}
		return false
	}
	if taken {
		return false
	}
	r.p.owners[key] = r.plugin
	r.note(kind, name)
	return true
}

func (r *Registry) note(kind, name string) {
	items := &r.p.installed[len(r.p.installed)-1].items
	items.set(kind, append(asList(items.values[kind]), name))
}

// Screens registers screens.
func (r *Registry) Screens(list ...*Screen) {
	for _, s := range list {
		if s != nil && r.claim("screen", s.key, r.p.screens.find(s.key) != nil) {
			r.p.Screens(s)
		}
	}
}

// Mask registers an input mask.
func (r *Registry) Mask(name string, mask Mask) {
	name = strings.ToLower(strings.TrimSpace(name))
	if _, taken := r.p.masks[name]; r.claim("mask", name, taken) {
		r.p.Mask(name, mask)
	}
}

// CellMethod registers the function a colsMetodoCustom names.
func (r *Registry) CellMethod(name string, method CellMethod) {
	if _, taken := r.p.cellMethods[methodName(name)]; r.claim("cell method", methodName(name), taken) {
		r.p.CellMethod(name, method)
	}
}

// ActionVisibility registers the function an actionVisibleWhen names.
func (r *Registry) ActionVisibility(name string, check ActionVisibility) {
	if _, taken := r.p.visibility[visibilityName(name)]; r.claim("action visibility", visibilityName(name), taken) {
		r.p.ActionVisibility(name, check)
	}
}

// LookupSource registers the options of a searchdropdown in service mode.
func (r *Registry) LookupSource(name string, source LookupSource) {
	if _, taken := r.p.lookups[name]; r.claim("lookup source", name, taken) {
		r.p.LookupSource(name, source)
	}
}

// BulkHandler registers the function of a bulk action.
func (r *Registry) BulkHandler(name string, handler BulkHandler) {
	if _, taken := r.p.bulk[name]; r.claim("bulk handler", name, taken) {
		r.p.BulkHandler(name, handler)
	}
}

// Settings registers settings.
func (r *Registry) Settings(defs ...SettingDef) {
	for _, def := range defs {
		taken := slices.ContainsFunc(r.p.settings, func(d SettingDef) bool { return d.Key == def.Key })
		if r.claim("setting", def.Key, taken) {
			r.p.Settings(def)
		}
	}
}

// AITools registers tools of the assistant.
func (r *Registry) AITools(tools ...AITool) {
	for _, tool := range tools {
		if r.claim("AI tool", tool.Name, r.p.aiTool(tool.Name) != nil) {
			r.p.AITools(tool)
		}
	}
}

// Widgets adds widgets to the dashboard.
func (r *Registry) Widgets(list ...Widget) {
	for _, w := range list {
		r.note("widget", w.Label)
	}
	r.p.Widgets(list...)
}

// FieldType registers a type for colsTipo. Its name has the name of the plugin
// and a dot, such as br.cep.
func (r *Registry) FieldType(name string, kind FieldType) {
	if !strings.HasPrefix(name, r.plugin+".") || !isPluginKind(name) {
		if r.err == nil {
			r.err = fmt.Errorf("ptah: the field type %q of the plugin %q must be %s.something, in lower case", name, r.plugin, r.plugin)
		}
		return
	}
	if r.claim("field type", name, false) {
		r.p.types[name] = &kind
		if len(kind.Mask.Patterns) > 0 || kind.Mask.Store != "" {
			r.Mask(name, kind.Mask)
		}
	}
}

// OnRecord calls listen for each record that ptah writes, on any screen. See
// [RecordEvent].
func (r *Registry) OnRecord(listen RecordListener) {
	r.note("listener", "record")
	r.p.listeners = append(r.p.listeners, recordListener{r.plugin, listen})
}

// declared is what the application registered, without the plugins.
type declared struct {
	screens     screens
	masks       map[string]Mask
	cellMethods map[string]CellMethod
	visibility  map[string]ActionVisibility
	lookups     map[string]LookupSource
	bulk        map[string]BulkHandler
	widgets     map[string][]Widget
	settings    []SettingDef
	aiTools     []AITool
}

// withoutPlugins goes back to what the application registered: the framework
// may register the same package again, to migrate and then to serve.
func (p *Ptah) withoutPlugins() {
	if p.declared == nil {
		p.declared = &declared{p.screens, p.masks, p.cellMethods, p.visibility, p.lookups, p.bulk, p.widgets, p.settings, p.aiTools}
	}
	own := p.declared
	p.screens, p.settings, p.aiTools = slices.Clone(own.screens), slices.Clone(own.settings), slices.Clone(own.aiTools)
	p.masks, p.cellMethods, p.visibility = maps.Clone(own.masks), maps.Clone(own.cellMethods), maps.Clone(own.visibility)
	p.lookups, p.bulk, p.widgets = maps.Clone(own.lookups), maps.Clone(own.bulk), map[string][]Widget{}
	for group, list := range own.widgets {
		p.widgets[group] = slices.Clone(list)
	}
	p.installed, p.listeners, p.owners, p.types = nil, nil, map[string]string{}, map[string]*FieldType{}
}

// installPlugins runs each plugin.
func (p *Ptah) installPlugins(app *laravel.Registrar) error {
	if len(p.plugins) == 0 {
		return nil
	}
	p.withoutPlugins()
	for _, plugin := range p.plugins {
		if plugin == nil {
			return fmt.Errorf("ptah: a registered plugin is nil")
		}
		name := plugin.Name()
		if !pluginName.MatchString(name) {
			return fmt.Errorf("ptah: the plugin name %q must have only lower case letters, digits, - and _", name)
		}
		if slices.ContainsFunc(p.installed, func(i installed) bool { return i.name == name }) {
			return fmt.Errorf("ptah: the plugin %q is registered twice", name)
		}
		p.installed = append(p.installed, installed{name: name})
		r := &Registry{p: p, app: app, plugin: name}
		if err := plugin.Register(r); err != nil {
			return fmt.Errorf("ptah: the plugin %q: %w", name, err)
		}
		if r.err != nil {
			return r.err
		}
	}
	return nil
}

var (
	pluginName = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)
	pluginKind = regexp.MustCompile(`^[a-z][a-z0-9_-]*\.[a-z][a-z0-9_-]*$`)
)

// isPluginKind reports a colsTipo that belongs to a plugin, installed or not.
func isPluginKind(kind string) bool { return pluginKind.MatchString(kind) }

// FieldType is a colsTipo of a plugin: a text with a mask, a validation, and a
// function that fills other fields. For the listing, the filters, the exports,
// and the browser, the field is a text.
type FieldType struct {
	// Mask is the input mask. Its Store says what goes to the database.
	Mask Mask
	// Placeholder is for a field whose config has none.
	Placeholder string
	// Store changes the text that goes to the database, after the mask.
	Store func(text string) string
	// Format is how the listing shows a stored value, instead of the mask.
	Format func(stored string) string
	// Valid returns why the text is not valid, or "". :label becomes the label
	// of the field.
	Valid func(text string) string
	// Fill returns values for other fields when this one changes, such as the
	// street of a postal code. colsFill says which field receives each value:
	//
	//	"colsFill": {"street": "address", "city": "city"}
	//
	// or, as a text, "street=address; city=city".
	//
	// An error is logged, and the person types the values.
	Fill func(ctx context.Context, text string) (map[string]string, error)
}

const pluginType = "colsPluginType"

// readTypes turns the types of the plugins, in a config just read, into the
// types ptah knows. It changes the config.
func (p *Ptah) readTypes(s *Screen, stored map[string]any) {
	for _, item := range asList(stored["cols"]) {
		raw := asMap(item)
		delete(raw, pluginType)
		kind, _ := raw["colsTipo"].(string)
		if !isPluginKind(kind) {
			continue
		}
		raw["colsTipo"] = "text"
		found := p.types[kind]
		if found == nil {
			// Without the plugin nothing says what is valid: show it, and store
			// nothing.
			raw["colsReadonly"] = true
			p.warnOnce("type "+s.key+kind, "ptah: a field has a type of a plugin that is not installed, and is read-only", "screen", s.key, "field", raw["colsNomeFisico"], "type", kind)
			continue
		}
		raw[pluginType] = kind
		if _, masked := p.masks[kind]; masked && phpEmpty(raw["colsMask"]) {
			raw["colsMask"] = kind
		}
		if found.Placeholder != "" && phpEmpty(raw["colsPlaceholder"]) {
			raw["colsPlaceholder"] = found.Placeholder
		}
	}
}

// typeOf is the type a plugin gave to a column, or nil.
func (p *Ptah) typeOf(c *column) *FieldType {
	name, _ := c.raw[pluginType].(string)
	return p.types[name]
}

// shownText is a stored value as the listing shows it, for the type of a plugin.
// What is not valid for the type stays as it is: the mask would make an old CPF
// look like a CNPJ.
func (p *Ptah) shownText(c *column, text string) string {
	switch kind := p.typeOf(c); {
	case kind == nil || text == "" || kind.Valid != nil && kind.Valid(text) != "":
		return text
	case kind.Format != nil:
		return kind.Format(text)
	}
	return p.mask(c.text("colsMask")).format(text)
}

func (p *Ptah) kindNames() []string {
	names := make([]string, 0, len(p.types))
	for name := range p.types {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// RecordEvent is a write of a record.
type RecordEvent struct {
	// Name is created, updated, deleted, restored, or force_deleted. A deletion
	// in a table without a trash is deleted.
	Name string
	// Screen and Table say where, and ID which record.
	Screen, Table, ID string
	// Before is nil for a new record, and After for one that is gone. Hidden
	// columns are in neither.
	Before, After Record
	// Changes are the fields that changed, as {before, after}.
	Changes map[string][2]any
	// UserID is who wrote; empty for nobody, as in a command.
	UserID string
	// Company is the active company, or zero.
	Company int64
	// Impersonator is who is behind the account, or nil.
	Impersonator *Impersonator
}

// RecordListener receives the writes of ptah: forms, inline edits, the kanban,
// bulk actions, imports, and the tools of the assistant. ctx is in the
// transaction of the write: what a listener stores is saved with the record, and
// its error undoes both. Slow work goes to a queue.
type RecordListener func(ctx context.Context, ev *RecordEvent) error

type recordListener struct {
	plugin string
	listen RecordListener
}

func (p *Ptah) listening() bool { return len(p.listeners) > 0 }

// together runs write in a transaction when somebody listens to the records.
func (p *Ptah) together(ctx context.Context, write func(ctx context.Context) error) error {
	if !p.listening() {
		return write(ctx)
	}
	return db.Transaction(ctx, write)
}

// announce tells the listeners. from is the request, and ctx the transaction.
func (e *engine) announce(ctx, from context.Context, name string, id any, before, after Record, changes ordered) error {
	if !e.app.listening() {
		return nil
	}
	seen := func(record Record) Record {
		if record == nil {
			return nil
		}
		out := Record{}
		for field, value := range record {
			if !e.cfg.isHidden(field) {
				out[field] = value
			}
		}
		return out
	}
	ev := &RecordEvent{
		Name: name, Screen: e.screen.key, Table: e.cfg.table, ID: scalarText(id), Before: seen(before), After: seen(after), Changes: map[string][2]any{},
		UserID: e.user, Company: e.company, Impersonator: impersonatorIn(from),
	}
	for _, field := range changes.keys {
		if pair := asList(changes.values[field]); len(pair) == 2 && !e.cfg.isHidden(field) {
			ev.Changes[field] = [2]any{pair[0], pair[1]}
		}
	}
	for _, l := range e.app.listeners {
		if err := l.listen(ctx, ev); err != nil {
			slog.ErrorContext(ctx, "ptah: a plugin refused a write", "plugin", l.plugin, "screen", ev.Screen, "event", name, "id", ev.ID, "error", err)
			return failed("the plugin "+l.plugin, err)
		}
	}
	return nil
}

// leavingRows are the whole records of where, when somebody listens.
func (e *engine) leavingRows(ctx context.Context, where fragment) ([]Record, error) {
	if !e.app.listening() {
		return nil, nil
	}
	return selectRecords(ctx, frag("select * from "+quote(e.cfg.table)+" where "+where.sql, where.args...))
}

// RecordChanged tells the plugins about a write the application did outside the
// screens, as [RecordHistory] does for the history. Call it in the transaction
// of the write, with its context. name is a Name of [RecordEvent]; before and
// after are the record around the change.
func RecordChanged(ctx context.Context, r *web.Request, screen string, id any, name string, before, after Record) error {
	p := servicesOf(r)
	if !p.listening() {
		return nil
	}
	e, err := p.load(r, screen)
	if e == nil || err != nil {
		return err
	}
	changes := e.wholeChanges(before, after)
	if name == "updated" && len(changes.keys) == 0 {
		return nil
	}
	return e.announce(ctx, r, name, id, before, after, changes)
}

// fillTime is how long a form waits for the values of a plugin.
const fillTime = 3 * time.Second

// fills reports a field whose type fills others.
func (p *Ptah) fills(c *column) bool {
	kind := p.typeOf(c)
	return kind != nil && kind.Fill != nil && len(fillTargets(c.raw["colsFill"]).keys) > 0
}

// fill puts in the form the values that the type of a field finds. It writes
// over empty fields, and over what it wrote before; never over what the person
// typed.
func (e *engine) fill(ctx context.Context, field, id string, form *opened) {
	c := e.cfg.find(field)
	text := fieldText(form.data[field])
	if c == nil || text == "" || !e.app.fills(c) {
		return
	}
	kind := e.app.typeOf(c)
	if kind.Valid != nil && kind.Valid(text) != "" {
		return
	}
	limited, cancel := context.WithTimeout(ctx, fillTime)
	defer cancel()
	found, err := kind.Fill(limited, text)
	if err != nil {
		slog.WarnContext(ctx, "ptah: a field type found no values", "screen", e.screen.key, "field", field, "type", c.raw[pluginType], "error", err)
		return
	}
	// What was filled is remembered on the server: the browser only sends the
	// values of the form.
	key := "ptah:fill:" + md5Hex(strings.Join([]string{e.user, e.screen.key, id, field}, "|"))
	last, _, err := cache.Get[map[string]string](ctx, key)
	if err != nil {
		slog.WarnContext(ctx, "ptah: the cache did not answer", "error", err)
	}
	filled := map[string]string{}
	targets := fillTargets(c.raw["colsFill"])
	for _, name := range targets.keys {
		to := e.cfg.find(scalarText(targets.values[name]))
		value, given := found[name]
		if to == nil || !to.saved() || !given || to.field == field {
			continue
		}
		now := fieldText(form.data[to.field])
		if now != "" && now != last[to.field] {
			continue
		}
		filled[to.field] = strings.TrimSpace(value)
		if now != filled[to.field] {
			form.data[to.field] = filled[to.field]
		}
	}
	if len(filled) > 0 {
		if err := cache.Put(ctx, key, filled, fillMemory); err != nil {
			slog.WarnContext(ctx, "ptah: the cache did not answer", "error", err)
		}
	}
}

// fillMemory is how long a form may stay open and still have its filled values
// replaced.
const fillMemory = 12 * time.Hour

// fillTargets reads colsFill: which field receives each value.
func fillTargets(raw any) (out ordered) {
	if text, ok := raw.(string); ok {
		for pair := range strings.SplitSeq(text, ";") {
			name, field, found := strings.Cut(pair, "=")
			if name, field = strings.TrimSpace(name), strings.TrimSpace(field); found && name != "" && field != "" {
				out.set(name, field)
			}
		}
		return out
	}
	given := asMap(raw)
	for _, name := range storedKeys(given) {
		if field := strings.TrimSpace(scalarText(given[name])); field != "" {
			out.set(name, field)
		}
	}
	return out
}
