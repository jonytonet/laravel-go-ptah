package ptah

import (
	"context"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"go.laravel.com/console"
	"go.laravel.com/str"
)

const maxTodos = 30

type mapCommand struct {
	models      string
	json, write bool
}

func (*mapCommand) Name() string { return "ptah:map" }
func (*mapCommand) Description() string {
	return "Map the project: entities, screens, menu, and pending TODOs"
}

func (m *mapCommand) Flags(flags *flag.FlagSet) {
	flags.StringVar(&m.models, "models", "models", "Read the models of this `folder`")
	flags.BoolVar(&m.json, "json", false, "Print JSON")
	flags.BoolVar(&m.write, "write", false, "Also write the map to .ptah/map.md")
}

func (m *mapCommand) Run(ctx context.Context, c *console.Console) error {
	root := projectRoot(ctx)
	found, err := servicesOf(ctx).projectMap(ctx, inProject(root, m.models), root)
	if err != nil {
		return err
	}
	if m.json {
		printJSON(c, found)
		return nil
	}
	text := found.text()
	c.Line(text)
	if m.write {
		if _, err := publish(filepath.Join(root, ".ptah", "map.md"), text+"\n"); err != nil {
			return err
		}
		c.Info("Written to .ptah/map.md")
	}
	return nil
}

type modelRelation struct{ name, kind, related, foreign string }

type modelDecl struct {
	class, name, table string
	relations          []modelRelation
}

// readModels finds the models declared under a folder.
func readModels(dir string) []modelDecl {
	var out []modelDecl
	tables := map[string]string{}
	for _, file := range goFiles(dir) {
		parsed, err := parser.ParseFile(gotoken.NewFileSet(), file, nil, parser.SkipObjectResolution)
		if err != nil || strings.HasSuffix(file, "_test.go") {
			continue
		}
		folder := relativeTo(dir, filepath.Dir(file))
		for _, decl := range parsed.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if name, table := tableNameOf(d); table != "" {
					tables[path.Join(folder, name)] = table
				}
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					if m, ok := modelOf(spec); ok {
						m.class = path.Join(folder, m.name)
						out = append(out, m)
					}
				}
			}
		}
	}
	for i := range out {
		out[i].table = firstFilled(tables[out[i].class], str.Plural(str.Snake(out[i].name)))
	}
	slices.SortFunc(out, func(a, b modelDecl) int { return strings.Compare(a.class, b.class) })
	return out
}

// tableNameOf reads func (Order) TableName() string { return "orders" }.
func tableNameOf(f *ast.FuncDecl) (model, table string) {
	if f.Name.Name != "TableName" || f.Recv == nil || len(f.Recv.List) != 1 || f.Body == nil || len(f.Body.List) != 1 {
		return "", ""
	}
	if ret, ok := f.Body.List[0].(*ast.ReturnStmt); ok && len(ret.Results) == 1 {
		if lit, ok := ret.Results[0].(*ast.BasicLit); ok {
			table, _ = strconv.Unquote(lit.Value)
		}
	}
	return typeName(f.Recv.List[0].Type), table
}

// typeName is the last name in a type: Tag for []Tag, and User for *models.User.
func typeName(expr ast.Expr) string {
	switch x := expr.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.StarExpr:
		return typeName(x.X)
	case *ast.ArrayType:
		return typeName(x.Elt)
	case *ast.SelectorExpr:
		return x.Sel.Name
	}
	return ""
}

// modelOf is a struct with an ID, or that embeds model.Model.
func modelOf(spec ast.Spec) (m modelDecl, ok bool) {
	named, _ := spec.(*ast.TypeSpec)
	if named == nil {
		return m, false
	}
	fields, isStruct := named.Type.(*ast.StructType)
	if !isStruct || !named.Name.IsExported() {
		return m, false
	}
	m.name = named.Name.Name
	for _, field := range fields.Fields.List {
		if len(field.Names) == 0 {
			ok = ok || typeName(field.Type) == "Model"
			continue
		}
		name := field.Names[0].Name
		ok = ok || name == "ID"
		if field.Tag == nil {
			continue
		}
		tag, _ := strconv.Unquote(field.Tag.Value)
		options := strings.Split(reflect.StructTag(tag).Get("model"), ",")
		if options[0] == "" {
			continue
		}
		relation := modelRelation{name: str.Snake(name), kind: str.Camel(options[0]), related: typeName(field.Type)}
		if options[0] == "belongs_to" {
			relation.foreign = relation.name + "_id"
		}
		for _, option := range options[1:] {
			if key, found := strings.CutPrefix(option, "foreign_key="); found && relation.foreign != "" {
				relation.foreign = key
			}
		}
		m.relations = append(m.relations, relation)
	}
	return m, ok
}

type mapEntity struct {
	Class       string   `json:"class"`
	Table       string   `json:"table"`
	TableExists bool     `json:"table_exists"`
	SoftDeletes bool     `json:"soft_deletes"`
	Fields      []string `json:"fields"`
	Audit       bool     `json:"audit"`
	Relations   []string `json:"relations"`
}

type mapScreen struct {
	Model      string `json:"model"`
	Route      string `json:"route"`
	Permission any    `json:"permission"`
	// Cols is null for a screen without a saved config.
	Cols    *int     `json:"cols"`
	Filters int      `json:"filters"`
	Screens []string `json:"screens"`
}

type projectMap struct {
	Entities []mapEntity `json:"entities"`
	Screens  []mapScreen `json:"screens"`
	Menu     []string    `json:"menu"`
	Todos    []string    `json:"todos"`
	Plugins  []mapPlugin `json:"plugins"`
}

// mapPlugin is a plugin and what it registered, by kind.
type mapPlugin struct {
	Name  string  `json:"name"`
	Items ordered `json:"items"`
}

func (p *Ptah) projectMap(ctx context.Context, models, root string) (*projectMap, error) {
	out := &projectMap{Entities: []mapEntity{}, Menu: []string{}, Todos: todosIn(root), Plugins: []mapPlugin{}}
	for _, plugin := range p.installed {
		out.Plugins = append(out.Plugins, mapPlugin{plugin.name, plugin.items})
	}
	declared := readModels(models)
	for _, m := range declared {
		entity, err := describeEntity(ctx, m, declared)
		if err != nil {
			return nil, err
		}
		out.Entities = append(out.Entities, entity)
	}
	var err error
	if out.Screens, err = p.mapScreens(ctx); err != nil {
		return nil, err
	}
	if exists, err := newCatalog("", nil).hasTable(ctx, "menus"); !exists || err != nil {
		return out, err
	}
	rows, err := selectRecords(ctx, frag("select id, parent_id, text, url from menus where is_active and deleted_at is null order by link_order, id"))
	out.Menu = menuLines(out.Menu, nestMenu(rows, nil, 16), "")
	return out, err
}

func describeEntity(ctx context.Context, m modelDecl, declared []modelDecl) (mapEntity, error) {
	out := mapEntity{Class: m.class, Table: m.table, Fields: []string{}, Relations: []string{}}
	targets := map[string]string{}
	for _, r := range m.relations {
		out.Relations = append(out.Relations, fmt.Sprintf("%s→%s (%s)", r.name, r.related, r.kind))
		if r.foreign != "" {
			targets[r.foreign] = r.related
		}
	}
	columns, err := tableShape(ctx, m.table)
	if err != nil {
		return out, err
	}
	keys, err := foreignKeys(ctx, m.table)
	for _, key := range keys {
		if targets[key.column] != "" {
			continue
		}
		targets[key.column] = modelOfTable(key.table)
		if i := slices.IndexFunc(declared, func(other modelDecl) bool { return other.table == key.table }); i >= 0 {
			targets[key.column] = declared[i].name
		}
	}
	out.TableExists = len(columns) > 0
	for _, c := range columns {
		if slices.Contains(managedColumns, c.name) {
			out.SoftDeletes = out.SoftDeletes || c.name == "deleted_at"
			out.Audit = out.Audit || c.name != "id"
			continue
		}
		field := c.name + ":" + c.udt
		if c.nullable {
			field += "?"
		}
		if target := targets[c.name]; target != "" {
			field += "→" + target
		}
		out.Fields = append(out.Fields, field)
	}
	return out, err
}

func (p *Ptah) mapScreens(ctx context.Context) ([]mapScreen, error) {
	out := []mapScreen{}
	// The map also opens before the migrations of ptah run.
	exists, err := newCatalog("", nil).hasTable(ctx, "crud_configs")
	var rows []storedConfig
	if exists && err == nil {
		rows, err = storedConfigs(ctx)
	}
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		cols := len(asList(row.config["cols"]))
		screen := mapScreen{
			Model: row.table, Route: row.route, Permission: at(row.config, "permissions", "permissionIdentifier"), Cols: &cols,
			Filters: len(asList(row.config["customFilters"])), Screens: []string{},
		}
		for _, s := range p.screens.allOf(row.table) {
			screen.Screens = append(screen.Screens, s.key)
		}
		out = append(out, screen)
	}
	for _, s := range p.screens {
		if !slices.ContainsFunc(rows, func(row storedConfig) bool { return row.table == s.table }) {
			out = append(out, mapScreen{Model: s.table, Screens: []string{s.key}})
		}
	}
	return out, nil
}

func menuLines(out []string, nodes []any, prefix string) []string {
	for _, node := range nodes {
		label := prefix + textAt(node, "text")
		if children := childrenOf(node); len(children) > 0 {
			out = menuLines(out, children, label+" > ")
			continue
		}
		if url := textAt(node, "url"); url != "" {
			label += " (" + url + ")"
		}
		out = append(out, label)
	}
	return out
}

func todosIn(root string) []string {
	out := []string{}
	for _, file := range goFiles(root) {
		code, _ := readText(file)
		n := 0
		for line := range strings.SplitSeq(code, "\n") {
			n++
			text := todoText(line)
			if text == "" {
				continue
			}
			if len(out) == maxTodos {
				return append(out, fmt.Sprintf("… (more — first %d shown)", maxTodos))
			}
			out = append(out, fmt.Sprintf("%s:%d  %s", relativeTo(root, file), n, text))
		}
	}
	return out
}

// todoText is what follows TODO in a comment.
func todoText(line string) string {
	comment := strings.TrimSpace(line)
	if !strings.HasPrefix(comment, "*") {
		var ok bool
		if _, comment, ok = strings.Cut(line, "//"); !ok {
			return ""
		}
	}
	text, ok := strings.CutPrefix(strings.TrimLeft(comment, "/* \t"), "TODO")
	if !ok {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(text, ":"))
}

func (m *projectMap) text() string {
	lines := []string{"# Project map (ptah:map)", "", fmt.Sprintf("## Entities (%d)", len(m.Entities))}
	for _, e := range m.Entities {
		var flags []string
		if !e.TableExists {
			flags = append(flags, "NO TABLE")
		}
		if e.SoftDeletes {
			flags = append(flags, "soft")
		}
		if e.Audit {
			flags = append(flags, "audit")
		}
		line := e.Class + "  " + e.Table
		if len(flags) > 0 {
			line += "  [" + strings.Join(flags, ",") + "]"
		}
		lines = append(lines, line)
		if len(e.Fields) > 0 {
			lines = append(lines, "  "+strings.Join(e.Fields, " "))
		}
		if len(e.Relations) > 0 {
			lines = append(lines, "  rel: "+strings.Join(e.Relations, ", "))
		}
	}
	lines = append(lines, "", fmt.Sprintf("## Screens (%d)", len(m.Screens)))
	for _, s := range m.Screens {
		cols, served := "(no saved config)", ""
		if s.Cols != nil {
			cols = strconv.Itoa(*s.Cols)
		}
		switch {
		case len(s.Screens) == 0:
			served = "  screen=(none registered)"
		case len(s.Screens) > 1 || s.Screens[0] != s.Model:
			served = "  screen=" + strings.Join(s.Screens, ",")
		}
		lines = append(lines, fmt.Sprintf("%s  route=%s  perm=%s  cols=%s  filters=%d%s", s.Model, firstFilled(s.Route, "(global)"),
			firstFilled(scalarText(s.Permission), "(none)"), cols, s.Filters, served))
	}
	if len(m.Plugins) > 0 {
		lines = append(lines, "", fmt.Sprintf("## Plugins (%d)", len(m.Plugins)))
		for _, plugin := range m.Plugins {
			line := plugin.Name
			for _, kind := range plugin.Items.keys {
				line += "  " + kind + "=" + strings.Join(textsOf(plugin.Items.values[kind]), ",")
			}
			lines = append(lines, line)
		}
	}
	if len(m.Menu) > 0 {
		lines = append(append(lines, "", "## Menu"), m.Menu...)
	}
	if len(m.Todos) > 0 {
		lines = append(append(lines, "", "## Pending (TODO)"), m.Todos...)
	}
	return strings.Join(lines, "\n")
}
