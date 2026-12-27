package ptah

import (
	"cmp"
	"context"
	_ "embed"
	"flag"
	"fmt"
	"slices"
	"strings"

	laravel "go.laravel.com"
	"go.laravel.com/console"
)

//go:embed README.md
var readme string

type docsCommand struct {
	search string
	limit  int
	json   bool
}

func (*docsCommand) Name() string { return "ptah:docs" }
func (*docsCommand) Description() string {
	return "Show the options of the screen configs, or search the documentation"
}

func (d *docsCommand) Flags(flags *flag.FlagSet) {
	flags.StringVar(&d.search, "search", "", "Search the documentation for these `words`")
	flags.IntVar(&d.limit, "limit", 3, "Show this many `sections` of a search")
	flags.BoolVar(&d.json, "json", false, "Print JSON")
}

func (*docsCommand) Arguments() []laravel.Argument {
	return []laravel.Argument{{Name: "TOPIC", Description: strings.Join(docTopics, ", ")}}
}

func (d *docsCommand) Run(_ context.Context, c *console.Console) error {
	switch query := strings.TrimSpace(d.search); {
	case query != "":
		d.showSearch(c, query)
		return nil
	case len(c.Args) == 0:
		c.Line("topics: " + strings.Join(docTopics, ", ") + "\nusage: ptah:docs <topic> [--json]")
		return nil
	}
	topic, ok := docTopic(c.Args[0])
	if !ok {
		return fmt.Errorf("unknown topic %q; topics: %s", c.Args[0], strings.Join(docTopics, ", "))
	}
	if d.json {
		printJSON(c, topic)
	} else {
		c.Line(topicText(c.Args[0], topic))
	}
	return nil
}

func (d *docsCommand) showSearch(c *console.Console, query string) {
	hits := searchDocs(query, d.limit)
	if d.json {
		printJSON(c, hits)
		return
	}
	if len(hits) == 0 {
		c.Linef("No section of the docs matches '%s'. Try fewer or other words (accents and case are ignored).", query)
	}
	for _, hit := range hits {
		c.Linef("── %s § %s\n%s\n", hit.File, hit.Heading, hit.Body)
	}
}

var docTopics = []string{"column", "filter", "style", "action", "join", "mask"}

// docTopic describes a flag of ptah:config with the lists its parser reads.
func docTopic(name string) (ordered, bool) {
	switch name {
	case "column":
		options := ordered{}
		for _, o := range columnOptions {
			options.set(o.name, o.key)
		}
		return orderedOf("flag", "--column", "format", "field:type[:modifier...][:key=value...]",
			"types", configKinds, "modifiers", columnModifiers, "options", options,
			"structured", orderedOf(
				"validation", "rule|rule — e.g. required|email", "options", "value:Label,value:Label — a select's choices",
				"badges", "value|color|label,... — a select with only badges derives its options", "sd_array_search", "col,col"),
			"renderers", configRenderers,
			"notes", []string{
				"Modifiers are BARE: `:sortable`, never `sortable=true` (that stores a key nothing reads).",
				"Search covers every text column automatically — there is no searchable option.",
				"A full config key (`colsMinWidth=120px`) is accepted as-is.",
				"An unknown option is stored AND warned about; the warning names the likely intent.",
			},
			"example", "status:select:label=Status:renderer=badge:badges=active|green|Active,inactive|red|Inactive"), true
	case "filter":
		return orderedOf("flag", "--filter", "format", "field:type[:key=value...]", "types", []string{"text", "number", "date", "select"},
			"options", orderedOf("label", "shown in the panel", "operator", "default operator (see operators)", "options", "value:Label,... for a select filter",
				"whereHas", "relation to filter through", "field_relation", "column on the related model", "aggregate", "sum|count|… for a HAVING filter"),
			"operators", []string{"=", "!=", ">", "<", ">=", "<=", "LIKE"},
			"example", "status:select:label=Status:operator==:options=active:Active,inactive:Inactive"), true
	case "style":
		return orderedOf("flag", "--style", "format", "field:condition:value:css", "conditions", configConditions,
			"notes", []string{
				"The css segment is last and may contain `:` and `;`.",
				"The css may use `{{column}}` placeholders — only a safe value (hex colour, keyword) is substituted.",
				"`*` as the condition applies to every row.",
			},
			"example", "is_active:==:0:background:#FEF2F2;color:#B91C1C;"), true
	case "action":
		return orderedOf("flag", "--action", "format", "name:type:value[:key=value...]", "types", configActions,
			"colors", []string{"primary", "success", "danger", "warning", "info", "secondary"},
			"options", orderedOf("icon", "Boxicons class, e.g. bx-check", "color", "see colors", "permission", "gate or ptah permission that shows the action"),
			"example", "approve:livewire:approve(%id%):icon=bx-check:color=success"), true
	case "join":
		return orderedOf("flag", "--join", "format", "type:table:first=second[:distinct][:select=...]", "types", []string{"left", "inner"},
			"options", orderedOf("select", "col:alias,col2:alias2 or `col as alias`", "distinct", "bare `distinct`, or distinct=true|false"),
			"example", "left:suppliers:products.supplier_id=suppliers.id:select=suppliers.name:supplier_name"), true
	case "mask":
		return orderedOf("flag", "--column", "format", "field:type:mask=<name>",
			"masks", maskNames(),
			"transforms", []string{"money_to_float", "digits_only", "plate_clean", "date_br_to_iso", "date_iso_to_br", "uppercase", "lowercase", "trim"},
			"notes", []string{"Register a mask of the app with ptah.New().Mask(name, ptah.Mask{Patterns: ..., Store: ...}). `digits` and `decimal` always exist; the others are the `br` preset, which PTAH_MASK_PRESETS=br turns on."},
			"example", "document:text:mask=digits"), true
	}
	return ordered{}, false
}

// maskNames are the masks the editor offers, and the two that only a config
// names.
func maskNames() []string {
	names := []string{"digits", "decimal"}
	for _, name := range asList(editorChoices["masks"]) {
		if name != "" {
			names = append(names, scalarText(name))
		}
	}
	return names
}

func topicText(name string, topic ordered) string {
	usage := func(key string) string {
		return fmt.Sprintf(`%s="%s"`, topic.values["flag"], topic.values[key])
	}
	lines := []string{name + " — " + usage("format")}
	for _, key := range topic.keys {
		switch value := topic.values[key].(type) {
		case ordered:
			var pairs []string
			for _, option := range value.keys {
				pairs = append(pairs, option+"→"+scalarText(value.values[option]))
			}
			lines = append(lines, key+": "+strings.Join(pairs, ", "))
		case []string:
			if key != "notes" {
				lines = append(lines, key+": "+strings.Join(value, ", "))
			}
		}
	}
	notes, _ := topic.values["notes"].([]string)
	for _, note := range notes {
		lines = append(lines, "• "+note)
	}
	return strings.Join(append(lines, "example: "+usage("example")), "\n")
}

type docHit struct {
	File    string `json:"file"`
	Heading string `json:"heading"`
	Score   int    `json:"score"`
	Body    string `json:"body"`
}

var stopWords = strings.Fields(`and the for with how what from that this into not are can does
	por para com que uma como dos das nos nas sem mais qual quando`)

func searchTerms(query string) []string {
	var out []string
	for _, word := range strings.FieldsFunc(foldText(query), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || strings.ContainsRune("_.:-", r))
	}) {
		if len(word) >= 3 && !slices.Contains(stopWords, word) && !slices.Contains(out, word) {
			out = append(out, word)
		}
	}
	return out
}

// searchDocs ranks the sections of the README and of the agent files. A term
// counts at the start of a word, and more in a heading.
func searchDocs(query string, limit int) []docHit {
	files := [][2]string{{"README.md", strings.ReplaceAll(readme, "\r\n", "\n")}, {"AGENTS.md (ptah block)", resource("agents/AGENTS.md")}}
	for _, name := range skillNames {
		files = append(files, [2]string{skillFile(name), skillText(name)})
	}
	hits, terms := []docHit{}, searchTerms(query)
	for _, file := range files {
		for _, s := range docSections(file[1]) {
			heading, body := foldText(s.Heading), foldText(s.Body)
			score, matched := 0, 0
			for _, term := range terms {
				found := wordStarts(heading, term)*15 + min(wordStarts(body, term), 6)
				if found > 0 {
					matched++
				}
				score += found
			}
			if matched == 0 {
				continue
			}
			s.File, s.Score, s.Body = file[0], score*matched, strings.TrimSpace(s.Body)
			if lines := strings.Split(s.Body, "\n"); len(lines) > 40 {
				s.Body = strings.Join(lines[:40], "\n") + "\n…"
			}
			hits = append(hits, s)
		}
	}
	slices.SortStableFunc(hits, func(a, b docHit) int {
		return cmp.Or(b.Score-a.Score, strings.Compare(a.File, b.File), strings.Compare(a.Heading, b.Heading))
	})
	return hits[:min(len(hits), max(limit, 1))]
}

// docSections splits a Markdown document at its headings, outside code.
func docSections(markdown string) []docHit {
	var out []docHit
	var current docHit
	fence := false
	for line := range strings.SplitSeq(markdown, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			fence = !fence
		}
		text := strings.TrimLeft(line, "#")
		level := len(line) - len(text)
		if fence || level < 1 || level > 4 || !strings.HasPrefix(text, " ") {
			current.Body += line + "\n"
			continue
		}
		if current.Heading != "" || !isBlank(current.Body) {
			out = append(out, current)
		}
		current = docHit{Heading: strings.TrimSpace(text)}
	}
	return append(out, current)
}

func wordStarts(text, term string) int {
	count := 0
	for from := 0; ; {
		i := strings.Index(text[from:], term)
		if i < 0 {
			return count
		}
		i += from
		if i == 0 || !(isAlnum(rune(text[i-1])) || text[i-1] == '_') {
			count++
		}
		from = i + len(term)
	}
}
