package ptah

import (
	"context"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.laravel.com/config"
	"go.laravel.com/console"
)

const (
	modulePath = "github.com/jonytonet/laravel-go-ptah"
	uiPackage  = "@ptah-ui/kit"
	// uiVersion is the first release of the kit that knows everything the API of
	// this version answers.
	uiVersion = "0.6.0"
	maxListed = 15
)

// envKeys are the variables of the package. A test compares them with the code.
var envKeys = strings.Fields(`
	PTAH_ADMIN_EMAIL PTAH_ADMIN_NAME PTAH_ADMIN_PASSWORD
	PTAH_AI_ATTACHMENTS PTAH_AI_ATTACH_EXTENSIONS PTAH_AI_ATTACH_MAX_CHARS PTAH_AI_ATTACH_MAX_FILES PTAH_AI_ATTACH_MAX_KB
	PTAH_AI_CONFIRMATION_TTL PTAH_AI_DAILY_TOKEN_LIMIT PTAH_AI_EXPOSE_SYSTEM_DETAILS PTAH_AI_FAKE_PROVIDER PTAH_AI_MAX_HISTORY
	PTAH_AI_MAX_MESSAGE_CHARS PTAH_AI_MAX_PREVIEW_ROWS PTAH_AI_MAX_STEPS PTAH_AI_MAX_STORED_MESSAGES PTAH_AI_NORMALIZE_TOOL_SCHEMA
	PTAH_AI_RATE_LIMIT PTAH_AI_REQUEST_TIMEOUT PTAH_AI_STREAM PTAH_AI_SYSTEM_PROMPT PTAH_AI_TOOL_RESULT_HISTORY_BYTES
	PTAH_ATTACHMENTS_DISK PTAH_ATTACHMENTS_MAX_KB PTAH_ATTACHMENTS_MIMES
	PTAH_BRAND_LOGO PTAH_BRAND_LOGO_DARK PTAH_COLOR_DANGER PTAH_COLOR_DARK PTAH_COLOR_PRIMARY PTAH_COLOR_SUCCESS PTAH_COLOR_WARN
	PTAH_COMPANY_SESSION_KEY PTAH_CONFIG_EDITOR
	PTAH_CRUD_COMPARE PTAH_CRUD_CONFLICT_CHECK PTAH_CRUD_FILTER_PANEL PTAH_CRUD_FORM_DRAFT PTAH_CRUD_RESPONSIVE_CARDS PTAH_CRUD_ROW_ACTIONS
	PTAH_EXPORT_ASYNC_MAX_ROWS PTAH_EXPORT_DISK PTAH_EXPORT_PATH PTAH_EXPORT_TTL_HOURS
	PTAH_LOCALE PTAH_LOGO_DISK PTAH_MASK_PRESETS
	PTAH_MENU_CACHE PTAH_MENU_CACHE_TTL PTAH_MENU_DRIVER PTAH_MENU_MAX_DEPTH PTAH_MENU_PERSONAL
	PTAH_MODULE_AI_AGENT PTAH_MODULE_COMPANY PTAH_MODULE_MENU PTAH_MODULE_NOTIFICATIONS PTAH_MODULE_PERMISSIONS
	PTAH_MULTI_COMPANY PTAH_NAVBAR_NOTIFICATIONS
	PTAH_NOTIFICATIONS_BROADCAST PTAH_NOTIFICATIONS_DROPDOWN_LIMIT PTAH_NOTIFICATIONS_POLL PTAH_NOTIFICATIONS_QUEUE_CONNECTION PTAH_NOTIFICATIONS_RETENTION_DAYS
	PTAH_PERMISSION_ALLOW_GUEST PTAH_PERMISSION_AUDIT PTAH_PERMISSION_AUDIT_DENIED PTAH_PERMISSION_AUDIT_MASTER PTAH_PERMISSION_AUDIT_RETENTION_DAYS
	PTAH_PERMISSION_CACHE PTAH_PERMISSION_CACHE_TTL PTAH_PERMISSION_DRIVER PTAH_PERMISSION_GATE_ABILITY
	PTAH_SETTINGS_PER_COMPANY PTAH_GLOBAL_SEARCH PTAH_IMPERSONATION PTAH_SIDEBAR_JUMP PTAH_SIDEBAR_JUMP_MIN PTAH_STRUCTURE_EDITOR`)

type upgradeCheckCommand struct{ json, strict bool }

func (*upgradeCheckCommand) Name() string { return "ptah:upgrade-check" }
func (*upgradeCheckCommand) Description() string {
	return "List what this project must do after an update of ptah"
}

func (u *upgradeCheckCommand) Flags(flags *flag.FlagSet) {
	flags.BoolVar(&u.json, "json", false, "Print JSON")
	flags.BoolVar(&u.strict, "strict", false, "Exit with status 1 when there is something to act on")
}

type upgradeFinding struct {
	Check   string `json:"check"`
	Level   string `json:"level"`
	Message string `json:"message"`
	Action  string `json:"action"`
}

func (u *upgradeCheckCommand) Run(ctx context.Context, c *console.Console) error {
	findings, err := servicesOf(ctx).upgradeFindings(ctx, projectRoot(ctx))
	if err != nil {
		return err
	}
	warnings := 0
	for _, f := range findings {
		if f.Level == "warn" {
			warnings++
		}
	}
	switch {
	case u.json:
		printJSON(c, orderedOf("version", Version, "findings", findings))
	case len(findings) == 0:
		c.Infof("ptah %s: nothing to do in this project.", Version)
	default:
		for _, f := range findings {
			mark := "·"
			if f.Level == "warn" {
				mark = "⚠"
			}
			c.Linef("%s [%s] %s\n    → %s", mark, f.Check, f.Message, f.Action)
		}
		c.Linef("\n%d to act on, %d informational.", warnings, len(findings)-warnings)
	}
	if u.strict && warnings > 0 {
		return console.Exit(1)
	}
	return nil
}

func (p *Ptah) upgradeFindings(ctx context.Context, root string) ([]upgradeFinding, error) {
	out := []upgradeFinding{}
	add := func(check, level, message, action string) {
		out = append(out, upgradeFinding{check, level, message, action})
	}
	read := func(path ...string) string {
		text, _ := readText(filepath.Join(append([]string{root}, path...)...))
		return text
	}

	if dead := deadEnvKeys(read(".env")); len(dead) > 0 {
		add("config", "info", fmt.Sprintf("%d key(s) in .env are not read by this version: %s", len(dead), namesList(dead)), "remove them — they look meaningful and do nothing")
	}
	switch required, replaced := moduleVersion(read("go.mod")); {
	case replaced != "":
		add("go_mod", "info", fmt.Sprintf("go.mod replaces %s with %s: go get will not update it, and says nothing", modulePath, replaced), "remove the replace directive to follow the releases")
	case required != "" && required != Version:
		add("go_mod", "warn", fmt.Sprintf("go.mod requires ptah %s, and this program was built with %s", required, Version), "go mod tidy, then build again")
	}
	if found := uiFound(read("package.json"), read("node_modules", "@ptah-ui", "kit", "package.json")); found != "" && olderThan(found, uiVersion) {
		add("ui_package", "warn", fmt.Sprintf("the project has %s %s, and this version of ptah needs %s or newer", uiPackage, found, uiVersion), "npm install "+uiPackage+"@latest, then npm run build")
	}
	if edited := editedPages(root); len(edited) > 0 {
		add("views", "warn", fmt.Sprintf("%d generated file(s) differ from this version and do not receive its changes (fixes included): %s", len(edited), namesList(edited)),
			"compare each with the template of the package (ptah:install leaves edited files alone), and apply your edit to the new version")
	}

	if p.hasPanels() && !panelPage(root) {
		add("panel_page", "warn", "a plugin has a panel, and the page that draws it (resources/js/pages/Ptah/Panel) is missing", "laravel ptah:install, then npm run build")
	}

	tables := newCatalog("", nil)
	if exists, err := tables.hasTable(ctx, "user_preferences"); err != nil {
		return nil, err
	} else if exists {
		keys, err := foreignKeys(ctx, "user_preferences")
		if err != nil {
			return nil, err
		}
		if i := slices.IndexFunc(keys, func(key foreignKey) bool { return key.column == "user_id" && key.table != "users" }); i >= 0 {
			add("preferences", "warn", fmt.Sprintf("user_preferences.user_id points at %s, and the users of the application are in users — saving preferences can fail on the foreign key", keys[i].table),
				"a new migration that drops the foreign key and points it at users")
		}
	}
	pending, err := p.pendingMigrations(ctx, root)
	if err != nil {
		return nil, err
	}
	if len(pending) > 0 {
		add("migrations", "warn", fmt.Sprintf("%d migration(s) not run: %s", len(pending), namesList(pending)), "laravel migrate (back up production first)")
	}
	if !p.cfg.StructureEditor && !p.cfg.Permissions && (p.menuOn() || p.cfg.Company) {
		add("structure_editor", "info", "the menu/company screens (/ptah-menu, /ptah-companies) are closed: PTAH_STRUCTURE_EDITOR is off (default)",
			"set PTAH_STRUCTURE_EDITOR=true only where administrators edit the menu or companies from the UI")
	}
	if stale := staleSkills(root); len(stale) > 0 {
		add("agents", "warn", "ptah's agent skills and instructions are missing or from another version: "+namesList(stale), "laravel ptah:skills (--force replaces edited ones)")
	}
	if stale := staleSchemas(filepath.Join(root, ".ptah", "ide")); len(stale) > 0 {
		add("ide", "warn", ".ptah/ide is not the schema of the installed ptah: "+namesList(stale), "laravel ptah:ide")
	}
	return out, nil
}

func namesList(items []string) string {
	text := strings.Join(items[:min(len(items), maxListed)], ", ")
	if more := len(items) - maxListed; more > 0 {
		text += fmt.Sprintf(" … (+%d)", more)
	}
	return text
}

func deadEnvKeys(env string) []string {
	var out []string
	for line := range strings.SplitSeq(env, "\n") {
		key, _, ok := strings.Cut(strings.TrimPrefix(strings.TrimSpace(line), "export "), "=")
		key = strings.TrimSpace(key)
		if ok && strings.HasPrefix(key, "PTAH_") && !slices.Contains(envKeys, key) && !slices.Contains(out, key) {
			out = append(out, key)
		}
	}
	return out
}

var (
	requiredModule = regexp.MustCompile(`(?m)^\s*(?:require\s+)?` + regexp.QuoteMeta(modulePath) + `\s+v(\S+)`)
	replacedModule = regexp.MustCompile(`(?m)^\s*(?:replace\s+)?` + regexp.QuoteMeta(modulePath) + `(?:\s+v\S+)?\s+=>\s+(\S+)`)
)

func moduleVersion(goMod string) (required, replaced string) {
	if found := replacedModule.FindStringSubmatch(goMod); found != nil {
		replaced = found[1]
	}
	if found := requiredModule.FindStringSubmatch(goMod); found != nil {
		required = found[1]
	}
	return required, replaced
}

var plainVersion = regexp.MustCompile(`\d+\.\d+\.\d+`)

// uiFound is the version of the kit that is installed or, without
// node_modules, the one package.json asks for; empty for a project without it.
func uiFound(project, installed string) string {
	manifest, _ := decodeJSON([]byte(project))
	asked := firstFilled(textAt(at(manifest, "dependencies"), uiPackage), textAt(at(manifest, "devDependencies"), uiPackage))
	if asked == "" {
		return ""
	}
	kit, _ := decodeJSON([]byte(installed))
	return plainVersion.FindString(firstFilled(textAt(kit, "version"), asked))
}

// panelPage reports whether the project has the page of the panels. A project
// without the page of the screens has a front end of its own.
func panelPage(root string) bool {
	for _, extension := range []string{".tsx", ".vue"} {
		pages := filepath.Join(root, "resources", "js", "pages", "Ptah")
		if _, screens := readText(filepath.Join(pages, "Crud"+extension)); !screens {
			continue
		}
		if _, exists := readText(filepath.Join(pages, "Panel"+extension)); !exists {
			return false
		}
	}
	return true
}

// editedPages are the published files that are not the templates of this
// version.
func editedPages(root string) []string {
	var out []string
	for _, stack := range []string{"react", "vue"} {
		pages, err := fs.Sub(stubFiles, "stubs/"+stack)
		if err != nil {
			continue
		}
		_ = fs.WalkDir(pages, ".", func(name string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return nil
			}
			published := "resources/js/" + name
			current, exists := readText(filepath.Join(root, filepath.FromSlash(published)))
			template, _ := fs.ReadFile(pages, name)
			if exists && current != strings.ReplaceAll(string(template), "\r\n", "\n") {
				out = append(out, published)
			}
			return nil
		})
	}
	return out
}

var migrationFile = regexp.MustCompile(`^\d{4}_\d{2}_\d{2}_\d{6}_.+\.go$`)

// PendingMigrations are the migrations of the application and of its packages
// that did not run. It asks migrate:status of this same program, so it needs no
// source files. In a test it answers nothing.
func PendingMigrations(ctx context.Context) ([]string, error) {
	program, err := os.Executable()
	if err != nil || strings.HasSuffix(strings.TrimSuffix(program, ".exe"), ".test") {
		return nil, err
	}
	command := exec.CommandContext(ctx, program, "migrate:status")
	command.Dir, command.Env = config.From(ctx).App.BasePath, append(os.Environ(), "NO_COLOR=1")
	out, err := command.Output()
	if err != nil {
		return nil, failed("reading migrate:status", err)
	}
	return pendingIn(string(out)), nil
}

// pendingIn reads the answer of migrate:status.
func pendingIn(status string) []string {
	var names []string
	for _, line := range pendingLine.FindAllStringSubmatch(status, -1) {
		names = append(names, line[1])
	}
	return names
}

var pendingLine = regexp.MustCompile(`(?mi)^\s*(\d\w*)\s+pending(?:, out of order)?\s*$`)

// pendingMigrations are those of the package and of the application that the
// migrations table does not have.
func (p *Ptah) pendingMigrations(ctx context.Context, root string) ([]string, error) {
	var names []string
	for _, m := range p.moduleMigrations() {
		names = append(names, m.Name)
	}
	for _, file := range goFiles(filepath.Join(root, "database", "migrations")) {
		if name := filepath.Base(file); migrationFile.MatchString(name) && !strings.HasSuffix(name, "_test.go") {
			names = append(names, strings.TrimSuffix(name, ".go"))
		}
	}
	ran := map[string]bool{}
	if exists, err := newCatalog("", nil).hasTable(ctx, "migrations"); err != nil {
		return nil, err
	} else if exists {
		rows, err := selectRecords(ctx, frag("select migration from migrations"))
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			ran[textAt(row, "migration")] = true
		}
	}
	return slices.DeleteFunc(names, func(name string) bool { return ran[name] }), nil
}
