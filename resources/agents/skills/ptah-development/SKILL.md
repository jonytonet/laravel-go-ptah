---
name: ptah-development
description: Build and change a Laravel for Go app that uses laravel-go-ptah (the `ptah` package) — screens registered with ptah.NewScreen and configured in crud_configs, the ptah.New() API (gates, hooks, bulk handlers, searchdropdown sources, masks, menu, widgets, settings), the optional modules (auth, company, permissions, notifications, menu), the @ptah-ui/kit pages and the diagnostic commands. Use whenever creating or modifying an entity, screen, module, permission or page in a ptah-based Go app.
---

# Developing with laravel-go-ptah

`laravel-go-ptah` gives a Laravel for Go app config-driven CRUD screens. Three pieces, always:

1. **The screen** — `ptah.NewScreen("<key>", "<table>")`, in the `Screens(...)` of the `ptah.New()`
   that `bootstrap/app.go` lists in `Packages` (`screens/screens.go`, where `All` lists them). The key is what the API URL uses
   (`/ptah/api/crud/<key>`); the client never names the table. `.Page("/path")` gives it a page
   (`Ptah/Crud`), and `.Gate(g)`, `.Hooks(ptah.Hooks{...})`, `.History()`, `.Attachments()`,
   `.Hidden("column")`, `.Label`, `.Icon`, `.HideFromMenu()` and `.ConfigRoute` change the rest.
2. **The config** — one row in `crud_configs` (`model` = the table, `route = ""`), the same JSON as
   the PHP package: `cols`, `customFilters`, `contitionStyles`, `joins`, `permissions`,
   `uiPreferences`, `exportConfig`, `bulkActions`, `kanbanConfig`, `calendarConfig`,
   `masterDetail`, `notifications.rules`... Without a row the screen lists every column of the
   table (all filterable).
3. **The frontend** — `@ptah-ui/kit` (React) through `resources/js/pages/Ptah/*.tsx` and the persistent
   layout `resources/js/ptah/layout.tsx`, written by `laravel ptah:install`.

Start every session with `laravel ptah:map` and read `laravel ptah:screen <table>` before touching a
screen. Never guess option names: `laravel ptah:docs column` (or filter, style, action, join, mask).

## The package value

```go
p := ptah.New().
	Screens(ptah.NewScreen("orders", "orders").Page("/orders").Icon("bx bx-cart")).
	Menu(ptah.MenuItem{Label: "Dashboard", URL: "/dashboard", Icon: "bx bx-home"}).
	BulkHandler("Orders", ordersBulk).   // bulkActions[].method = "Orders@close"
	LookupSource("Breeds", breeds).      // colsSDTipo = service
	Mask("sku", ptah.Mask{Patterns: []string{"AAA-000"}})
ptah.Auth[models.User](p, ptah.AuthConfig{Home: "/dashboard"}) // login, 2FA, profile (optional)
```

Mask presets come from the environment: `PTAH_MASK_PRESETS=br`.

- `ptah.Gate` answers `Allows(r, screen, action)` and, when it is also a `ptah.AbilityGate`,
  `AllowsAbility(r, screen, name)` for the named abilities of the config (`actionPermission`,
  `permissions.create`...). An ability nobody answers is denied.
- `ptah.Hooks`: `BeforeCreate` and `BeforeUpdate` may change the data, or refuse it with
  `ptah.Abort("reason")` or `ptah.FieldErrors{"field": "reason"}`; the `After` hooks may return a
  redirect; `BeforeDelete` and `DeletionBlocked` refuse a delete with a reason. JSON
  `lifecycleHooks` are never executed in Go — `ptah:config:doctor` reports them.

## Modules (all off by default, as in PHP)

`laravel ptah:module company|permissions|notifications` writes the `.env` flags
(`PTAH_MODULE_*`; the menu admin is `PTAH_MODULE_MENU=true`); `laravel migrate` creates the tables.
With permissions: `permissions.permissionIdentifier` on a config gates the screen
(`ptah:permission:sync` registers the page objects), `colsPermission` hides a column,
`ptah.Can(r, "key", ptah.Read)` asks in code, and `ptah.RequirePermission("key", ptah.Read)` is
route middleware. `PTAH_PERMISSION_DRIVER=gate` sends the same questions to the app's `ptah.AbilityGate`.

## Optional features of the application

- `PTAH_GLOBAL_SEARCH=true`: search everything with Ctrl+K. The records of a screen come in with `.GlobalSearch()` on the `ptah.Screen`.
- `PTAH_CRUD_COMPARE=true`: compare the selected rows, on every screen.
- `PTAH_IMPERSONATION=true`: a MASTER enters as another user, with a reason and an audit entry. `ptah.RequireOwnAccount()` locks
  your own sensitive pages, and `ptah.ImpersonatorOf(r)` says who is behind the request.
- `laravel ptah:forge Entity --service` writes `services/<entity>.go`: put the rules of the entity there, and the API,
  jobs and commands share them.

## Conventions

- Generated files (`ptah:forge`, `ptah:install`) are the starting point: edit them freely; the
  installer never overwrites an edited file.
- Migrations only go forward (no down). A new column: `laravel ptah:field Entity add "..."`.
- Money in cents: `colsRendererCents`; dates follow `colsRendererFormat`.
- Text the end user sees comes from the pt_BR and en catalogs (`PTAH_LOCALE`); command output is for
  developers.
- PostgreSQL, or MySQL 8.0 or newer. SQL that you write yourself is sent as it is.

## Diagnose instead of guessing

| Symptom | Command |
|---|---|
| A config option has no effect | `laravel ptah:config:doctor` |
| A screen errors or shows empty cells | `laravel ptah:check <table>` (`--write` round-trips a record) |
| A user sees no rows | `laravel ptah:why-empty <screen> --as=<id>` |
| A 500 | `laravel ptah:last-error` (or `--file=<log>`) |
| A permission denies | `laravel ptah:permission:why <user> <key> --action=read` |
| After `go get -u github.com/jonytonet/laravel-go-ptah` | `laravel ptah:upgrade-check` |
