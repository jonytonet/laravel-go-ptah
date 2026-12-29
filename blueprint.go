package ptah

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/console"
)

// blueprintCommand builds the screens a JSON file describes:
//
//	{"module": "Catalog", "entities": {
//		"Category": {"fields": "name:string(80)"},
//		"Product": {"fields": ["name:string", "category_id:foreignId"], "api": true, "service": true}}}
type blueprintCommand struct{ dryRun, noMigrate, force bool }

func (*blueprintCommand) Name() string        { return "ptah:blueprint" }
func (*blueprintCommand) Description() string { return "Create the screens a JSON file describes" }

func (*blueprintCommand) Arguments() []laravel.Argument {
	return []laravel.Argument{{Name: "FILE", Description: "The JSON file", Required: true}}
}

func (b *blueprintCommand) Flags(flags *flag.FlagSet) {
	flags.BoolVar(&b.dryRun, "dry-run", false, "Show the steps, without running them")
	flags.BoolVar(&b.noMigrate, "no-migrate", false, "Leave the database alone")
	flags.BoolVar(&b.force, "force", false, "Run in production")
}

// blueprintStep runs a command, adds a group to the menu, or waits for the
// build, when the application must have the new screens.
type blueprintStep struct {
	label   string
	command []string
	module  string
	links   []blueprintEntity
}

func (s *blueprintStep) isBuild() bool { return s.command == nil && s.module == "" }

type blueprintEntity struct {
	// key has the module, as in Catalog/Product.
	key, name, table, fields                 string
	depends                                  []string
	api, service, factory, menu, softDeletes bool
	// config are the options of ptah:config.
	config []string
}

var configKeys = [][2]string{
	{"columns", "column"}, {"filters", "filter"}, {"actions", "action"}, {"styles", "style"}, {"set", "set"}, {"permissions", "permission"},
}

// textsOf reads a list, or a single value, as texts.
func textsOf(v any) []string {
	var out []string
	if list := asList(v); list != nil {
		for _, item := range list {
			out = append(out, scalarText(item))
		}
	} else if v != nil {
		out = append(out, scalarText(v))
	}
	return out
}

// blueprintEntities reads the entities in the order of the file.
func blueprintEntities(document []byte) ([]blueprintEntity, error) {
	spec, err := decodeJSON(document)
	if err != nil {
		return nil, fmt.Errorf("the file is not valid JSON: %w", err)
	}
	entities := asMap(at(spec, "entities"))
	if len(entities) == 0 {
		return nil, errors.New(`the file needs a list of entities, as in {"entities": {"Product": {"fields": "name:string"}}}`)
	}
	module := strings.Trim(strings.ReplaceAll(textAt(spec, "module"), `\`, "/"), "/")
	var out []blueprintEntity
	for _, key := range keysAt(document, "entities") {
		for part := range strings.SplitSeq(key, "/") {
			if !forgeEntity.MatchString(part) {
				return nil, fmt.Errorf("the entity %q is not valid: use PascalCase, as in Product or Catalog/Product", key)
			}
		}
		given := asMap(entities[key])
		flag := func(name string, fallback bool) bool {
			if given[name] == nil {
				return fallback
			}
			return !phpEmpty(given[name])
		}
		e := blueprintEntity{
			key: key, name: key[strings.LastIndexByte(key, '/')+1:], fields: strings.Join(textsOf(given["fields"]), ","),
			api: flag("api", false), service: flag("service", false), factory: flag("factory", true), menu: flag("menu", true), softDeletes: flag("soft_deletes", true),
		}
		if e.key == e.name && module != "" {
			e.key = module + "/" + e.name
		}
		e.table = plural(snake(e.name))
		if isBlank(e.fields) {
			return nil, fmt.Errorf("the entity %s has no fields", key)
		}
		fields, err := parseFields(e.fields)
		if err != nil {
			return nil, fmt.Errorf("the entity %s: %w", key, err)
		}
		for _, f := range fields {
			if related, ok := strings.CutSuffix(f.name, "_id"); ok && f.kind == "biginteger" {
				e.depends = append(e.depends, strings.ReplaceAll(humanize(related), " ", ""))
			}
		}
		e.depends = append(e.depends, textsOf(given["depends"])...)
		for _, option := range configKeys {
			for _, value := range textsOf(given[option[0]]) {
				e.config = append(e.config, "--"+option[1]+"="+value)
			}
		}
		out = append(out, e)
	}
	return out, nil
}

// inOrder puts an entity after the ones it depends on.
func inOrder(entities []blueprintEntity) ([]blueprintEntity, error) {
	var sorted []blueprintEntity
	done := map[string]bool{}
	var visit func(name string, path []string) error
	visit = func(name string, path []string) error {
		i := slices.IndexFunc(entities, func(e blueprintEntity) bool { return e.name == name })
		if i < 0 || done[name] {
			return nil
		}
		if from := slices.Index(path, name); from >= 0 {
			return fmt.Errorf("the entities depend on each other: %s. Leave one of the foreign keys out, and add it with ptah:field when both exist",
				strings.Join(append(path[from:], name), " -> "))
		}
		for _, other := range entities[i].depends {
			if other == name {
				continue
			}
			if err := visit(other, append(slices.Clone(path), name)); err != nil {
				return err
			}
		}
		done[name] = true
		sorted = append(sorted, entities[i])
		return nil
	}
	for _, e := range entities {
		if err := visit(e.name, nil); err != nil {
			return nil, err
		}
	}
	return sorted, nil
}

func blueprintSteps(document []byte, migrate bool) ([]blueprintStep, error) {
	entities, err := blueprintEntities(document)
	if err != nil {
		return nil, err
	}
	if entities, err = inOrder(entities); err != nil {
		return nil, err
	}
	spec, _ := decodeJSON(document)
	var steps, groups []blueprintStep
	for _, e := range entities {
		command := []string{"ptah:forge", e.name, "--fields=" + e.fields}
		for _, option := range []struct {
			on   bool
			name string
		}{{e.api, "--api"}, {e.service, "--service"}, {e.factory, "--factory"}, {!e.menu, "--no-menu"}, {!e.softDeletes, "--no-soft-deletes"}} {
			if option.on {
				command = append(command, option.name)
			}
		}
		steps = append(steps, blueprintStep{label: "forge " + e.key, command: command})
		if at := strings.LastIndexByte(e.key, '/'); at > 0 && e.menu {
			module := e.key[:at]
			i := slices.IndexFunc(groups, func(g blueprintStep) bool { return g.module == module })
			if i < 0 {
				groups = append(groups, blueprintStep{label: "menu " + module, module: module})
				i = len(groups) - 1
			}
			groups[i].links = append(groups[i].links, e)
		}
	}
	steps = append(append(steps, groups...), blueprintStep{label: "build"})
	if migrate {
		steps = append(steps, blueprintStep{label: "migrate", command: []string{"migrate"}})
	}
	for _, e := range entities {
		if len(e.config) > 0 {
			steps = append(steps, blueprintStep{label: "config " + e.key, command: append([]string{"ptah:config", e.table}, e.config...)})
		}
	}
	if slices.ContainsFunc(entities, func(e blueprintEntity) bool { return e.menu }) {
		steps = append(steps, blueprintStep{label: "menu-sync", command: []string{"ptah:menu-sync"}})
	}
	if role := textAt(spec, "role"); role != "" {
		command := []string{"ptah:permission:sync"}
		if grant := textAt(spec, "grant"); grant != "" {
			command = append(command, "--role="+role, "--grant="+grant)
		}
		steps = append(steps, blueprintStep{label: "permissions of " + role, command: command})
	}
	if migrate && !phpEmpty(at(spec, "seed")) {
		for _, e := range entities {
			if e.factory {
				steps = append(steps, blueprintStep{label: "seed " + e.key, command: []string{"db:seed", e.table}})
			}
		}
	}
	return steps, nil
}

var plainWord = regexp.MustCompile(`^[\pL\pN_/.:,=()|-]+$`)

func (s *blueprintStep) describe() string {
	switch {
	case s.isBuild():
		return "build the application, which then has the new screens"
	case s.module != "":
		names := make([]string, len(s.links))
		for i, e := range s.links {
			names[i] = e.name
		}
		return fmt.Sprintf("%s: the group %s, with %s", menuFile, s.module, strings.Join(names, ", "))
	}
	out := "laravel"
	for _, word := range s.command {
		if !plainWord.MatchString(word) {
			word = strconv.Quote(word)
		}
		out += " " + word
	}
	return out
}

func (b *blueprintCommand) Run(ctx context.Context, c *console.Console) error {
	p, err := projectOf(ctx, c, false)
	if err != nil {
		return err
	}
	name := c.Args[0]
	if !filepath.IsAbs(name) {
		if _, err := os.Stat(name); err != nil {
			name = p.path(name)
		}
	}
	document, err := os.ReadFile(name)
	if err != nil {
		return err
	}
	document = bytes.TrimPrefix(document, []byte("\ufeff"))
	steps, err := blueprintSteps(document, !b.noMigrate)
	if err != nil {
		return err
	}
	if b.dryRun {
		for i := range steps {
			c.Linef("%2d. %s", i+1, steps[i].describe())
		}
		return nil
	}
	production := config.From(ctx).App.Env == config.Production
	if ok, err := c.ConfirmToProceed(ctx, b.force); err != nil {
		return err
	} else if !ok {
		return console.Exit(1)
	}
	entities, err := blueprintEntities(document)
	if err != nil {
		return err
	}
	for i := range steps {
		step := &steps[i]
		var left []string
		for _, other := range steps[i+1:] {
			left = append(left, other.label)
		}
		switch {
		case step.isBuild():
			if slices.ContainsFunc(entities, func(e blueprintEntity) bool { return servicesOf(ctx).screens.find(e.table) == nil }) {
				c.Note("Run the same command again", "The files are ready, but this build of the application does not have the new screens. "+
					"What is done is skipped. Left: "+strings.Join(left, ", ")+".")
				return nil
			}
		case step.module != "":
			if err := p.addMenuGroup(step.module, step.links); err != nil {
				return err
			}
		default:
			if step.command[0] == "ptah:menu-sync" && !servicesOf(ctx).menuOn() {
				c.Infof("Skipped %s: the menu does not come from the database.", step.label)
				continue
			}
			command := append(slices.Clone(step.command), "-n")
			if production && (command[0] == "migrate" || command[0] == "db:seed") {
				command = append(command, "--force")
			}
			output, err := p.runSelf(ctx, command)
			if err != nil {
				c.Errorf("%s failed (%v):", step.label, err)
				c.Line(lastLines(output, 15))
				if len(left) > 0 {
					c.Infof("Did not run: %s.", strings.Join(left, ", "))
				}
				c.Info("Fix the cause and run the command again: what is done is skipped.")
				return console.Exit(1)
			}
		}
		c.Successf("%s", ucfirst(step.label))
	}
	return nil
}

// runSelf runs another command of the application, in a process of its own: a
// migration or a config changes what this one has already read.
func (p *project) runSelf(ctx context.Context, arguments []string) (string, error) {
	program, err := os.Executable()
	if err != nil {
		return "", err
	}
	command := exec.CommandContext(ctx, program, arguments...)
	command.Dir = p.root
	output, err := command.CombinedOutput()
	return string(output), err
}

func lastLines(output string, n int) string {
	lines := strings.FieldsFunc(output, func(r rune) bool { return r == '\n' || r == '\r' })
	return "    " + strings.Join(lines[max(len(lines)-n, 0):], "\n    ")
}

const menuFile = "screens/menu.go"

// addMenuGroup adds a group to the menu, or its missing links to the group.
func (p *project) addMenuGroup(module string, links []blueprintEntity) error {
	source := p.read(menuFile)
	if source == "" {
		source = "package screens\n\n" + p.importBlock([]string{packagePath}) + "\n\n// Menu are the groups of the menu. ptah:blueprint adds one for each module.\nvar Menu = []ptah.MenuItem{}\n"
	}
	f, err := p.parse(menuFile, source)
	if err != nil {
		return err
	}
	menu := f.list("Menu")
	if menu == nil {
		return fmt.Errorf("%s has no Menu list", menuFile)
	}
	label := fieldLabel(snake(module[strings.LastIndexByte(module, '/')+1:]))
	var entries []string
	for _, e := range links {
		if url := strconv.Quote("/" + e.table); !strings.Contains(source, "URL: "+url) {
			entries = append(entries, fmt.Sprintf(`{Label: %q, URL: %s, Icon: "bx bx-file"}`, fieldLabel(plural(snake(e.name))), url))
		}
	}
	if len(entries) > 0 {
		group := findNode(menu, func(n *ast.CompositeLit) bool {
			key := literalKey(n, "Label")
			return key != nil && f.text(key.Value) == strconv.Quote(label) && literalKey(n, "Children") != nil
		})
		var children *ast.CompositeLit
		if group != nil {
			children, _ = literalKey(group, "Children").Value.(*ast.CompositeLit)
		}
		if children != nil {
			f.addToLiteral(children, strings.Join(entries, ",\n"))
		} else {
			f.addToLiteral(menu, fmt.Sprintf("{Label: %q, Icon: \"bx bx-folder\", Children: []ptah.MenuItem{\n%s,\n}}", label, strings.Join(entries, ",\n")))
		}
		if err := f.save(); err != nil {
			return err
		}
	}
	return p.chain("Menu", "Menu...")
}
