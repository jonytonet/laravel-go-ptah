package ptah

import (
	"net/http"
	"slices"
	"strconv"
	"strings"

	"go.laravel.com/auth"
	"go.laravel.com/crypt"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	"github.com/jonytonet/laravel-go-ptah/internal/markdown"
)

func (p *Ptah) aiRoutes(route *routing.Router) {
	route.Get("/ptah-ai/models", p.managesAI(func(r *web.Request) *web.Response {
		return p.page(r, "Ptah/Admin/AiModels", object{"title": p.t("ai_config_title")})
	}))
	route.Prefix("/ptah/api/admin/ai/models").Group(func(route *routing.Router) {
		route.Get("/", p.managesAI(p.listAIModels))
		route.Post("/", p.managesAI(p.saveAIModel))
		route.Get("/{id}", p.managesAI(p.showAIModel))
		route.Put("/{id}", p.managesAI(p.saveAIModel))
		route.Delete("/{id}", p.managesAI(p.deleteAIModel))
		route.Post("/{id}/default", p.managesAI(p.chooseAIModel))
	})
	uploads := (int64(p.cfg.AI.AttachMaxFiles)*int64(p.cfg.AI.AttachMaxKB) + 1024) << 10
	route.Prefix("/ptah/api/admin/ai/chat").Group(func(route *routing.Router) {
		route.Get("/", p.showChat)
		route.Get("/conversations", p.listConversations)
		route.Post("/conversations", p.newConversation)
		route.Get("/conversations/{id}", p.showConversation)
		route.Post("/messages", p.sendMessage).Limits(web.Limits{Uploads: uploads})
		route.Post("/confirmations", p.answerCard)
	})
}

// firstProblems keeps one error per field, with the name of the field in the
// language of the person.
type firstProblems struct {
	problems
	p *Ptah
}

func (f *firstProblems) say(field, message string) {
	if f.values[field] == nil {
		f.add(field, message)
	}
}

func (f *firstProblems) name(field string) string {
	if name := f.p.t("attr_" + field); name != "attr_"+field {
		return name
	}
	return spaced(field)
}

func (f *firstProblems) rule(key, field string, n ...int64) {
	f.say(field, f.p.rule(key, f.name(field), n...))
}

func (f *firstProblems) required(field, text string) {
	if isBlank(text) {
		f.rule("v_required", field)
	}
}

func (f *firstProblems) limit(field, text string, n int) {
	if isLonger(text, n) {
		f.rule("v_max", field, int64(n))
	}
}

func spaced(field string) string { return strings.ReplaceAll(field, "_", " ") }

// positive reads a whole number from 1 to limit, when it was sent; zero is no
// limit.
func (f *firstProblems) positive(input map[string]any, key string, limit int64) int64 {
	text := strings.TrimSpace(textAt(input, key))
	if text == "" {
		return 0
	}
	n, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		f.say(key, f.p.rule("v_integer", spaced(key)))
		return 0
	}
	if n < 1 {
		f.say(key, f.p.rule("v_min_number", spaced(key), 1))
		return 0
	}
	if limit > 0 && n > limit {
		f.say(key, f.p.rule("v_max_number", spaced(key), limit))
		return 0
	}
	return n
}

// The models.

func (p *Ptah) managesAI(handler web.Handler) web.Handler {
	return func(r *web.Request) *web.Response {
		allowed, err := p.canManageAI(r)
		if err == nil && !allowed {
			err = web.Errorf(http.StatusForbidden, "%s", p.t("permission_denied"))
		}
		if err != nil {
			return web.Fail(err)
		}
		return handler(r)
	}
}

func (p *Ptah) listAIModels(r *web.Request) *web.Response {
	query, wrong := requestQuery(r), firstProblems{p: p}
	search, sort, direction := plainText(query, "search"), plainText(query, "sort"), plainText(query, "direction")
	wrong.limit("search", search, 255)
	if sort != "" && sort != "name" {
		wrong.rule("v_selected", "sort")
	}
	if direction != "" && direction != "asc" && direction != "desc" {
		wrong.rule("v_selected", "direction")
	}
	page := wrong.positive(query, "page", 0)
	if !wrong.none() {
		return p.respondAll(&wrong.problems)
	}
	list := nameList{search: search, direction: firstFilled(direction, "asc")}
	rows, meta, err := adminQuery{
		table: aiModels, where: allOf(frag("deleted_at is null"), searching(search, "name", "provider", "model")),
		order: "name " + list.direction + ", id", size: adminPageSize, ranges: true,
	}.read(r, max(page, 1))
	if err != nil {
		return web.Fail(err)
	}
	data, providers := []any{}, []any{}
	for _, row := range rows {
		data = append(data, object{
			"id": row["id"], "name": row["name"], "provider": row["provider"], "provider_label": p.aiProviderLabel(textAt(row, "provider")),
			"model": row["model"], "notes": row["notes"], "is_active": row["is_active"], "is_default": row["is_default"],
		})
	}
	for _, provider := range p.aiProviderList() {
		providers = append(providers, object{"value": provider.name, "label": provider.label})
	}
	return respond(object{"data": data, "meta": meta, "state": list.state(), "providers": providers})
}

// aiModelForm is a model as its form edits it. The key never leaves the server.
func aiModelForm(row Record) object {
	if row == nil {
		return object{
			"name": "", "provider": "openai", "model": "gpt-4o-mini", "api_key": "", "api_endpoint": "", "max_tokens": int64(1024), "temperature": "0.70",
			"system_prompt": "", "notes": "", "is_active": true, "is_default": false,
		}
	}
	return object{
		"name": textAt(row, "name"), "provider": textAt(row, "provider"), "model": textAt(row, "model"), "api_key": "",
		"api_endpoint": textAt(row, "api_endpoint"), "max_tokens": row["max_tokens"], "temperature": strconv.FormatFloat(floatOf(row["temperature"]), 'f', 2, 64),
		"system_prompt": textAt(row, "system_prompt"), "notes": textAt(row, "notes"), "is_active": row["is_active"], "is_default": row["is_default"],
	}
}

func (p *Ptah) showAIModel(r *web.Request) *web.Response {
	row, err := rowIn(r, aiModels)
	if err != nil {
		return web.Fail(err)
	}
	return respond(object{"id": row["id"], "form": aiModelForm(row)})
}

func isWebAddress(link string) bool {
	link = strings.ToLower(link)
	rest, ok := strings.CutPrefix(link, "https://")
	if !ok {
		rest, ok = strings.CutPrefix(link, "http://")
	}
	return ok && rest != "" && rest[0] != '/' && len(strings.Fields(rest)) == 1 && strings.TrimSpace(rest) == rest
}

// saveAIModel creates a model or, with an id in the path, changes one.
func (p *Ptah) saveAIModel(r *web.Request) *web.Response {
	var current Record
	if r.PathValue("id") != "" {
		var err error
		if current, err = rowIn(r, aiModels); err != nil {
			return web.Fail(err)
		}
	}
	input, form, wrong := requestBody(r), aiModelForm(current), firstProblems{p: p}
	if value, sent := input["max_tokens"]; sent && !isWholeNumber(trimmedText(value)) {
		wrong.say("max_tokens", p.rule("v_integer", "max tokens"))
	}
	if value := input["temperature"]; value != nil && !isNumeric(trimmedText(value)) {
		wrong.say("temperature", p.rule("v_numeric", "temperature"))
	}
	if !wrong.none() {
		return p.respondAll(&wrong.problems)
	}
	for _, field := range []string{"name", "provider", "model", "api_key", "api_endpoint", "temperature", "system_prompt", "notes"} {
		if _, sent := input[field]; sent {
			form[field] = textAt(input, field)
		}
	}
	for _, field := range []string{"model", "api_key", "api_endpoint", "temperature"} {
		form[field] = strings.TrimSpace(textAt(form, field))
	}
	if _, sent := input["max_tokens"]; sent {
		form["max_tokens"] = wholeAt(input, "max_tokens")
	}
	form["is_active"], form["is_default"] = adminFlag(input, "is_active", form["is_active"] == true), adminFlag(input, "is_default", form["is_default"] == true)

	provider, key, endpoint, temperature := textAt(form, "provider"), textAt(form, "api_key"), textAt(form, "api_endpoint"), textAt(form, "temperature")
	wrong.required("name", textAt(form, "name"))
	wrong.limit("name", textAt(form, "name"), 255)
	wrong.required("provider", provider)
	if !slices.ContainsFunc(p.aiProviderList(), func(known aiProvider) bool { return known.name == provider }) {
		wrong.rule("v_selected", "provider")
	}
	wrong.required("model", textAt(form, "model"))
	wrong.limit("model", textAt(form, "model"), 100)
	if current == nil && provider != "ollama" && provider != fakeProvider {
		wrong.required("api_key", key)
	}
	if provider == "openai_compatible" {
		wrong.required("api_endpoint", endpoint)
	}
	if endpoint != "" && !isWebAddress(endpoint) {
		wrong.say("api_endpoint", p.rule("v_url", "api endpoint"))
	}
	wrong.limit("api_endpoint", endpoint, 500)
	if tokens := intValue(form["max_tokens"]); tokens < 1 || tokens > 128000 {
		wrong.say("max_tokens", p.t("v_between_number", "attribute", "max tokens", "min", "1", "max", "128000"))
	}
	wrong.required("temperature", temperature)
	if degrees := floatOf(temperature); degrees < 0 || degrees > 2 {
		wrong.say("temperature", p.t("v_between_number", "attribute", "temperature", "min", "0", "max", "2"))
	}
	wrong.limit("system_prompt", textAt(form, "system_prompt"), 5000)
	wrong.limit("notes", textAt(form, "notes"), 1000)
	if !wrong.none() {
		return p.respondAll(&wrong.problems)
	}

	user, _ := userKey(auth.ID(r))
	values := []any{
		"name", form["name"], "provider", provider, "model", form["model"], "api_endpoint", emptyAsNil(endpoint), "max_tokens", form["max_tokens"],
		"temperature", floatOf(temperature), "system_prompt", emptyAsNil(textAt(form, "system_prompt")), "notes", emptyAsNil(textAt(form, "notes")),
		"is_active", form["is_active"], "is_default", form["is_default"], "updated_by", user,
	}
	message := "ai_config_updated"
	if current == nil {
		values, message = append(values, "created_by", user), "ai_config_created"
	}
	if current == nil || key != "" {
		secret, err := crypt.EncryptString(r, key)
		if err != nil {
			return web.Fail(err)
		}
		values = append(values, "api_key", secret)
	}
	id := intValue(current["id"])
	if form["is_default"] == true {
		if err := setDefaultAIModel(r, id); err != nil {
			return web.Fail(err)
		}
	}
	if err := saveRow(r, aiModels, id, values...); err != nil {
		return web.Fail(err)
	}
	return done(p.t(message))
}

func trimmedText(v any) any {
	if text, ok := v.(string); ok {
		return strings.TrimSpace(text)
	}
	return v
}

func (p *Ptah) deleteAIModel(r *web.Request) *web.Response {
	if pathID(r, "id") == 0 {
		return web.Fail(notFound())
	}
	user, _ := userKey(auth.ID(r))
	deleted, err := execute(r, updateTable(aiModels, assignments{
		{"deleted_at", frag("current_timestamp")}, {"deleted_by", frag("?", user)}, {"is_default", frag("false")},
	}, frag("deleted_at is null and id = ?", pathID(r, "id"))))
	switch {
	case err != nil:
		return web.Fail(err)
	case deleted == 0:
		return p.missingAIModel()
	}
	return done(p.t("ai_config_deleted"))
}

func (p *Ptah) missingAIModel() *web.Response {
	return unprocessable(object{"ok": false, "error": p.t("ai_config_not_found"), "messages": []any{}})
}

func (p *Ptah) chooseAIModel(r *web.Request) *web.Response {
	if pathID(r, "id") == 0 {
		return web.Fail(notFound())
	}
	row, err := kept(r, aiModels, pathID(r, "id"))
	if err != nil {
		return web.Fail(err)
	}
	if row == nil {
		return p.missingAIModel()
	}
	id := intValue(row["id"])
	if err := setDefaultAIModel(r, id); err != nil {
		return web.Fail(err)
	}
	if err := saveRow(r, aiModels, id, "is_default", true); err != nil {
		return web.Fail(err)
	}
	return done(p.t("ai_config_set_default_ok"))
}

// The chat.

const (
	shownConversations = 5
	maxConversations   = 100
)

// chatter is who is talking; nil when the assistant is off or has no model.
func (p *Ptah) chatter(r *web.Request) (*AIContext, error) {
	user, known := userKey(auth.ID(r))
	if !known {
		return nil, nil
	}
	if ready, err := hasAIModel(r); err != nil || !ready {
		return nil, err
	}
	c := &AIContext{Request: r, User: user}
	if p.cfg.companyOn() {
		var err error
		if c.Company, err = p.currentCompany(r); err != nil {
			return nil, err
		}
	}
	return c, nil
}

func (p *Ptah) requireChatter(r *web.Request) (*AIContext, error) {
	c, err := p.chatter(r)
	if err == nil && c == nil {
		err = web.Errorf(http.StatusNotFound, "%s", p.t("ai_widget_no_provider"))
	}
	return c, err
}

// chosenModel is the one that was asked for, the default one, or the first.
func chosenModel(r *web.Request, asked int64, choices []any) (id int64, provider string, err error) {
	if id = asked; id == 0 {
		model, err := aiModelFor(r, 0)
		if err != nil {
			return 0, "", err
		}
		if id = intValue(model["id"]); id == 0 && len(choices) > 0 {
			id = intValue(at(choices[0], "id"))
		}
	}
	model, err := aiModelFor(r, id)
	return id, textAt(model, "provider"), err
}

func (p *Ptah) showChat(r *web.Request) *web.Response {
	wrong := firstProblems{p: p}
	asked := wrong.positive(requestQuery(r), "config_id", 0)
	if !wrong.none() {
		return p.respondAll(&wrong.problems)
	}
	c, err := p.chatter(r)
	if err != nil {
		return web.Fail(err)
	}
	if c == nil {
		return respond(object{"available": false})
	}
	return sendAdmin(p.chatPayload(c, asked))
}

func (p *Ptah) chatPayload(c *AIContext, asked int64) (object, error) {
	latest, err := latestConversation(c, c.User)
	if err != nil {
		return nil, err
	}
	choices, err := aiChoices(c)
	if err != nil {
		return nil, err
	}
	selected, provider, err := chosenModel(c.Request, asked, choices)
	if err != nil {
		return nil, err
	}
	commands, err := p.commandsFor(c)
	if err != nil {
		return nil, err
	}
	conversations, err := p.conversationList(c, c.User, shownConversations)
	var id any
	messages := []any{}
	if latest != nil {
		id, messages = latest.id, shownMessages(latest.messages)
	}
	return object{
		"available": true, "conversation_id": id, "messages": messages, "providers": choices, "selected_config_id": emptyID(selected), "commands": commands,
		"history": true, "conversations": conversations, "history_limit": shownConversations, "attachments": p.attachmentRules(provider),
		"stream": p.cfg.AI.Stream, "max_message_chars": p.cfg.AI.MaxMessageChars,
	}, err
}

func emptyID(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

func (p *Ptah) listConversations(r *web.Request) *web.Response {
	wrong := firstProblems{p: p}
	limit := wrong.positive(requestQuery(r), "limit", 1000)
	if !wrong.none() {
		return p.respondAll(&wrong.problems)
	}
	c, err := p.requireChatter(r)
	if err != nil {
		return web.Fail(err)
	}
	limit = min(max(limit, shownConversations), maxConversations)
	list, err := p.conversationList(r, c.User, limit)
	return sendAdmin(object{"conversations": list, "limit": limit}, err)
}

func (p *Ptah) showConversation(r *web.Request) *web.Response {
	c, err := p.requireChatter(r)
	if err != nil {
		return web.Fail(err)
	}
	stored, err := conversationIn(r, pathID(r, "id"), c.User)
	if err == nil && stored == nil {
		err = notFound()
	}
	if err != nil {
		return web.Fail(err)
	}
	return respond(object{"conversation_id": stored.id, "messages": shownMessages(stored.messages)})
}

func (p *Ptah) newConversation(r *web.Request) *web.Response {
	if _, err := p.requireChatter(r); err != nil {
		return web.Fail(err)
	}
	return respond(object{"conversation_id": nil, "messages": []any{}})
}

func refusedMessage(text string) *web.Response {
	return unprocessable(object{"ok": false, "accepted": false, "error": text})
}

type chatForm struct {
	Message        *string       `json:"message"`
	ConversationID *string       `json:"conversation_id"`
	ConfigID       *string       `json:"config_id"`
	Stream         *string       `json:"stream"`
	Attachments    []*web.Upload `json:"attachments"`
}

func chatInput(r *web.Request) (map[string]any, []*web.Upload, error) {
	if !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/form-data") {
		return requestBody(r), nil, nil
	}
	form, err := r.Bind[chatForm]()
	out := object{}
	for key, value := range map[string]*string{"message": form.Message, "conversation_id": form.ConversationID, "config_id": form.ConfigID, "stream": form.Stream} {
		if value != nil {
			out[key] = *value
		}
	}
	return out, slices.DeleteFunc(form.Attachments, func(file *web.Upload) bool { return file == nil }), err
}

func (p *Ptah) sendMessage(r *web.Request) *web.Response {
	fields, uploads, err := chatInput(r)
	if err != nil {
		return web.Fail(err)
	}
	wrong := firstProblems{p: p}
	if _, isText := fields["message"].(string); fields["message"] != nil && !isText {
		wrong.say("message", p.rule("v_string", "message"))
	}
	asked := turnInput{conversation: wrong.positive(fields, "conversation_id", 0), config: wrong.positive(fields, "config_id", 0)}
	if !wrong.none() {
		return p.respondAll(&wrong.problems)
	}
	c, err := p.requireChatter(r)
	if err != nil {
		return web.Fail(err)
	}
	var shown []any
	if asked.conversation > 0 {
		stored, err := conversationIn(r, asked.conversation, c.User)
		if err == nil && stored == nil {
			err = notFound()
		}
		if err != nil {
			return web.Fail(err)
		}
		shown = stored.messages
	}
	choices, err := aiChoices(r)
	if err != nil {
		return web.Fail(err)
	}
	selected, provider, err := chosenModel(r, asked.config, choices)
	if err != nil {
		return web.Fail(err)
	}
	asked.config = selected
	var names []any
	if p.cfg.AI.Attachments {
		for i, upload := range uploads {
			if refusal := p.refusedFile(provider, upload, i); refusal != "" {
				return refusedMessage(refusal)
			}
			file, err := readAIFile(upload)
			if err != nil {
				return web.Fail(failed("reading a file of the chat", err))
			}
			asked.files, names = append(asked.files, file), append(names, file.name)
		}
	}
	asked.message = strings.TrimSpace(textAt(fields, "message"))
	if isLonger(asked.message, p.cfg.AI.MaxMessageChars) {
		return refusedMessage(p.t("ai_message_too_long", "max", strconv.Itoa(p.cfg.AI.MaxMessageChars)))
	}
	if asked.message == "" && len(asked.files) == 0 {
		return refusedMessage(p.rule("v_required", "message"))
	}
	message := object{"role": "user", "content": asked.message}
	if names != nil {
		message["attachments"] = names
	}
	shown = append(shown, message)
	session := r.Session().ID()
	if !truthyFilter(fields["stream"]) && !strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
		answer := p.takeTurn(c, session, asked, shown, nil)
		if answer["ok"] == true {
			return respond(answer)
		}
		return unprocessable(answer)
	}
	asked.stream = p.cfg.AI.Stream && streams(provider)
	res := web.EventStream{WithoutEndEvent: true, Stream: func(send func(web.Event) error) error {
		answer := p.takeTurn(c, session, asked, shown, func(html string) {
			// The request ends with the browser, and stops the provider.
			_ = send(web.Event{Name: "delta", Data: string(encodeJSON(object{"html": html}))})
		})
		answer["status"] = http.StatusOK
		if answer["ok"] != true {
			answer["status"] = http.StatusUnprocessableEntity
		}
		return send(web.Event{Name: "done", Data: string(encodeJSON(answer))})
	}}.Response()
	return res.WithHeader("Cache-Control", "no-cache")
}

// takeTurn answers a message with what the client shows. An error of the turn
// is part of the answer.
func (p *Ptah) takeTurn(c *AIContext, session string, asked turnInput, shown []any, send func(html string)) object {
	var show func(string)
	if send != nil {
		show = func(text string) { send(markdown.Render(text)) }
	}
	var t *turn
	var err error
	text := asked.message
	if name := commandIn(asked.message); name != "" {
		text = "/" + name
		t, err = p.command(c, session, name, asked, show)
	} else if t, err = p.newTurn(c, session, asked, show); err == nil {
		err = t.run(asked.stream)
	}
	id := asked.conversation
	if err == nil {
		id, err = t.save(text)
	}
	var failure any
	if err != nil {
		failure, id = p.turnFailure(c, err), asked.conversation
	} else {
		shown = append(shown, object{"role": "assistant", "content": t.text, "confirmations": t.cards})
	}
	conversations, _ := p.conversationList(c, c.User, shownConversations)
	return object{
		"ok": err == nil, "accepted": true, "error": failure, "conversation_id": emptyID(id), "messages": shownMessages(shown), "conversations": conversations,
	}
}

func (p *Ptah) answerCard(r *web.Request) *web.Response {
	fields, wrong := requestBody(r), firstProblems{p: p}
	id := wrong.positive(fields, "conversation_id", 0)
	if id == 0 {
		wrong.required("conversation_id", "")
	}
	token := textAt(fields, "token")
	wrong.required("token", token)
	wrong.limit("token", token, 128)
	confirm := fields["confirm"]
	if confirm == nil {
		wrong.required("confirm", "")
	} else if !isFlag(confirm) && confirm != "true" && confirm != "false" {
		wrong.say("confirm", p.rule("v_boolean", "confirm"))
	}
	if !wrong.none() {
		return p.respondAll(&wrong.problems)
	}
	c, err := p.requireChatter(r)
	if err != nil {
		return web.Fail(err)
	}
	stored, err := conversationIn(r, id, c.User)
	if err == nil && stored == nil {
		err = notFound()
	}
	if err != nil {
		return web.Fail(err)
	}
	messages, err := p.resolveCard(c, stored, token, truthyFilter(confirm))
	if err != nil {
		return refusedMessage(p.cardFailure(c, err))
	}
	return respond(object{"ok": true, "error": nil, "conversation_id": stored.id, "messages": shownMessages(messages)})
}
