package ptah_test

import (
	"go/format"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"

	"github.com/jonytonet/laravel-go-ptah"
)

// workshop is a new application on disk, as `laravel new` writes it, and an
// application in memory whose commands change it.
type workshop struct {
	t      *testing.T
	client *laraveltest.Client
	root   string
}

func newWorkshop(t *testing.T) workshop {
	t.Helper()
	root := t.TempDir()
	if err := os.CopyFS(root, os.DirFS("testdata/skeleton")); err != nil {
		t.Fatal(err)
	}
	w := workshop{t: t, root: root, client: newApp(t, ptah.New(), laraveltest.Env(map[string]string{"APP_BASE_PATH": root}))}
	w.write("go.mod", "module shop\n\ngo 1.27\n")
	// How the command becomes available, before the first install.
	app := strings.Replace(w.read("bootstrap/app.go"), "import (\n", "import (\n\t\"github.com/jonytonet/laravel-go-ptah\"\n", 1)
	app = strings.ReplaceAll(app, `"app/`, `"shop/`)
	w.write("bootstrap/app.go", strings.Replace(app, "\t\tServices:", "\t\tPackages: []laravel.Package{ptah.New()},\n\t\tServices:", 1))
	return w
}

func (w workshop) write(name, text string) {
	w.t.Helper()
	if err := os.WriteFile(filepath.Join(w.root, name), []byte(text), 0o644); err != nil {
		w.t.Fatal(err)
	}
}

func (w workshop) read(name string) string {
	w.t.Helper()
	data, err := os.ReadFile(filepath.Join(w.root, name))
	if err != nil {
		w.t.Fatal(err)
	}
	return strings.ReplaceAll(string(data), "\r\n", "\n")
}

func (w workshop) run(line string) *laraveltest.CommandResult {
	w.t.Helper()
	return w.client.Command(line).AssertSuccessful()
}

func (w workshop) has(name string, texts ...string) {
	w.t.Helper()
	source := w.read(name)
	for _, text := range texts {
		if !strings.Contains(source, text) {
			w.t.Errorf("%s does not have %q:\n%s", name, text, source)
		}
	}
}

func (w workshop) lacks(name string, texts ...string) {
	w.t.Helper()
	source := w.read(name)
	for _, text := range texts {
		if strings.Contains(source, text) {
			w.t.Errorf("%s has %q:\n%s", name, text, source)
		}
	}
}

// files reads the whole application, and checks that each Go file parses and
// is formatted.
func (w workshop) files() map[string]string {
	w.t.Helper()
	out := map[string]string{}
	err := fs.WalkDir(os.DirFS(w.root), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		out[name] = w.read(name)
		if filepath.Ext(name) == ".go" {
			if formatted, err := format.Source([]byte(out[name])); err != nil || string(formatted) != out[name] {
				w.t.Errorf("%s is not well formed (%v):\n%s", name, err, out[name])
			}
		}
		return nil
	})
	if err != nil {
		w.t.Fatal(err)
	}
	return out
}

func (w workshop) migration(name string) string {
	w.t.Helper()
	found, _ := filepath.Glob(filepath.Join(w.root, "database/migrations/*_"+name+".go"))
	if len(found) != 1 {
		w.t.Fatalf("found %d migrations named %s", len(found), name)
	}
	return "database/migrations/" + filepath.Base(found[0])
}

// An application that lists another package, on one line.
func TestForgeBesidesAnotherPackage(t *testing.T) {
	w := newWorkshop(t)
	app := strings.Replace(w.read("bootstrap/app.go"), "\t\"github.com/jonytonet/laravel-go-ptah\"\n", "", 1)
	w.write("bootstrap/app.go", strings.Replace(app, "{ptah.New()}", "{other.Package()}", 1))
	w.run("ptah:install --skip-npm")
	w.has("bootstrap/app.go", "other.Package(),", "screens.Package(),", `"shop/screens"`)
}

func TestInstallSpeaksTheLanguageOfTheApplication(t *testing.T) {
	for locale, want := range map[string]string{"pt_BR": "pt_BR", `"pt-BR"`: "pt_BR", "en": "en", "es": "en"} {
		t.Run(locale, func(t *testing.T) {
			w := newWorkshop(t)
			w.write(".env.example", "APP_NAME=Shop\nAPP_LOCALE="+locale+"\n")
			w.run("ptah:install --skip-npm")
			w.has(".env.example", "PTAH_LOCALE="+want)
		})
	}
}

func TestInstallAndForge(t *testing.T) {
	w := newWorkshop(t)
	w.run("ptah:install --skip-npm")
	w.has("bootstrap/app.go", `"shop/screens"`, "Packages: []laravel.Package{screens.Package()},")
	w.lacks("bootstrap/app.go", "ErrorPage", "laravel-go-ptah")
	w.has("screens/screens.go", `"shop/models"`, "ptah.Auth[models.User](ptah.New(), ")
	w.has("resources/views/app.html", "<html {{ptahAttributes}}>", `content="{{csrfToken}}"`, "boxicons", "{{ptahHead}}\n    </head>")
	w.has("resources/views/errors/404.html", `{{template "ptah::errors.layout" .}}`)
	w.has("package.json", `"@ptah-ui/kit": "^0.5.0",`)
	w.has(".env.example", "PTAH_LOCALE=en")
	w.has("resources/js/pages/Ptah/Login.tsx", "PtahLogin")
	w.has("resources/js/pages/Ptah/Admin/Roles.tsx", "PtahRoles")

	installed := w.files()
	w.run("ptah:install --skip-npm")
	if !maps.Equal(installed, w.files()) {
		t.Error("the second install changed files")
	}

	page := "resources/js/pages/Ptah/Crud.tsx"
	w.write(page, "// mine\n")
	w.run("ptah:install --skip-npm").AssertErrorOutputContains("Kept " + page)
	w.has(page, "// mine")
	w.run("ptah:install --skip-npm --force")
	w.lacks(page, "// mine")

	const forge = `ptah:forge Product --fields="name:string(120),price:decimal(10,2):nullable,customer_id:foreignId,status:enum(draft|sent):default(draft),meta:json:nullable" --api --factory`
	w.run(forge)
	w.has(w.migration("create_products_table"), "func createProductsTable(ctx context.Context) error {", `schema.Create(ctx, "products"`,
		`table.String("name").Length(120)`, "table.Timestamps()", "table.SoftDeletes()")
	w.has("database/migrations/migrations.go", `_create_products_table", Run: createProductsTable},`)
	w.has("models/product.go", `"go.laravel.com/numeric"`, "model.Model", "DeletedAt")
	w.lacks("models/product.go", "TableName")
	w.has("database/factories/product.go", `fake.Pick("draft", "sent")`, `"shop/models"`)
	w.has("database/seeders/seeders.go", `{Name: "products", Run: seedProducts, WithoutEvents: true},`)
	w.has("routes/api.go", `route.Get("/products/{id}", productsapi.Show)`, `"shop/handlers/productsapi"`, `"go.laravel.com/auth"`)
	w.has("handlers/productsapi/productsapi.go", `rule.Exists("customers", "id")`, "func document(value any)", `item.DeletedAt != nil`)
	w.has("screens/screens.go", `ptah.NewScreen("products", "products").Page("/products"),`)
	document := decode(w.read("docs/openapi/products.json"))
	if got := dig(document, "components.schemas.ProductInput.required"); len(got.([]any)) != 2 {
		t.Errorf("required: %v", got)
	}

	// Again: everything is kept.
	forged := w.files()
	w.run(forge).AssertErrorOutputContains("Kept the config of products")
	if !maps.Equal(forged, w.files()) {
		t.Error("the second forge changed files")
	}

	w.run("ptah:field Product add sku:string(20):unique --dry-run").AssertErrorOutputContains("Nothing was written.")
	if !maps.Equal(forged, w.files()) {
		t.Error("the dry run changed files")
	}
	w.run("ptah:field Product add ship_at timestamp nullable")
	w.has(w.migration("add_ship_at_to_products_table"), `schema.Alter(ctx, "products"`, `table.TimestampTZ("ship_at").Nullable()`)
	w.has("models/product.go", "ShipAt     *time.Time")
	w.has("database/factories/product.go", `"time"`, "ShipAt:")
	w.has("handlers/productsapi/productsapi.go", "validation.Sometimes[*time.Time]", "form.ShipAt,", `"ship_at":`)
	if got := dig(decode(w.read("docs/openapi/products.json")), "components.schemas.Product.properties.ship_at.format"); got != "date-time" {
		t.Errorf("ship_at in the document: %v", got)
	}
	added := w.files()
	w.run("ptah:field Product add ship_at:timestamp:nullable")
	if !maps.Equal(added, w.files()) {
		t.Error("the second ptah:field changed files")
	}

	// With a service, the API goes through it, and ptah:field still finds its place.
	w.run(`ptah:forge Coupon --fields="code:string(20)" --api --service`)
	w.has("services/coupon.go", "type CouponService struct{}", `WhereNull("deleted_at").Find(ctx, id)`, `"go.laravel.com/pagination"`)
	w.has("handlers/couponsapi/couponsapi.go", "var service services.CouponService", `service.Find(r, r.PathValue("id"))`, "service.Delete(r, &item)")
	w.lacks("handlers/couponsapi/couponsapi.go", "model.", "func find(")
	w.run("ptah:field Coupon add amount:integer")
	w.has("handlers/couponsapi/couponsapi.go", "form.Amount,", `"amount":`)
	w.lacks("handlers/productsapi/productsapi.go", "services")

	// A table that exists, with a name that is not the one of the model.
	w.run("ptah:forge Purchase --table orders --db").AssertErrorOutputContains("no migration")
	w.has("models/purchase.go", `func (Purchase) TableName() string { return "orders" }`, "Due", "*date.Date", "DeletedAt")
	w.lacks("models/purchase.go", "CreatedAt")
	w.client.Command("ptah:forge Ghost --db").AssertFailed().AssertErrorOutputContains("does not exist")
	w.client.Command("ptah:field Ghost add x:string").AssertFailed()
	w.client.Command("ptah:field Product drop name").AssertFailed().AssertErrorOutputContains("loses data")

	w.run("ptah:settings:install")
	w.run("ptah:settings:install")
	w.has("screens/screens.go", "Settings(Settings...).\n\t\tScreens(All...)")

	w.write("shop.json", `{"module": "Catalog", "entities": {"Brand": {"fields": "name:string"}, "Tag": {"fields": "name:string"}}}`)
	w.run("ptah:blueprint shop.json --dry-run").AssertOutputContains("the group Catalog, with Brand, Tag")
	w.files()
}

func TestForgedConfig(t *testing.T) {
	w := newWorkshop(t)
	w.run(`ptah:forge City --fields="nome:string(80):label=City,preco:decimal(10,2):nullable,status:enum(open|closed):default(open)" --no-soft-deletes`)
	var config string
	if err := db.From(w.client.Context()).QueryRowContext(w.client.Context(), ptah.ForDatabase(w.client.Context(), "select config::text from crud_configs where model = 'cities'")[0]).Scan(&config); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]any{
		"displayName": "Cities", "displayNameSingular": "City", "permissions.permissionIdentifier": "pageCity", "uiPreferences.defaultSort": "nome",
		"cols.0.colsNomeFisico": "id", "cols.1.colsNomeLogico": "City", "cols.1.colsRequired": true, "cols.1.colsValidations.0": "maxLength:80",
		"cols.2.colsNomeLogico": "Preço", "cols.2.colsRenderer": "money", "cols.2.colsRequired": false,
		"cols.3.colsTipo": "select", "cols.3.colsSelect.Open": "open", "cols.3.colsSelectOrder.1": "closed", "cols.3.colsDefaultValue": "open",
	} {
		if got := dig(decode(config), path); got != want {
			t.Errorf("%s: got %v, want %v", path, got, want)
		}
	}
	// ptah:forge registers ptah by itself when ptah:install did not run.
	w.has("bootstrap/app.go", "screens.Package()")
	w.files()
}

func TestInstallWithVue(t *testing.T) {
	w := newWorkshop(t)
	w.run("ptah:install --skip-npm --stack vue --no-auth")
	w.has("resources/views/app.html", `{{vite "resources/js/app.ts" (print "resources/js/pages/" .Component ".vue")}}`)
	w.lacks("resources/views/app.html", "viteReactRefresh")
	w.has("vite.config.ts", "import vue from '@vitejs/plugin-vue';", "        vue(),", "'resources/js/app.ts'")
	w.has("tsconfig.json", `"resources/js/**/*.vue"`)
	w.has("package.json", `"vue": `, `"@inertiajs/vue3": `, `"@vitejs/plugin-vue": `)
	w.has("screens/screens.go", "return ptah.New().\n\t\tScreens(All...)")
	w.has("resources/js/ptah/PtahShell.vue", "PtahLayout")
	if _, err := os.Stat(filepath.Join(w.root, "resources/js/pages/Ptah/Login.vue")); err == nil {
		t.Error("--no-auth published the login")
	}
	installed := w.files()
	// The stack is remembered.
	w.run("ptah:install --skip-npm --no-auth")
	if !maps.Equal(installed, w.files()) {
		t.Error("the second install changed files")
	}
	w.client.Command("ptah:install --stack svelte").AssertFailed().AssertErrorOutputContains("react or vue")
}
