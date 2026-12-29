package ptah

import (
	"context"
	"strings"
	"sync"
	"time"

	"go.laravel.com/config"
	"go.laravel.com/web"
)

// ModulesConfig are the settings of the optional modules, each off until its
// switch is on.
type ModulesConfig struct {
	// Company turns on the companies: every screen of a table with a company
	// column shows only the active one. PTAH_MODULE_COMPANY sets it.
	Company bool
	// Permissions turns on roles and permissions, and the companies with them.
	// PTAH_MODULE_PERMISSIONS sets it.
	Permissions bool
	// Menu turns on the screen that edits the menu in the database.
	// PTAH_MODULE_MENU sets it.
	Menu bool

	// LogoDisk stores the logos of the companies. PTAH_LOGO_DISK sets it.
	LogoDisk string
	// CompanySessionKey is where the session keeps the active company.
	// PTAH_COMPANY_SESSION_KEY sets it.
	CompanySessionKey string
	// MultiCompany makes a role count only in its company. PTAH_MULTI_COMPANY
	// sets it.
	MultiCompany bool

	// PermissionDriver is ptah, for the roles in the database, or gate, for the
	// [AbilityGate] of the application. PTAH_PERMISSION_DRIVER sets it.
	PermissionDriver string
	// GateAbility names the ability the gate driver asks for.
	// PTAH_PERMISSION_GATE_ABILITY sets it.
	GateAbility string
	// PermissionCache keeps the permissions of a person in the cache for
	// PermissionTTL. PTAH_PERMISSION_CACHE and PTAH_PERMISSION_CACHE_TTL, in
	// seconds, set them.
	PermissionCache bool
	PermissionTTL   time.Duration
	// AllowGuest answers yes to a person without a login. PTAH_PERMISSION_ALLOW_GUEST
	// sets it.
	AllowGuest bool
	// Audit records each answer of the permissions, AuditDenied the denied ones
	// too, and AuditMaster the ones of a MASTER. PTAH_PERMISSION_AUDIT,
	// PTAH_PERMISSION_AUDIT_DENIED, and PTAH_PERMISSION_AUDIT_MASTER set them.
	Audit, AuditDenied, AuditMaster bool
	// AuditDays is how long the audit is kept. PTAH_PERMISSION_AUDIT_RETENTION_DAYS
	// sets it.
	AuditDays int
	// Impersonation adds to the screen of the users a button that enters the
	// account of a person, for a MASTER and for who can read ptah.impersonate.
	// PTAH_IMPERSONATION sets it.
	Impersonation bool
	// AdminName, AdminEmail, and AdminPassword are the first MASTER.
	// PTAH_ADMIN_NAME, PTAH_ADMIN_EMAIL, and PTAH_ADMIN_PASSWORD set them.
	AdminName, AdminEmail, AdminPassword string

	// StructureEditor lets every logged-in person edit companies, the menu, and
	// the settings, when the permissions module is off. PTAH_STRUCTURE_EDITOR
	// sets it.
	StructureEditor bool
	// ConfigEditor opens the visual editor of the configs to every logged-in
	// person, when the permissions module is off. PTAH_CONFIG_EDITOR sets it.
	ConfigEditor bool
}

func modulesFrom(env *config.Env) ModulesConfig {
	return ModulesConfig{
		Company:           env.Bool("PTAH_MODULE_COMPANY", false),
		Permissions:       env.Bool("PTAH_MODULE_PERMISSIONS", false),
		Menu:              env.Bool("PTAH_MODULE_MENU", false),
		LogoDisk:          env.String("PTAH_LOGO_DISK", "public"),
		CompanySessionKey: env.String("PTAH_COMPANY_SESSION_KEY", "ptah_company_id"),
		MultiCompany:      env.Bool("PTAH_MULTI_COMPANY", true),
		PermissionDriver:  env.String("PTAH_PERMISSION_DRIVER", "ptah"),
		GateAbility:       env.String("PTAH_PERMISSION_GATE_ABILITY", "{identifier}.{action}"),
		PermissionCache:   env.Bool("PTAH_PERMISSION_CACHE", true),
		PermissionTTL:     time.Duration(max(env.Int("PTAH_PERMISSION_CACHE_TTL", 3600), 1)) * time.Second,
		AllowGuest:        env.Bool("PTAH_PERMISSION_ALLOW_GUEST", false),
		Audit:             env.Bool("PTAH_PERMISSION_AUDIT", false),
		AuditDenied:       env.Bool("PTAH_PERMISSION_AUDIT_DENIED", true),
		AuditMaster:       env.Bool("PTAH_PERMISSION_AUDIT_MASTER", false),
		AuditDays:         env.Int("PTAH_PERMISSION_AUDIT_RETENTION_DAYS", 90),
		Impersonation:     env.Bool("PTAH_IMPERSONATION", false),
		AdminName:         env.String("PTAH_ADMIN_NAME", "Admin"),
		AdminEmail:        env.String("PTAH_ADMIN_EMAIL", "admin@admin.com"),
		AdminPassword:     env.String("PTAH_ADMIN_PASSWORD", ""),
		StructureEditor:   env.Bool("PTAH_STRUCTURE_EDITOR", false),
		ConfigEditor:      env.Bool("PTAH_CONFIG_EDITOR", false),
	}
}

func (m *ModulesConfig) gateDriver() bool {
	return strings.EqualFold(strings.TrimSpace(m.PermissionDriver), "gate")
}

// enforced reports whether a config with an identifier is asked about.
func (m *ModulesConfig) enforced() bool { return m.gateDriver() || m.Permissions }

func (m *ModulesConfig) companyOn() bool { return m.Company || m.Permissions }

func (m *ModulesConfig) abilityOf(identifier, action string) string {
	pattern := m.GateAbility
	if isBlank(pattern) {
		pattern = "{identifier}.{action}"
	}
	return strings.NewReplacer("{identifier}", identifier, "{action}", action).Replace(pattern)
}

// requestState is what one request already found out.
type requestState struct {
	mu    sync.Mutex
	known map[string]any
}

type requestStateKey struct{}

// trackRequest gives each request its state. Without it, as in a job, nothing
// is remembered.
func trackRequest(r *web.Request, next web.Next) *web.Response {
	return next(r.WithContext(context.WithValue(r.Context(), requestStateKey{}, &requestState{known: map[string]any{}})))
}

func recall[T any](ctx context.Context, key string) (T, bool) {
	var none T
	state, ok := ctx.Value(requestStateKey{}).(*requestState)
	if !ok {
		return none, false
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	value, ok := state.known[key].(T)
	return value, ok
}

func note(ctx context.Context, key string, value any) {
	if state, ok := ctx.Value(requestStateKey{}).(*requestState); ok {
		state.mu.Lock()
		defer state.mu.Unlock()
		state.known[key] = value
	}
}

// forgetNotes drops what a request noted under a prefix.
func forgetNotes(ctx context.Context, prefix string) {
	if state, ok := ctx.Value(requestStateKey{}).(*requestState); ok {
		state.mu.Lock()
		defer state.mu.Unlock()
		for key := range state.known {
			if strings.HasPrefix(key, prefix) {
				delete(state.known, key)
			}
		}
	}
}
