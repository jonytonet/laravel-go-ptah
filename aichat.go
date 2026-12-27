package ptah

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"go.laravel.com/cache"
	"go.laravel.com/config"
	"go.laravel.com/rate"
	"go.laravel.com/web"

	"github.com/jonytonet/laravel-go-ptah/internal/markdown"
)

// A turn is a message of a person and the answer of the assistant, with the
// tools it ran in between.

// turnError has a text for the person.
type turnError string

func (e turnError) Error() string { return string(e) }

// turnFailure is the text of an error of a turn.
func (p *Ptah) turnFailure(ctx context.Context, err error) string {
	var known turnError
	if errors.As(err, &known) {
		return string(known)
	}
	slog.ErrorContext(ctx, "ptah: a turn of the assistant failed", "error", err)
	if config.From(ctx).App.Debug {
		return "[Error] " + err.Error()
	}
	return p.t("ai_widget_error")
}

// cardFailure is the text of an error of a confirmation.
func (p *Ptah) cardFailure(ctx context.Context, err error) string {
	var known turnError
	if errors.As(err, &known) {
		return string(known)
	}
	slog.ErrorContext(ctx, "ptah: a confirmation of the assistant failed", "error", err)
	return p.t("ai_widget_error")
}

type toolRun struct {
	id, name  string
	arguments map[string]any
	result    string
}

type turn struct {
	*Ptah
	c       *AIContext
	session string
	model   Record
	target  aiTarget
	stored  *conversation
	ask     aiAsk
	files   []any
	// text is the answer so far, and show receives it whenever it changes.
	text   string
	show   func(text string)
	runs   []toolRun
	cards  []any
	tokens int64
	steps  int
}

func (t *turn) push(text string) { t.replace(t.text + text) }

func (t *turn) replace(text string) {
	if t.text = text; t.show != nil {
		t.show(text)
	}
}

type turnInput struct {
	message              string
	conversation, config int64
	files                []aiFile
	stream               bool
}

// newTurn counts the turn in the limits, and gathers what the model reads.
func (p *Ptah) newTurn(c *AIContext, session string, input turnInput, show func(string)) (*turn, error) {
	limit := limiter{"ptah:ai:user:" + strconv.FormatInt(c.User, 10), rate.PerMinute(p.cfg.AI.RateLimit)}
	if _, err := rate.Check(c, limit.key, limit.limit); err != nil {
		if web.StatusOf(err) == 429 {
			return nil, turnError(p.t("ai_widget_rate_limit"))
		}
		return nil, err
	}
	if err := hitAll(c, limit); err != nil {
		return nil, err
	}
	if p.cfg.AI.DailyTokenLimit > 0 {
		if used, err := tokensToday(c, c.User); err != nil {
			return nil, err
		} else if used >= p.cfg.AI.DailyTokenLimit {
			return nil, turnError(p.t("ai_widget_rate_limit"))
		}
	}
	model, err := aiModelFor(c, input.config)
	if err != nil {
		return nil, err
	}
	if model == nil {
		return nil, turnError(p.t("ai_widget_no_provider"))
	}
	t := &turn{Ptah: p, c: c, session: session, model: model, target: p.targetOf(c, model), show: show}
	if input.conversation > 0 {
		if t.stored, err = conversationIn(c, input.conversation, c.User); err == nil && t.stored == nil {
			err = notFound()
		}
		if err != nil {
			return nil, err
		}
		history := t.stored.messages
		t.ask.messages = remembered(history[max(len(history)-p.cfg.AI.MaxHistory, 0):])
	}
	t.ask.system = textAt(model, "system_prompt")
	if isBlank(t.ask.system) {
		t.ask.system = p.cfg.AI.SystemPrompt
	}
	t.ask.messages = append(t.ask.messages, aiMessage{role: "user", text: input.message, parts: p.aiParts(input.files, t.target.provider)})
	for _, file := range input.files {
		if file.name != "" {
			t.files = append(t.files, file.name)
		}
	}
	return t, nil
}

// remembered turns stored messages into the ones of an ask. What a tool said
// goes as a note, because its call is not repeated.
func remembered(history []any) []aiMessage {
	var out []aiMessage
	for _, message := range history {
		content := jsonText(orElse(at(message, "content"), ""))
		if textAt(message, "role") != "assistant" {
			out = append(out, aiMessage{role: "user", text: content})
			continue
		}
		var lines []string
		for _, tool := range asList(at(message, "tools")) {
			if at(tool, "id") != nil && at(tool, "name") != nil {
				lines = append(lines, "- "+textAt(tool, "name")+" "+string(encodeJSON(objectOf(at(tool, "arguments"))))+" => "+jsonText(orElse(at(tool, "result"), "")))
			}
		}
		if lines != nil {
			out = append(out, aiMessage{role: "assistant", text: "[Internal note, not shown to the user: tools I ran in this turn and what they returned. " +
				"They already ran; call a tool again only for new data.]\n" + strings.Join(lines, "\n")})
		}
		out = append(out, aiMessage{role: "assistant", text: content})
	}
	return out
}

func (t *turn) offerTools() error {
	for i := range t.aiTools {
		tool := &t.aiTools[i]
		allowed, err := t.mayUse(t.c, tool)
		if err != nil {
			return err
		}
		if allowed {
			t.ask.tools = append(t.ask.tools, aiToolSpec{tool.Name, tool.Description, tool.schema(t.cfg.AI.KeepToolSchema)})
		}
	}
	return nil
}

// explain turns the failure of a provider into a text. Who may fix it reads the
// details.
func (t *turn) explain(err error) error {
	var failure *aiFailure
	if !errors.As(err, &failure) {
		return err
	}
	slog.ErrorContext(t.c, "ptah: the AI provider failed", "provider", t.target.provider, "model", t.target.model,
		"reason", failure.reason(), "status", failure.status, "error", failure.message, "body", failure.body)
	text := t.t("ai_error_" + failure.reason())
	manages, _ := t.canManageAI(t.c.Request)
	if details := failure.Error(); details != "" && (manages || config.From(t.c).App.Debug) {
		text += " — " + details
	}
	return turnError(text)
}

func toolRefusal(message, code string) string {
	out := orderedOf("error", true)
	if code != "" {
		out.set("code", code)
	}
	out.set("message", message)
	return string(encodeJSON(out))
}

// use runs a tool the model chose; its errors are for the model to read.
func (t *turn) use(call aiCall) string {
	tool := t.aiTool(call.name)
	if tool == nil {
		return toolRefusal(t.t("ai_tool_failed", "tool", call.name), "")
	}
	allowed, err := t.mayUse(t.c, tool)
	if err == nil && !allowed {
		return toolRefusal(t.t("ai_tool_forbidden", "tool", call.name), "forbidden")
	}
	var result any
	if err == nil {
		result, err = t.execute(tool, tool.decode(call.arguments))
	}
	if err != nil {
		slog.ErrorContext(t.c, "ptah: a tool of the assistant failed", "tool", call.name, "error", err)
		return toolRefusal(t.t("ai_tool_failed", "tool", call.name), "")
	}
	return string(encodeJSON(result))
}

func (t *turn) execute(tool *AITool, arguments map[string]any) (any, error) {
	if tool.Preview != nil {
		return t.stage(tool, arguments)
	}
	if tool.Run == nil {
		return object{}, nil
	}
	return tool.Run(t.c, arguments)
}

// converse asks the model until it stops calling tools.
func (t *turn) converse(stream bool) error {
	ask := t.ask
	ask.messages = slices.Clone(ask.messages)
	for t.steps = 1; ; t.steps++ {
		step, err := t.Ptah.ask(t.c, t.target, ask, stream, t.push)
		if err != nil {
			return t.explain(err)
		}
		t.tokens += step.input + step.output
		if len(step.calls) == 0 {
			return nil
		}
		ask.messages = append(ask.messages, aiMessage{role: "assistant", text: step.text, calls: step.calls})
		for _, call := range step.calls {
			result := t.use(call)
			ask.messages = append(ask.messages, aiMessage{role: "tool", text: result, callID: call.id, tool: call.name})
			t.runs = append(t.runs, toolRun{call.id, call.name, call.arguments, result})
		}
		if t.steps == t.cfg.AI.MaxSteps {
			return nil
		}
	}
}

// compose asks for the answer when the tools ran and no text came.
func (t *turn) compose() string {
	var summary []any
	for _, run := range t.runs {
		text := clipBytes(run.result, cmp.Or(t.cfg.AI.ToolResultHistory, 8000))
		var result any = text
		if decoded, _ := decodeJSON([]byte(text)); decoded != nil && !isScalar(decoded) {
			result = json.RawMessage(text)
		}
		summary = append(summary, orderedOf("tool", run.name, "arguments", objectOf(run.arguments), "result", result))
	}
	ask := aiAsk{system: t.ask.system, messages: append(slices.Clone(t.ask.messages), aiMessage{role: "user", text: composeRequest +
		" — do not call any tool again. Using only their results, write the answer to the user's last message, in the user's language.\n\n" + string(encodeJSON(summary))})}
	step, err := t.Ptah.ask(t.c, t.target, ask, false, func(string) {})
	if err != nil {
		_ = t.explain(err)
		return ""
	}
	t.tokens += step.input + step.output
	return step.text
}

func (t *turn) run(stream bool) error {
	if err := t.offerTools(); err != nil {
		return err
	}
	if err := t.converse(stream); err != nil {
		return err
	}
	if stream && isBlank(t.text) && len(t.runs) == 0 {
		slog.WarnContext(t.c, "ptah: the stream of the assistant ended without text; asking again without it", "provider", t.target.provider, "model", t.target.model)
		if err := t.converse(false); err != nil {
			return err
		}
	}
	if isBlank(t.text) && len(t.runs) > 0 {
		if text := t.compose(); text != "" {
			t.replace(text)
		}
	}
	if !isBlank(t.text) {
		return nil
	}
	var names []string
	for _, run := range t.runs {
		if !slices.Contains(names, run.name) {
			names = append(names, run.name)
		}
	}
	slog.ErrorContext(t.c, "ptah: a turn of the assistant ended without text", "provider", t.target.provider, "model", t.target.model, "steps", t.steps, "tools", names)
	if names == nil {
		t.replace(t.t("ai_empty_turn"))
	} else {
		t.replace(t.t("ai_empty_turn_after_tools", "tools", strings.Join(names, ", ")))
	}
	return nil
}

func clipBytes(text string, size int) string {
	if len(text) <= size {
		return text
	}
	for size > 0 && !utf8.RuneStart(text[size]) {
		size--
	}
	return text[:size] + "…[truncated]"
}

func (p *Ptah) toolRecords(runs []toolRun) []any {
	var out []any
	for _, run := range runs {
		if tool := p.aiTool(run.name); p.cfg.AI.ToolResultHistory > 0 && (tool == nil || !tool.Forget) {
			out = append(out, object{
				"id": run.id, "result_id": run.id, "name": run.name, "arguments": objectOf(run.arguments), "result": clipBytes(run.result, p.cfg.AI.ToolResultHistory),
			})
		}
	}
	return out
}

// save stores the turn, and returns the conversation.
func (t *turn) save(message string) (int64, error) {
	user, assistant := object{"role": "user", "content": message}, object{"role": "assistant", "content": t.text}
	if t.files != nil {
		user["attachments"] = t.files
	}
	if records := t.toolRecords(t.runs); records != nil {
		assistant["tools"] = records
	}
	if t.cards != nil {
		assistant["confirmations"] = t.cards
	}
	// Another tab may have written in the meantime.
	var fresh conversation
	if t.stored != nil {
		found, err := conversationIn(t.c, t.stored.id, t.c.User)
		if err != nil {
			return 0, err
		}
		if fresh.id = t.stored.id; found != nil {
			fresh = *found
		}
	}
	messages := append(fresh.messages, user, assistant)
	if limit := t.cfg.AI.MaxStoredMessages; limit > 0 && len(messages) > limit {
		messages = messages[len(messages)-limit:]
	}
	id, err := storeConversation(t.c, fresh.id, t.c.User, t.session, message, messages, t.model, fresh.tokens+t.tokens)
	if err != nil {
		return 0, err
	}
	for _, card := range t.cards {
		if err := t.bindCard(t.c, textAt(card, "token"), id); err != nil {
			return 0, err
		}
	}
	return id, nil
}

// The commands.

var slashCommand = regexp.MustCompile(`^/([A-Za-z0-9][A-Za-z0-9_-]*)$`)

func commandIn(message string) string {
	if found := slashCommand.FindStringSubmatch(strings.TrimSpace(message)); found != nil {
		return strings.ToLower(found[1])
	}
	return ""
}

func (p *Ptah) mayCommand(c *AIContext, command namedCommand) (bool, error) {
	tool := p.aiTool(command.Tool)
	if tool == nil {
		return false, nil
	}
	if command.Permission != "" {
		if allowed, err := p.aiPermission(c, command.Permission, command.Action); !allowed || err != nil {
			return false, err
		}
	}
	return p.mayUse(c, tool)
}

func (p *Ptah) commandsFor(c *AIContext) ([]any, error) {
	out := []any{}
	for _, command := range p.aiCommands {
		allowed, err := p.mayCommand(c, command)
		if err != nil {
			return nil, err
		}
		if allowed {
			out = append(out, object{"name": command.name, "description": command.Description})
		}
	}
	return out, nil
}

// command runs the tool of a command; the model only writes the answer.
func (p *Ptah) command(c *AIContext, session, name string, input turnInput, show func(string)) (*turn, error) {
	slash := "/" + name
	at := slices.IndexFunc(p.aiCommands, func(command namedCommand) bool { return command.name == name })
	allowed := false
	if at >= 0 {
		var err error
		if allowed, err = p.mayCommand(c, p.aiCommands[at]); err != nil {
			return nil, err
		}
	}
	if !allowed {
		return nil, turnError(p.t("ai_command_unknown", "command", slash))
	}
	t, err := p.newTurn(c, session, turnInput{message: slash, conversation: input.conversation, config: input.config}, show)
	if err != nil {
		return nil, err
	}
	command := p.aiCommands[at]
	arguments := objectOf(roundTrip(command.Arguments))
	result, err := t.execute(p.aiTool(command.Tool), arguments)
	if err != nil {
		slog.ErrorContext(c, "ptah: a command of the assistant failed", "command", name, "error", err)
		return nil, turnError(p.t("ai_tool_failed", "tool", slash))
	}
	t.runs = []toolRun{{"cmd_" + randomText(12), command.Tool, arguments, string(encodeJSON(result))}}
	text := t.compose()
	if isBlank(text) {
		text = firstFilled(stringAt(roundTrip(json.RawMessage(t.runs[0].result)), "summary"), p.t("ai_empty_turn_after_tools", "tools", slash))
	}
	t.replace(text)
	return t, nil
}

// The confirmations. What a tool will write waits in the cache, and a card in
// the conversation shows it.

func cardKey(token string) string { return "ptah:ai:confirm:" + token }

func (t *turn) stage(tool *AITool, arguments map[string]any) (any, error) {
	preview, err := tool.Preview(t.c, arguments)
	if err != nil {
		return nil, err
	}
	if preview == nil {
		preview = &AIPreview{}
	}
	payload := roundTrip(preview.Payload)
	if len(preview.Rows) == 0 && (payload == nil || len(asMap(payload)) == 0 && len(asList(payload)) == 0 && !isScalar(payload)) {
		return orderedOf("status", "nothing_to_confirm", "summary", preview.Summary), nil
	}
	columns, rows := []any{}, []any{}
	for _, column := range preview.Columns {
		columns = append(columns, []any{column.Key, column.Label})
	}
	if len(columns) == 0 && len(preview.Rows) > 0 {
		for _, key := range slices.Sorted(maps.Keys(preview.Rows[0])) {
			columns = append(columns, []any{key, key})
		}
	}
	for _, row := range preview.Rows[:min(len(preview.Rows), t.cfg.AI.MaxPreviewRows)] {
		rows = append(rows, roundTrip(row))
	}
	token := randomText(40)
	card := object{
		"token": token, "tool": tool.Name, "summary": preview.Summary, "columns": columns, "rows": rows, "total_rows": int64(len(preview.Rows)), "status": "pending",
	}
	entry := object{"tool": tool.Name, "payload": payload, "user": t.c.User, "company": t.c.Company, "conversation": nil}
	if err := cache.Put(t.c, cardKey(token), string(encodeJSON(entry)), t.cfg.AI.ConfirmationTTL); err != nil {
		return nil, err
	}
	t.cards = append(t.cards, card)
	return orderedOf("status", "awaiting_confirmation", "summary", preview.Summary, "rows", len(preview.Rows),
		"instruction", "Nothing was written. The user sees this preview as a card with Confirm and Cancel buttons and must click Confirm. "+
			`Tell them so in one or two sentences; do not call this tool again and do not ask them to type "yes".`), nil
}

func waitingCard(ctx context.Context, token string) (map[string]any, error) {
	text, found, err := cache.Get[string](ctx, cardKey(token))
	if !found || err != nil {
		return nil, err
	}
	entry, _ := decodeJSON([]byte(text))
	return asMap(entry), nil
}

func (p *Ptah) bindCard(ctx context.Context, token string, conversation int64) error {
	entry, err := waitingCard(ctx, token)
	if entry == nil || err != nil {
		return err
	}
	entry["conversation"] = conversation
	return cache.Put(ctx, cardKey(token), string(encodeJSON(entry)), p.cfg.AI.ConfirmationTTL)
}

// commit runs the tool of a card, once.
func (p *Ptah) commit(c *AIContext, token string, conversation int64) (status, message string, run *toolRun, err error) {
	entry, err := waitingCard(c, token)
	if err != nil {
		return "", "", nil, err
	}
	if entry == nil {
		return "expired", p.t("ai_confirm_expired"), nil, nil
	}
	if intValue(entry["user"]) != c.User || intValue(entry["company"]) != c.Company || intValue(entry["conversation"]) != conversation {
		return "denied", p.t("ai_confirm_denied"), nil, nil
	}
	// Of two clicks, only one takes it.
	if _, found, err := cache.Pull[string](c, cardKey(token)); err != nil || !found {
		return "expired", p.t("ai_confirm_expired"), nil, err
	}
	name := textAt(entry, "tool")
	tool := p.aiTool(name)
	allowed := false
	if tool != nil && tool.Preview != nil && tool.Commit != nil {
		if allowed, err = p.mayUse(c, tool); err != nil {
			return "", "", nil, err
		}
	}
	if !allowed {
		return "denied", p.t("ai_tool_forbidden", "tool", name), nil, nil
	}
	result, err := tool.Commit(c, entry["payload"])
	if err != nil {
		slog.ErrorContext(c, "ptah: a confirmed action of the assistant failed", "tool", name, "error", err)
		return "failed", p.t("ai_tool_failed", "tool", name), nil, nil
	}
	answer := roundTrip(result)
	return "confirmed", firstFilled(stringAt(answer, "message"), p.t("ai_confirm_done")),
		&toolRun{"confirm_" + clipText(token, 12), name, nil, string(encodeJSON(orElse(answer, object{})))}, nil
}

func clipText(text string, size int) string { return text[:min(len(text), size)] }

func (p *Ptah) dismiss(c *AIContext, token string, conversation int64) (status, message string, err error) {
	entry, err := waitingCard(c, token)
	if err != nil {
		return "", "", err
	}
	if intValue(entry["user"]) != c.User || intValue(entry["company"]) != c.Company || intValue(entry["conversation"]) != conversation {
		return "expired", p.t("ai_confirm_expired"), nil
	}
	return "cancelled", p.t("ai_confirm_cancelled"), cache.Forget(c, cardKey(token))
}

// resolveCard answers a card, and returns the messages. An answered one stays
// as it is.
func (p *Ptah) resolveCard(c *AIContext, stored *conversation, token string, confirm bool) ([]any, error) {
	var card map[string]any
	for _, message := range stored.messages {
		for _, item := range asList(at(message, "confirmations")) {
			if textAt(item, "token") == token {
				card = asMap(item)
			}
		}
	}
	if card == nil {
		return nil, turnError(p.t("ai_confirm_denied"))
	}
	if firstFilled(textAt(card, "status"), "pending") != "pending" {
		return stored.messages, nil
	}
	var status, message string
	var run *toolRun
	var err error
	if confirm {
		status, message, run, err = p.commit(c, token, stored.id)
	} else {
		status, message, err = p.dismiss(c, token, stored.id)
	}
	if err != nil {
		return nil, err
	}
	if status == "denied" {
		return nil, turnError(message)
	}
	card["status"] = status
	reply := object{"role": "assistant", "content": message}
	if run != nil {
		if records := p.toolRecords([]toolRun{*run}); records != nil {
			reply["tools"] = records
		}
	}
	messages := append(stored.messages, reply)
	_, err = execute(c, frag("update "+aiConversations+" set messages = ?::json, updated_at = current_timestamp where id = ?", string(encodeJSON(messages)), stored.id))
	return messages, err
}

// What the client shows.

var cardToken = regexp.MustCompile(`^[A-Za-z0-9]{20,64}$`)

func shownCard(card any) object {
	var keys []string
	columns, rows := []any{}, []any{}
	add := func(key string, label any) {
		keys = append(keys, key)
		columns = append(columns, object{"key": key, "label": jsonText(label)})
	}
	switch list := at(card, "columns").(type) {
	case []any:
		for _, pair := range list {
			if pair := asList(pair); len(pair) > 1 {
				add(jsonText(pair[0]), pair[1])
			}
		}
	case map[string]any:
		for _, key := range slices.Sorted(maps.Keys(list)) {
			add(key, list[key])
		}
	}
	for _, row := range asList(at(card, "rows")) {
		cells := []any{}
		for _, key := range keys {
			cells = append(cells, jsonText(orElse(asMap(row)[key], "")))
		}
		rows = append(rows, cells)
	}
	total, known := intOf(at(card, "total_rows"))
	if !known {
		total = int64(len(rows))
	}
	return object{
		"token": cardToken.FindString(textAt(card, "token")), "summary": jsonText(orElse(at(card, "summary"), "")), "columns": columns, "rows": rows, "total_rows": total,
		"status": firstFilled(oneOf(firstFilled(textAt(card, "status"), "pending"), []string{"pending", "confirmed", "cancelled", "expired", "failed"}), "expired"),
	}
}

func shownMessages(messages []any) []any {
	out := []any{}
	for _, message := range messages {
		content := jsonText(orElse(at(message, "content"), ""))
		switch textAt(message, "role") {
		case "user":
			files := []any{}
			for _, file := range asList(at(message, "attachments")) {
				files = append(files, jsonText(file))
			}
			out = append(out, object{"role": "user", "content": content, "attachments": files})
		case "assistant":
			cards := []any{}
			for _, card := range asList(at(message, "confirmations")) {
				if asMap(card) != nil {
					cards = append(cards, shownCard(card))
				}
			}
			out = append(out, object{"role": "assistant", "content": content, "html": markdown.Render(content), "confirmations": cards})
		}
	}
	return out
}
