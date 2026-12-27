package ptah

import (
	"context"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/config"
	"go.laravel.com/date"
	"go.laravel.com/web"
)

// AIConfig are the settings of the assistant. The environment sets each one
// with the name in its comment.
type AIConfig struct {
	// Enabled turns the assistant on: PTAH_MODULE_AI_AGENT.
	Enabled bool
	// SystemPrompt is for the models without one: PTAH_AI_SYSTEM_PROMPT.
	SystemPrompt string
	// MaxHistory is how many messages a turn sends back: PTAH_AI_MAX_HISTORY.
	MaxHistory int
	// MaxStoredMessages is how many a conversation keeps, zero for all of them:
	// PTAH_AI_MAX_STORED_MESSAGES.
	MaxStoredMessages int
	// ToolResultHistory is how many bytes of the result of a tool stay in the
	// history, zero for none: PTAH_AI_TOOL_RESULT_HISTORY_BYTES.
	ToolResultHistory int
	// ConfirmationTTL is how long a preview waits: PTAH_AI_CONFIRMATION_TTL, in
	// minutes.
	ConfirmationTTL time.Duration
	// MaxPreviewRows is how many rows a preview shows: PTAH_AI_MAX_PREVIEW_ROWS.
	MaxPreviewRows int
	// RateLimit is how many turns a person has per minute: PTAH_AI_RATE_LIMIT.
	RateLimit int
	// Stream sends the answer as it arrives: PTAH_AI_STREAM.
	Stream bool
	// MaxMessageChars limits a message: PTAH_AI_MAX_MESSAGE_CHARS.
	MaxMessageChars int
	// MaxSteps is how many times a turn may ask the model: PTAH_AI_MAX_STEPS.
	MaxSteps int
	// DailyTokenLimit is per person, zero for no limit: PTAH_AI_DAILY_TOKEN_LIMIT.
	DailyTokenLimit int64
	// ExposeSystemDetails tells the assistant the versions and the environment:
	// PTAH_AI_EXPOSE_SYSTEM_DETAILS.
	ExposeSystemDetails bool
	// KeepToolSchema sends the parameters of a tool as they were written, even
	// incomplete: PTAH_AI_NORMALIZE_TOOL_SCHEMA=false.
	KeepToolSchema bool
	// Attachments lets a message have files: PTAH_AI_ATTACHMENTS.
	Attachments bool
	// AttachMaxKB, AttachMaxFiles, and AttachMaxChars limit the files:
	// PTAH_AI_ATTACH_MAX_KB, PTAH_AI_ATTACH_MAX_FILES, PTAH_AI_ATTACH_MAX_CHARS.
	AttachMaxKB, AttachMaxFiles, AttachMaxChars int
	// AttachExtensions are the accepted ones: PTAH_AI_ATTACH_EXTENSIONS.
	AttachExtensions string
	// RequestTimeout is for each request to a provider: PTAH_AI_REQUEST_TIMEOUT,
	// in seconds.
	RequestTimeout time.Duration
	// FakeProvider offers a provider without a network: PTAH_AI_FAKE_PROVIDER.
	FakeProvider bool
}

func aiFrom(env *config.Env) AIConfig {
	timeout := env.Int("PTAH_AI_REQUEST_TIMEOUT", 0)
	if timeout <= 0 {
		timeout, _ = strconv.Atoi(strings.TrimSpace(os.Getenv("PRISM_REQUEST_TIMEOUT")))
	}
	if timeout <= 0 {
		timeout = 30
	}
	return AIConfig{
		Enabled:             env.Bool("PTAH_MODULE_AI_AGENT", false),
		SystemPrompt:        env.String("PTAH_AI_SYSTEM_PROMPT", "You are a helpful assistant."),
		MaxHistory:          max(env.Int("PTAH_AI_MAX_HISTORY", 20), 0),
		MaxStoredMessages:   max(env.Int("PTAH_AI_MAX_STORED_MESSAGES", 500), 0),
		ToolResultHistory:   max(env.Int("PTAH_AI_TOOL_RESULT_HISTORY_BYTES", 8000), 0),
		ConfirmationTTL:     time.Duration(max(env.Int("PTAH_AI_CONFIRMATION_TTL", 30), 1)) * time.Minute,
		MaxPreviewRows:      max(env.Int("PTAH_AI_MAX_PREVIEW_ROWS", 50), 1),
		RateLimit:           max(env.Int("PTAH_AI_RATE_LIMIT", 30), 1),
		Stream:              env.Bool("PTAH_AI_STREAM", true),
		MaxMessageChars:     max(env.Int("PTAH_AI_MAX_MESSAGE_CHARS", 8000), 1),
		MaxSteps:            min(max(env.Int("PTAH_AI_MAX_STEPS", 5), 1), 50),
		DailyTokenLimit:     int64(env.Int("PTAH_AI_DAILY_TOKEN_LIMIT", 0)),
		ExposeSystemDetails: env.Bool("PTAH_AI_EXPOSE_SYSTEM_DETAILS", false),
		KeepToolSchema:      !env.Bool("PTAH_AI_NORMALIZE_TOOL_SCHEMA", true),
		Attachments:         env.Bool("PTAH_AI_ATTACHMENTS", true),
		AttachMaxKB:         max(env.Int("PTAH_AI_ATTACH_MAX_KB", 8192), 1),
		AttachMaxFiles:      max(env.Int("PTAH_AI_ATTACH_MAX_FILES", 4), 1),
		AttachMaxChars:      max(env.Int("PTAH_AI_ATTACH_MAX_CHARS", 60000), 1000),
		AttachExtensions:    env.String("PTAH_AI_ATTACH_EXTENSIONS", "png,jpg,jpeg,gif,webp,pdf,txt,md,csv,json,docx"),
		RequestTimeout:      time.Duration(timeout) * time.Second,
		FakeProvider:        env.Bool("PTAH_AI_FAKE_PROVIDER", false),
	}
}

// AITool is something the assistant can do for a person.
type AITool struct {
	// Name and Description are what the model reads to choose the tool.
	Name, Description string
	// Parameters is the JSON Schema of the arguments.
	Parameters map[string]any
	// Permission is the key a person needs, with Action, which is Read when it is
	// empty. A tool without one is for everybody who is logged in.
	Permission string
	Action     Action
	// Forget keeps the result out of the history of the conversation.
	Forget bool
	// Run does the work, and returns what the model reads as JSON. A struct keeps
	// the order of its fields.
	Run func(c *AIContext, arguments map[string]any) (any, error)
	// Preview replaces Run in a tool that writes: the person sees what will
	// happen, and only their click calls Commit, with the payload of the preview.
	Preview func(c *AIContext, arguments map[string]any) (*AIPreview, error)
	Commit  func(c *AIContext, payload any) (any, error)
}

// AIContext is who is talking to the assistant. It is a context.Context.
type AIContext struct {
	*web.Request
	User, Company int64
}

// AIPreview is what a tool will write. Without rows and without a payload there
// is nothing to confirm.
type AIPreview struct {
	Summary string
	Rows    []map[string]any
	// Columns are the ones of the table, in order; all of them when it is empty.
	Columns []AIColumn
	Payload any
}

// AIColumn is a column of a preview.
type AIColumn struct{ Key, Label string }

// AICommand runs a tool when a person types its name after a slash, without
// asking the model to choose it.
type AICommand struct {
	Tool        string
	Arguments   map[string]any
	Description string
	// Permission is asked besides the one of the tool.
	Permission string
	Action     Action
}

type namedCommand struct {
	AICommand
	name string
}

// AITools adds tools to the assistant. One with the name of another replaces it.
func (p *Ptah) AITools(tools ...AITool) *Ptah {
	for _, tool := range tools {
		p.aiTools = append(slices.DeleteFunc(p.aiTools, func(t AITool) bool { return t.Name == tool.Name }), tool)
	}
	return p
}

// AICommand adds a command, which a person types as /name.
func (p *Ptah) AICommand(name string, command AICommand) *Ptah {
	p.aiCommands = append(p.aiCommands, namedCommand{command, strings.ToLower(strings.TrimSpace(name))})
	return p
}

func (p *Ptah) aiTool(name string) *AITool {
	if at := slices.IndexFunc(p.aiTools, func(t AITool) bool { return t.Name == name }); at >= 0 {
		return &p.aiTools[at]
	}
	return nil
}

func (p *Ptah) aiPermission(c *AIContext, key string, action Action) (bool, error) {
	if !p.cfg.Permissions {
		return true, nil
	}
	if action == "" {
		action = Read
	}
	return p.canDo(c.Request, key, action)
}

func (p *Ptah) mayUse(c *AIContext, tool *AITool) (bool, error) {
	if tool.Permission == "" {
		return true, nil
	}
	return p.aiPermission(c, tool.Permission, tool.Action)
}

// schema is the one of the parameters, which some providers refuse without
// properties.
func (t *AITool) schema(keep bool) map[string]any {
	out := objectOf(roundTrip(t.Parameters))
	if t.Parameters == nil {
		out["type"] = "object"
	}
	if !keep {
		if asMap(out["properties"]) == nil {
			out["properties"] = object{}
		}
		if out["type"] == nil {
			out["type"] = "object"
		}
	}
	return out
}

// decode reads the lists and objects a model sent as text.
func (t *AITool) decode(arguments map[string]any) map[string]any {
	out := merged(arguments, nil)
	for name, definition := range asMap(roundTrip(t.Parameters["properties"])) {
		text, isText := out[name].(string)
		if kind := stringAt(definition, "type"); !isText || kind != "array" && kind != "object" {
			continue
		}
		if decoded, err := decodeJSON([]byte(text)); err == nil && (asMap(decoded) != nil || asList(decoded) != nil) {
			out[name] = decoded
		}
	}
	return out
}

func (p *Ptah) canManageAI(r *web.Request) (bool, error) {
	if allowed, err := p.canDo(r, "ai.config", Read); err != nil || allowed {
		return allowed, err
	}
	return p.isMaster(r)
}

// The tools of the package.

func (p *Ptah) ownAITools() []AITool {
	return []AITool{
		{
			Name:        "getSystemInfo",
			Description: "Returns information about the system: application name, framework version and current environment.",
			Run: func(c *AIContext, _ map[string]any) (any, error) {
				app := config.From(c).App
				out := orderedOf("app_name", app.Name, "timezone", "UTC", "locale", p.locale)
				if p.cfg.AI.ExposeSystemDetails {
					out.set("framework", "Laravel for Go")
					out.set("ptah_version", Version)
					out.set("environment", string(app.Env))
				}
				return out, nil
			},
		},
		{
			Name: "getCurrentDateTime",
			Description: "Returns the current date and time in the application timezone. Use this whenever the user asks about the current date, time, " +
				"day of the week, etc.",
			Run: func(c *AIContext, _ map[string]any) (any, error) {
				now := date.Now(c).UTC()
				return orderedOf("datetime", now.Format(time.DateTime), "date", now.Format(time.DateOnly), "time", now.Format(time.TimeOnly),
					"day_of_week", weekdayName(now.Weekday(), p.locale), "timezone", "UTC", "unix", now.Unix()), nil
			},
		},
		{
			Name: "find_menu",
			Description: "Finds where a screen or feature lives in this application's navigation menu. Use it whenever the user asks where something is, " +
				"how to reach a screen, or what screens exist. Returns the trail to click, from the top level down, and the URL. " +
				"Call it with no query to see the menu.",
			Parameters: object{"type": "object", "properties": object{"query": object{
				"type": "string", "description": `Words to look for in the menu, e.g. "cotacao" or "cadastro cliente". Accents and case are ignored. Omit to list the menu.`,
			}}},
			Run: func(c *AIContext, arguments map[string]any) (any, error) {
				tree, err := p.menuTree(c.Request)
				if err != nil {
					return nil, err
				}
				return foundInMenu(flatMenu(tree), stringAt(arguments, "query")), nil
			},
		},
	}
}

func weekdayName(day time.Weekday, locale string) string {
	if locale != "pt_BR" {
		return day.String()
	}
	return []string{"domingo", "segunda-feira", "terça-feira", "quarta-feira", "quinta-feira", "sexta-feira", "sábado"}[day]
}

func foundInMenu(links []any, query string) ordered {
	query = strings.TrimSpace(query)
	limit, total := 8, 0
	if query == "" {
		limit, total = 60, len(links)
	}
	words, results := strings.Fields(foldText(query)), []any{}
	for _, link := range links {
		if len(results) < limit && !slices.ContainsFunc(words, func(word string) bool { return !strings.Contains(textAt(link, "search"), word) }) {
			results = append(results, orderedOf("screen", at(link, "label"), "path", at(link, "path"), "url", at(link, "url")))
		}
	}
	if len(results) == 0 {
		return orderedOf("query", query, "found", 0, "note", "No menu entry matches. Say so instead of guessing a path, and suggest other words.")
	}
	out := orderedOf("query", query, "found", len(results), "results", results)
	if total > len(results) {
		out.set("truncated", true)
		out.set("total", total)
		out.set("note", "The menu has more entries than shown. Ask for a narrower query.")
	}
	return out
}

// AskAI sends one prompt to the default model, without tools or history, and
// returns its answer. The error has a text for the person.
func AskAI(ctx context.Context, system, prompt string) (string, error) {
	p := servicesOf(ctx)
	model, err := aiModelFor(ctx, 0)
	if err != nil {
		return "", err
	}
	if model == nil {
		return "", Abort(p.t("ai_widget_no_provider"))
	}
	step, err := p.ask(ctx, p.targetOf(ctx, model), aiAsk{system: system, messages: []aiMessage{{role: "user", text: prompt}}}, false, func(string) {})
	if failure, ok := err.(*aiFailure); ok {
		slog.ErrorContext(ctx, "ptah: the AI provider failed", "provider", textAt(model, "provider"), "reason", failure.reason(), "error", failure.message)
		return "", Abort(p.t("ai_error_" + failure.reason()))
	}
	return step.text, err
}
