package ptah

import (
	"cmp"
	"context"
	"embed"
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	gotoken "go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/config"
	"go.laravel.com/console"
	"go.laravel.com/str"
)

// The pages of the application, in stubs/react and stubs/vue.
//
//go:embed stubs
var stubFiles embed.FS

const packagePath = "github.com/jonytonet/laravel-go-ptah"

// project is the source code of the application, which the generators change.
type project struct {
	root, module string
	console      *console.Console
	// force replaces the files the developer changed.
	force bool
}

var moduleLine = regexp.MustCompile(`(?m)^module\s+"?([^\s"]+)`)

func projectOf(ctx context.Context, c *console.Console, force bool) (*project, error) {
	p := &project{root: config.From(ctx).App.BasePath, console: c, force: force}
	found := moduleLine.FindStringSubmatch(p.read("go.mod"))
	if found == nil || !p.exists("bootstrap/app.go") {
		return nil, errors.New("run the command in the root of the application, where go.mod and bootstrap/app.go are")
	}
	p.module = found[1]
	return p, nil
}

func (p *project) path(name string) string { return filepath.Join(p.root, filepath.FromSlash(name)) }

func (p *project) exists(name string) bool {
	_, err := os.Stat(p.path(name))
	return err == nil
}

// read returns the text of a file; empty when there is none.
func (p *project) read(name string) string {
	data, _ := os.ReadFile(p.path(name))
	return strings.ReplaceAll(string(data), "\r\n", "\n")
}

func (p *project) write(name, content string) error {
	if err := os.MkdirAll(filepath.Dir(p.path(name)), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p.path(name), []byte(content), 0o644)
}

// place writes a file, unless the developer changed the one that is there.
func (p *project) place(name, content string) error {
	exists := p.exists(name)
	switch {
	case exists && p.read(name) == content:
		p.console.Infof("%s is up to date.", name)
		return nil
	case exists && !p.force:
		p.console.Warnf("Kept %s, which is different; --force replaces it.", name)
		return nil
	}
	if err := p.write(name, content); err != nil {
		return err
	}
	if exists {
		p.console.Successf("Replaced %s.", name)
	} else {
		p.console.Successf("Created %s.", name)
	}
	return nil
}

// change writes the text a function makes of a file, and reports it.
func (p *project) change(name, what string, edit func(text string) string) error {
	before := p.read(name)
	after := edit(before)
	if after == before {
		p.console.Infof("%s already has %s.", name, what)
		return nil
	}
	if err := p.write(name, after); err != nil {
		return err
	}
	p.console.Successf("%s: added %s.", name, what)
	return nil
}

// goFile is a Go file being edited. The edits are applied together by save, so
// every position is one of the file as it was read.
type goFile struct {
	p      *project
	name   string
	source string
	tree   *ast.File
	edits  []sourceEdit
	// imported are the imports added so far.
	imported []string
}

type sourceEdit struct {
	from, to int
	text     string
}

func (p *project) open(name string) (*goFile, error) { return p.parse(name, p.read(name)) }

func (p *project) parse(name, source string) (*goFile, error) {
	tree, err := parser.ParseFile(gotoken.NewFileSet(), name, source, parser.ParseComments)
	if err != nil {
		return nil, fmt.Errorf("%s cannot be read: %w", name, err)
	}
	return &goFile{p: p, name: name, source: source, tree: tree}, nil
}

func (f *goFile) offset(pos gotoken.Pos) int { return int(pos - f.tree.FileStart) }

func (f *goFile) text(n ast.Node) string { return f.source[f.offset(n.Pos()):f.offset(n.End())] }

func (f *goFile) replace(from, to gotoken.Pos, text string) {
	f.edits = append(f.edits, sourceEdit{f.offset(from), f.offset(to), text})
}

func (f *goFile) insert(at gotoken.Pos, text string) { f.replace(at, at, text) }

// removeLine removes the lines a node is on.
func (f *goFile) removeLine(n ast.Node) {
	from := strings.LastIndexByte(f.source[:f.offset(n.Pos())], '\n') + 1
	to := f.offset(n.End())
	if end := strings.IndexByte(f.source[to:], '\n'); end >= 0 {
		to += end + 1
	}
	f.edits = append(f.edits, sourceEdit{from: from, to: to})
}

// addTo adds an entry at the end of a list, on its own line. last is the end of
// the last item, or NoPos in an empty list, and closing the bracket.
func (f *goFile) addTo(last, closing gotoken.Pos, entry string) {
	empty := !last.IsValid()
	if empty {
		last = closing
	}
	between := f.source[f.offset(last):f.offset(closing)]
	if !empty && !strings.HasPrefix(strings.TrimLeft(between, " \t"), ",") {
		f.insert(last, ",")
	}
	if !strings.Contains(between, "\n") {
		entry = "\n" + entry
	}
	f.insert(closing, entry+",\n")
}

func (f *goFile) addToLiteral(list *ast.CompositeLit, entry string) {
	last := gotoken.NoPos
	if n := len(list.Elts); n > 0 {
		last = list.Elts[n-1].End()
	}
	f.addTo(last, list.Rbrace, entry)
}

func (f *goFile) result() (string, error) {
	slices.SortStableFunc(f.edits, func(a, b sourceEdit) int { return cmp.Compare(a.from, b.from) })
	var out strings.Builder
	at := 0
	for _, edit := range f.edits {
		out.WriteString(f.source[at:edit.from] + edit.text)
		at = edit.to
	}
	return formatGo(f.name, out.String()+f.source[at:])
}

func formatGo(name, source string) (string, error) {
	formatted, err := format.Source([]byte(source))
	if err != nil {
		return "", fmt.Errorf("%s cannot be formatted: %w", name, err)
	}
	return string(formatted), nil
}

func (f *goFile) save() error {
	source, err := f.result()
	if err != nil {
		return err
	}
	return f.p.write(f.name, source)
}

// findNode returns the first node that matches, or nil.
func findNode[T ast.Node](root ast.Node, match func(n T) bool) (found T) {
	done := false
	ast.Inspect(root, func(n ast.Node) bool {
		if node, ok := n.(T); ok && !done && match(node) {
			found, done = node, true
		}
		return !done
	})
	return found
}

// list is the literal a package variable is set to, such as All.
func (f *goFile) list(name string) *ast.CompositeLit {
	spec := findNode(f.tree, func(n *ast.ValueSpec) bool {
		return len(n.Names) == 1 && n.Names[0].Name == name && len(n.Values) == 1
	})
	if spec == nil {
		return nil
	}
	list, _ := spec.Values[0].(*ast.CompositeLit)
	return list
}

func (f *goFile) structType(name string) *ast.StructType {
	spec := findNode(f.tree, func(n *ast.TypeSpec) bool { return n.Name.Name == name })
	if spec == nil {
		return nil
	}
	fields, _ := spec.Type.(*ast.StructType)
	return fields
}

// literalOf is the first literal of a type, such as models.Product.
func (f *goFile) literalOf(root ast.Node, name string) *ast.CompositeLit {
	return findNode(root, func(n *ast.CompositeLit) bool { return n.Type != nil && f.text(n.Type) == name })
}

func (f *goFile) function(name, receiver string) *ast.FuncDecl {
	return findNode(f.tree, func(n *ast.FuncDecl) bool {
		if n.Name.Name != name || n.Body == nil {
			return false
		}
		if n.Recv == nil {
			return receiver == ""
		}
		return strings.TrimPrefix(f.text(n.Recv.List[0].Type), "*") == receiver
	})
}

func importPath(spec *ast.ImportSpec) string {
	path, _ := strconv.Unquote(spec.Path.Value)
	return path
}

// importGroup puts the standard library first, and the application last.
func (p *project) importGroup(path string) int {
	switch first, _, _ := strings.Cut(path, "/"); {
	case first == p.module:
		return 2
	case strings.Contains(first, "."):
		return 1
	}
	return 0
}

func (f *goFile) addImport(paths ...string) {
	paths = slices.DeleteFunc(slices.Clone(paths), func(path string) bool {
		return slices.Contains(f.imported, path) || slices.ContainsFunc(f.tree.Imports, func(spec *ast.ImportSpec) bool { return importPath(spec) == path })
	})
	if len(paths) == 0 {
		return
	}
	f.imported = append(f.imported, paths...)
	decl := findNode(f.tree, func(n *ast.GenDecl) bool { return n.Tok == gotoken.IMPORT })
	switch {
	case decl == nil:
		f.insert(f.tree.Name.End(), "\n\n"+f.p.importBlock(paths))
		return
	case !decl.Lparen.IsValid():
		spec := decl.Specs[0].(*ast.ImportSpec)
		if spec.Name != nil {
			f.insert(decl.End(), "\n\n"+f.p.importBlock(paths))
			return
		}
		f.replace(decl.Pos(), decl.End(), f.p.importBlock(append(paths, importPath(spec))))
		return
	}
	for _, path := range paths {
		var last ast.Spec
		for _, spec := range decl.Specs {
			if f.p.importGroup(importPath(spec.(*ast.ImportSpec))) == f.p.importGroup(path) {
				last = spec
			}
		}
		if last != nil {
			f.insert(last.End(), "\n"+strconv.Quote(path))
		} else {
			f.insert(decl.Rparen, "\n"+strconv.Quote(path)+"\n")
		}
	}
}

func (p *project) importBlock(paths []string) string {
	if len(paths) == 1 {
		return "import " + strconv.Quote(paths[0])
	}
	groups := [3]string{}
	for _, path := range paths {
		groups[p.importGroup(path)] += strconv.Quote(path) + "\n"
	}
	return "import (\n" + strings.TrimLeft(strings.Join(groups[:], "\n"), "\n") + ")"
}

// generatedImports are the packages generated code may use.
var generatedImports = []string{
	"context", "net/http", "time", "go.laravel.com/auth", "go.laravel.com/date", "go.laravel.com/db", "go.laravel.com/factory",
	"go.laravel.com/model", "go.laravel.com/numeric", "go.laravel.com/pagination", "go.laravel.com/schema", "go.laravel.com/validation",
	"go.laravel.com/validation/rule", "go.laravel.com/web",
}

func (p *project) importsOf(code string) []string {
	var out []string
	for _, path := range append(slices.Clone(generatedImports), p.module+"/models", p.module+"/services", p.module+"/database/factories") {
		if regexp.MustCompile(`(^|[^\w."])` + path[strings.LastIndexByte(path, '/')+1:] + `\.[A-Z]`).MatchString(code) {
			out = append(out, path)
		}
	}
	return out
}

// goSource is a new file: its package clause, the imports the body needs, and
// the body.
func (p *project) goSource(name, clause, body string) (string, error) {
	return formatGo(name, clause+"\n\n"+p.importBlock(p.importsOf(body))+"\n\n"+body)
}

// addToList adds an entry to a list of a package, such as migrations.All,
// unless the file already has marker.
func (p *project) addToList(name, list, marker, entry string) error {
	f, err := p.open(name)
	if err != nil {
		return err
	}
	if strings.Contains(f.source, marker) {
		return nil
	}
	literal := f.list(list)
	if literal == nil {
		return fmt.Errorf("%s has no %s list; add this to it: %s", name, list, entry)
	}
	f.addToLiteral(literal, entry)
	return f.save()
}

const (
	migrationsDir  = "database/migrations"
	migrationStamp = "2006_01_02_150405"
)

// migrationNamed is the file of a migration, whatever its time; empty when
// there is none.
func (p *project) migrationNamed(name string) string {
	entries, _ := os.ReadDir(p.path(migrationsDir))
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), "_"+name+".go") {
			return migrationsDir + "/" + entry.Name()
		}
	}
	return ""
}

// nextStamp is the time of a new migration, always after the ones there are:
// two migrations of the same second would run by name, and not by order.
func (p *project) nextStamp() string {
	next := time.Now().UTC().Truncate(time.Second)
	entries, _ := os.ReadDir(p.path(migrationsDir))
	for _, entry := range entries {
		if name := entry.Name(); len(name) > len(migrationStamp) {
			if at, err := time.Parse(migrationStamp, name[:len(migrationStamp)]); err == nil && !at.Before(next) {
				next = at.Add(time.Second)
			}
		}
	}
	return next.Format(migrationStamp)
}

// addMigration writes a migration and adds it to migrations.All, as
// make:migration does.
func (p *project) addMigration(name, body string) (string, error) {
	stamped := p.nextStamp() + "_" + name
	file, function := migrationsDir+"/"+stamped+".go", str.Camel(name)
	source, err := p.goSource(file, "package migrations", fmt.Sprintf("func %s(ctx context.Context) error {\n%s\n}\n", function, body))
	if err != nil {
		return "", err
	}
	if err := p.write(file, source); err != nil {
		return "", err
	}
	return file, p.addToList(migrationsDir+"/migrations.go", "All", strconv.Quote(stamped), fmt.Sprintf("{Name: %q, Run: %s}", stamped, function))
}

func (p *project) usesVue() bool {
	return strings.Contains(p.read("package.json"), `"@inertiajs/vue3"`) || p.exists("resources/js/pages/Ptah/Crud.vue")
}

func (p *project) stack() string {
	if p.usesVue() {
		return "vue"
	}
	return "react"
}

// stubPages returns the pages of a stack, as paths below resources/js.
func stubPages(stack string) ([]string, error) {
	var out []string
	root := "stubs/" + stack
	err := fs.WalkDir(stubFiles, root, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			out = append(out, strings.TrimPrefix(path, root+"/"))
		}
		return err
	})
	return out, err
}

func stubPage(stack, name string) string {
	data, _ := stubFiles.ReadFile("stubs/" + stack + "/" + name)
	return strings.ReplaceAll(string(data), "\r\n", "\n")
}
