package ptah

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"slices"
	"strings"

	laravel "go.laravel.com"
	"go.laravel.com/console"
	"go.laravel.com/str"
)

func generatorCommands() []laravel.Command {
	return []laravel.Command{&installCommand{}, &settingsInstallCommand{}, &forgeCommand{}, &fieldCommand{}, &blueprintCommand{}}
}

// forgeCommand writes everything a new screen needs.
type forgeCommand struct {
	fields, table                                             string
	noSoftDeletes, force, db, api, service, factory, hideMenu bool
}

func (*forgeCommand) Name() string        { return "ptah:forge" }
func (*forgeCommand) Description() string { return "Create a screen: its migration, model, and config" }

func (*forgeCommand) Arguments() []laravel.Argument {
	return []laravel.Argument{{Name: "ENTITY", Description: "The name of the model, such as Product or OrderItem", Required: true}}
}

func (f *forgeCommand) Flags(flags *flag.FlagSet) {
	flags.StringVar(&f.fields, "fields", "", "The `columns`, as in name:string(120),price:decimal(10,2):nullable,status:enum(draft|published):default(draft)")
	flags.StringVar(&f.table, "table", "", "The `table`, when it is not the plural of the entity")
	flags.BoolVar(&f.noSoftDeletes, "no-soft-deletes", false, "Create the table without deleted_at")
	flags.BoolVar(&f.force, "force", false, "Replace the files and the config that exist")
	flags.BoolVar(&f.db, "db", false, "Read the columns of a table that exists, instead of --fields")
	flags.BoolVar(&f.api, "api", false, "Also write a JSON API and its OpenAPI document")
	flags.BoolVar(&f.service, "service", false, "Also write a service with the rules of the entity; the JSON API uses it")
	flags.BoolVar(&f.factory, "factory", false, "Also write a factory and a seeder")
	flags.BoolVar(&f.hideMenu, "no-menu", false, "Leave the screen out of the menu")
}

// forged is what a run of ptah:forge writes.
type forged struct {
	*project
	entity, table string
	fields        []forgeField
	// managed are the timestamps the table has.
	managed []string
	// service puts the reads and writes of the API in a file of their own.
	service bool
}

func (f *forged) softDeletes() bool { return slices.Contains(f.managed, "deleted_at") }

func (f *forgeCommand) Run(ctx context.Context, c *console.Console) error {
	entity := c.Args[0]
	if !forgeEntity.MatchString(entity) {
		return console.Usagef("the entity %q is not valid: use PascalCase, as in Product or OrderItem", entity)
	}
	p, err := projectOf(ctx, c, f.force)
	if err != nil {
		return err
	}
	out := &forged{project: p, entity: entity, service: f.service, table: firstFilled(f.table, plural(snake(entity)))}
	if !forgeColumn.MatchString(out.table) {
		return console.Usagef("the table %q is not valid", out.table)
	}
	if f.db {
		err = out.readTable(ctx)
	} else if f.fields == "" {
		return console.Usagef(`give the columns with --fields="name:type,...", or --db to read a table that exists`)
	} else {
		out.managed = []string{"created_at", "updated_at"}
		if !f.noSoftDeletes {
			out.managed = append(out.managed, "deleted_at")
		}
		out.fields, err = parseFields(f.fields)
	}
	if err != nil {
		return err
	}
	if ok, err := newCatalog("", nil).hasTable(ctx, "crud_configs"); err != nil || !ok {
		return orMissing(err, "the table crud_configs does not exist yet: run `laravel migrate` first")
	}

	steps := []func() error{}
	if f.db {
		c.Infof("The table %s exists: no migration.", out.table)
	} else {
		steps = append(steps, out.migration)
	}
	steps = append(steps, out.model)
	if f.factory {
		steps = append(steps, out.factory, out.seeder)
	}
	if f.service {
		steps = append(steps, out.serviceLayer)
	}
	if f.api {
		steps = append(steps, out.apiHandlers, out.apiRoutes, out.openAPI)
	}
	steps = append(steps, func() error { return out.screen(f.hideMenu) }, out.pages, func() error { return out.config(ctx) })
	for _, step := range steps {
		if err := step(); err != nil {
			return err
		}
	}
	if f.db {
		c.Successf("Done. Run `npm run build`, start the server again, and open /%s.", out.table)
	} else {
		c.Successf("Done. Run `laravel migrate` and `npm run build`, start the server again, and open /%s.", out.table)
	}
	return nil
}

func orMissing(err error, message string) error {
	if err != nil {
		return err
	}
	return errors.New(message)
}

var databaseKinds = map[string]string{
	"character varying": "string", "character": "char", "integer": "integer", "bigint": "biginteger", "smallint": "smallinteger",
	"numeric": "decimal", "real": "float", "double precision": "double", "boolean": "boolean", "date": "date",
	"timestamp without time zone": "datetime", "timestamp with time zone": "timestamp", "time without time zone": "time",
	"json": "json", "jsonb": "jsonb",
}

// readTable describes a table that exists. What has no type here is a text.
func (f *forged) readTable(ctx context.Context) error {
	rows, err := selectRecords(ctx, frag(`select column_name::text as name, data_type::text as kind, is_nullable::text as nullable, column_default::text as fallback,
		character_maximum_length::bigint as size, numeric_precision::bigint as "precision", numeric_scale::bigint as scale
		from information_schema.columns where table_schema = 'public' and table_name = ? order by ordinal_position`, f.table))
	if err != nil {
		return err
	}
	for _, row := range rows {
		name := textAt(row, "name")
		if slices.Contains(filledColumns, name) {
			if strings.HasSuffix(name, "_at") {
				f.managed = append(f.managed, name)
			}
			continue
		}
		field := forgeField{name: name, kind: firstFilled(databaseKinds[textAt(row, "kind")], "text"), nullable: row["nullable"] == "YES"}
		if kind := textAt(row, "kind"); field.kind == "text" && kind != "text" {
			f.console.Warnf("%s.%s is of type %s, which has no field of its own: it is treated as a text.", f.table, name, kind)
		}
		number := func(key string, fallback int64) int64 {
			if n, ok := intOf(row[key]); ok {
				return n
			}
			return fallback
		}
		switch field.kind {
		case "string":
			field.size = number("size", 255)
		case "char":
			field.size = number("size", 1)
		case "decimal":
			field.precision, field.scale = number("precision", 10), number("scale", 2)
		}
		field.fallback = defaultOf(textAt(row, "fallback"))
		f.fields = append(f.fields, field)
	}
	if len(f.fields) == 0 {
		return fmt.Errorf("the table %q does not exist in the public schema, or has only the columns ptah fills in", f.table)
	}
	return nil
}

// defaultOf reads the default of a column, such as 'open'::character varying;
// nil for an expression.
func defaultOf(raw string) *string {
	value, _, _ := strings.Cut(strings.TrimSpace(raw), "::")
	value = strings.TrimSpace(value)
	if value == "" || strings.Contains(raw, "(") || strings.EqualFold(value, "null") {
		return nil
	}
	if len(value) > 1 && value[0] == '\'' && value[len(value)-1] == '\'' {
		value = strings.ReplaceAll(value[1:len(value)-1], "''", "'")
	}
	return &value
}

func (f *forged) migration() error {
	name := "create_" + f.table + "_table"
	if old := f.migrationNamed(name); old != "" {
		if !f.force {
			f.console.Warnf("Kept %s; --force replaces it.", old)
			return nil
		}
		source, err := f.goSource(old, "package migrations", fmt.Sprintf("func %s(ctx context.Context) error {\n%s\n}\n", str.Camel(name), f.migrationBody()))
		if err != nil {
			return err
		}
		return f.place(old, source)
	}
	file, err := f.addMigration(name, f.migrationBody())
	if err == nil {
		f.console.Successf("Created %s.", file)
	}
	return err
}

func (f *forged) migrationBody() string {
	var lines strings.Builder
	for i := range f.fields {
		lines.WriteString(f.fields[i].columnLine() + "\n")
	}
	lines.WriteString("table.Timestamps()\n")
	if f.softDeletes() {
		lines.WriteString("table.SoftDeletes()\n")
	}
	return fmt.Sprintf("return schema.Create(ctx, %q, func(table *schema.Blueprint) {\ntable.ID()\n%s})", f.table, lines.String())
}

func (f *forged) modelFile() string { return "models/" + snake(f.entity) + ".go" }

func (f *forged) model() error {
	var out strings.Builder
	fmt.Fprintf(&out, "// %s is a row of %s.\ntype %s struct {\nmodel.Model\n\nID int64 `json:\"id\"`\n", f.entity, f.table, f.entity)
	for i := range f.fields {
		out.WriteString(f.fields[i].modelLine() + "\n")
	}
	for _, column := range f.managed {
		moment := forgeField{name: column, kind: "timestamp", nullable: true}
		out.WriteString(moment.modelLine() + "\n")
	}
	out.WriteString("}\n")
	if str.Plural(str.Snake(f.entity)) != f.table {
		fmt.Fprintf(&out, "\nfunc (%s) TableName() string { return %q }\n", f.entity, f.table)
	}
	return f.placeGo(f.modelFile(), "package models", out.String())
}

func (p *project) placeGo(name, clause, body string) error {
	source, err := p.goSource(name, clause, body)
	if err != nil {
		return err
	}
	return p.place(name, source)
}

func (f *forged) factory() error {
	var lines strings.Builder
	for i := range f.fields {
		if value := f.fields[i].fake(); value != "" {
			lines.WriteString(f.fields[i].goName() + ": " + value + ",\n")
		}
	}
	return f.placeGo("database/factories/"+snake(f.entity)+".go", "package factories", fmt.Sprintf(
		"var %s = factory.New(func(fake *factory.Faker) models.%[1]s {\nreturn models.%[1]s{\n%s}\n})\n", f.entity, lines.String()))
}

func (f *forged) seeder() error {
	function := "seed" + str.Studly(f.table)
	err := f.placeGo("database/seeders/"+f.table+".go", "package seeders", fmt.Sprintf(
		"func %s(ctx context.Context) error {\n_, err := factories.%s.CreateMany(ctx, 10)\n\nreturn err\n}\n", function, f.entity))
	if err != nil {
		return err
	}
	return f.addToList("database/seeders/seeders.go", "All", "Run: "+function+",", fmt.Sprintf("{Name: %q, Run: %s, WithoutEvents: true}", f.table, function))
}

// apiPackage is a package of its own, so it never meets the handlers the
// developer already has for the table.
func (f *forged) apiPackage() string { return strings.ReplaceAll(f.table, "_", "") + "api" }

func (f *forged) apiFile() string { return "handlers/" + f.apiPackage() + "/" + f.apiPackage() + ".go" }

const apiTemplate = `func Index(r *web.Request) *web.Response {
	page, err := model.Query[models.ENTITY]().LIVE.OrderBy("id").Paginate(r, r.Page(25))
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(page)
}

func Show(r *web.Request) *web.Response {
	item, err := find(r)
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(item)
}

func Store(r *web.Request) *web.Response {
	form, err := r.Validate[StoreENTITY]()
	if err != nil {
		return web.Fail(err)
	}

	item := models.ENTITY{
VALUES
	}
	if err := model.Create(r, &item); err != nil {
		return web.Fail(err)
	}

	return web.Created(item)
}

// Update changes only the fields the request sends.
func Update(r *web.Request) *web.Response {
	item, err := find(r)
	if err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[UpdateENTITY]()
	if err != nil {
		return web.Fail(err)
	}
	if err := model.Update(r, &item, db.Values{
CHANGES
	}); err != nil {
		return web.Fail(err)
	}

	return web.JSON(item)
}

func Destroy(r *web.Request) *web.Response {
	item, err := find(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := REMOVE; err != nil {
		return web.Fail(err)
	}

	return web.NoContent()
}

func find(r *web.Request) (models.ENTITY, error) {
	item, err := model.FromRoute[models.ENTITY](r, "id")
TRASHED

	return item, err
}
`

const serviceTemplate = `// ENTITYService has the rules of TABLE. The JSON API goes through it, and so
// can jobs, commands, and other handlers. Its zero value is ready to use.
type ENTITYService struct{}

// List returns a page of TABLE, by ID.
func (ENTITYService) List(ctx context.Context, page pagination.Page) (*pagination.Paginator[models.ENTITY], error) {
	return model.Query[models.ENTITY]().LIVE.OrderBy("id").Paginate(ctx, page)
}

// Find returns a record, or an error that answers with 404.
func (ENTITYService) Find(ctx context.Context, id any) (models.ENTITY, error) {
	return model.Query[models.ENTITY]().LIVE.Find(ctx, id)
}

func (ENTITYService) Create(ctx context.Context, item *models.ENTITY) error {
	return model.Create(ctx, item)
}

// Update changes only the columns in changes.
func (ENTITYService) Update(ctx context.Context, item *models.ENTITY, changes db.Values) error {
	return model.Update(ctx, item, changes)
}

DELETES
func (ENTITYService) Delete(ctx context.Context, item *models.ENTITY) error {
	return REMOVE
}
`

func (f *forged) serviceFile() string { return "services/" + snake(f.entity) + ".go" }

func (f *forged) serviceLayer() error {
	live, deletes, remove := "", "// Delete deletes the record.", "model.Delete(ctx, item)"
	if f.softDeletes() {
		live, deletes, remove = `WhereNull("deleted_at").`, "// Delete moves the record to the trash.", `model.Update(ctx, item, db.Values{"deleted_at": date.Now(ctx)})`
	}
	return f.placeGo(f.serviceFile(), "package services",
		strings.NewReplacer("ENTITY", f.entity, "TABLE", f.table, "LIVE.", live, "DELETES", deletes, "REMOVE", remove).Replace(serviceTemplate))
}

func (f *forged) apiHandlers() error {
	var out strings.Builder
	input := func(name string, update bool) {
		var fields, rules strings.Builder
		for i := range f.fields {
			fields.WriteString(f.fields[i].inputLine(update) + "\n")
			if line := f.fields[i].ruleLine(update); line != "" {
				rules.WriteString(line + ",\n")
			}
		}
		fmt.Fprintf(&out, "type %s struct {\n%s}\n\nfunc (f *%[1]s) Rules() validation.Rules {\nreturn validation.For(f,\n%[3]s)\n}\n\n", name, fields.String(), rules.String())
	}
	input("Store"+f.entity, false)
	input("Update"+f.entity, true)

	var values, changes strings.Builder
	for i := range f.fields {
		values.WriteString(f.fields[i].createdLine() + ",\n")
		fmt.Fprintf(&changes, "%q: form.%s,\n", f.fields[i].name, f.fields[i].goName())
	}
	live, trashed, remove := "", "", "model.Delete(r, &item)"
	if f.softDeletes() {
		live = `WhereNull("deleted_at").`
		trashed = "if err == nil && item.DeletedAt != nil {\nerr = web.Errorf(http.StatusNotFound, \"Not Found\")\n}\n"
		remove = `model.Update(r, &item, db.Values{"deleted_at": date.Now(r)})`
	}
	parts := []string{"ENTITY", f.entity, "LIVE.", live, "TRASHED\n", trashed, "REMOVE", remove, "VALUES\n", values.String(), "CHANGES\n", changes.String()}
	template := apiTemplate
	if f.service {
		template, _, _ = strings.Cut(template, "\nfunc find(")
		template = "// The rules are in " + f.serviceFile() + ".\nvar service services.ENTITYService\n\n" + strings.NewReplacer(
			`model.Query[models.ENTITY]().LIVE.OrderBy("id").Paginate(`, "service.List(", "find(r)", `service.Find(r, r.PathValue("id"))`,
			"model.Create(", "service.Create(", "model.Update(", "service.Update(", "REMOVE", "service.Delete(r, &item)").Replace(template)
	}
	out.WriteString(strings.NewReplacer(parts...).Replace(template))
	if slices.ContainsFunc(f.fields, func(field forgeField) bool { return field.isJSON() && field.pointer() }) {
		out.WriteString(documentFunc)
	}
	return f.placeGo(f.apiFile(), "// Package "+f.apiPackage()+" is the JSON API of "+f.table+".\npackage "+f.apiPackage(), out.String())
}

func (f *forged) apiRoutes() error {
	const name = "routes/api.go"
	pkg := f.apiPackage()
	block := func(route string) string {
		return strings.NewReplacer("ROUTE", route, "TABLE", f.table, "PKG", pkg).Replace(`ROUTE.Middleware(auth.Authenticate{}).Group(func(ROUTE *routing.Router) {
	ROUTE.Get("/TABLE", PKG.Index)
	ROUTE.Post("/TABLE", PKG.Store)
	ROUTE.Get("/TABLE/{id}", PKG.Show)
	ROUTE.Put("/TABLE/{id}", PKG.Update)
	ROUTE.Delete("/TABLE/{id}", PKG.Destroy)
})
`)
	}
	source := f.read(name)
	if strings.Contains(source, pkg+".Index") {
		f.console.Infof("%s already has the routes of %s.", name, f.table)
		return nil
	}
	file, err := f.open(name)
	if err != nil && source != "" {
		return err
	}
	if err == nil {
		if api := file.function("API", ""); api != nil && len(api.Type.Params.List) > 0 && len(api.Type.Params.List[0].Names) > 0 {
			file.insert(api.Body.Lbrace+1, "\n"+block(api.Type.Params.List[0].Names[0].Name)+"\n")
			file.addImport("go.laravel.com/auth", "go.laravel.com/routing", f.module+"/handlers/"+pkg)
			if err := file.save(); err != nil {
				return err
			}
			f.console.Successf("%s: added /api/%s.", name, f.table)
			if !strings.Contains(f.read("bootstrap/app.go"), "Tokens") {
				f.console.Warn("The API has no session, and fails until people can sign in to it: set m.Tokens in the Middleware of bootstrap/app.go, and create the table of the tokens.")
			}
			return nil
		}
	}
	f.console.Warnf("There is no func API(route *routing.Router, ...) in %s. Add these routes:", name)
	f.console.Line(block("route"))
	return nil
}

func (f *forged) openAPIFile() string { return "docs/openapi/" + f.table + ".json" }

func (f *forged) openAPI() error {
	reference := func(name string) object {
		return object{"application/json": object{"schema": object{"$ref": "#/components/schemas/" + name}}}
	}
	answer := func(description, name string) object {
		return object{"description": description, "content": reference(name)}
	}
	properties, input, required := object{"id": object{"type": "integer", "format": "int64", "readOnly": true}}, object{}, []string{}
	for i := range f.fields {
		field := &f.fields[i]
		properties[field.name], input[field.name] = field.openAPIType(), field.openAPIType()
		if field.needed() {
			required = append(required, field.name)
		}
	}
	for _, column := range f.managed {
		properties[column] = object{"type": []string{"string", "null"}, "format": "date-time", "readOnly": true}
	}
	missing, body := object{"description": "Not found"}, object{"required": true, "content": reference(f.entity + "Input")}
	deletes := "Deletes the record."
	if f.softDeletes() {
		deletes = "Moves the record to the trash."
	}
	document := object{
		"openapi": "3.1.0", "info": object{"title": fieldLabel(plural(snake(f.entity))), "version": "1.0.0"},
		"servers": []any{object{"url": "/api"}}, "security": []any{object{"bearer": []any{}}},
		"paths": object{
			"/" + f.table: object{
				"get": object{
					"operationId": "list" + f.entity, "summary": "Lists " + f.table + ", 25 per page",
					"parameters": []any{object{"name": "page", "in": "query", "schema": object{"type": "integer", "minimum": 1}}},
					"responses": object{"200": object{"description": "A page", "content": object{"application/json": object{"schema": object{
						"type": "object", "properties": object{"data": object{"type": "array", "items": object{"$ref": "#/components/schemas/" + f.entity}}},
					}}}}},
				},
				"post": object{"operationId": "create" + f.entity, "requestBody": body, "responses": object{"201": answer("Created", f.entity), "422": answer("Invalid data", "ValidationError")}},
			},
			"/" + f.table + "/{id}": object{
				"parameters": []any{object{"name": "id", "in": "path", "required": true, "schema": object{"type": "integer", "format": "int64"}}},
				"get":        object{"operationId": "show" + f.entity, "responses": object{"200": answer("The record", f.entity), "404": missing}},
				"put": object{"operationId": "update" + f.entity, "description": "Changes only the fields the request sends.", "requestBody": body,
					"responses": object{"200": answer("The record", f.entity), "404": missing, "422": answer("Invalid data", "ValidationError")}},
				"delete": object{"operationId": "delete" + f.entity, "description": deletes, "responses": object{"204": object{"description": "Deleted"}, "404": missing}},
			},
		},
		"components": object{
			"securitySchemes": object{"bearer": object{"type": "http", "scheme": "bearer"}},
			"schemas": object{
				f.entity:           object{"type": "object", "properties": properties},
				f.entity + "Input": object{"type": "object", "properties": input, "required": required},
				"ValidationError": object{"type": "object", "properties": object{
					"message": object{"type": "string"}, "errors": object{"type": "object", "additionalProperties": object{"type": "array", "items": object{"type": "string"}}},
				}},
			},
		},
	}
	return f.place(f.openAPIFile(), indentedJSON(document))
}

func indentedJSON(v any) string {
	data, _ := json.MarshalIndent(v, "", "    ")
	return string(data) + "\n"
}

const screensFile = "screens/screens.go"

// screenList is the file that registers ptah in the application.
func (p *project) screenList(withAuth bool) (string, error) {
	created := "ptah.New()"
	imports := []string{packagePath}
	if withAuth {
		created = `ptah.Auth[models.User](ptah.New(), ptah.AuthConfig{Home: "/dashboard"})`
		imports = append(imports, p.module+"/models")
	}
	return formatGo(screensFile, "// Package screens registers ptah and its screens.\npackage screens\n\n"+p.importBlock(imports)+`

// Package is ptah as the application uses it: add its gate, its widgets, and
// the rest here. bootstrap/app.go lists it in Packages.
func Package() *ptah.Ptah {
	return `+created+`.
		Screens(All...)
}

// All are the screens. ptah:forge adds each new one.
var All = []*ptah.Screen{}
`)
}

func (p *project) hasUsers() bool {
	return strings.Contains(p.read("models/user.go"), "type User struct")
}

func (f *forged) screen(hidden bool) error {
	if !f.exists(screensFile) {
		source, err := f.screenList(f.hasUsers())
		if err != nil {
			return err
		}
		if err := f.place(screensFile, source); err != nil {
			return err
		}
		if err := f.wirePackage(); err != nil {
			return err
		}
	}
	marker, entry := fmt.Sprintf("ptah.NewScreen(%q", f.table), fmt.Sprintf(`ptah.NewScreen(%q, %[1]q).Page("/%[1]s")`, f.table)
	if hidden {
		entry += ".HideFromMenu()"
	}
	if strings.Contains(f.read(screensFile), marker) {
		f.console.Infof("%s already has the screen %s.", screensFile, f.table)
		return nil
	}
	if err := f.addToList(screensFile, "All", marker, entry); err != nil {
		return err
	}
	f.console.Successf("%s: added the screen %s.", screensFile, f.table)
	return nil
}

// pages publishes the page of the screens, when ptah:install did not.
func (f *forged) pages() error {
	names := []string{"pages/Ptah/Crud.tsx", "ptah/layout.tsx"}
	if f.usesVue() {
		names = []string{"pages/Ptah/Crud.vue", "ptah/PtahShell.vue"}
	}
	for _, name := range names {
		if f.exists("resources/js/" + name) {
			continue
		}
		if err := f.place("resources/js/"+name, stubPage(f.stack(), name)); err != nil {
			return err
		}
	}
	return nil
}

func (f *forged) config(ctx context.Context) error {
	exists, err := anyRow(ctx, frag("select 1 from crud_configs where model = ? and route = ''", f.table))
	if err != nil {
		return err
	}
	if exists && !f.force {
		f.console.Warnf("Kept the config of %s; --force replaces it.", f.table)
		return nil
	}
	if err := saveConfig(ctx, f.table, "", asMap(roundTrip(f.screenConfig()))); err != nil {
		return err
	}
	f.console.Successf("Saved the config of %s in crud_configs.", f.table)
	return nil
}

func (f *forged) screenConfig() object {
	columns := []any{object{
		"colsNomeFisico": "id", "colsNomeLogico": "ID", "colsTipo": "number", "colsAlign": "text-center", "colsGravar": false,
		"colsRequired": false, "colsIsFilterable": true,
	}}
	sortBy, dates := "", object{}
	period := object{"enableRange": true, "defaultOperator": "BETWEEN", "quickFilters": []any{}, "disableEndDateWhenEquals": true}
	for i := range f.fields {
		field := &f.fields[i]
		columns = append(columns, field.configColumn())
		if sortBy == "" && (field.kind == "string" || field.kind == "char") {
			sortBy = field.name
		}
		if field.kind == "date" || field.isMoment() {
			dates[field.name] = period
		}
	}
	dates["created_at"] = period
	name := snake(f.entity)
	return object{
		"crud": f.entity, "displayName": fieldLabel(plural(name)), "displayNameSingular": fieldLabel(name),
		"totalizador": false, "configLinkLinha": "",
		"tableClass": "table table-hover table-condensed table-sm table-bordered table-nowrap align-middle", "theadClass": "",
		"cols": columns, "customFilters": []any{}, "contitionStyles": []any{},
		"totalizadores": object{"enabled": false, "columns": []any{}},
		"permissions": object{
			"create": nil, "edit": nil, "delete": nil, "export": nil, "restore": nil,
			"showCreateButton": true, "showEditButton": true, "showDeleteButton": true, "showTrashButton": true,
			"permissionIdentifier": "page" + f.entity,
		},
		"cacheStrategy": object{"enabled": true, "ttl": 300, "tags": []any{}},
		"exportConfig": object{
			"enabled": true, "asyncThreshold": 1000, "maxRows": 10000, "orientation": "landscape", "formats": []any{"excel", "pdf"},
			"chunkSize": 500, "notificationChannel": "database", "asyncExport": object{"enabled": false, "excel": true, "pdf": false},
		},
		"dateRangeFilters": dates,
		"uiPreferences": object{
			"theme": "light", "compactMode": false, "stickyHeader": true, "highlightOnHover": true,
			"perPage": 25, "defaultSort": firstFilled(sortBy, "id"), "defaultDirection": "asc",
		},
	}
}
