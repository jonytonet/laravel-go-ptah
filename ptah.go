// Package ptah adds configurable CRUD screens to a Laravel for Go application:
// a listing with filters, totals, and preferences per user, and a form, all
// described by a JSON config in the database. It speaks the same HTTP contract
// as ptah for Laravel PHP, and its pages use @ptah-ui/kit.
//
// Install it in bootstrap/app.go:
//
//	Packages: []laravel.Package{
//		ptah.New().Screens(
//			ptah.NewScreen("products", "products").Page("/products").Icon("bx bx-cube"),
//		),
//	},
package ptah

import (
	"context"
	"io/fs"
	"log/slog"
	"strings"
	"sync"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/routing"
	"go.laravel.com/schedule"
	"go.laravel.com/web"
)

// Config is the settings of the package. New reads them from the environment.
type Config struct {
	// Locale is the language of the texts: pt_BR or en. PTAH_LOCALE sets it.
	Locale string
	// ResponsiveCards turns a table into cards on a narrow screen.
	// PTAH_CRUD_RESPONSIVE_CARDS sets it.
	ResponsiveCards bool
	// FilterPanel is accordion or modal. PTAH_CRUD_FILTER_PANEL sets it.
	FilterPanel string
	// RowActions is merged or columns. PTAH_CRUD_ROW_ACTIONS sets it.
	RowActions string
	// MaskPresets are the mask presets that are on, such as br.
	// PTAH_MASK_PRESETS sets them, separated by commas.
	MaskPresets []string
	// FormDraft keeps in the browser what a person typed in a form they closed,
	// in the screens whose config does not say. PTAH_CRUD_FORM_DRAFT sets it.
	FormDraft bool
	// ConflictCheck keeps what another person changed in a record while its form
	// was open, and asks when both changed the same field, in the screens whose
	// config does not say. PTAH_CRUD_CONFLICT_CHECK sets it.
	ConflictCheck bool
	// Compare shows the selected records side by side, in the screens whose config
	// does not say. PTAH_CRUD_COMPARE sets it.
	Compare bool
	// AttachmentDisk is a private disk. PTAH_ATTACHMENTS_DISK sets it.
	AttachmentDisk string
	// AttachmentMaxKB is the largest attached file. PTAH_ATTACHMENTS_MAX_KB sets
	// it.
	AttachmentMaxKB int64
	// AttachmentTypes are the extensions accepted, separated by commas.
	// PTAH_ATTACHMENTS_MIMES sets it.
	AttachmentTypes string
	// ExportDisk, ExportPath, and ExportTTL are where a queued export stays, and
	// for how long. PTAH_EXPORT_DISK, PTAH_EXPORT_PATH, and
	// PTAH_EXPORT_TTL_HOURS set them.
	ExportDisk, ExportPath string
	ExportTTL              time.Duration
	// ExportMaxRows limits a queued export; zero for no limit.
	// PTAH_EXPORT_ASYNC_MAX_ROWS sets it.
	ExportMaxRows int64
	ModulesConfig

	Brand         BrandConfig
	Menus         MenuConfig
	Notifications NotificationsConfig
	AI            AIConfig
	// SettingsPerCompany lets each company have its own settings.
	// PTAH_SETTINGS_PER_COMPANY sets it.
	SettingsPerCompany bool
}

// Version is the version of the package.
const Version = "0.6.0"

// Ptah is the package. Configure it with its methods, then list it in
// laravel.Options.Packages.
type Ptah struct {
	configure   []func(cfg *Config)
	cfg         Config
	locale      string
	presets     []string
	screens     screens
	gate        Gate
	masks       map[string]Mask
	cellMethods map[string]CellMethod
	visibility  map[string]ActionVisibility
	lookups     map[string]LookupSource
	bulk        map[string]BulkHandler
	menu        []MenuItem
	widgets     map[string][]Widget
	settings    []SettingDef
	auth        AuthConfig
	accounts    accounts
	aiTools     []AITool
	aiCommands  []namedCommand
	warned      sync.Map
	plugins     []Plugin
	// installed, owners, types, and listeners are what the plugins registered.
	installed []installed
	owners    map[string]string
	types     map[string]*FieldType
	listeners []recordListener
	declared  *declared
}

// New returns the package. Each configure function changes the settings read
// from the environment.
func New(configure ...func(cfg *Config)) *Ptah {
	p := &Ptah{
		configure: configure, masks: map[string]Mask{}, cellMethods: map[string]CellMethod{},
		visibility: map[string]ActionVisibility{}, lookups: map[string]LookupSource{}, bulk: map[string]BulkHandler{},
		owners: map[string]string{}, types: map[string]*FieldType{},
		widgets: map[string][]Widget{}, auth: AuthConfig{Home: "/dashboard", PhotoDisk: "public"},
	}
	return p.AITools(p.ownAITools()...)
}

// Screens registers screens. A screen that is not registered does not exist
// for the API.
func (p *Ptah) Screens(list ...*Screen) *Ptah { p.screens = append(p.screens, list...); return p }

// Gate sets who may do what, on every screen without a gate of its own.
func (p *Ptah) Gate(gate Gate) *Ptah { p.gate = gate; return p }

// Mask defines an input mask, or replaces one of a preset.
func (p *Ptah) Mask(name string, mask Mask) *Ptah {
	p.masks[strings.ToLower(strings.TrimSpace(name))] = mask
	return p
}

// CellMethod registers the function a colsMetodoCustom names, such as
// CellFormatter\dateTime.
func (p *Ptah) CellMethod(name string, method CellMethod) *Ptah {
	p.cellMethods[methodName(name)] = method
	return p
}

// ActionVisibility registers the function an actionVisibleWhen names.
func (p *Ptah) ActionVisibility(name string, check ActionVisibility) *Ptah {
	p.visibility[visibilityName(name)] = check
	return p
}

// LookupSource registers the options of a searchdropdown in service mode.
func (p *Ptah) LookupSource(name string, source LookupSource) *Ptah {
	p.lookups[name] = source
	return p
}

// BulkHandler registers the function a bulk action names before the @ of its
// method.
func (p *Ptah) BulkHandler(name string, handler BulkHandler) *Ptah {
	p.bulk[name] = handler
	return p
}

// Menu declares the menu of the application, for when it is not in the database.
func (p *Ptah) Menu(items ...MenuItem) *Ptah { p.menu = append(p.menu, items...); return p }

// Widgets adds widgets to the dashboard.
func (p *Ptah) Widgets(list ...Widget) *Ptah { return p.WidgetGroup(defaultDashboard, list...) }

// WidgetGroup adds widgets to another dashboard, which a page asks for by name.
func (p *Ptah) WidgetGroup(name string, list ...Widget) *Ptah {
	p.widgets[name] = append(p.widgets[name], list...)
	return p
}

// Register installs the package in an application.
func (p *Ptah) Register(app *laravel.Registrar) error {
	env := app.Env()
	p.cfg = Config{
		Locale:          env.String("PTAH_LOCALE", "pt_BR"),
		ResponsiveCards: env.Bool("PTAH_CRUD_RESPONSIVE_CARDS", true),
		FilterPanel:     env.String("PTAH_CRUD_FILTER_PANEL", "accordion"),
		RowActions:      env.String("PTAH_CRUD_ROW_ACTIONS", "merged"),
		MaskPresets:     strings.Split(env.String("PTAH_MASK_PRESETS", ""), ","),
		FormDraft:       env.Bool("PTAH_CRUD_FORM_DRAFT", false),
		ConflictCheck:   env.Bool("PTAH_CRUD_CONFLICT_CHECK", true),
		Compare:         env.Bool("PTAH_CRUD_COMPARE", false),
		AttachmentDisk:  env.String("PTAH_ATTACHMENTS_DISK", "local"),
		AttachmentMaxKB: int64(env.Int("PTAH_ATTACHMENTS_MAX_KB", 10240)),
		AttachmentTypes: env.String("PTAH_ATTACHMENTS_MIMES", defaultAttachments),
		ExportDisk:      env.String("PTAH_EXPORT_DISK", "local"),
		ExportPath:      env.String("PTAH_EXPORT_PATH", "ptah-exports"),
		ExportTTL:       time.Duration(max(env.Int("PTAH_EXPORT_TTL_HOURS", 48), 0)) * time.Hour,
		ModulesConfig:   modulesFrom(env),
		ExportMaxRows:   int64(max(env.Int("PTAH_EXPORT_ASYNC_MAX_ROWS", 0), 0)),
		Brand:           brandFrom(env), Menus: menuFrom(env), Notifications: notificationsFrom(env), AI: aiFrom(env),
		SettingsPerCompany: env.Bool("PTAH_SETTINGS_PER_COMPANY", true),
	}
	for _, change := range p.configure {
		change(&p.cfg)
	}
	p.cfg.AttachmentMaxKB = max(p.cfg.AttachmentMaxKB, 1)
	p.locale = localeOf(p.cfg.Locale)
	p.presets = nil
	for _, name := range p.cfg.MaskPresets {
		p.presets = append(p.presets, strings.ToLower(strings.TrimSpace(name)))
	}
	if err := p.installPlugins(app); err != nil {
		return err
	}
	if err := p.screens.validate(); err != nil {
		return err
	}

	app.Services(p)
	app.Migrations(p.moduleMigrations()...)
	app.Channels(p.channels)
	app.Jobs(generateExport{}, sendNotification{})
	app.ViewFuncs(p.viewFuncs)
	views, err := fs.Sub(viewFiles, "views")
	if err != nil {
		return err
	}
	app.Views("ptah", views)
	public, err := fs.Sub(publicFiles, "public")
	if err != nil {
		return err
	}
	app.Assets("ptah", public)
	app.Middleware(func(m *laravel.Middleware) {
		m.Web.Append(web.MiddlewareFunc(trackRequest), web.MiddlewareFunc(shareDocument))
	})
	app.Commands(&pruneExports{})
	app.Commands(moduleCommands()...)
	app.Commands(devCommands()...)
	app.Commands(configCommands()...)
	app.Commands(generatorCommands()...)
	app.Schedule(func(_ context.Context, s *schedule.Schedule) { s.Command("ptah:export-prune").Hourly() })
	app.Web(func(route *routing.Router, _ *config.Config) {
		if p.accounts != nil {
			p.guestRoutes(route)
		}
		route.Middleware(auth.Authenticate{}).Group(func(route *routing.Router) {
			p.routes(route)
			p.moduleRoutes(route)
		})
	})
	return nil
}

func servicesOf(ctx context.Context) *Ptah { return laravel.ServicesOf[*Ptah](ctx) }

func (p *Ptah) routes(route *routing.Router) {
	route.Get("/ptah/export/download/{token}", p.downloadExport)
	route.Get("/ptah/print/{token}", p.printListing)
	route.Get("/ptah/export/file/{export}", p.downloadQueuedExport)
	route.Get("/ptah/api/exports", p.showExports)
	route.Delete("/ptah/api/exports/{export}", p.removeExport)
	// The path of ptah PHP, which is the default of the client.
	route.Prefix("/ptah/api/crud/{screen}").Group(func(route *routing.Router) {
		route.Get("/schema", p.showSchema)
		route.Get("/preferences", p.showPreferences)
		route.Put("/preferences", p.updatePreferences)
		route.Post("/saved-filters", p.saveFilter)
		route.Delete("/saved-filters", p.forgetFilter)
		route.Get("/columns", p.showColumns)
		route.Post("/columns/reset", p.resetColumns)
		route.Post("/bulk", p.runBulk)
		route.Post("/compare", p.compareRecords)
		route.Get("/charts", p.showCharts)
		route.Get("/lookup/{field}", p.lookupOptions)
		route.Post("/lookup/{field}", p.lookupOptions)
		route.Get("/filters/meta", p.filtersMeta)
		route.Get("/filters/url", p.filtersURL)
		route.Post("/filters/by-cell", p.filterByCell)
		route.Put("/filters/labels", p.filterLabels)
		route.Post("/form/change", p.changeField)
		route.Get("/form/triggers", p.formTriggers)
		route.Post("/form/draft", p.draftForm)
		route.Get("/kanban", p.showKanban)
		route.Get("/calendar", p.showCalendar)
		route.Get("/attachments/counts", p.countAttachments)
		route.Get("/import", p.importInfo)
		route.Post("/import", p.uploadImport).Limits(web.Limits{Uploads: 64 << 20})
		route.Post("/import/preview", p.previewImport)
		route.Post("/import/run", p.runImport)
		route.Delete("/import/{token}", p.discardImport)
		route.Post("/export", p.startExport)
		route.Get("/config/can", p.canEditConfig)
		route.Get("/config", p.showConfig)
		route.Put("/config", p.updateConfig)
		route.Post("/config/preview", p.previewConfig)
		route.Post("/config/audience-count", p.countAudience)
		route.Post("/config/actions/{action}", p.runEditorAction)
		route.Get("/create", p.newRecord)
		route.Get("/", p.index)
		route.Post("/", p.createRecord)
		route.Get("/{id}", p.showRecord)
		route.Put("/{id}", p.updateRecord)
		// A form with files only arrives by POST.
		route.Post("/{id}", p.updateRecord)
		route.Delete("/{id}", p.deleteRecord)
		// One pattern for every verb: {id}/restore would be ambiguous with
		// lookup/{field}, which this one is not.
		uploads := attachmentsPerUpload*p.cfg.AttachmentMaxKB*1024 + 2<<20
		route.Get("/{id}/{verb}", p.recordView)
		route.Post("/{id}/{verb}", p.recordVerb).Limits(web.Limits{Uploads: uploads})
		route.Get("/{id}/attachments/{attachment}/download", p.downloadAttachment)
		route.Delete("/{id}/attachments/{attachment}", p.removeAttachment)
	})
}

// t is the text of key in the language of the application.
func (p *Ptah) t(key string, pairs ...string) string { return translate(p.locale, key, pairs...) }

// warnOnce logs a mistake in a config once, not once per row.
func (p *Ptah) warnOnce(key, message string, args ...any) {
	if _, seen := p.warned.LoadOrStore(key, true); !seen {
		slog.Warn(message, args...)
	}
}
