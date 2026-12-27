package ptah

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"

	"go.laravel.com/console"
)

// ptah:mcp serves the developer tools to an agent: JSON-RPC, one message per
// line, over the standard input and output. Each call runs the command in a new
// process, so it prints what a person would see.

type mcpCommand struct{}

func (*mcpCommand) Name() string { return "ptah:mcp" }
func (*mcpCommand) Description() string {
	return "Serve the developer tools to agents over MCP (stdio)"
}
func (*mcpCommand) LongRunning() bool { return true }

func (*mcpCommand) Run(ctx context.Context, c *console.Console) error {
	root := projectRoot(ctx)
	return serveMCP(cmp.Or[io.Reader](c.Input, os.Stdin), c.Stdout(), func(args []string) (string, bool) { return runTool(ctx, root, args) })
}

// toolRunner runs a command line and returns what it printed.
type toolRunner func(args []string) (text string, failed bool)

func runTool(ctx context.Context, root string, args []string) (string, bool) {
	program, err := os.Executable()
	if err != nil {
		return args[0] + " failed: " + err.Error(), true
	}
	command := exec.CommandContext(ctx, program, args...)
	command.Dir = root
	command.Env = append(os.Environ(), "NO_COLOR=1", "LOG_LEVEL=error")
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	err = command.Run()
	exit, exited := errors.AsType[*exec.ExitError](err)
	if err != nil && !exited {
		return args[0] + " failed: " + err.Error(), true
	}
	text := strings.TrimSpace(strings.TrimSpace(stdout.String()) + "\n" + strings.TrimSpace(stderr.String()))
	switch {
	case exited && text == "":
		return fmt.Sprintf("%s exited with code %d.", args[0], exit.ExitCode()), true
	case exited:
		return fmt.Sprintf("%s\n(exit %d)", text, exit.ExitCode()), false
	}
	return firstFilled(text, "(no output)"), false
}

func serveMCP(in io.Reader, out io.Writer, run toolRunner) error {
	reader := bufio.NewReader(in)
	for {
		line, err := reader.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			if reply := answerMCP(line, run); reply != nil {
				if _, err := out.Write(append(encodeJSON(reply), '\n')); err != nil {
					return err
				}
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// answerMCP is nil for a message that expects no answer.
func answerMCP(line []byte, run toolRunner) any {
	message, err := decodeJSON(line)
	if err != nil {
		return rpcError(nil, -32700, "Parse error: "+err.Error())
	}
	batch, ok := message.([]any)
	if !ok {
		return handleMCP(message, run)
	}
	var replies []any
	for _, item := range batch {
		if reply := handleMCP(item, run); reply != nil {
			replies = append(replies, reply)
		}
	}
	if replies == nil {
		return nil
	}
	return replies
}

func rpcResult(id, result any) any { return orderedOf("jsonrpc", "2.0", "id", id, "result", result) }

func rpcError(id any, code int, message string) any {
	return orderedOf("jsonrpc", "2.0", "id", id, "error", orderedOf("code", code, "message", message))
}

func toolText(text string, failed bool) any {
	return orderedOf("content", []any{orderedOf("type", "text", "text", text)}, "isError", failed)
}

var mcpProtocols = []string{"2025-06-18", "2025-03-26", "2024-11-05", "2025-11-25"}

const mcpInstructions = `Tools for a Laravel for Go app built with laravel-go-ptah (config-driven CRUD screens, stored as JSON in crud_configs). ` +
	`Prefer them to reading files: ptah-map for what exists, ptah-screen before editing a screen, ptah-docs for options and documentation, ` +
	`ptah-validate-config before saving a config you wrote, ptah-check and ptah-doctor after changes, ptah-why-empty and ptah-last-error when something does not show up or breaks. ` +
	`All are read-only. Screen and column permissions follow PTAH_PERMISSION_DRIVER: "ptah" (the roles of this package) or "gate" (the ptah.AbilityGate of the app); ptah-screen says which one checks a screen.`

func handleMCP(message any, run toolRunner) any {
	request := asMap(message)
	id, expectsReply := request["id"]
	if !expectsReply {
		return nil
	}
	params := request["params"]
	switch method := textAt(message, "method"); method {
	case "initialize":
		version := textAt(params, "protocolVersion")
		if !slices.Contains(mcpProtocols, version) {
			version = mcpProtocols[0]
		}
		return rpcResult(id, orderedOf(
			"protocolVersion", version, "capabilities", object{"tools": object{"listChanged": false}},
			"serverInfo", orderedOf("name", "ptah", "title", "ptah (laravel-go-ptah)", "version", Version), "instructions", mcpInstructions,
		))
	case "ping":
		return rpcResult(id, object{})
	case "tools/list":
		list := []any{}
		for _, tool := range mcpTools {
			list = append(list, orderedOf("name", tool.name, "description", tool.description, "inputSchema", tool.schema(), "annotations", object{"readOnlyHint": true}))
		}
		return rpcResult(id, object{"tools": list})
	case "tools/call":
		name := textAt(params, "name")
		i := slices.IndexFunc(mcpTools, func(tool mcpTool) bool { return tool.name == name })
		if i < 0 {
			return rpcError(id, -32602, fmt.Sprintf("Unknown tool %q.", name))
		}
		args, err := mcpTools[i].commandLine(asMap(at(params, "arguments")))
		if err != nil {
			return rpcResult(id, toolText(err.Error(), true))
		}
		return rpcResult(id, toolText(run(args)))
	case "resources/list":
		return rpcResult(id, object{"resources": []any{}})
	case "prompts/list":
		return rpcResult(id, object{"prompts": []any{}})
	default:
		return rpcError(id, -32601, "Method not found: "+method)
	}
}

// mcpInput is an argument of a tool: a flag of its command, or its positional
// argument when flag is empty.
type mcpInput struct {
	name, flag, kind, description string
	required                      bool
}

type mcpTool struct {
	name, command, description string
	inputs                     []mcpInput
}

func (t mcpTool) schema() any {
	properties := ordered{values: map[string]any{}}
	var required []string
	for _, in := range t.inputs {
		properties.set(in.name, orderedOf("type", in.kind, "description", in.description))
		if in.required {
			required = append(required, in.name)
		}
	}
	out := orderedOf("type", "object", "properties", properties)
	if required != nil {
		out.set("required", required)
	}
	return out
}

func (t mcpTool) commandLine(given map[string]any) ([]string, error) {
	args, positional := []string{t.command}, []string{}
	for _, in := range t.inputs {
		value := given[in.name]
		text := scalarText(value)
		if asMap(value) != nil || asList(value) != nil {
			text = string(encodeJSON(value))
		}
		switch {
		case text == "" && in.required:
			return nil, fmt.Errorf("Missing required argument %q.", in.name)
		case text == "":
		case in.flag == "":
			positional = append(positional, text)
		default:
			args = append(args, "--"+in.flag+"="+text)
		}
	}
	if len(positional) > 0 {
		// After --, a text that starts with a dash is not a flag.
		args = append(append(args, "--"), positional...)
	}
	return args, nil
}

var mcpTools = []mcpTool{
	{"ptah-map", "ptah:map", "Compact map of this ptah project: every model (table, typed fields, foreign key targets, relations), every configured screen (route, permission, column and filter counts), the database menu, and the TODOs in the code. Call this first in a session instead of opening models, migrations, and configs.", nil},
	{"ptah-screen", "ptah:screen", "One ptah screen summarized in ~20 lines: columns (type, label, form/required/filter/hidden, renderer, mask, relation, searchdropdown, rules, column permission), filters, row actions, styles, joins, hooks, permission, and settings. Use before editing a screen instead of reading its JSON config.", []mcpInput{
		{"model", "", "string", "The screen: its table (the crud_configs key), its registered key, or a model name (Product).", true},
		{"route", "route", "string", "Only the route-specific config for this path (optional).", false},
	}},
	{"ptah-check", "ptah:check", "Smoke-test ptah screens: opens each configured screen through the engine (the listing query) and checks its config against the table (columns not in the table, NOT NULL columns the form never fills, invalid relations and sort or filter columns, unregistered masks). Read-only. Run after changing models, migrations, or configs.", []mcpInput{
		{"model", "", "string", "Only screens that match (table, screen key, or model name). Omit for all screens.", false},
		{"user_id", "as", "integer", "Open as this user (screens behind permissions return 403 anonymously).", false},
		{"guard", "guard", "string", "Kept for parity with the PHP tool; a Go app has one kind of user.", false},
	}},
	{"ptah-docs", "ptah:docs", `Ptah documentation. With "topic": the option reference for laravel ptah:config, generated from the parser itself (column types, renderers, modifiers, filter/style/action/join syntax, masks). With "search": the best-matching sections of the docs shipped with the INSTALLED laravel-go-ptah version (e.g. "column permission", "bulk action handler"). Use instead of reading the README whole.`, []mcpInput{
		{"topic", "", "string", "column, filter, style, action, join, or mask. Omit (and omit search) to list topics.", false},
		{"search", "search", "string", "Free-text search over the docs, by section. English words match best; accents and case are ignored.", false},
		{"limit", "limit", "integer", "How many sections a search returns (default 3).", false},
	}},
	{"ptah-why-empty", "ptah:why-empty", "Explain why a ptah screen lists no rows for a user: opens the real screen as that user (saved preferences, active company) and prints the row count after each layer (soft deletes, company, search, saved filters, date ranges), marking the one that emptied it, plus the final SQL. Also reports a failing listing query, which the screen shows as empty.", []mcpInput{
		{"model", "", "string", "The screen: its registered key (or the table of a screen).", true},
		{"user_id", "as", "integer", "The user who sees the empty screen. Preferences and company are per user.", false},
		{"guard", "guard", "string", "Kept for parity with the PHP tool; no effect.", false},
		{"route", "route", "string", "Kept for parity with the PHP tool; the screen decides its config.", false},
	}},
	{"ptah-last-error", "ptah:last-error", "The last ERROR entry of the application log, compact: error type, message, the SQL separated from it, where it was raised, the frames of the app when it was a panic, and the request id. Reads storage/logs (LOG_CHANNEL with daily) or the file given.", []mcpInput{
		{"frames", "frames", "integer", "How many frames of the app to show for a panic (default 6). Other Go errors carry no stack.", false},
		{"file", "file", "string", "The log file (e.g. where the server's stderr goes).", false},
	}},
	{"ptah-upgrade-check", "ptah:upgrade-check", "After updating laravel-go-ptah: what THIS project must do — PTAH_* keys in .env no longer read, the version in go.mod, an old @ptah-ui/kit, generated pages that differ from this version, the user_preferences foreign key, pending migrations, agent skills and IDE schemas of another version.", nil},
	{"ptah-doctor", "ptah:config:doctor", `Audit every saved screen config (crud_configs) for the silent failures: keys the runtime never reads (with "did you mean"), legacy sections (actions, filters, styles), unrenderable selects, hooks and bulk/searchdropdown handlers that never run, notification rules that reach nobody, permission collisions. Read-only — never runs --fix; tell the user to run laravel ptah:config:doctor --fix when it says so.`, nil},
	{"ptah-validate-config", "ptah:config:doctor", `Check a screen config JSON BEFORE saving it — the same audit ptah:config:doctor runs on saved configs, on one config that is not saved (nothing is written). Catches keys the runtime never reads (e.g. a top-level "actions"/"filters"/"rowStyles", a misspelled cols* key), malformed sections, and handlers that would never run. Call it on any config you wrote by hand; exit 1 in the text means errors.`, []mcpInput{
		{"config", "config", "string", `The config as a JSON string: the bare config ({"cols": [...], ...}) or an export envelope ({"model", "route", "config"}).`, true},
		{"model", "model", "string", "The screen it is for (its table, or a model name). Optional for an export envelope.", false},
		{"route", "route", "string", "Route of a route-specific config.", false},
	}},
}
