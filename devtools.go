package ptah

import (
	"cmp"
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/console"
)

// The developer tools: what a person, or an agent, runs instead of opening
// models, migrations, and configs. All but ptah:check --write only read.

func devCommands() []laravel.Command {
	return []laravel.Command{
		&mapCommand{}, &screenCommand{}, &checkCommand{}, &whyEmptyCommand{}, &lastErrorCommand{}, &upgradeCheckCommand{},
		&mcpCommand{}, &ideCommand{}, &skillsCommand{}, &docsCommand{},
	}
}

// managedColumns are filled by the engine, never by a form.
var managedColumns = []string{"id", "created_at", "updated_at", "deleted_at", "created_by", "updated_by", "deleted_by"}

// storedConfig is a row of crud_configs.
type storedConfig struct {
	model, route string
	config       map[string]any
}

func storedConfigs(ctx context.Context) ([]storedConfig, error) {
	if exists, err := newCatalog("", nil).hasTable(ctx, "crud_configs"); !exists || err != nil {
		return nil, err
	}
	rows, err := selectRecords(ctx, frag("select model, route, config from crud_configs order by model, route"))
	out := make([]storedConfig, len(rows))
	for i, row := range rows {
		out[i] = storedConfig{textAt(row, "model"), textAt(row, "route"), asMap(row["config"])}
	}
	return out, err
}

// columnShape is a column with what a form needs to fill it.
type columnShape struct {
	tableColumn
	udt       string
	generated bool
	length    int64
}

func tableShape(ctx context.Context, table string) ([]columnShape, error) {
	rows, err := selectRecords(ctx, frag(`select column_name::text as name, data_type::text as kind, udt_name::text as udt, is_nullable::text as nullable,
			column_default::text as fallback, is_identity = 'YES' or coalesce(column_default like 'nextval(%', false) as generated,
			character_maximum_length::bigint as length
		from information_schema.columns where table_schema = 'public' and table_name = ? order by ordinal_position`, table))
	out := make([]columnShape, len(rows))
	for i, r := range rows {
		length, _ := intOf(r["length"])
		out[i] = columnShape{
			tableColumn: tableColumn{
				name: textAt(r, "name"), dataType: textAt(r, "kind"), nullable: r["nullable"] == "YES", defaultValue: strings.TrimSpace(textAt(r, "fallback")),
			},
			udt: textAt(r, "udt"), generated: r["generated"] == true, length: length,
		}
	}
	return out, err
}

type foreignKey struct{ column, table, target string }

func foreignKeys(ctx context.Context, table string) ([]foreignKey, error) {
	rows, err := selectRecords(ctx, frag(`select a.attname::text as name, r.relname::text as target, f.attname::text as key
		from pg_constraint c join pg_class t on t.oid = c.conrelid join pg_namespace n on n.oid = t.relnamespace
		join pg_class r on r.oid = c.confrelid join pg_attribute a on a.attrelid = c.conrelid and a.attnum = c.conkey[1]
		join pg_attribute f on f.attrelid = c.confrelid and f.attnum = c.confkey[1]
		where c.contype = 'f' and cardinality(c.conkey) = 1 and n.nspname = 'public' and t.relname = ? order by a.attnum`, table))
	out := make([]foreignKey, len(rows))
	for i, r := range rows {
		out[i] = foreignKey{textAt(r, "name"), textAt(r, "target"), textAt(r, "key")}
	}
	return out, err
}

func (list screens) allOf(table string) []*Screen {
	return slices.DeleteFunc(slices.Clone(list), func(s *Screen) bool { return s.table != table })
}

// viewer is the person, and the company, a command opens a screen as.
type viewer struct {
	user    string
	company int64
}

// viewerOf checks the --as of a command. Without a company it is the one the
// person would start in.
func (p *Ptah) viewerOf(ctx context.Context, user string, company int64) (viewer, error) {
	v := viewer{strings.TrimSpace(user), company}
	if v.user != "" {
		exists, err := newCatalog("", nil).hasTable(ctx, "users")
		if exists && err == nil {
			exists, err = anyRow(ctx, frag("select 1 as hit from users where id::text = ?", v.user))
		}
		if err != nil {
			return v, err
		}
		if !exists {
			return v, fmt.Errorf("no user with id %s", v.user)
		}
	}
	if v.company != 0 || !p.cfg.companyOn() {
		return v, nil
	}
	if exists, err := newCatalog("", nil).hasTable(ctx, "ptah_companies"); !exists || err != nil {
		return v, err
	}
	id, known := userKey(v.user)
	pool, err := p.companiesOf(ctx, id, known)
	if err == nil && len(pool) == 0 {
		pool, err = activeCompanies(ctx)
	}
	if err != nil {
		return v, err
	}
	v.company = defaultCompany(pool)
	return v, nil
}

// mayOpen reports whether the viewer reads the screen. A gate of the
// application needs a request, so its answer is unknown here and counts as yes.
func (p *Ptah) mayOpen(ctx context.Context, s *Screen, v viewer) (bool, error) {
	if !p.cfg.enforced() {
		return true, nil
	}
	identifier, err := p.identifierOf(ctx, s)
	if identifier == "" || err != nil {
		return err == nil, err
	}
	if _, known := userKey(v.user); !known {
		return false, nil
	}
	if p.cfg.gateDriver() {
		return true, nil
	}
	return p.mayRead(ctx, s, identifier, v.user, v.company)
}

// openAs opens a screen as the viewer sees it, with what they saved; nil when
// the screen or its table does not exist.
func (p *Ptah) openAs(ctx context.Context, key string, v viewer) (*engine, error) {
	e, err := p.loadFor(ctx, key, v.user, v.company, func(parent string) (*engine, error) { return p.openAs(ctx, parent, v) })
	if e == nil || err != nil {
		return nil, err
	}
	return e, e.start(ctx, true)
}

// sqlText is a query with its values in place, to read and not to run.
func sqlText(query fragment) string {
	var out strings.Builder
	var inside rune
	n := 0
	for _, c := range query.sql {
		switch {
		case inside != 0:
			if c == inside {
				inside = 0
			}
		case c == '\'' || c == '"':
			inside = c
		case c == '?' && n < len(query.args):
			out.WriteString(sqlLiteral(query.args[n]))
			n++
			continue
		}
		out.WriteRune(c)
	}
	return oneLine(out.String(), 400)
}

func sqlLiteral(value any) string {
	switch x := value.(type) {
	case nil:
		return "NULL"
	case bool, int, int64, float64:
		return fmt.Sprint(x)
	case time.Time:
		return "'" + x.Format(time.RFC3339) + "'"
	}
	return "'" + strings.ReplaceAll(fmt.Sprint(value), "'", "''") + "'"
}

func oneLine(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	if letters := []rune(text); len(letters) > limit {
		return string(letters[:limit]) + "…"
	}
	return text
}

// pairsText is a map as key='value', key=1.
func pairsText(values map[string]any) string {
	var out []string
	for _, key := range storedKeys(values) {
		text := string(encodeJSON(values[key]))
		if s, ok := values[key].(string); ok {
			text = "'" + strings.ReplaceAll(s, "'", `\'`) + "'"
		}
		out = append(out, key+"="+text)
	}
	return strings.Join(out, ", ")
}

func printJSON(c *console.Console, value any) { c.Line(string(encodeJSON(value))) }

// The files of the project.

func projectRoot(ctx context.Context) string {
	base := cmp.Or(config.From(ctx).App.BasePath, ".")
	if full, err := filepath.Abs(base); err == nil {
		return full
	}
	return base
}

// inProject is a path a person typed: absolute, or from the root.
func inProject(root, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(root, path)
}

func relativeTo(root, path string) string {
	if rel, err := filepath.Rel(root, path); err == nil && filepath.IsLocal(rel) {
		path = rel
	}
	return filepath.ToSlash(path)
}

// goFiles are the Go files of the application under a folder.
func goFiles(dir string) []string {
	var out []string
	_ = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return nil
		case entry.IsDir():
			name := entry.Name()
			if path != dir && (strings.HasPrefix(name, ".") || slices.Contains([]string{"node_modules", "vendor", "storage", "public"}, name)) {
				return filepath.SkipDir
			}
		case strings.HasSuffix(path, ".go"):
			out = append(out, path)
		}
		return nil
	})
	return out
}

// readText is a file with \n line ends; ok is false without the file.
func readText(path string) (text string, ok bool) {
	data, err := os.ReadFile(path)
	return strings.ReplaceAll(string(data), "\r\n", "\n"), err == nil
}

// publish writes a file, and says what that did to it.
func publish(path, content string) (status string, err error) {
	current, exists := readText(path)
	switch {
	case exists && current == content:
		return "up to date", nil
	case exists:
		status = "updated"
	default:
		status = "created"
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	return status, os.WriteFile(path, []byte(content), 0o644)
}
