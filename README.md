# laravel-go-ptah: ptah for Laravel for Go

> **Admin panel and low-code CRUD for [Laravel for Go](https://go.laravel.com)**: listings with
> filters, forms and validation, roles and permissions, dashboard, kanban and calendar, import and
> export, an AI assistant, and an MCP server. React or Vue. A port of the PHP package
> [jonytonet/ptah](https://github.com/jonytonet/ptah), with the same HTTP contract, the same screen
> config (`crud_configs`), and the same front end ([`@ptah-ui/kit`](https://www.npmjs.com/package/@ptah-ui/kit)).

**Who it is for:** teams building back-office applications on Laravel for Go who want CRUD screens
configured in the database instead of written by hand, and users of ptah for PHP or for Rust who move
an application, or a part of it, to Go. Their screen configs carry over as they are.

Website: [jonytonet.github.io/ptah](https://jonytonet.github.io/ptah/#go)

> **Status: beta (0.x).** The Go API of the package can change in a minor release. The screen config
> and the HTTP contract are the ones of the PHP package, and are the stable part.

## Requirements

- Go 1.27 and Laravel for Go 0.7
- PostgreSQL, or MySQL 8.0 or newer (see [MySQL](#mysql))
- Node 22.18 or newer, for the React 19 or Vue 3.5 pages

## From zero to a CRUD screen

```shell
# 1. A Laravel for Go application, with the React starter
laravel new shop --go && cd shop

# 2. The package
go get github.com/jonytonet/laravel-go-ptah
```

List it in `bootstrap/app.go`:

```go
Packages: []laravel.Package{
	ptah.New(),
},
```

```shell
# 3. The pages, the layout, the error pages, and the keys in .env. Running it again breaks nothing.
laravel ptah:install                 # --stack vue for Vue, --no-auth to keep your own login

# 4. The tables
laravel migrate

# 5. A screen: migration, model, config, and the line in screens/screens.go
laravel ptah:forge Product --fields="name:string(120),price:decimal(10,2),active:boolean:default(true)"
laravel migrate

# 6. The front end and the server
npm run build && laravel serve
```

The screens ask for a login. The permissions module creates the first administrator, and shows the
password once:

```shell
laravel ptah:module permissions
laravel migrate
laravel ptah:seed-defaults
```

Without that module, create the user with a seeder of yours. After the install, `bootstrap/app.go` lists
`screens.Package()`, from `screens/screens.go`, where the rest of this document happens.

## Features

- **Listing**: search, filters with operators, quick dates, advanced search, saved filters, sorting,
  totals, group breaks, cards on a phone, columns and density per person, trash, bulk actions, row
  actions, row styles, and cells such as badge, progress, rating, and QR code
- **Form**: searchable dropdowns with cascade, masks, computed fields, validation,
  uploads, drafts, duplicate, and a warning when two people edit the same record
- **Views**: kanban, calendar, master and detail, history of each record, attachments
- **Data**: Excel, PDF, and print, in the request or in a queue; CSV and Excel import with a review
- **Visual config editor**, and the same thing from the command line
- **Modules**, each one optional: login with 2FA and sessions, menu, companies, roles and
  permissions, notifications, settings, AI assistant
- **Plugins**, with three ready: Brazilian fields (CEP, CNPJ, CPF, phone, and Pix key), webhooks,
  and the health of the application
- **Appearance** per person: light and dark, accent, density, font size; English and Portuguese
- **For developers and agents**: `ptah:map`, `ptah:check`, `ptah:why-empty`, an MCP server, skills, and
  a JSON Schema of the config

## The package in your application

```go
package screens

import (
	"github.com/jonytonet/laravel-go-ptah"

	"app/models"
)

func Package() *ptah.Ptah {
	return ptah.Auth[models.User](ptah.New(), ptah.AuthConfig{Home: "/dashboard"}).
		Menu(ptah.MenuItem{Label: "Records", Icon: "bx bx-folder", Children: []ptah.MenuItem{
			{Label: "Customers", URL: "/customers"},
		}}).
		Screens(
			ptah.NewScreen("products", "products").Page("/products").Icon("bx bx-cube"),
			ptah.NewScreen("orders", "orders").Page("/orders").History().Attachments().Hooks(orderHooks),
			ptah.NewScreen("report", "orders").Gate(readOnly{}).HideFromMenu(),
		)
}
```

`ptah.NewScreen(key, table)` is a screen: the key is in its URLs, and the config is the one of the
table in `crud_configs`.

| Method of a screen | What it does |
| --- | --- |
| `Page(path)` | Serves the page `Ptah/Crud` there. Without it the screen is only an API |
| `Component(name)` | Another page of yours, with the same props |
| `Label`, `Icon`, `HideFromMenu` | The entry in the menu |
| `Gate(gate)` | Who may do what |
| `Hooks(hooks)` | Your code around the writes |
| `History()`, `Attachments()` | The history of a record, and its files |
| `ConfigRoute(route)` | Reads the config of that route, to have two screens of one table |
| `Hidden(columns...)` | Columns that never reach the browser |
| `PasswordWithoutHash(field)` | Hands a password to the hooks as it was typed, for a secret you must read back |

| Method of the package | What it registers |
| --- | --- |
| `Menu`, `Screens` | The items before the screens in the menu, and the screens |
| `Gate` | The gate of every screen without its own |
| `Widgets`, `WidgetGroup` | The cards of the dashboard |
| `Settings` | Typed settings that an administrator changes |
| `BulkHandler(name, fn)` | A bulk action that the config names in `bulkActions[].method` |
| `LookupSource(name, fn)` | A dropdown whose options come from your code |
| `CellMethod(name, fn)` | A computed cell (`colsMetodoCustom`) |
| `ActionVisibility(name, fn)` | A rule for `actionVisibleWhen: "@name"` |
| `Mask(name, mask)` | An input mask |
| `AITools`, `AICommand` | What the assistant can do |

### Gates and hooks

```go
type readOnly struct{}

func (readOnly) Allows(r *web.Request, screen string, action ptah.Action) (bool, error) {
	return action == ptah.Read, nil
}

var orderHooks = ptah.Hooks{
	BeforeCreate: func(h *ptah.HookContext, data ptah.Record) error {
		if data["total"] == nil {
			return ptah.FieldErrors{"total": "Tell the total of the order."}
		}
		return nil
	},
	DeletionBlocked: func(h *ptah.HookContext, order ptah.Record) (string, error) {
		if order["status"] == "paid" {
			return "A paid order cannot be deleted.", nil
		}
		return "", nil
	},
}
```

The routes always require a login. Without a gate, a person who logged in may do everything the config
of the screen allows. A gate with the method `AllowsAbility` also answers the abilities that a config
names, in `permissions.create`, `actionPermission`, or the `permission` of a bulk action; an ability
nobody answers is denied. An After hook may return a URL to send the person to. `ptah.Abort("...")`
stops a write with a message.

### Computed cells

`"colsMetodoCustom": "CellFormatter\\total(%price%, %quantity%)"` calls the function registered under
that name. The text is escaped unless the column has `colsMetodoRaw`.

```go
CellMethod(`CellFormatter\total`, func(args []any, row ptah.Record) string {
	return fmt.Sprintf("%v of %v", args[0], args[1])
})
```

## Configuring a screen

The gear in the toolbar opens the visual editor. Who may use it: a MASTER, or a person who can read
`crud.config`; without the permissions module, `PTAH_CONFIG_EDITOR=true` opens it to every person who
logged in. The command line does the same:

```shell
laravel ptah:config deals --column="stage:select:options=lead:Lead,won:Won" --set=displayName=Deals
laravel ptah:config deals --list            # also --export=deals.json, --import=deals.json, --dry-run
laravel ptah:config deals                   # no option: a wizard asks
laravel ptah:config:doctor [--fix]          # audits every config
laravel ptah:config:export-all configs/     # and ptah:config:import-all
laravel ptah:docs column                    # the vocabulary, from the installed version
```

The [documentation of the PHP package](https://github.com/jonytonet/ptah/tree/main/docs) describes
every key of the config. What Go resolves in another way:

- **Relations.** There are no Eloquent models to read. `colsRelacao: "customer"` finds the table by
  the convention of Laravel (`customer_id` belongs to `customers`), or by the `relations` key of the
  config: `"relations": {"customer": {"table": "clients", "foreignKey": "client_id"}}`.
- **Tabs with a count.** `"tabs": [{"key": "late", "label": "Late", "color": "danger", "filters": [{"field":
  "due", "operator": "<", "value": "{today}"}]}]` puts tabs over the listing: "All 40, Late 3". From the
  command line: `--tab="late:label=Late:color=danger:where=due < {today};status IN open,partial"`.
- **Charts over the listing.** `"charts": [{"key": "month", "type": "trend", "label": "Revenue", "aggregate": "sum", "field":
  "total", "format": "money", "date_field": "issued_at", "group": "month", "days": 365}, {"key": "status", "type":
  "breakdown", "label": "By status", "group_by": "status"}]` draws bars that count what the listing shows, with its
  search, filters, tab, and permissions. A click on a bar filters the listing and the other charts, and another click takes
  the filter off. They load after the records, and each person may hide them. `group_by` also takes a column of a
  `belongsTo` relation (`customer.name`), `limit` says how many bars come before "Others" (5, up to 20), and `labels` names
  the values. `style` draws a `trend` as `bar`, `line`, or `area`, and a `breakdown` as `bar` or `donut` (`count` and
  `sum` only). From the command line:
  `--chart="status:type=breakdown:style=donut:label=By status:group_by=status:labels=open=Open;paid=Paid"`. A chart over a column the
  person may not read does not show, and `ptah:config:doctor` says what is wrong with one.
- **Several related records.** `"colsTipo": "manytomany"` links a record to many others, such as the tags of a
  product: `"colsPivotTable": "product_tag", "colsPivotForeign": "product_id", "colsPivotRelated": "tag_id"`, with
  `colsSDModel` and `colsSDLabel` for the related record.
- **Lists inside a record.** `"colsTipo": "repeater"` keeps a list of lines, such as the items of a budget, in
  one `jsonb` or text column. `"colsRepeater": "product=Product,required; qty=Quantity,number; unit=Unit,select(Box=box|Can=can)"`
  names the fields; `colsRepeaterMin` and `colsRepeaterMax` limit the lines.
- **Formatted text.** `"colsTipo": "richtext"` draws an editor (bold, headings, lists, links). The server
  writes the HTML again with a short list of tags, on saving and on opening; the listing shows one line of
  it, with bold, italic, and underline, and the exports show the text without tags.
- **Search everything (Ctrl+K).** `PTAH_GLOBAL_SEARCH=true` puts a button in the top bar: the screens of
  the menu, and the records of each screen that opts in, `ptah.NewScreen("clients", "clients").Page("/clients").GlobalSearch()`.
- **Compare records.** `"compare": {"enabled": true}` adds "Compare" to the bar of the selected rows: 2
  to 10 records side by side, one line per field, with "Only differences".
- **Link to the related record.** `"colsRelacaoLink": "clients"` turns the text of a relation into a
  link to `/clients?f[id]=<key>`. It stays plain text for a person who may not read that screen.
- **Classes.** A name that is a class in PHP is a name registered in Go, with the methods above.
- **`lifecycleHooks`** in the config do not run. Use `Hooks`.

## Plugins

A plugin adds screens, masks, field types, cell methods, lookup sources, bulk handlers, settings, AI tools,
widgets, and record listeners in one line. The contract is experimental: a minor release may change it.

```go
ptah.New().Plugins(br.New())
```

After `ptah:install`, that is `Package` in `screens/screens.go`: add `.Plugins(...)` there, not in `bootstrap/app.go`.

### `plugins/br`: Brazilian fields

| `colsTipo` | Accepts | Stores | Fills |
| --- | --- | --- | --- |
| `br.cep` | 8 digits | digits | `street`, `district`, `city`, `state` |
| `br.cnpj` | numbers or letters, with the check digits | 14 characters, in upper case | `name`, `trade_name`, `street`, `number`, `complement`, `district`, `city`, `state`, `zip`, `email`, `phone` |
| `br.cpf` | 11 digits, with the check digits | digits | |
| `br.phone` | 10 or 11 digits, with a real area code | digits | |
| `br.pix` | CPF, CNPJ, e-mail, phone, or random key | the key as the banks write it: a phone is `+55...` | |

`colsFill` says which field receives each value, in the config or on the command line
(`zip:br.cep:fill=street=address;city=city`):

```json
{"colsNomeFisico": "zip", "colsTipo": "br.cep",
 "colsFill": {"street": "address", "district": "district", "city": "city", "state": "uf"}}
```

It writes in empty fields, and over what it wrote before. It never replaces what a person typed. When the
service does not answer in 3 seconds, the form goes on without it.

**What leaves your server**: the CEP or the CNPJ, sent to [BrasilAPI](https://brasilapi.com.br); a CEP that it
does not answer goes to [ViaCEP](https://viacep.com.br). Answers stay in the cache for 30 days. `br.Offline()`
turns the services off, and `br.Services(...)` points at your own copy.

### `plugins/webhooks`: send the records to other systems

```go
ptah.New().Plugins(webhooks.New())
```

It sends the records that change to other systems. Two screens, only for a MASTER (or for everyone, with the
permissions module off and `PTAH_STRUCTURE_EDITOR=true`): **Webhooks**, with who receives what, and
**Deliveries**, with the status, the attempts, the answer, and the action "Send again". Run `laravel migrate`
after you add it, and keep `laravel queue:work` and the schedule running.

Each delivery is a `POST`:

```text
X-Ptah-Event: updated
X-Ptah-Delivery: 42
X-Ptah-Timestamp: 1798560000
X-Ptah-Signature: sha256=5f0c...

{"event": "updated", "screen": "orders", "record_id": "7", "company_id": 1, "user_id": "3",
 "before": {...}, "after": {...}, "changes": {"status": ["open", "paid"]}, "occurred_at": "2026-12-29T12:00:00Z"}
```

- **Signature.** The HMAC-SHA256, with the secret of the webhook, of the timestamp, a dot, and the body.
  `webhooks.Verify(secret, r.Header, body)` checks it and refuses what is more than 5 minutes old. The secret is
  typed in the form, stored encrypted, and never shown again.
- **Nothing is lost.** The delivery is stored in the transaction of the record. The queue sends it, and
  `ptah:webhooks-send`, every minute, takes what is waiting. The same delivery may arrive twice: compare
  `X-Ptah-Delivery`.
- **Attempts.** Any answer other than 2xx is tried again after 1 minute, 5 minutes, 30 minutes, and 2 hours. After
  the fifth attempt it is "failed", and the MASTERs get a notification, once a day for each webhook.
- **Addresses.** Only https, and never the internal network, checked when connecting. Redirects are not followed, and
  no proxy is used. The `local` and `testing` environments accept any address. For a system of your own network:
  `webhooks.Allow("erp.internal")`.
- **What is sent**: the whole record, without the hidden columns of the screen. A webhook of one company receives only
  the records of that company.
- **Cleaning.** `ptah:webhooks-prune`, every day, deletes the finished deliveries of more than 30 days ago
  (`webhooks.Keep(days)`).

### `plugins/health`: know when something stops

```go
ptah.New().Plugins(health.New())
```

It watches the application. For a MASTER (or for everyone, with the permissions module off and
`PTAH_STRUCTURE_EDITOR=true`), a screen at `/ptah-health` has a card for each check, with its value and its last
24 hours, and a card on the dashboard counts the problems. Run `laravel migrate` after you add it, and keep the
schedule running. The screen needs `@ptah-ui/kit` 0.7.0 and the page `Ptah/Panel`, which `laravel ptah:install`
writes in a project that does not have it.

| Check | It is a problem when |
| --- | --- |
| `database` | It does not answer, or takes more than 500 ms |
| `queue` | A job has been waiting for more than 10 minutes, or one failed in the last 24 hours |
| `schedule` | It has not run for more than 10 minutes |
| `disk` | Less than 10% is free where `storage` is |
| `storage`, `cache` | What is written does not come back |
| `migrations` | One did not run |
| `debug` | `APP_DEBUG` is on in production |
| `certificate` | The one of an https `APP_URL` is not accepted, or expires in less than 15 days |
| `webhooks` | A delivery failed in the last 24 hours, with the webhooks plugin in use |

- **When.** The schedule runs them every 5 minutes and stores the last result, and 24 hours of history. The
  screen only reads them, and asks again every minute. "Check now" runs the checks. A schedule that stopped cannot tell, so the screen and the card look at it when they open.
- **A card opens** (`@ptah-ui/kit` 0.7.0). It shows the reason, since when, and what to do; the jobs or the deliveries that failed
  in the last 24 hours, with the first line of the error; what happened in each half hour; and the problems of the
  last 30 days, with the start, the end, and the reason. A button runs only that check. Passwords and tokens in the text
  of an error become `***`. That is a search for patterns, such as `password=`: do not put a secret in the error of
  a check of your own.
- **Notices.** The MASTERs get one notification when a check goes wrong, and one when it is back.
- **Monitoring.** `ptah:health` runs the checks now, prints them, and exits with 1 when there is a problem.
- **Your own.** An error is a problem, and its text appears on the screen. A check has 10 seconds:

```go
health.New(health.Check("erp", "ERP", func(ctx context.Context) (string, error) {
	return "Connected.", erp.Ping(ctx)
}))
```

- **What to do, in your words:** `health.Help("erp", "Call the ERP team.")`. It also replaces the text of a check of the plugin.
- **Without one of them:** `health.Skip("certificate")`. A server that cannot open its own public address needs that one off.
- With Redis or SQS, only the default queue is watched, and SQS does not tell for how long a job waits.

### Writing one

```go
type Audit struct{}

func (Audit) Name() string { return "audit" }

func (Audit) Register(r *ptah.Registry) error {
	r.FieldType("audit.code", ptah.FieldType{Mask: ptah.Mask{Patterns: []string{"AAA-000"}, Store: "upper"}})
	r.OnRecord(func(ctx context.Context, ev *ptah.RecordEvent) error {
		_, err := db.Exec(ctx, "insert into audits (screen, record, event) values (?, ?, ?)", ev.Screen, ev.ID, ev.Name)
		return err
	})
	return nil
}
```

A screen may be a **panel**: cards in place of the listing, drawn by the page `Ptah/Panel`. Whoever reads the screen
sees it.

```go
ptah.NewScreen("printers", "printers").Panel(ptah.Panel{
	Show: func(ctx context.Context) (ptah.PanelView, error) {
		card := ptah.PanelCard{Key: "a1", Label: "Warehouse", Tone: ptah.ToneDanger, Value: "Offline"}
		return ptah.PanelView{Title: "1 problem", Tone: ptah.ToneDanger, CheckedAt: time.Now(), Cards: []ptah.PanelCard{card}}, nil
	},
	Action: "Check now",
	Run:    checkPrinters,
})
```

What is wrong comes first, and `History` draws bars.

- **Names.** Two plugins that register the same name stop the application at the start, with the name of both.
  What the application registers replaces what a plugin registers.
- **Field types.** The browser, the filters, and the exports see a text with a mask. Without the plugin the
  field is read-only, and `ptah:config:doctor` says which plugin is missing.
- **Record events.** `created`, `updated`, `deleted`, `restored`, and `force_deleted`, from the form, the inline
  edit, the kanban, the bulk actions, and the import. A listener runs in the transaction of the write: what it
  stores is saved with the record, and its error undoes both. Slow work goes to a queue. Without a listener
  there is no extra query.
- The columns with secrets, and the hidden ones of the screen, are never in an event.
- `ptah.RecordChanged` tells the plugins about a write your own code did.
- A screen of a plugin brings its columns with `Screen.DefaultConfig`. What somebody saves in the editor replaces them.

## Generators

```shell
laravel ptah:forge Order --fields="code:string,customer_id:foreign,total:decimal(10,2)" --factory
laravel ptah:forge Order --db                       # reads the columns of a table that exists
laravel ptah:field Order add "notes:text:nullable"  # migration, model, and config
laravel ptah:blueprint shop.json                    # several entities, in the order of their keys
```

`--api` also writes a JSON API with its OpenAPI document. `--service` writes `services/<entity>.go`, with
the rules of the entity: the API goes through it, and so can jobs, commands, and other handlers.

## Modules

`laravel ptah:module <name>` turns a module on in `.env`; run `laravel migrate` after it.
`laravel ptah:module list` shows them.

- **Login** (`ptah.Auth[models.User](...)`): login, forgotten password, two-factor codes by application
  or email, recovery codes, sessions, photo, and appearance. Without it, the application keeps its own
  login.
- **menu**: `/ptah-menu` edits it. `PTAH_MENU_DRIVER=database` reads the menu from the table, and
  `laravel ptah:menu-sync` fills it with the declared one.
- **company**: companies and a switcher. A screen with `companyField` in its config only shows the rows
  of the active company, in every query and every write.
- **permissions**: roles, pages, objects, and an audit. A screen with `permissions.permissionIdentifier`
  answers by it. `laravel ptah:seed-defaults` creates the first MASTER, `ptah:permission:sync` registers
  the screens, and `ptah:permission:why` explains an answer.
- **Enter as another user** (`PTAH_IMPERSONATION=true`): a button in the Users screen opens the application as
  another person, to see what they see. It is for a MASTER, or for a role with `read` on the object
  `ptah.impersonate`; never in the account of a MASTER, and always with a reason. A bar on every page has the way
  back, the audit keeps the start and the end, and the record history shows both people. The e-mail, password,
  two-factor, and sessions of the person stay locked meanwhile; `ptah.RequireOwnAccount()` locks your own sensitive pages, and
  `ptah.ImpersonatorOf(r)` says who is behind a request. The framework's login event fires on the way in and on the way back:
  a listener that keeps the "last login" should ask `ptah.ImpersonatorOf(r)` first.
- **notifications**: the bell, and rules in the config of a screen (on create, on change of a field).
- **ai_agent**: see below.

In your code:

```go
allowed, err := ptah.Can(r, "orders", ptah.Update)
route.Middleware(ptah.RequirePermission("reports", ptah.Read)).Group(func(route *routing.Router) {
	route.Get("/reports", reports)
})

err = ptah.Notify(ctx, user.ID, ptah.Notification{Title: "Order paid", URL: "/orders?f[id]=7"})

days, err := ptah.Setting(ctx, "invoice_due_days") // of the company, or global, or the default
```

### Settings

`laravel ptah:settings:install` writes the page and the list in `screens`:

```go
Settings(
	ptah.SettingDef{Key: "invoice_due_days", Type: "integer", Label: "Due in (days)", Default: 30, Rules: "min:0|max:365"},
	ptah.SettingDef{Key: "api_token", Type: "text", Label: "Token", Secret: true},
)
```

### AI assistant

Create an active, default provider in `/ptah-ai/models`: OpenAI, Anthropic, Gemini, xAI, DeepSeek,
Groq, Mistral, OpenRouter, Perplexity, Ollama, or any server with the protocol of OpenAI. The key is
encrypted with `APP_KEY`. To try it without a key, use `PTAH_AI_FAKE_PROVIDER=true` and the provider
`fake`.

```go
AITools(ptah.AITool{
	Name: "count_contracts", Description: "Counts the contracts of the active company.",
	Permission: "contracts",
	Run: func(c *ptah.AIContext, _ map[string]any) (any, error) {
		var total int64
		err := db.From(c).QueryRowContext(c, "select count(*) from contracts where company_id = $1", c.Company).Scan(&total)
		return map[string]any{"contracts": total}, err
	},
})
```

A tool that writes has `Preview` and `Commit` instead of `Run`: the person sees what will happen, and
only their click writes. A tool with a permission does not exist for who does not have it. The history
of the conversations is kept per person, with a limit per minute and a budget of tokens per day.

## Developer tools and agents

```shell
laravel ptah:map                    # entities, relations, screens, and menu in one read
laravel ptah:screen orders          # one screen in about twenty lines
laravel ptah:check [--write]        # opens every screen; --write also saves a record and rolls it back
laravel ptah:why-empty orders --as=2   # the rows after each layer of the query
laravel ptah:last-error             # the last error of the log, short
laravel ptah:upgrade-check          # after an update: keys, pages, and versions
laravel ptah:mcp                    # an MCP server over stdio, with the tools above
laravel ptah:skills                 # skills for coding agents, and a block in AGENTS.md
laravel ptah:ide                    # the JSON Schema of the config
```

In `.mcp.json`: `{ "mcpServers": { "ptah": { "command": "laravel", "args": ["ptah:mcp"] } } }`.

## Pages, language, and appearance

The pages are yours: `resources/js/pages/Ptah`, and the layout in `resources/js/ptah`. A page of the
application uses the same layout, with the prop `ptah` from `ptah.LayoutProps(r)`:

```tsx
export default function Reports() { return <h1>Reports</h1>; }
Reports.layout = ptahLayout;
```

- `resources/views/app.html` calls `{{ptahAttributes}}` in `<html>` and `{{ptahHead}}` in `<head>`, so
  the first frame already has the theme and the language of the person.
- The error pages in `resources/views/errors` extend `ptah::errors.layout`. For Laravel to use them,
  leave `ErrorPage` of the Inertia middleware empty.
- `PTAH_LOCALE` is the language of everything the server writes and of the screens: `pt_BR`, the
  default, or `en`.

## Environment variables

| Variable | Default | What it does |
| --- | --- | --- |
| `PTAH_LOCALE` | `pt_BR` | Language of everything the server writes and of the screens. `pt`, `pt_BR`, `pt-BR` → pt_BR; anything else → en |
| `PTAH_BRAND_LOGO` | (empty) | Logo on the login, sidebar and top bar: a URL or a path in `public/`. Without it, the initial of `APP_NAME` |
| `PTAH_BRAND_LOGO_DARK` | (empty) | Dark-mode variant of the logo |
| `PTAH_COLOR_PRIMARY` | `#5b21b6` | Brand colour (`--color-primary`); a non-default value adds the `brand` accent |
| `PTAH_COLOR_SUCCESS` / `_DANGER` / `_WARN` / `_DARK` | `#10b981` / `#ef4444` / `#f59e0b` / `#1e293b` | `--color-*` (hex, `rgb()`, `hsl()`, `oklch()` or a name) |
| `PTAH_MENU_DRIVER` | `config` | `config` (provider items + screens with a page) or `database` (`menus` table) |
| `PTAH_MODULE_MENU` | `false` | Menu module: the `menus` table, `/ptah-menu`, `ptah:menu-sync` |
| `PTAH_MENU_CACHE` / `_TTL` | `true` / `300` | Cache of the `database` driver's tree |
| `PTAH_MENU_MAX_DEPTH` | `4` | Depth of the database tree |
| `PTAH_MENU_PERSONAL` | `false` | Personal menu (order, favourites, folders per user) |
| `PTAH_SIDEBAR_JUMP` / `_MIN` | `true` / `8` | "Go to a screen" box in the sidebar, and from how many links |
| `PTAH_GLOBAL_SEARCH` | `false` | Search everything (Ctrl+K): the menu, and the records of the screens that opt in |
| `PTAH_CRUD_RESPONSIVE_CARDS` | `true` | The `auto` view becomes cards on a narrow screen |
| `PTAH_CRUD_FILTER_PANEL` | `accordion` | `modal`: filters open in a dialog |
| `PTAH_CRUD_ROW_ACTIONS` | `merged` | `columns`: row actions in their own columns |
| `PTAH_CRUD_FORM_DRAFT` | `false` | Form draft on screens without `formDraft.enabled` |
| `PTAH_CRUD_COMPARE` | `false` | Compare the selected records, on screens without `compare.enabled` |
| `PTAH_CRUD_CONFLICT_CHECK` | `true` | Two people on the same record, on screens without `conflictCheck.enabled` |
| `PTAH_MASK_PRESETS` | (empty) | Mask presets on (`br`: cpf, cnpj, document, cep, phone, plate, pis, state registration) |
| `PTAH_EXPORT_DISK` / `_PATH` | `local` / `ptah-exports` | Where queued exports are written |
| `PTAH_EXPORT_TTL_HOURS` | `48` | How long a finished file stays (and the age `ptah:export-prune` clears) |
| `PTAH_EXPORT_ASYNC_MAX_ROWS` | `0` | Row cap of a queued export (0 = none) |
| `PTAH_ATTACHMENTS_DISK` | `local` | Attachments disk (keep it private) |
| `PTAH_ATTACHMENTS_MAX_KB` | `10240` | Max size per attachment |
| `PTAH_ATTACHMENTS_MIMES` | `pdf,jpg,jpeg,png,webp,txt,csv,xlsx,xls,doc,docx,zip` | Accepted extensions, checked by content |
| `PTAH_MODULE_COMPANY` | `false` | Companies, switcher and the `companyField` scope |
| `PTAH_MODULE_PERMISSIONS` | `false` | RBAC (turns the company scope on too) |
| `PTAH_PERMISSION_DRIVER` | `ptah` | `gate`: the gate of the application instead of the tables |
| `PTAH_PERMISSION_GATE_ABILITY` | `{identifier}.{action}` | The ability name of the `gate` driver |
| `PTAH_PERMISSION_CACHE` / `_CACHE_TTL` | `true` / `3600` | Cache of the permission map |
| `PTAH_COMPANY_SESSION_KEY` | `ptah_company_id` | Session key of the active company |
| `PTAH_MULTI_COMPANY` | `true` | Per-company roles count (otherwise only global ones) |
| `PTAH_PERMISSION_AUDIT` / `_AUDIT_DENIED` / `_AUDIT_MASTER` | `false` / `true` / `false` | Audit |
| `PTAH_PERMISSION_AUDIT_RETENTION_DAYS` | `90` | Window of `ptah:audit-prune` |
| `PTAH_PERMISSION_ALLOW_GUEST` | `false` | Guests pass |
| `PTAH_IMPERSONATION` | `false` | Enter as another user, from the Users screen |
| `PTAH_ADMIN_NAME` / `_EMAIL` / `_PASSWORD` | | The admin of `ptah:seed-defaults` (no password: a random one, shown once) |
| `PTAH_LOGO_DISK` | `public` | Disk of the company logos |
| `PTAH_STRUCTURE_EDITOR` / `PTAH_CONFIG_EDITOR` | `false` | Without RBAC: open the company/settings screens / the config editor |
| `PTAH_SETTINGS_PER_COMPANY` | `true` | System settings per company (otherwise global only) |
| `PTAH_MODULE_NOTIFICATIONS` | `false` | Notification centre |
| `PTAH_NAVBAR_NOTIFICATIONS` | (empty) | The bell: empty = static; `none` = no bell; other = the real one |
| `PTAH_NOTIFICATIONS_POLL` | `60s` | Bell polling (`1500ms`, `none`) |
| `PTAH_NOTIFICATIONS_DROPDOWN_LIMIT` | `20` | How many the bell lists |
| `PTAH_NOTIFICATIONS_RETENTION_DAYS` | `30` | Window of `ptah:notification-prune` |
| `PTAH_NOTIFICATIONS_BROADCAST` | `false` | Real-time event on each push |
| `PTAH_NOTIFICATIONS_QUEUE_CONNECTION` | (empty) | Queue connection of the rules (`sync` = in the request) |
| `PTAH_MODULE_AI_AGENT` | `false` | AI assistant |
| `PTAH_AI_SYSTEM_PROMPT` | `You are a helpful assistant.` | System prompt |
| `PTAH_AI_MAX_HISTORY` / `_MAX_STORED_MESSAGES` | `20` / `500` | Messages sent to the model / kept |
| `PTAH_AI_TOOL_RESULT_HISTORY_BYTES` | `8000` | Tool result kept in the conversation |
| `PTAH_AI_CONFIRMATION_TTL` | `30` | Minutes a confirmation card stays valid |
| `PTAH_AI_MAX_PREVIEW_ROWS` | `50` | Rows in a confirmable preview |
| `PTAH_AI_RATE_LIMIT` | `30` | Messages per minute per user |
| `PTAH_AI_STREAM` | `true` | SSE streaming |
| `PTAH_AI_MAX_MESSAGE_CHARS` / `_MAX_STEPS` | `8000` / `5` | Message size / tool steps per turn |
| `PTAH_AI_DAILY_TOKEN_LIMIT` | `0` | Daily token budget (0 = none) |
| `PTAH_AI_EXPOSE_SYSTEM_DETAILS` / `_NORMALIZE_TOOL_SCHEMA` | `false` / `true` | What `getSystemInfo` tells / tool schemas every provider accepts |
| `PTAH_AI_ATTACHMENTS` | `true` | Chat attachments |
| `PTAH_AI_ATTACH_MAX_KB` / `_MAX_FILES` / `_MAX_CHARS` | `8192` / `4` / `60000` | Attachment limits |
| `PTAH_AI_ATTACH_EXTENSIONS` | `png,jpg,jpeg,gif,webp,pdf,txt,md,csv,json,docx` | Extensions, narrowed by provider |
| `PTAH_AI_REQUEST_TIMEOUT` | `0` | Seconds to wait for the provider (0 = 30, or `PRISM_REQUEST_TIMEOUT`) |
| `PTAH_AI_FAKE_PROVIDER` | `false` | Offer the `fake` provider (no key, no network) |

`ptah.New(func(cfg *ptah.Config) { ... })` changes the same settings in code.

## Production

- A queued export, the notifications of a screen, and the broadcasts need `laravel queue:work`.
- `laravel schedule:work` deletes expired exports every hour. Schedule `ptah:audit-prune` and
  `ptah:notification-prune` yourself: they delete rows.
- Attachments and exports belong on a private disk. Downloads always go through the gate again.
- To update a screen in real time, `broadcast` in its config needs a WebSocket server, such as Reverb.
  Call `ptah.ScreenChanged(r, "orders")` when your own code writes.

## MySQL

Add the driver of the framework to `bootstrap/app.go`, and point `DATABASE_URL` at the database. Nothing else
changes: the migrations, the screens, and the commands are the same.

```go
import "go.laravel.com/db/mysql"

Drivers: []db.Driver{mysql.Driver},
```

```ini
DATABASE_URL=mysql://user:password@127.0.0.1:3306/shop
```

What the database itself does differently:

- The search and the filters ignore accents as well as case (`manha` finds `manhã`), with the usual
  `utf8mb4_unicode_ci` collation. On PostgreSQL only case is ignored.
- Empty values come first in an ascending order. On PostgreSQL they come last.
- A `datetime` has no time zone, so the API sends it without one.
- `tinyint(1)` is a boolean. Any other `tinyint` that holds 0 or 1 is read as one too: use `smallint` for a
  small number.
- The id of a new record has to be an `auto_increment`. A table whose key the database fills in another way, such
  as a UUID by default, can be listed and edited, but not receive new records.
- The SQL that you write yourself, in hooks, tools, and lookups, is sent as it is: write it for MySQL.

MariaDB is not supported yet, nor is SQLite.

## Security

- A query only has columns and tables that exist in the database; every value is a parameter.
- A column that is hidden, denied by a permission, or a password never reaches the browser, a filter, a
  template, or an export.
- The company of a person is part of every query and write, and of the search of a dropdown.
- Cells are escaped. `colsMetodoRaw` is the only way out: escape what comes from the row yourself.
- Uploads are checked by content, and an SVG is never an image.

## Differences from ptah for PHP

- PostgreSQL and MySQL only, and no Livewire or Bootstrap: the pages are React or Vue.
- Hooks, gates, formulas, and sources are Go code. The config of a PHP application opens, and
  `ptah:check` lists the names it still needs.
- The pages of the PHP package for its own documentation do not exist here; use `ptah:docs`.

## Versioning

[Semantic versioning](https://semver.org), with 0.x minors that may change the Go API. See the
[changelog](CHANGELOG.md).

## License

MIT. See [LICENSE](LICENSE).
