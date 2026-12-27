package ptah

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func write(t *testing.T, path, text string) {
	t.Helper()
	if _, err := publish(path, text); err != nil {
		t.Fatal(err)
	}
}

func TestReadModels(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "order.go"), `package models
import "go.laravel.com/model"
type Order struct {
	model.Model
	ID int64
	Customer *Customer `+"`json:\"customer\" model:\"belongs_to\"`"+`
	Author *User `+"`model:\"belongs_to,foreign_key=written_by\"`"+`
	Items []OrderItem `+"`model:\"has_many\"`"+`
}
type status struct{ ID int }
type Totals struct{ Sum float64 }`)
	write(t, filepath.Join(dir, "sales", "person.go"), "package sales\ntype Person struct{ ID int64 }\nfunc (Person) TableName() string { return \"members\" }")
	models := readModels(dir)
	if len(models) != 2 || models[0].table != "orders" || models[1].class != "sales/Person" || models[1].table != "members" {
		t.Fatalf("models: %+v", models)
	}
	want := []modelRelation{{"customer", "belongsTo", "Customer", "customer_id"}, {"author", "belongsTo", "User", "written_by"}, {"items", "hasMany", "OrderItem", ""}}
	if !slices.Equal(models[0].relations, want) {
		t.Errorf("relations: %+v", models[0].relations)
	}
}

func TestTodoText(t *testing.T) {
	for line, want := range map[string]string{
		"	x := 1 // TODO: price it": "price it", "//TODO later": "later", " * TODO: this": "this", `s := "TODO: no"`: "", "// nothing TODO": "", "// TODO": "",
	} {
		if got := todoText(line); got != want {
			t.Errorf("%q: %q, not %q", line, got, want)
		}
	}
}

func TestLastError(t *testing.T) {
	root := t.TempDir()
	file := filepath.ToSlash(filepath.Join(root, "handlers", "orders.go"))
	text := `time=2026-11-10T03:53:15.478Z level=INFO msg="fine"
time=2026-11-10T03:54:02.031Z level=ERROR msg="loading: column \"x\" does not exist (SQL: select x\n from orders where note = $1)" method=GET path=/a location=` + file + `:42 type=*db.QueryError request_id=abc
time=2026-11-10T03:55:00Z level=WARN msg="level=ERROR"
a line that is not an entry`
	found := lastErrorIn(text, root, 6)
	if found == nil || found.Message != `loading: column "x" does not exist` || *found.SQL != "select x from orders where note = $1" ||
		*found.File != "handlers/orders.go" || *found.Line != 42 || *found.Exception != "*db.QueryError" || *found.ErrorID != "abc" {
		t.Fatalf("text: %+v", found)
	}

	stack := `goroutine 34 [running]:\napp/handlers.Show(0xc000)\n\t` + file + `:27 +0x1f\ngo.laravel.com/web.run(...)\n\t/go/pkg/web/router.go:9 +0x2\napp/routes.Web()\n\t` + file + `:30 +0x3\n`
	json := `{"time":"2026-11-10T03:54:02Z","level":"error","message":"panic: boom","type":"*web.PanicError","location":"` + file + `:27","stack":"` + stack + `"}`
	found = lastErrorIn(json, root, 1)
	if found == nil || len(found.Frames) != 1 || found.HiddenFrames != 2 || found.Frames[0] != (errorFrame{1, "handlers/orders.go", 27, "app/handlers.Show"}) {
		t.Fatalf("json: %+v", found)
	}
	if lastErrorIn("level=INFO msg=x", root, 1) != nil {
		t.Error("an entry that is not an error was found")
	}
}

// The list of upgrade-check is written by hand, so it is compared with what the
// code reads.
func TestEnvKeys(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	read := map[string]bool{}
	for _, file := range files {
		code, _ := os.ReadFile(file)
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		for _, found := range regexp.MustCompile(`\("(PTAH_[A-Z0-9_]+)"`).FindAllStringSubmatch(string(code), -1) {
			read[found[1]] = true
			if !slices.Contains(envKeys, found[1]) {
				t.Errorf("%s reads %s, which envKeys does not have", file, found[1])
			}
		}
	}
	for _, key := range envKeys {
		if !read[key] {
			t.Errorf("no code reads %s", key)
		}
	}
	if dead := deadEnvKeys("PTAH_LOCALE=en\n# PTAH_OLD=1\nexport PTAH_GONE=1\nPTAH_GONE=2\nAPP_ENV=x"); !slices.Equal(dead, []string{"PTAH_GONE"}) {
		t.Errorf("dead keys: %v", dead)
	}
}

func TestVersions(t *testing.T) {
	for goMod, want := range map[string][2]string{
		"require (\n\t" + modulePath + " v0.0.9\n)":                                  {"0.0.9", ""},
		"require " + modulePath + " v0.1.0\nreplace " + modulePath + " => ../ptah\n": {"0.1.0", "../ptah"},
		"module app": {"", ""},
	} {
		if required, replaced := moduleVersion(goMod); required != want[0] || replaced != want[1] {
			t.Errorf("%q: %q %q", goMod, required, replaced)
		}
	}
	manifest := `{"dependencies": {"@ptah-ui/kit": "^0.1.9"}}`
	if got := uiFound(manifest, ""); got != "0.1.9" {
		t.Errorf("asked: %q", got)
	}
	if got := uiFound(manifest, `{"version": "0.2.1"}`); got != "0.2.1" {
		t.Errorf("installed: %q", got)
	}
	if got := uiFound(`{}`, `{"version": "0.2.1"}`); got != "" {
		t.Errorf("a project without the kit: %q", got)
	}
}

func TestAgentsBlock(t *testing.T) {
	first := withAgentsBlock("# My app\n")
	if !strings.HasPrefix(first, "# My app\n\n"+blockStart) || withAgentsBlock(first) != first {
		t.Errorf("block: %.80q", first)
	}
	old := "before\n" + blockStart + "\nold\n" + blockEnd + "\nafter\n"
	if got := withAgentsBlock(old); strings.Contains(got, "\nold\n") || !strings.HasPrefix(got, "before\n") || !strings.HasSuffix(got, blockEnd+"\nafter\n") {
		t.Errorf("replaced: %q", got)
	}
}

func TestMCP(t *testing.T) {
	in := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}
{"jsonrpc":"2.0","method":"notifications/initialized"}

{"jsonrpc":"2.0","id":"a","method":"tools/call","params":{"name":"ptah-why-empty","arguments":{"model":"orders","user_id":7}}}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"ptah-validate-config","arguments":{"config":{"cols":[]}}}}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"ptah-screen"}}
{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"nope"}}
[{"jsonrpc":"2.0","id":5,"method":"ping"},{"jsonrpc":"2.0","method":"x"}]
{broken
{"jsonrpc":"2.0","id":6,"method":"nope"}`
	var out strings.Builder
	if err := serveMCP(strings.NewReader(in), &out, func(args []string) (string, bool) { return strings.Join(args, "|"), false }); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	for i, want := range []string{
		`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2024-11-05"`,
		`{"jsonrpc":"2.0","id":"a","result":{"content":[{"type":"text","text":"ptah:why-empty|--as=7|--|orders"}],"isError":false}}`,
		`{"jsonrpc":"2.0","id":2,"result":{"content":[{"type":"text","text":"ptah:config:doctor|--config={\"cols\":[]}"}],"isError":false}}`,
		`{"jsonrpc":"2.0","id":3,"result":{"content":[{"type":"text","text":"Missing required argument \"model\"."}],"isError":true}}`,
		`{"jsonrpc":"2.0","id":4,"error":{"code":-32602,"message":"Unknown tool \"nope\"."}}`,
		`[{"jsonrpc":"2.0","id":5,"result":{}}]`,
		`{"jsonrpc":"2.0","id":null,"error":{"code":-32700`,
		`{"jsonrpc":"2.0","id":6,"error":{"code":-32601,"message":"Method not found: nope"}}`,
	} {
		if i >= len(lines) || !strings.HasPrefix(lines[i], want) {
			t.Fatalf("answer %d is not %s:\n%s", i, want, out.String())
		}
	}
	names := map[string]bool{}
	for _, command := range devCommands() {
		names[command.Name()] = true
	}
	for _, tool := range mcpTools {
		if !names[tool.command] && tool.command != "ptah:config:doctor" {
			t.Errorf("%s runs %s, which does not exist", tool.name, tool.command)
		}
	}
}
