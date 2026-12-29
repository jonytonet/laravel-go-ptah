package ptah

import (
	"context"
	"slices"
	"strings"

	"go.laravel.com/db"
)

// The tables of the modules, in the names and types of ptah PHP. Each one is
// only created when the module is on, and never when it is already there.

const (
	auditColumns = `created_by bigint, updated_by bigint, deleted_by bigint,
		created_at timestamp(6), updated_at timestamp(6), deleted_at timestamp(6)`
	touchColumns = `created_by bigint, updated_by bigint, created_at timestamp(6), updated_at timestamp(6)`
)

func moduleTables(name, table, columns string, indexes ...string) db.Migration {
	return db.Migration{Name: name, Run: func(ctx context.Context) error {
		if exists, err := newCatalog("", nil).hasTable(ctx, table); exists || err != nil {
			return err
		}
		statements := []string{"create table " + table + " (id bigserial primary key, " + columns + ")"}
		for _, index := range indexes {
			plain := strings.ReplaceAll(index, ", ", "_")
			statements = append(statements, "create index "+table+"_"+plain+"_index on "+table+" ("+index+")")
		}
		return runAll(ctx, statements...)
	}}
}

func runAll(ctx context.Context, statements ...string) error {
	for _, statement := range statements {
		if onMySQL(ctx) {
			statement = tableForMySQL(statement)
		}
		if _, err := db.From(ctx).ExecContext(ctx, statement); err != nil {
			return failed("creating a table", err)
		}
	}
	return nil
}

var twoFactorColumns = []string{
	"two_factor_secret text", "two_factor_recovery_codes text", "two_factor_confirmed_at timestamp(6)", "two_factor_type varchar(10)",
	"profile_photo_path varchar(2048)",
}

var authMigrations = []db.Migration{
	{Name: "2026_12_02_100000_add_two_factor_columns_to_users_table", Run: func(ctx context.Context) error {
		if onMySQL(ctx) {
			return addToUsersOnMySQL(ctx, twoFactorColumns)
		}
		return runAll(ctx, "alter table users add column if not exists "+strings.Join(twoFactorColumns, ", add column if not exists "))
	}},
}

var companyMigrations = []db.Migration{
	moduleTables("2026_12_05_000000_create_ptah_companies_table", "ptah_companies",
		`name varchar(255) not null, slug varchar(255) not null unique, label varchar(4), logo_path varchar(255), email varchar(255), phone varchar(30),
		tax_id varchar(50), tax_type varchar(20), address json, settings json, is_default boolean not null default false,
		is_active boolean not null default true, `+auditColumns, "is_default", "is_active"),
}

var permissionMigrations = []db.Migration{
	moduleTables("2026_12_05_000001_create_ptah_departments_table", "ptah_departments",
		"name varchar(255) not null, description varchar(255), is_active boolean not null default true, "+auditColumns, "is_active", "deleted_by"),
	moduleTables("2026_12_05_000002_create_ptah_roles_table", "ptah_roles",
		`name varchar(255) not null, description varchar(255), color varchar(20),
		department_id bigint references ptah_departments (id) on delete set null, is_master boolean not null default false,
		is_active boolean not null default true, `+auditColumns, "is_master", "is_active", "deleted_by", "department_id, is_active"),
	moduleTables("2026_12_05_000003_create_ptah_pages_table", "ptah_pages",
		`slug varchar(255) not null unique, name varchar(255) not null, description varchar(255), route varchar(255), icon varchar(255),
		is_active boolean not null default true, sort_order integer not null default 0, `+touchColumns, "is_active", "created_by", "updated_by"),
	moduleTables("2026_12_05_000004_create_ptah_page_objects_table", "ptah_page_objects",
		`page_id bigint not null references ptah_pages (id) on delete cascade, section varchar(255) not null default 'main',
		obj_key varchar(255) not null, obj_label varchar(255) not null, obj_type varchar(255) not null default 'button'
			check (obj_type in ('page', 'button', 'field', 'link', 'section', 'api', 'report', 'tab')),
		obj_order integer not null default 0, is_active boolean not null default true, `+touchColumns+`, unique (page_id, section, obj_key)`,
		"is_active", "created_by", "updated_by", "page_id, is_active"),
	moduleTables("2026_12_05_000005_create_ptah_role_permissions_table", "ptah_role_permissions",
		`role_id bigint not null references ptah_roles (id) on delete cascade,
		page_object_id bigint not null references ptah_page_objects (id) on delete cascade,
		can_create boolean not null default false, can_read boolean not null default true, can_update boolean not null default false,
		can_delete boolean not null default false, extra json, `+auditColumns+`, unique (role_id, page_object_id)`, "deleted_by"),
	moduleTables("2026_12_05_000006_create_ptah_user_roles_table", "ptah_user_roles",
		`user_id bigint not null, role_id bigint not null references ptah_roles (id) on delete cascade, company_id bigint,
		is_active boolean not null default true, `+auditColumns+`, constraint ptah_user_roles_unique unique (user_id, role_id, company_id)`,
		"user_id", "company_id", "is_active", "updated_by", "deleted_by", "user_id, is_active"),
	moduleTables("2026_12_05_000007_create_ptah_permission_audits_table", "ptah_permission_audits",
		`user_id bigint, company_id bigint, resource_key varchar(255), action varchar(20) not null,
		result varchar(255) not null check (result in ('granted', 'denied')), ip_address varchar(45), user_agent text, context json,
		created_at timestamp(6) not null default current_timestamp`,
		"user_id", "result", "created_at", "user_id, created_at", "result, created_at"),
}

var menuMigrations = []db.Migration{
	moduleTables("2026_12_02_200000_create_menus_table", "menus",
		`parent_id bigint references menus (id) on delete set null, text varchar(255) not null, url varchar(255),
		icon varchar(255) default 'bx bx-circle', type varchar(255) not null default 'menuLink' check (type in ('menuLink', 'menuGroup')),
		target varchar(255) not null default '_self' check (target in ('_self', '_blank')), link_order smallint not null default 0,
		is_active boolean not null default true, `+auditColumns, "parent_id, is_active, link_order"),
}

var notificationMigrations = []db.Migration{
	moduleTables("2026_12_06_000000_create_ptah_notifications_table", "ptah_notifications",
		`user_id bigint not null, company_id bigint, type varchar(20) not null default 'info', category varchar(60), title varchar(180) not null,
		body text, icon varchar(60), url varchar(500), action_label varchar(60), dedupe_key varchar(191), read_at timestamp(6),
		dismissed_at timestamp(6), created_at timestamp(6), updated_at timestamp(6), unique (user_id, dedupe_key)`,
		"user_id, read_at", "created_at"),
}

var settingsMigrations = []db.Migration{
	moduleTables("2026_12_08_000000_create_ptah_settings_table", settingsTable,
		`key varchar(100) not null, company_id bigint not null default 0, value text, updated_by bigint, created_at timestamp(6),
		updated_at timestamp(6), constraint ptah_settings_key_company_unique unique (key, company_id)`),
}

var aiMigrations = []db.Migration{
	moduleTables("2026_03_23_000001_create_ptah_ai_model_configs_table", "ptah_ai_model_configs",
		`name varchar(255) not null, notes text, provider varchar(255) not null, model varchar(255) not null default 'gpt-4o-mini',
		api_key text not null, api_endpoint varchar(255), max_tokens integer not null default 1024, temperature numeric(3,2) not null default 0.70,
		system_prompt text, is_active boolean not null default false, is_default boolean not null default false, `+auditColumns,
		"is_active", "is_default", "is_active, is_default"),
	moduleTables("2026_03_23_000002_create_ptah_ai_conversations_table", "ptah_ai_conversations",
		`user_id bigint, session_id varchar(64) not null, title varchar(160), messages json, provider_used varchar(255), model_used varchar(255),
		tokens_used integer not null default 0, created_at timestamp(6), updated_at timestamp(6)`, "user_id", "session_id"),
}

// allMigrations is for the tests, which migrate one database once for every
// combination of modules.
var allMigrations bool

func (p *Ptah) moduleMigrations() []db.Migration {
	out := slices.Clone(migrations)
	for _, module := range []struct {
		on   bool
		list []db.Migration
	}{
		{p.accounts != nil, authMigrations},
		{p.cfg.companyOn(), companyMigrations},
		{p.cfg.Permissions, permissionMigrations},
		{p.cfg.Menu, menuMigrations},
		{p.cfg.Notifications.Enabled, notificationMigrations},
		{len(p.settings) > 0, settingsMigrations},
		{p.cfg.AI.Enabled, aiMigrations},
	} {
		if module.on || allMigrations {
			out = append(out, module.list...)
		}
	}
	slices.SortStableFunc(out, func(a, b db.Migration) int { return strings.Compare(a.Name, b.Name) })
	return out
}
