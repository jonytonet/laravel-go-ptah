package ptah

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"strings"

	laravel "go.laravel.com"
	"go.laravel.com/console"
	"go.laravel.com/str"
)

// fieldCommand adds a column to what ptah:forge wrote.
type fieldCommand struct {
	table                         string
	noMigration, noConfig, dryRun bool
}

func (*fieldCommand) Name() string        { return "ptah:field" }
func (*fieldCommand) Description() string { return "Add a field to an entity made by ptah:forge" }

func (*fieldCommand) Arguments() []laravel.Argument {
	return []laravel.Argument{
		{Name: "ENTITY", Description: "The entity given to ptah:forge", Required: true},
		{Name: "ACTION", Description: "add", Required: true},
		{Name: "FIELD", Description: "The field, as in sku:string(60):nullable", Required: true, Many: true},
	}
}

func (f *fieldCommand) Flags(flags *flag.FlagSet) {
	flags.StringVar(&f.table, "table", "", "The `table`, when the model does not say")
	flags.BoolVar(&f.noMigration, "no-migration", false, "Leave the database alone")
	flags.BoolVar(&f.noConfig, "no-config", false, "Leave the config of the screens alone")
	flags.BoolVar(&f.dryRun, "dry-run", false, "Show what would change")
}

// fieldChange is a run of ptah:field.
type fieldChange struct {
	*forged
	field forgeField
	dry   bool
	// byHand counts what the developer still has to edit.
	byHand int
}

func (f *fieldCommand) Run(ctx context.Context, c *console.Console) error {
	if c.Args[1] != "add" {
		return console.Usagef("only add is supported: renaming or removing a column loses data, so write that migration by hand")
	}
	fields, err := parseFields(strings.Join(c.Args[2:], ":"))
	if err != nil {
		return err
	}
	if len(fields) != 1 {
		return console.Usagef("give one field, as in sku:string(60):nullable")
	}
	p, err := projectOf(ctx, c, false)
	if err != nil {
		return err
	}
	entity := c.Args[0][strings.LastIndexAny(c.Args[0], `/\`)+1:]
	if !forgeEntity.MatchString(entity) {
		entity = str.Studly(entity)
	}
	out := &fieldChange{forged: &forged{project: p, entity: entity}, field: fields[0], dry: f.dryRun}
	model, err := p.open(out.modelFile())
	if err != nil || model.structType(entity) == nil {
		return fmt.Errorf("there is no type %s in %s: is that the entity given to ptah:forge?", entity, out.modelFile())
	}
	if out.table = firstFilled(f.table, model.declaredTable(entity), plural(snake(entity))); !forgeColumn.MatchString(out.table) {
		return console.Usagef("the table %q is not valid", out.table)
	}

	if !f.noMigration {
		if err := out.addColumn(ctx); err != nil {
			return err
		}
	}
	steps := []func() error{out.addToModel, out.addToFactory, out.addToAPI, out.addToDocument}
	if !f.noConfig {
		steps = append(steps, func() error { return out.addToConfigs(ctx) })
	}
	for _, step := range steps {
		if err := step(); err != nil {
			return err
		}
	}
	switch {
	case out.dry:
		c.Info("Nothing was written.")
	case out.byHand > 0:
		c.Warnf("Edit by hand what the %d warnings above name, then run `laravel migrate`.", out.byHand)
	default:
		c.Success("Done. Run `laravel migrate` and start the server again.")
	}
	return nil
}

// declaredTable is what TableName returns; empty when the model has none.
func (f *goFile) declaredTable(entity string) string {
	method := f.function("TableName", entity)
	if method == nil {
		return ""
	}
	value := findNode(method, func(n *ast.BasicLit) bool { return true })
	if value == nil {
		return ""
	}
	return strings.Trim(value.Value, "\"`")
}

func (f *fieldChange) warn(format string, args ...any) {
	f.byHand++
	f.console.Warnf(format, args...)
}

func (f *fieldChange) addColumn(ctx context.Context) error {
	name := "add_" + f.field.name + "_to_" + f.table + "_table"
	if old := f.migrationNamed(name); old != "" {
		f.console.Infof("%s exists.", old)
		return nil
	}
	if kind, err := newCatalog("", nil).columnType(ctx, f.table, f.field.name); err != nil {
		return err
	} else if kind != "" {
		f.console.Infof("The database already has %s.%s: no migration.", f.table, f.field.name)
		return nil
	}
	file := migrationsDir + "/..._" + name + ".go"
	if !f.dry {
		var err error
		file, err = f.addMigration(name, fmt.Sprintf("return schema.Alter(ctx, %q, func(table *schema.Blueprint) {\n%s\n})", f.table, f.field.columnLine()))
		if err != nil {
			return err
		}
	}
	f.console.Successf("Created %s.", file)
	if !f.field.nullable && f.field.fallback == nil {
		f.console.Warnf("%s.%s is required and has no default: the database refuses it in a table that has rows. Consider nullable, or default(x).", f.table, f.field.name)
	}
	return nil
}

// edit changes a Go file. The function returns false when it does not find
// where ptah:forge puts the field.
func (f *fieldChange) edit(name, what, marker string, change func(file *goFile) bool) error {
	file, err := f.open(name)
	if err != nil {
		return err
	}
	if strings.Contains(file.source, marker) {
		f.console.Infof("%s already has the field.", name)
		return nil
	}
	if !change(file) {
		f.warn("%s: add the field to %s by hand.", name, what)
		return nil
	}
	if !f.dry {
		if err := file.save(); err != nil {
			return err
		}
	}
	f.console.Successf("%s: added the field to %s.", name, what)
	return nil
}

// addField adds a field to a struct, before the timestamps.
func (f *goFile) addField(name, line string) bool {
	fields := f.structType(name)
	if fields == nil {
		return false
	}
	at := fields.Fields.Closing
	for _, field := range fields.Fields.List {
		if len(field.Names) == 1 && field.Names[0].Name == "CreatedAt" {
			at = field.Pos()
		}
	}
	f.insert(at, line+"\n")
	f.addImport(f.p.importsOf(line)...)
	return true
}

func (f *fieldChange) addToModel() error {
	return f.edit(f.modelFile(), f.entity, fmt.Sprintf("json:%q", f.field.name), func(file *goFile) bool {
		return file.addField(f.entity, f.field.modelLine())
	})
}

func (f *fieldChange) addToFactory() error {
	name, value := "database/factories/"+snake(f.entity)+".go", f.field.fake()
	if !f.exists(name) || value == "" {
		return nil
	}
	return f.edit(name, "the factory", f.field.goName()+":", func(file *goFile) bool {
		list := file.literalOf(file.tree, "models."+f.entity)
		if list == nil {
			return false
		}
		file.addToLiteral(list, f.field.goName()+": "+value)
		file.addImport(f.importsOf(value)...)
		return true
	})
}

func (f *fieldChange) addToAPI() error {
	if !f.exists(f.apiFile()) {
		return nil
	}
	return f.edit(f.apiFile(), "the inputs", fmt.Sprintf("json:%q", f.field.name), func(file *goFile) bool {
		for _, update := range []bool{false, true} {
			name := "Store" + f.entity
			if update {
				name = "Update" + f.entity
			}
			if !file.addField(name, f.field.inputLine(update)) {
				return false
			}
			line := f.field.ruleLine(update)
			if line == "" {
				continue
			}
			rules := file.function("Rules", name)
			if rules == nil {
				return false
			}
			call := findNode(rules, func(n *ast.CallExpr) bool { return file.text(n.Fun) == "validation.For" })
			if call == nil || len(call.Args) == 0 {
				return false
			}
			file.addTo(call.Args[len(call.Args)-1].End(), call.Rparen, line)
			file.addImport("go.laravel.com/validation/rule")
		}
		store, update := file.function("Store", ""), file.function("Update", "")
		if store == nil || update == nil {
			return false
		}
		created, changed := file.literalOf(store, "models."+f.entity), file.literalOf(update, "db.Values")
		if created == nil || changed == nil {
			return false
		}
		file.addToLiteral(created, f.field.createdLine())
		if f.field.isJSON() && f.field.pointer() && file.function("document", "") == nil {
			file.insert(file.tree.End(), documentFunc)
			file.addImport("go.laravel.com/db")
		}
		file.addToLiteral(changed, fmt.Sprintf("%q: form.%s", f.field.name, f.field.goName()))
		return true
	})
}

func (f *fieldChange) addToDocument() error {
	name := f.openAPIFile()
	if !f.exists(name) {
		return nil
	}
	var document map[string]any
	if json.Unmarshal([]byte(f.read(name)), &document) != nil {
		f.warn("%s is not valid JSON: add the field by hand.", name)
		return nil
	}
	schemas := at(document, "components", "schemas")
	properties, input := asMap(at(schemas, f.entity, "properties")), asMap(at(schemas, f.entity+"Input"))
	inputs := asMap(input["properties"])
	if properties == nil || inputs == nil {
		f.warn("%s has no schema %s: add the field by hand.", name, f.entity)
		return nil
	}
	if properties[f.field.name] != nil {
		f.console.Infof("%s already has the field.", name)
		return nil
	}
	properties[f.field.name], inputs[f.field.name] = f.field.openAPIType(), f.field.openAPIType()
	if f.field.needed() {
		input["required"] = append(asList(input["required"]), f.field.name)
	}
	if !f.dry {
		if err := f.write(name, indentedJSON(document)); err != nil {
			return err
		}
	}
	f.console.Successf("%s: added the field.", name)
	return nil
}

// addToConfigs adds the column to every config of the table.
func (f *fieldChange) addToConfigs(ctx context.Context) error {
	rows, err := selectRecords(ctx, frag("select route, config from crud_configs where model = ? order by route", f.table))
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		f.warn("There is no config of %s: add the column with ptah:config.", f.table)
		return nil
	}
	for _, row := range rows {
		label := "the config of " + f.table
		route := textAt(row, "route")
		if route != "" {
			label += " (" + route + ")"
		}
		config := asMap(row["config"])
		columns := itemsOf(config["cols"])
		known := false
		for _, column := range columns {
			known = known || textAt(column, "colsNomeFisico") == f.field.name
		}
		if known {
			f.console.Infof("%s already has the field.", ucfirst(label))
			continue
		}
		if config == nil {
			config = map[string]any{}
		}
		config["cols"] = append(columns, roundTrip(f.field.configColumn()))
		if !f.dry {
			err := saveConfig(ctx, f.table, route, config)
			if refused, ok := errors.AsType[*configError](err); ok {
				f.warn("%s was refused: %s.", ucfirst(label), refused.message)
				continue
			}
			if err != nil {
				return err
			}
		}
		f.console.Successf("Added the field to %s.", label)
	}
	return nil
}
