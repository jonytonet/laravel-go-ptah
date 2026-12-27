package ptah

import (
	"bufio"
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/httpclient"
)

// The providers of AI. Each one speaks one of six protocols; the rest of the
// assistant only knows asks and steps.

type aiProvider struct{ name, label string }

var aiProviders = []aiProvider{
	{"openai", "OpenAI"}, {"anthropic", "Anthropic (Claude)"}, {"gemini", "Google Gemini"}, {"xai", "xAI (Grok)"}, {"deepseek", "DeepSeek"},
	{"groq", "Groq"}, {"mistral", "Mistral"}, {"openrouter", "OpenRouter"}, {"perplexity", "Perplexity"}, {"z", "z.ai (GLM)"},
	{"ollama", "Ollama (Local)"}, {"openai_compatible", "OpenAI-compatible (custom endpoint)"},
}

const fakeProvider = "fake"

func (p *Ptah) aiProviderList() []aiProvider {
	if p.cfg.AI.FakeProvider {
		return append(slices.Clone(aiProviders), aiProvider{fakeProvider, p.t("ai_provider_fake")})
	}
	return aiProviders
}

func (p *Ptah) aiProviderLabel(name string) string {
	if name == fakeProvider {
		return p.t("ai_provider_fake")
	}
	for _, provider := range aiProviders {
		if provider.name == name {
			return provider.label
		}
	}
	return name
}

var aiEndpoints = map[string]string{
	"openai": "https://api.openai.com/v1", "anthropic": "https://api.anthropic.com/v1", "gemini": "https://generativelanguage.googleapis.com/v1beta",
	"xai": "https://api.x.ai/v1", "deepseek": "https://api.deepseek.com/v1", "groq": "https://api.groq.com/openai/v1",
	"mistral": "https://api.mistral.ai/v1", "openrouter": "https://openrouter.ai/api/v1", "perplexity": "https://api.perplexity.ai",
	"z": "https://api.z.ai/api/paas/v4",
}

// documentProviders read a PDF by themselves.
var documentProviders = []string{"anthropic", "gemini", "mistral", "openai", "openrouter", "perplexity", "z", fakeProvider}

func providerName(name string) string { return strings.ToLower(strings.TrimSpace(name)) }

func streams(provider string) bool { return providerName(provider) != "z" }

// aiPart is a file of a message, or a text about one.
type aiPart struct {
	text, mime, name string
	data             []byte
	image            bool
}

func (part aiPart) dataURL() string { return "data:" + part.mime + ";base64," + part.base64() }
func (part aiPart) base64() string  { return base64.StdEncoding.EncodeToString(part.data) }

type aiCall struct {
	id, name  string
	arguments map[string]any
}

// aiMessage is from the user, from the assistant, or the result of a tool.
type aiMessage struct {
	role, text string
	parts      []aiPart
	calls      []aiCall
	callID     string
	tool       string
}

type aiToolSpec struct {
	name, description string
	parameters        map[string]any
}

type aiAsk struct {
	system   string
	messages []aiMessage
	tools    []aiToolSpec
}

type aiStep struct {
	text          string
	calls         []aiCall
	input, output int64
}

// aiTarget is the model that answers.
type aiTarget struct {
	provider, model, key, endpoint string
	maxTokens                      int64
	temperature                    float64
	timeout                        time.Duration
}

func (t aiTarget) base() string {
	if endpoint := strings.TrimRight(strings.TrimSpace(t.endpoint), "/"); endpoint != "" {
		return endpoint
	}
	if t.provider == "ollama" {
		return firstFilled(strings.TrimSpace(os.Getenv("OLLAMA_URL")), "http://localhost:11434")
	}
	return aiEndpoints[t.provider]
}

// aiProtocol is how a provider is asked and how it answers.
type aiProtocol interface {
	request(t aiTarget, ask aiAsk, stream bool) (url string, body object)
	parse(answer any) aiStep
	// feed reads one event of a stream, and returns the text it brought.
	feed(event any, state *aiStream) (string, error)
}

func protocolOf(provider string) aiProtocol {
	switch providerName(provider) {
	case "openai":
		return responsesProtocol{}
	case "anthropic":
		return anthropicProtocol{}
	case "gemini":
		return geminiProtocol{}
	case "ollama":
		return ollamaProtocol{}
	}
	return chatProtocol{}
}

// aiStream collects the pieces of a streamed step.
type aiStream struct {
	step    aiStep
	partial map[int64]*partialCall
}

type partialCall struct{ id, name, arguments string }

func (s *aiStream) at(index int64) *partialCall {
	if s.partial == nil {
		s.partial = map[int64]*partialCall{}
	}
	if s.partial[index] == nil {
		s.partial[index] = &partialCall{}
	}
	return s.partial[index]
}

func (s *aiStream) finish() aiStep {
	var order []int64
	for index := range s.partial {
		order = append(order, index)
	}
	slices.Sort(order)
	for _, index := range order {
		if call := s.partial[index]; call.name != "" {
			s.step.calls = append(s.step.calls, aiCall{firstFilled(call.id, "call_"+strconv.FormatInt(index, 10)), call.name, callArguments(call.arguments)})
		}
	}
	return s.step
}

func callArguments(raw string) map[string]any {
	value, _ := decodeJSON([]byte(raw))
	return objectOf(value)
}

func objectOf(v any) map[string]any {
	if m := asMap(v); m != nil {
		return m
	}
	return map[string]any{}
}

// ask runs one step. emit receives the text as it arrives.
func (p *Ptah) ask(ctx context.Context, t aiTarget, ask aiAsk, stream bool, emit func(string)) (aiStep, error) {
	if providerName(t.provider) == fakeProvider {
		return p.fakeStep(ctx, ask, stream, emit)
	}
	protocol := protocolOf(t.provider)
	link, body := protocol.request(t, ask, stream)
	client := httpclient.Body(encodeJSON(body), "application/json").Timeout(t.timeout).RedactURL()
	key := strings.TrimSpace(t.key)
	switch protocol.(type) {
	case anthropicProtocol:
		client = client.Header("x-api-key", key).Header("anthropic-version", "2023-06-01")
	case geminiProtocol:
		client = client.Header("x-goog-api-key", key)
	default:
		if key != "" {
			client = client.Token(key)
		}
	}
	if stream {
		return readStream(ctx, client, link, protocol, emit)
	}
	res, err := client.Post(ctx, link)
	if err != nil {
		return aiStep{}, clientFailure(err)
	}
	text := res.Text()
	if !res.Successful() {
		return aiStep{}, statusFailure(res.Status, text)
	}
	answer, err := decodeJSON([]byte(text))
	if err != nil {
		return aiStep{}, &aiFailure{message: "the answer is not JSON: " + err.Error()}
	}
	if err := embeddedFailure(answer); err != nil {
		return aiStep{}, err
	}
	step := protocol.parse(answer)
	if step.text != "" {
		emit(step.text)
	}
	return step, nil
}

func readStream(ctx context.Context, client *httpclient.Client, link string, protocol aiProtocol, emit func(string)) (aiStep, error) {
	res, err := client.Stream(ctx, http.MethodPost, link)
	if err != nil {
		return aiStep{}, clientFailure(err)
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode > 299 {
		text, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
		return aiStep{}, statusFailure(res.StatusCode, string(text))
	}
	var state aiStream
	feed := func(data string) error {
		event, err := decodeJSON([]byte(strings.TrimSpace(data)))
		if err != nil {
			return nil
		}
		text, err := protocol.feed(event, &state)
		if text != "" {
			state.step.text += text
			emit(text)
		}
		return err
	}
	if _, lines := protocol.(ollamaProtocol); lines {
		reader := bufio.NewReader(res.Body)
		for {
			line, err := reader.ReadString('\n')
			if wrong := feed(line); wrong != nil {
				return aiStep{}, wrong
			}
			if errors.Is(err, io.EOF) {
				return state.finish(), nil
			}
			if err != nil {
				return aiStep{}, clientFailure(err)
			}
		}
	}
	for event, err := range httpclient.Events(res.Body) {
		if err != nil {
			return aiStep{}, clientFailure(err)
		}
		if err := feed(event.Data); err != nil {
			return aiStep{}, err
		}
	}
	return state.finish(), nil
}

// The protocols.

func withTools(body object, ask aiAsk, tool func(spec aiToolSpec) object) object {
	if len(ask.tools) > 0 {
		var tools []any
		for _, spec := range ask.tools {
			tools = append(tools, tool(spec))
		}
		body["tools"] = tools
	}
	return body
}

func functionTool(spec aiToolSpec) object {
	return object{"type": "function", "function": object{"name": spec.name, "description": spec.description, "parameters": spec.parameters}}
}

// chatProtocol is chat completions, which most providers copy.
type chatProtocol struct{}

func (chatProtocol) request(t aiTarget, ask aiAsk, stream bool) (string, object) {
	messages := []any{object{"role": "system", "content": ask.system}}
	for _, m := range ask.messages {
		switch {
		case m.role == "tool":
			messages = append(messages, object{"role": "tool", "tool_call_id": m.callID, "content": m.text})
		case m.role == "assistant" && len(m.calls) > 0:
			var calls []any
			for _, call := range m.calls {
				calls = append(calls, object{"id": call.id, "type": "function", "function": object{"name": call.name, "arguments": string(encodeJSON(call.arguments))}})
			}
			messages = append(messages, object{"role": "assistant", "content": emptyAsNil(m.text), "tool_calls": calls})
		case len(m.parts) == 0:
			messages = append(messages, object{"role": m.role, "content": m.text})
		default:
			content := []any{object{"type": "text", "text": m.text}}
			for _, part := range m.parts {
				switch {
				case part.data == nil:
					content = append(content, object{"type": "text", "text": part.text})
				case part.image:
					content = append(content, object{"type": "image_url", "image_url": object{"url": part.dataURL()}})
				case t.provider == "mistral":
					content = append(content, object{"type": "document_url", "document_url": part.dataURL(), "document_name": part.name})
				default:
					content = append(content, object{"type": "file", "file": object{"filename": part.name, "file_data": part.dataURL()}})
				}
			}
			messages = append(messages, object{"role": "user", "content": content})
		}
	}
	body := object{"model": strings.TrimSpace(t.model), "messages": messages, "max_tokens": t.maxTokens, "temperature": t.temperature}
	if len(ask.tools) > 0 {
		body["tool_choice"] = "auto"
	}
	if stream {
		body["stream"] = true
	}
	return t.base() + "/chat/completions", withTools(body, ask, functionTool)
}

func firstOf(v any) any {
	if list := asList(v); len(list) > 0 {
		return list[0]
	}
	return nil
}

func (chatProtocol) parse(answer any) aiStep {
	message := at(firstOf(at(answer, "choices")), "message")
	step := aiStep{text: stringAt(message, "content"), input: countAt(answer, "usage", "prompt_tokens"), output: countAt(answer, "usage", "completion_tokens")}
	for i, call := range asList(at(message, "tool_calls")) {
		step.calls = append(step.calls, aiCall{firstFilled(stringAt(call, "id"), "call_"+strconv.Itoa(i)), stringAt(at(call, "function"), "name"),
			callArguments(stringAt(at(call, "function"), "arguments"))})
	}
	return step
}

func (chatProtocol) feed(event any, state *aiStream) (string, error) {
	if err := embeddedFailure(event); err != nil {
		return "", err
	}
	delta := at(firstOf(at(event, "choices")), "delta")
	for _, call := range asList(at(delta, "tool_calls")) {
		index, known := intOf(at(call, "index"))
		if !known {
			index = int64(len(state.partial))
		}
		partial := state.at(index)
		partial.id = firstFilled(stringAt(call, "id"), partial.id)
		partial.name += stringAt(at(call, "function"), "name")
		partial.arguments += stringAt(at(call, "function"), "arguments")
	}
	if asMap(at(event, "usage")) != nil {
		state.step.input, state.step.output = countAt(event, "usage", "prompt_tokens"), countAt(event, "usage", "completion_tokens")
	}
	return stringAt(delta, "content"), nil
}

// responsesProtocol is the Responses API of OpenAI.
type responsesProtocol struct{}

func (responsesProtocol) request(t aiTarget, ask aiAsk, stream bool) (string, object) {
	var input []any
	for _, m := range ask.messages {
		switch m.role {
		case "tool":
			input = append(input, object{"type": "function_call_output", "call_id": m.callID, "output": m.text})
		case "assistant":
			if m.text != "" {
				input = append(input, object{"role": "assistant", "content": m.text})
			}
			for _, call := range m.calls {
				input = append(input, object{"type": "function_call", "call_id": call.id, "name": call.name, "arguments": string(encodeJSON(call.arguments))})
			}
		default:
			content := []any{object{"type": "input_text", "text": m.text}}
			for _, part := range m.parts {
				switch {
				case part.data == nil:
					content = append(content, object{"type": "input_text", "text": part.text})
				case part.image:
					content = append(content, object{"type": "input_image", "image_url": part.dataURL()})
				default:
					content = append(content, object{"type": "input_file", "filename": part.name, "file_data": part.dataURL()})
				}
			}
			input = append(input, object{"role": "user", "content": content})
		}
	}
	body := object{"model": strings.TrimSpace(t.model), "instructions": ask.system, "input": input, "max_output_tokens": t.maxTokens, "temperature": t.temperature}
	if stream {
		body["stream"] = true
	}
	return t.base() + "/responses", withTools(body, ask, func(spec aiToolSpec) object {
		return object{"type": "function", "name": spec.name, "description": spec.description, "parameters": spec.parameters}
	})
}

func (responsesProtocol) call(item any) aiCall {
	return aiCall{stringAt(item, "call_id"), stringAt(item, "name"), callArguments(stringAt(item, "arguments"))}
}

func (r responsesProtocol) parse(answer any) aiStep {
	step := aiStep{input: countAt(answer, "usage", "input_tokens"), output: countAt(answer, "usage", "output_tokens")}
	for _, item := range asList(at(answer, "output")) {
		switch stringAt(item, "type") {
		case "message":
			for _, content := range asList(at(item, "content")) {
				step.text += stringAt(content, "text")
			}
		case "function_call":
			step.calls = append(step.calls, r.call(item))
		}
	}
	return step
}

func (r responsesProtocol) feed(event any, state *aiStream) (string, error) {
	switch stringAt(event, "type") {
	case "response.output_text.delta":
		return stringAt(event, "delta"), nil
	case "response.output_item.done":
		if item := at(event, "item"); stringAt(item, "type") == "function_call" {
			state.step.calls = append(state.step.calls, r.call(item))
		}
	case "response.completed":
		state.step.input = countAt(event, "response", "usage", "input_tokens")
		state.step.output = countAt(event, "response", "usage", "output_tokens")
	case "response.failed", "error":
		message := firstFilled(stringAt(at(event, "response", "error"), "message"), stringAt(at(event, "error"), "message"), stringAt(event, "message"), "error")
		return "", &aiFailure{message: message, body: string(encodeJSON(event))}
	}
	return "", nil
}

// alternating joins the turns of the same side, as Anthropic and Gemini ask,
// and starts with one of the user.
type alternating struct {
	key   string
	turns []any
}

func (a *alternating) add(role string, content []any) {
	if len(content) == 0 || len(a.turns) == 0 && role != "user" {
		return
	}
	if len(a.turns) > 0 {
		if last := a.turns[len(a.turns)-1].(object); last["role"] == role {
			last[a.key] = append(last[a.key].([]any), content...)
			return
		}
	}
	a.turns = append(a.turns, object{"role": role, a.key: content})
}

type anthropicProtocol struct{}

func (anthropicProtocol) request(t aiTarget, ask aiAsk, stream bool) (string, object) {
	turns := alternating{key: "content"}
	for _, m := range ask.messages {
		if m.role == "tool" {
			turns.add("user", []any{object{"type": "tool_result", "tool_use_id": m.callID, "content": m.text}})
			continue
		}
		var content []any
		if m.text != "" {
			content = append(content, object{"type": "text", "text": m.text})
		}
		for _, part := range m.parts {
			if part.data == nil {
				content = append(content, object{"type": "text", "text": part.text})
				continue
			}
			kind := "document"
			if part.image {
				kind = "image"
			}
			content = append(content, object{"type": kind, "source": object{"type": "base64", "media_type": part.mime, "data": part.base64()}})
		}
		for _, call := range m.calls {
			content = append(content, object{"type": "tool_use", "id": call.id, "name": call.name, "input": call.arguments})
		}
		turns.add(m.role, content)
	}
	body := object{"model": strings.TrimSpace(t.model), "system": ask.system, "messages": turns.turns, "max_tokens": t.maxTokens, "temperature": t.temperature}
	if stream {
		body["stream"] = true
	}
	return t.base() + "/messages", withTools(body, ask, func(spec aiToolSpec) object {
		return object{"name": spec.name, "description": spec.description, "input_schema": spec.parameters}
	})
}

func (anthropicProtocol) parse(answer any) aiStep {
	step := aiStep{input: countAt(answer, "usage", "input_tokens"), output: countAt(answer, "usage", "output_tokens")}
	for _, block := range asList(at(answer, "content")) {
		switch stringAt(block, "type") {
		case "text":
			step.text += stringAt(block, "text")
		case "tool_use":
			step.calls = append(step.calls, aiCall{stringAt(block, "id"), stringAt(block, "name"), objectOf(at(block, "input"))})
		}
	}
	return step
}

func (anthropicProtocol) feed(event any, state *aiStream) (string, error) {
	switch stringAt(event, "type") {
	case "message_start":
		state.step.input = countAt(event, "message", "usage", "input_tokens")
	case "content_block_start":
		if block := at(event, "content_block"); stringAt(block, "type") == "tool_use" {
			*state.at(countAt(event, "index")) = partialCall{id: stringAt(block, "id"), name: stringAt(block, "name")}
		}
	case "content_block_delta":
		delta := at(event, "delta")
		switch stringAt(delta, "type") {
		case "text_delta":
			return stringAt(delta, "text"), nil
		case "input_json_delta":
			state.at(countAt(event, "index")).arguments += stringAt(delta, "partial_json")
		}
	case "message_delta":
		state.step.output = countAt(event, "usage", "output_tokens")
	case "error":
		return "", &aiFailure{message: firstFilled(stringAt(at(event, "error"), "message"), "error"), body: string(encodeJSON(event))}
	}
	return "", nil
}

type geminiProtocol struct{}

func (geminiProtocol) request(t aiTarget, ask aiAsk, stream bool) (string, object) {
	turns := alternating{key: "parts"}
	for _, m := range ask.messages {
		if m.role == "tool" {
			result, _ := decodeJSON([]byte(m.text))
			if asMap(result) == nil {
				result = object{"result": m.text}
			}
			turns.add("user", []any{object{"functionResponse": object{"name": m.tool, "response": result}}})
			continue
		}
		var content []any
		if m.text != "" {
			content = append(content, object{"text": m.text})
		}
		for _, part := range m.parts {
			if part.data == nil {
				content = append(content, object{"text": part.text})
			} else {
				content = append(content, object{"inlineData": object{"mimeType": part.mime, "data": part.base64()}})
			}
		}
		for _, call := range m.calls {
			content = append(content, object{"functionCall": object{"name": call.name, "args": call.arguments}})
		}
		role := "user"
		if m.role == "assistant" {
			role = "model"
		}
		turns.add(role, content)
	}
	body := object{
		"systemInstruction": object{"parts": []any{object{"text": ask.system}}}, "contents": turns.turns,
		"generationConfig": object{"maxOutputTokens": t.maxTokens, "temperature": t.temperature},
	}
	if len(ask.tools) > 0 {
		var list []any
		for _, spec := range ask.tools {
			tool := object{"name": spec.name, "description": spec.description}
			if len(asMap(spec.parameters["properties"])) > 0 {
				tool["parameters"] = spec.parameters
			}
			list = append(list, tool)
		}
		body["tools"] = []any{object{"functionDeclarations": list}}
	}
	action := "generateContent"
	if stream {
		action = "streamGenerateContent?alt=sse"
	}
	return t.base() + "/models/" + url.PathEscape(strings.TrimSpace(t.model)) + ":" + action, body
}

func (geminiProtocol) parse(answer any) aiStep {
	var state aiStream
	state.step.text = geminiParts(answer, &state)
	return state.step
}

func geminiParts(answer any, state *aiStream) (text string) {
	for _, part := range asList(at(firstOf(at(answer, "candidates")), "content", "parts")) {
		text += stringAt(part, "text")
		if call := asMap(at(part, "functionCall")); call != nil {
			state.step.calls = append(state.step.calls, aiCall{"gemini_" + strconv.Itoa(len(state.step.calls)), stringAt(call, "name"), objectOf(call["args"])})
		}
	}
	if asMap(at(answer, "usageMetadata")) != nil {
		state.step.input = countAt(answer, "usageMetadata", "promptTokenCount")
		state.step.output = countAt(answer, "usageMetadata", "candidatesTokenCount")
	}
	return text
}

func (geminiProtocol) feed(event any, state *aiStream) (string, error) {
	if err := embeddedFailure(event); err != nil {
		return "", err
	}
	return geminiParts(event, state), nil
}

type ollamaProtocol struct{}

func (ollamaProtocol) request(t aiTarget, ask aiAsk, stream bool) (string, object) {
	messages := []any{object{"role": "system", "content": ask.system}}
	for _, m := range ask.messages {
		if m.role == "tool" {
			messages = append(messages, object{"role": "tool", "content": m.text, "tool_name": m.tool})
			continue
		}
		content, images, calls := m.text, []any(nil), []any(nil)
		for _, part := range m.parts {
			if part.data == nil {
				content += "\n\n" + part.text
			} else if part.image {
				images = append(images, part.base64())
			}
		}
		for _, call := range m.calls {
			calls = append(calls, object{"function": object{"name": call.name, "arguments": call.arguments}})
		}
		message := object{"role": m.role, "content": content}
		if images != nil {
			message["images"] = images
		}
		if calls != nil {
			message["tool_calls"] = calls
		}
		messages = append(messages, message)
	}
	return t.base() + "/api/chat", withTools(object{
		"model": strings.TrimSpace(t.model), "messages": messages, "stream": stream,
		"options": object{"num_predict": t.maxTokens, "temperature": t.temperature},
	}, ask, functionTool)
}

func (o ollamaProtocol) parse(answer any) aiStep {
	var state aiStream
	state.step.text = o.read(answer, &state)
	state.step.input, state.step.output = countAt(answer, "prompt_eval_count"), countAt(answer, "eval_count")
	return state.step
}

func (ollamaProtocol) read(answer any, state *aiStream) string {
	for _, call := range asList(at(answer, "message", "tool_calls")) {
		arguments := at(call, "function", "arguments")
		if text, ok := arguments.(string); ok {
			arguments = callArguments(text)
		}
		state.step.calls = append(state.step.calls, aiCall{"ollama_" + strconv.Itoa(len(state.step.calls)), stringAt(at(call, "function"), "name"), objectOf(arguments)})
	}
	return stringAt(at(answer, "message"), "content")
}

func (o ollamaProtocol) feed(event any, state *aiStream) (string, error) {
	if message := stringAt(event, "error"); message != "" {
		return "", &aiFailure{message: message}
	}
	if at(event, "done") == true {
		state.step.input, state.step.output = countAt(event, "prompt_eval_count"), countAt(event, "eval_count")
	}
	return o.read(event, state), nil
}

func stringAt(v any, key string) string { text, _ := at(v, key).(string); return text }

func countAt(v any, path ...string) int64 { n, _ := intOf(at(v, path...)); return max(n, 0) }

// The failures.

// aiFailure is why a provider did not answer.
type aiFailure struct {
	status        int
	body, message string
	connection    bool
}

func (e *aiFailure) Error() string { return strings.TrimSpace(e.message + " " + e.body) }

func clientFailure(err error) *aiFailure {
	var status *httpclient.StatusError
	if errors.As(err, &status) && status.Response != nil {
		return statusFailure(status.Response.Status, status.Response.Text())
	}
	var connection *httpclient.ConnectionError
	return &aiFailure{message: err.Error(), connection: errors.As(err, &connection) || errors.Is(err, context.DeadlineExceeded)}
}

func statusFailure(status int, body string) *aiFailure {
	if letters := []rune(body); len(letters) > 2000 {
		body = string(letters[:2000]) + "..."
	}
	out := &aiFailure{status: status, body: strings.TrimSpace(body)}
	answer, _ := decodeJSON([]byte(body))
	failure := cmp.Or[any](at(answer, "error"), answer)
	text, _ := failure.(string)
	out.message = firstFilled(stringAt(failure, "message"), text, fmt.Sprintf("HTTP %d", status))
	return out
}

func embeddedFailure(answer any) error {
	failure := at(answer, "error")
	if failure == nil {
		return nil
	}
	return &aiFailure{status: int(countAt(failure, "code")), body: string(encodeJSON(answer)), message: firstFilled(stringAt(failure, "message"), "error")}
}

// reason is the end of the key of the message the person reads.
func (e *aiFailure) reason() string {
	text := strings.ToLower(e.message + " " + e.body)
	has := func(phrases ...string) bool {
		return slices.ContainsFunc(phrases, func(phrase string) bool { return strings.Contains(text, phrase) })
	}
	switch {
	case e.connection, has("could not resolve host", "connection refused", "connection timed out", "failed to connect", "operation timed out",
		"curl error 6", "curl error 7", "curl error 28"):
		return "unreachable"
	case e.status == 401 || e.status == 403:
		return "auth"
	case has("model not found", "unknown model", "invalid model", "model_not_found", "no such model"), has("model") && has("does not exist", "not found"):
		return "model"
	case has("schema validation", "is not of type", "invalid_request_error", "tools[", "invalid schema"):
		return "schema"
	case e.status == 404:
		return "endpoint"
	case e.status == 429:
		return "rate_limit"
	case e.status >= 500:
		return "overloaded"
	case e.status >= 400:
		return "rejected"
	}
	return "generic"
}
