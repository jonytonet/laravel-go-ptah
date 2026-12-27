package ptah

import (
	"context"
	"embed"
	"flag"
	"path/filepath"
	"strings"

	"go.laravel.com/console"
)

//go:embed resources
var resourceFiles embed.FS

//go:embed stubs
var stubFiles embed.FS

// resource is a file of the package, with \n line ends.
func resource(name string) string {
	data, err := resourceFiles.ReadFile("resources/" + name)
	if err != nil {
		panic("ptah: " + err.Error())
	}
	return strings.ReplaceAll(string(data), "\r\n", "\n")
}

var (
	schemaFiles = []string{"crud-config.schema.json", "crud-config-export.schema.json", "components.json"}
	skillNames  = []string{"ptah-development", "ptah-scaffold", "ptah-config"}
)

type ideCommand struct{ path string }

func (*ideCommand) Name() string { return "ptah:ide" }
func (*ideCommand) Description() string {
	return "Write the JSON schemas of the screen configs for the editor"
}

func (i *ideCommand) Flags(flags *flag.FlagSet) {
	flags.StringVar(&i.path, "path", ".ptah/ide", "Write to this `folder`")
}

func (i *ideCommand) Run(ctx context.Context, c *console.Console) error {
	root := projectRoot(ctx)
	dir := inProject(root, i.path)
	for _, name := range schemaFiles {
		file := filepath.Join(dir, name)
		status, err := publish(file, resource("ide/"+name))
		if err != nil {
			return err
		}
		c.Linef("  %s  %s", status, relativeTo(root, file))
	}
	c.Infof("IDE files of ptah %s in %s", Version, relativeTo(root, dir))
	c.Line(`  In crud-config JSON files: "$schema": "./.ptah/ide/crud-config.schema.json" (or map it in .vscode/settings.json → json.schemas).`)
	return nil
}

// staleSchemas are the schemas of another version; none for a project that did
// not publish them.
func staleSchemas(dir string) []string {
	var out []string
	missing := 0
	for _, name := range schemaFiles {
		text, exists := readText(filepath.Join(dir, name))
		if !exists {
			missing++
		}
		if text != resource("ide/"+name) {
			out = append(out, name)
		}
	}
	if missing == len(schemaFiles) {
		return nil
	}
	return out
}

type skillsCommand struct{ force bool }

func (*skillsCommand) Name() string { return "ptah:skills" }
func (*skillsCommand) Description() string {
	return "Publish the skills and the AGENTS.md block that teach agents ptah"
}

func (s *skillsCommand) Flags(flags *flag.FlagSet) {
	flags.BoolVar(&s.force, "force", false, "Replace the skills that were edited")
}

func skillFile(name string) string { return ".agents/skills/" + name + "/SKILL.md" }

func skillText(name string) string { return resource("agents/skills/" + name + "/SKILL.md") }

func (s *skillsCommand) Run(ctx context.Context, c *console.Console) error {
	root := projectRoot(ctx)
	for _, name := range skillNames {
		rel, content := skillFile(name), skillText(name)
		file := filepath.Join(root, filepath.FromSlash(rel))
		if current, exists := readText(file); exists && current != content && !s.force {
			c.Warnf("%s differs from this version's (edited, or from an older ptah): left as is; --force replaces it.", rel)
			continue
		}
		status, err := publish(file, content)
		if err != nil {
			return err
		}
		c.Linef("  %s  %s", status, rel)
	}
	file := filepath.Join(root, "AGENTS.md")
	current, _ := readText(file)
	status, err := publish(file, withAgentsBlock(current))
	if err != nil {
		return err
	}
	c.Linef("  %s  AGENTS.md (ptah block)", status)
	c.Infof("Agent skills of ptah %s published.", Version)
	return nil
}

const (
	blockStart = "<!-- ptah:begin (laravel ptah:skills rewrites this block) -->"
	blockEnd   = "<!-- ptah:end -->"
)

// withAgentsBlock puts the block of the package in an AGENTS.md, over the one
// it has or at the end.
func withAgentsBlock(current string) string {
	block := blockStart + "\n" + resource("agents/AGENTS.md") + blockEnd + "\n"
	before, rest, started := strings.Cut(current, blockStart)
	if _, after, ended := strings.Cut(rest, blockEnd); started && ended {
		return before + block + strings.TrimLeft(after, "\n")
	}
	if current = strings.TrimRight(current, "\n"); current != "" {
		current += "\n\n"
	}
	return current + block
}

func staleSkills(root string) []string {
	var out []string
	for _, name := range skillNames {
		if text, _ := readText(filepath.Join(root, filepath.FromSlash(skillFile(name)))); text != skillText(name) {
			out = append(out, skillFile(name))
		}
	}
	if agents, _ := readText(filepath.Join(root, "AGENTS.md")); agents != withAgentsBlock(agents) {
		out = append(out, "AGENTS.md (ptah block)")
	}
	return out
}
