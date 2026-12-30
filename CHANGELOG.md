# Changelog

All notable changes to `laravel-go-ptah` (ptah for Laravel for Go) are documented here.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the versions follow
[Semantic Versioning](https://semver.org/spec/v2.0.0.html). In 0.x, a minor release may change the Go
API; a patch release only fixes.

## [Unreleased]

## [0.7.1] - 2026-12-30

The tag `v0.7.0` was created by mistake on the code of 0.6.0, without anything below, and is retracted. Use 0.7.1.

### Added

- **The cards of `/ptah-health` open** (`@ptah-ui/kit` 0.7.0): the reason, since when, what to do, the jobs and deliveries that
  failed with their error, what happened in each half hour, and the problems of the last 30 days. Until now the reason of
  a problem was gone when it was over. A new migration creates `ptah_health_events`: run `migrate`.
- `health.Help(name, text)` says what to do about a check. A panel of any plugin opens its cards with `Panel.Detail` and
  `Panel.RunCard`.
- Passwords and tokens in the error of a health check are hidden, on the screen and in the notices.

- **Charts over the listing.** `charts` in the config of a screen draws bars per day, week, or month (`trend`), or per value
  of a column (`breakdown`), with a count, a sum, or an average. `style` draws them as a `line`, an `area`, or a `donut`.
  A click on a bar filters the listing and the other charts. `--chart=` in `ptah:config`, a field in the visual editor, and `GET /ptah/api/crud/{screen}/charts`.

### Fixed

- **A `breakdown` of the dashboard over a true or false column** showed the false rows as "No value".
- Two bars of a `breakdown` with the same value could change places at each visit.
- On PostgreSQL, a group of a `breakdown` with nothing to sum came first, with 0, and took the place of a real bar.
- A `breakdown` over a date showed it as the database writes it (`2026-10-08T10:00:00`), not as `08/10/2026 10:00`.

### Documentation

- Where to add a plugin after `ptah:install`: `Package` in `screens/screens.go`.

## [0.6.0] - 2026-12-29

### Added

- **Plugins** (experimental contract). `ptah.New().Plugins(...)` adds screens, masks, field types, cell methods, lookup
  sources, bulk handlers, settings, AI tools, widgets, and record listeners in one line. Two plugins with the
  same name for something stop the application at the start.
- **Record events.** A plugin hears each record created, updated, deleted, restored, or force deleted, in the
  transaction of the write. Without a listener there is no extra query.
- **`plugins/br`**: the field types `br.cep`, `br.cnpj`, `br.cpf`, `br.phone`, and `br.pix`. The CEP
  and the CNPJ fill other fields of the form (`colsFill`), from BrasilAPI with ViaCEP as the reserve; it can be
  turned off.
- **`plugins/webhooks`**: sends the records that change to other systems, signed (HMAC-SHA256),
  with five attempts and two screens for a MASTER: Webhooks and Deliveries. The delivery is stored with the record, so a
  stopped queue loses nothing.
- **`plugins/health`**: checks of the database, queue, schedule, disk, files, cache, migrations, debug mode,
  certificate, and webhooks, every five minutes. A screen with 24 hours of history and a card for a MASTER, a notification when a check goes wrong
  and when it is back, and the command `ptah:health`, which exits with 1 when there is a problem. An application adds its own checks.
- **Panels.** `Screen.Panel` shows cards in place of the listing, with a value, a text, and a history in bars, and a button that
  runs something. Needs `@ptah-ui/kit` 0.6.0 and the page `Ptah/Panel`: run `laravel ptah:install`, which writes only
  the pages that are missing or that nobody edited. `ptah:upgrade-check` says when the page is missing.
- `Widget.Stat`, a stat whose number and color come from a function, and `Widget.Gate`, who sees it.
- For plugins: `Screen.DefaultConfig`, the config of a screen while nobody saved one; `CanManageStructure`, `NotifyMasters`,
  `PendingMigrations`, and `ScreenKeys`.
- The mask rule `alnum_upper`: letters and digits, stored in upper case.
- `ptah:map` lists the plugins, `ptah:config:doctor` reports a field type whose plugin is missing, and
  `ptah:check` a `colsFill` that points at no column.

## [0.5.1] - 2026-12-29

### Fixed

- **The rule `cnpj` refused a CNPJ with letters**, issued since July 2026: `12.ABC.345/01DE-35` was "invalid" in
  the form, although the mask already took it. The labels of a search field (`colsSDMaskOne: cnpj`) show it with
  its punctuation too.

### Documentation

- The skills for coding agents know the features of 0.2 to 0.5, and no longer say that only PostgreSQL works.
- The editor completes `compare` and `conflictCheck` in the configuration of a screen.

## [0.5.0] - 2026-12-29

### Added

- **MySQL 8.0 or newer.** Add `mysql.Driver` to `bootstrap/app.go` and point `DATABASE_URL` at the database: the
  migrations, the screens, the modules, the generators, and the developer tools work on both. On PostgreSQL the
  SQL is the same as before. The README lists what MySQL does differently, such as a search that also ignores
  accents, and empty values first in an ascending order. MariaDB and SQLite are not supported yet.

### Fixed

- **The error pages were dark in a light application.** Without a saved theme they followed the operating
  system, and the other pages start light. Now they do the same.

## [0.4.0] - 2026-12-29

### Added

- **Enter as another user.** With `PTAH_IMPERSONATION=true`, the Users screen has a button that opens the
  application as another person. It is for a MASTER, or for a role with `read` on the object `ptah.impersonate`.
  Nobody enters as a MASTER, and a reason is required. A bar on every page has the way back, the start and the
  end go to the permission audit, and the record history shows both people. The password, e-mail, two-factor, and
  sessions of the person stay locked meanwhile, and the
  middleware `ptah.RequireOwnAccount()` locks pages of your application the same way.
  `ptah.ImpersonatorOf(r)` says who is behind a request. Needs `@ptah-ui/kit` 0.5.0.

## [0.3.0] - 2026-12-29

### Added

- **Several related records in one field.** `colsTipo: manytomany` links a record to many others through a
  pivot table, such as the tags of a product. `colsPivotTable`, `colsPivotForeign`, and `colsPivotRelated`
  (`pivot=`, `pivot_foreign=`, `pivot_related=` in `ptah:config`) name the pivot; the `colsSD*` keys name the
  related model and its label. The form has a chip for each record and a search to add more, the listing shows
  tags, and the filter finds the records with, or without, a related one. The links are saved in the transaction
  of the record, and they go to the history.
- **Lists inside a record.** `colsTipo: repeater` keeps a list of lines in one JSON column, such as the items
  of a budget. `colsRepeater` names the fields of each line (`product=Product,required; qty=Quantity,number`),
  and the form draws the lines with buttons to add, remove, and reorder. The server keeps only the known fields,
  each with its type, and says which line has a mistake. The listing, the exports, and the history show the
  lines as text.
- **Formatted text fields.** `colsTipo: richtext` draws an editor with bold, italic, underline, headings,
  lists, quotes, and links. The server never keeps the HTML that it receives: it writes a new one, with a short
  list of tags and no attributes. The listing shows one line of it, with
  bold, italic, and underline; Excel, PDF, and the history show the text without tags.
- **Search everything (Ctrl+K).** With `PTAH_GLOBAL_SEARCH=true` the top bar has a button that finds the
  screens of the menu and the records of the screens registered with `.GlobalSearch()`: up to 5 per screen, with
  the search, company, locks, and permissions of that screen. Off by default.
- **Compare records.** With `compare.enabled` (gear → General → Features, or `PTAH_CRUD_COMPARE=true` for
  every screen), the bar of the selected rows has "Compare": 2 to 10 records side by side, one line per
  field, with a search and "Only differences". Columns that the person may not read stay out. Off by
  default.
- **Tabs with a count over the listing.** `tabs` in the config (`--tab=` in `ptah:config`, a field in the
  visual editor): "All 40, Open 12, Late 3". The numbers follow the company, permissions, search, and
  filters, in one query. The active tab goes to the address (`?tab=late`), and the totals, boards, print,
  and exports follow it.
- **A relation links to its record.** With `colsRelacaoLink` (`relation_link=` in `ptah:config`, and a
  field in the visual editor), the text of a relation column opens the related screen filtered by that
  record (`/clients?f[id]=42`). It stays plain text for a person who may not read that screen, and in
  Excel, PDF, and print.
- **`ptah:forge --service`.** Writes `services/<entity>.go` with the rules of the entity: list, find,
  create, update, and delete. The API of `--api` goes through it, and so can jobs, commands, and other
  handlers. A blueprint takes `"service": true`. Without the option, the output does not change.

### Changed

- `?f[id]=` filters every screen, even when the config has no `id` column. A denied column still never
  filters.

### Fixed

- **"This week" started on Monday in Brazil.** With `PTAH_LOCALE=pt_BR` the week of the filters and of the
  dashboard now starts on Sunday, as in ptah PHP. In English it still starts on Monday.
- **The search of a relation offered records from the trash.** They no longer appear, in the form or in the
  filter, and an import by name does not find them.

## [0.2.0] - 2026-12-28

### Added

- **Two people on the same record no longer erase each other's changes**, as in ptah PHP 1.72.0. Changes
  to different fields are both kept, and a message names the fields. When both changed the same field
  nothing is saved: the form shows both values, who changed it and when, and asks which one to keep. It is
  **on by default**: `PTAH_CRUD_CONFLICT_CHECK=false` turns it off for every screen, and
  `conflictCheck.enabled` for one screen. The form needs `@ptah-ui/kit` 0.3; with an older kit it saves as
  before. `ptah:install` now asks for this version of the kit.
- **Kanban: a card that another person already moved is not moved again.** The board says so and reloads.

## [0.1.4] - 2026-12-28

### Fixed

- **`ptah:install` chose Portuguese in every application.** `PTAH_LOCALE` now follows `APP_LOCALE`.
- **The installer and the README did not say how to create the first user.** They now show the three
  commands. The README also creates the application with `laravel new shop --go`, and asks for Node 22.18.

### Changed

- The administrator of `ptah:seed-defaults` is named `Admin`, not `Administrador`. `PTAH_ADMIN_NAME`
  changes it.

## [0.1.3] - 2026-12-28

### Changed

- **Large tables: a listing reads the table twice, not three times.** The query of the totals also
  counts the rows, and an empty listing does not ask for its page. A screen without totals, or one
  that groups its rows, counts them as before.
- **Faster global search.** A search that also looks in related tables reads every row, and now
  compares with `lower()` and `like`, which costs less than `ilike`. A search in the columns of one
  table keeps `ilike`, so a `pg_trgm` index still serves it.

## [0.1.2] - 2026-12-28

### Fixed

- **`ptah:install` and `ptah:forge` beside another package.** With `Packages: []laravel.Package{other.Package()}`
  on one line, the command stopped with "bootstrap/app.go cannot be formatted". `ptah:field` had the same
  defect with a one-line `validation.For`.

## [0.1.1] - 2026-12-28

### Changed

- **Fewer queries per request.** The config of a screen is read once per request, and the menu reads
  the configs of its screens at once.

## [0.1.0] - 2026-12-27

First release, for Laravel for Go 0.7 and PostgreSQL. It has the features of ptah for PHP 1.71 and of
`laravel-rust-ptah` 0.3.2, with the same HTTP contract, the same screen config, and the same pages of
`@ptah-ui/kit`.

### Added

- **Screens**: listing, form, trash, bulk and row actions, saved filters and preferences, totals and
  group breaks, kanban, calendar, master and detail, history, attachments, drafts, import, and export
  to Excel, PDF, and print, in the request or in a queue.
- **Login**: password reset, two-factor codes, recovery codes, sessions, profile, and appearance.
- **Modules**: menu, companies, roles and permissions with an audit, notifications, settings, and an
  AI assistant with tools that ask before they write.
- **Config**: the visual editor, `ptah:config` and its wizard, export, import, and a doctor.
- **Generators**: `ptah:install` for React and Vue, `ptah:forge`, `ptah:field`, and `ptah:blueprint`.
- **Developer tools**: `ptah:map`, `ptah:screen`, `ptah:check`, `ptah:why-empty`, `ptah:last-error`,
  `ptah:upgrade-check`, `ptah:docs`, an MCP server, skills for coding agents, and a JSON Schema.
