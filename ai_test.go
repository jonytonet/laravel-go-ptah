package ptah_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"go.laravel.com/httpclienttest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/webtest"

	"github.com/jonytonet/laravel-go-ptah"
)

func assistant() *ptah.Ptah {
	return orders().
		AITools(
			ptah.AITool{Name: "remind", Description: "Reminds.", Parameters: map[string]any{"type": "object", "properties": map[string]any{"text": map[string]any{"type": "string"}}},
				Preview: func(_ *ptah.AIContext, arguments map[string]any) (*ptah.AIPreview, error) {
					return &ptah.AIPreview{Summary: "One reminder", Rows: []map[string]any{{"text": arguments["text"]}},
						Columns: []ptah.AIColumn{{Key: "text", Label: "Text"}}, Payload: arguments}, nil
				},
				Commit: func(c *ptah.AIContext, payload any) (any, error) {
					return map[string]any{"message": fmt.Sprintf("Reminded %d: %v", c.User, payload.(map[string]any)["text"])}, nil
				}},
			ptah.AITool{Name: "broken", Run: func(*ptah.AIContext, map[string]any) (any, error) { return nil, errors.New("secret details") }},
			ptah.AITool{Name: "locked", Permission: "vault"},
		).
		AICommand("Remind", ptah.AICommand{Tool: "remind", Arguments: map[string]any{"text": "tea"}, Description: "Reminds of tea"})
}

func aiApp(t testing.TB, provider string, env ...string) *laraveltest.Client {
	t.Helper()
	settings := map[string]string{"PTAH_MODULE_AI_AGENT": "true", "PTAH_AI_FAKE_PROVIDER": "true", "PTAH_MODULE_PERMISSIONS": "true"}
	for i := 0; i+1 < len(env); i += 2 {
		settings[env[i]] = env[i+1]
	}
	client := newApp(t, assistant(), modules(settings))
	run(t, client, access)
	if provider != "" {
		as(t, client, 1).want(200, "POST", "/ptah/api/admin/ai/models", map[string]any{
			"name": "Main", "provider": provider, "model": "m1", "api_key": "sk-1", "api_endpoint": "https://ai.test/v1/", "is_default": true,
		}, "messages.0.text: AI provider added.")
	}
	return client
}

func TestAIModels(t *testing.T) {
	client := aiApp(t, "")
	ana := as(t, client, 1)
	const path = "/ptah/api/admin/ai/models"
	ana.want(200, "GET", "/ptah/api/admin/ai/chat", nil, "available: false")
	ana.want(404, "GET", "/ptah/api/admin/ai/chat/conversations", nil)
	ana.want(422, "POST", path, map[string]any{"name": " ", "provider": "nope", "temperature": 3, "max_tokens": 0},
		"errors.name.0: The name field is required.", "errors.provider.0: The selected provider is invalid.", "errors.api_key.0: The api key field is required.",
		"errors.temperature.0: The temperature field must be between 0 and 2.", "errors.max_tokens.0: The max tokens field must be between 1 and 128000.")
	ana.want(422, "POST", path, map[string]any{"max_tokens": "x"}, "errors.max_tokens.0: The max tokens field must be an integer.")
	ana.want(422, "POST", path, map[string]any{"name": "a", "provider": "openai_compatible", "api_key": "k", "api_endpoint": "ftp://x"}, "errors.api_endpoint.0: The api endpoint field must be a valid URL.")
	ana.want(200, "POST", path, map[string]any{"name": "One", "provider": "openai", "api_key": "sk-secret", "is_default": true})
	ana.want(200, "POST", path, map[string]any{"name": "Two", "provider": "fake", "model": "f", "is_default": true})
	list := ana.want(200, "GET", path+"?search=two", nil, "meta.total: 1", "data.0.provider_label: Fake (tests, no key)", "data.0.is_default: true")
	if raw := fmt.Sprint(ana.want(200, "GET", path, nil, "data.0.is_default: false")); strings.Contains(raw, "sk-secret") {
		t.Fatal("the key left the server")
	}
	two := fmt.Sprintf("%s/%v", path, dig(list, "data.0.id"))
	ana.want(200, "GET", two, nil, "form.temperature: 0.70", "form.api_key: ")
	ana.want(200, "PUT", two, map[string]any{"notes": "n", "temperature": "0,5"[:1]}, "messages.0.text: AI provider updated.")
	ana.want(200, "GET", two, nil, "form.notes: n", "form.name: Two", "form.temperature: 0.00")
	ana.want(200, "DELETE", two, nil)
	ana.want(422, "DELETE", two, nil, "error: Configuration not found.")
	ana.want(422, "POST", two+"/default", nil, "error: Configuration not found.")
	ana.want(404, "PUT", two, map[string]any{})
}

func TestChat(t *testing.T) {
	client := aiApp(t, "fake", "PTAH_AI_MAX_MESSAGE_CHARS", "200")
	ana := as(t, client, 1)
	const chat = "/ptah/api/admin/ai/chat"
	first := ana.want(200, "POST", chat+"/messages", map[string]any{"message": "hello <b>\n**you**"}, "ok: true", "messages.0.content: hello <b>\n**you**")
	if html, _ := dig(first, "messages.1.html").(string); !strings.Contains(html, "&lt;b&gt;") || strings.Contains(html, "<b>") {
		t.Fatal(html)
	}
	id := dig(first, "conversation_id")
	where := ana.want(200, "POST", chat+"/messages", map[string]any{"message": "where is orders?", "conversation_id": id}, "conversations.0.title: hello <b>\n**you**")
	if text, _ := dig(where, "messages.3.content").(string); !strings.Contains(text, "(/orders)") {
		t.Fatal(text)
	}
	ana.want(200, "POST", chat+"/messages", map[string]any{"message": "tool broken", "conversation_id": id}, "messages.5.content: Result of `broken`:\n\n| Field | Value |\n|---|---|\n| error | true |\n| message | The tool broken is unavailable right now. |")
	ana.want(422, "POST", chat+"/messages", map[string]any{"message": "fake:erro:429"}, "accepted: true",
		"error: The AI provider is throttling requests. Wait a moment and try again. — Rate limit reached (fake) {\"error\":{\"message\":\"Rate limit reached (fake)\"}}")
	ana.want(200, "POST", chat+"/messages", map[string]any{"message": "fake:vazio"}, "messages.1.content: I could not finish this answer. Please try again.")
	ana.want(422, "POST", chat+"/messages", map[string]any{"message": " "}, "accepted: false", "error: The message field is required.")
	ana.want(422, "POST", chat+"/messages", map[string]any{"message": strings.Repeat("x", 201)}, "error: The message is too long (max. 200 characters).")
	ana.want(422, "POST", chat+"/messages", map[string]any{"message": 1}, "errors.message.0: The message field must be a string.")
	ana.want(422, "POST", chat+"/messages", map[string]any{"message": "/nope"}, "error: Unknown command /nope (or you cannot use it).")
	ana.want(200, "GET", chat, nil, "available: true", "commands.0.name: remind", "attachments.enabled: true", "selected_config_id: "+fmt.Sprint(modelID(t, ana)))
	ana.want(422, "GET", chat+"/conversations?limit=0", nil, "errors.limit.0: The limit field must be at least 1.")

	bia := as(t, client, 2)
	bia.want(404, "GET", fmt.Sprintf("%s/conversations/%v", chat, id), nil)
	bia.want(404, "POST", chat+"/messages", map[string]any{"message": "x", "conversation_id": id})
	ana.want(200, "GET", fmt.Sprintf("%s/conversations/%v", chat, id), nil, "messages.0.role: user")
}

func modelID(t testing.TB, p person) any {
	t.Helper()
	return dig(p.want(200, "GET", "/ptah/api/admin/ai/models", nil), "data.0.id")
}

func TestChatConfirmation(t *testing.T) {
	client := aiApp(t, "fake")
	ana, bia := as(t, client, 1), as(t, client, 2)
	const chat = "/ptah/api/admin/ai/chat"
	answer := func(from map[string]any, confirm any) map[string]any {
		return map[string]any{"conversation_id": dig(from, "conversation_id"), "token": dig(from, "messages.1.confirmations.0.token"), "confirm": confirm}
	}
	asked := ana.want(200, "POST", chat+"/messages", map[string]any{"message": `use the tool remind {"text": "milk"}`},
		"messages.1.confirmations.0.status: pending", "messages.1.confirmations.0.rows.0.0: milk", "messages.1.confirmations.0.columns.0.label: Text")
	bia.want(404, "POST", chat+"/confirmations", answer(asked, true))
	ana.want(422, "POST", chat+"/confirmations", map[string]any{"conversation_id": dig(asked, "conversation_id"), "token": "x", "confirm": true}, "accepted: false")
	ana.want(422, "POST", chat+"/confirmations", map[string]any{"confirm": "maybe"}, "errors.confirm.0: The confirm field must be true or false.", "errors.token.0: The token field is required.")
	ana.want(200, "POST", chat+"/confirmations", answer(asked, true), "messages.1.confirmations.0.status: confirmed", "messages.2.content: Reminded 1: milk")
	// A second click changes nothing.
	if again := ana.want(200, "POST", chat+"/confirmations", answer(asked, true)); len(again["messages"].([]any)) != 3 {
		t.Fatal(again)
	}
	command := ana.want(200, "POST", chat+"/messages", map[string]any{"message": "/remind"}, "messages.0.content: /remind", "messages.1.confirmations.0.rows.0.0: tea")
	ana.want(200, "POST", chat+"/confirmations", answer(command, false), "messages.1.confirmations.0.status: cancelled", "messages.2.content: Cancelled — nothing was written.")
}

func TestChatStreamsAndLimits(t *testing.T) {
	client := aiApp(t, "fake", "PTAH_AI_RATE_LIMIT", "2")
	ana := as(t, client, 1)
	const path = "/ptah/api/admin/ai/chat/messages"
	body := ana.send("POST", path, map[string]any{"message": "what day is today?", "stream": true}).Body
	if !strings.Contains(body, "event: delta\ndata: {\"html\":") || !strings.Contains(body, "event: done\ndata: ") || strings.Count(body, "event: delta") < 3 {
		t.Fatal(body)
	}
	_, last, _ := strings.Cut(body, "event: done\ndata: ")
	if done := decode(strings.TrimSpace(last)); dig(done, "ok") != true || dig(done, "status") != 200.0 {
		t.Fatal(last)
	}
	ana.want(200, "POST", path, map[string]any{"message": "a"})
	ana.want(422, "POST", path, map[string]any{"message": "b"}, "error: Too many requests. Please wait a moment.")
}

// The first step calls a tool, and the second one has its result.
func TestAIProtocols(t *testing.T) {
	for _, test := range []struct{ provider, url, header, call, answer, sent string }{
		{"openai_compatible", "https://ai.test/v1/chat/completions", "Authorization: Bearer sk-1",
			`{"choices":[{"message":{"content":null,"tool_calls":[{"id":"c1","function":{"name":"locked","arguments":"{}"}},{"id":"c2","function":{"name":"find_menu","arguments":"{\"query\":\"orders\"}"}}]}}],"usage":{"prompt_tokens":3,"completion_tokens":2}}`,
			`{"choices":[{"message":{"content":"Done"}}]}`, `"tool_call_id":"c2"`},
		{"openai", "https://ai.test/v1/responses", "Authorization: Bearer sk-1",
			`{"output":[{"type":"function_call","call_id":"c2","name":"find_menu","arguments":"{}"}]}`,
			`{"output":[{"type":"message","content":[{"type":"output_text","text":"Done"}]}]}`, `"type":"function_call_output"`},
		{"anthropic", "https://ai.test/v1/messages", "X-Api-Key: sk-1",
			`{"content":[{"type":"tool_use","id":"c2","name":"find_menu","input":{}}]}`, `{"content":[{"type":"text","text":"Done"}]}`, `"tool_use_id":"c2"`},
		{"gemini", "https://ai.test/v1/models/m1:generateContent", "X-Goog-Api-Key: sk-1",
			`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"find_menu","args":{}}}]}}]}`,
			`{"candidates":[{"content":{"parts":[{"text":"Done"}]}}]}`, `"functionResponse"`},
		{"ollama", "https://ai.test/v1/api/chat", "Authorization: Bearer sk-1",
			`{"message":{"content":"","tool_calls":[{"function":{"name":"find_menu","arguments":{}}}]}}`, `{"message":{"content":"Done"}}`, `"tool_name":"find_menu"`},
	} {
		t.Run(test.provider, func(t *testing.T) {
			client := aiApp(t, test.provider)
			fake := httpclienttest.New(client).Respond("*", httpclienttest.NewSequence(httpclienttest.Text(test.call), httpclienttest.Text(test.answer)))
			as(t, client, 1).want(200, "POST", "/ptah/api/admin/ai/chat/messages", map[string]any{"message": "hi"}, "messages.1.content: Done")
			name, value, _ := strings.Cut(test.header, ": ")
			fake.AssertSent(func(r *httpclienttest.Request) bool {
				return r.URL == test.url && r.HasHeader(name, value) && json.Valid(r.Body) && strings.Contains(string(r.Body), test.sent) && strings.Contains(string(r.Body), "find_menu")
			})
		})
	}
}

func TestAIStreams(t *testing.T) {
	for provider, stream := range map[string]string{
		"openai_compatible": "data: {\"choices\":[{\"delta\":{\"content\":\"Do\"}}]}\n\ndata: {\"choices\":[{\"delta\":{\"content\":\"ne\"}}]}\n\ndata: [DONE]\n\n",
		"openai":            "event: x\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"Do\"}\n\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"ne\"}\n\n",
		"anthropic":         "data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"Do\"}}\n\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"ne\"}}\n\n",
		"gemini":            "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"Do\"}]}}]}\n\ndata: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"ne\"}]}}]}\n\n",
		"ollama":            "{\"message\":{\"content\":\"Do\"}}\n{\"message\":{\"content\":\"ne\"},\"done\":true}",
	} {
		t.Run(provider, func(t *testing.T) {
			client := aiApp(t, provider)
			httpclienttest.New(client).Respond("*", httpclienttest.Text(stream))
			body := as(t, client, 1).send("POST", "/ptah/api/admin/ai/chat/messages", map[string]any{"message": "hi", "stream": true}).Body
			if !strings.Contains(body, `{"html":"<p>Do</p>\n"}`) || !strings.Contains(body, `"content":"Done"`) {
				t.Fatal(body)
			}
		})
	}
}

func TestAIFailures(t *testing.T) {
	client := aiApp(t, "", "APP_DEBUG", "false")
	as(t, client, 1).want(200, "POST", "/ptah/api/admin/ai/models", map[string]any{"name": "Main", "provider": "groq", "model": "m", "api_key": "k", "is_default": true})
	fake := httpclienttest.New(client)
	fake.Respond("*", httpclienttest.NewSequence(httpclienttest.Text(`{"error":"bad key"}`).WithStatus(401), httpclienttest.FailedConnection()))
	bia := as(t, client, 2)
	const path = "/ptah/api/admin/ai/chat/messages"
	// Who cannot fix it does not read the details.
	bia.want(422, "POST", path, map[string]any{"message": "a"}, "error: The AI provider rejected the credential. Check the API key saved for this provider.")
	bia.want(422, "POST", path, map[string]any{"message": "a"}, "error: Could not reach the AI provider. Check the endpoint and whether the service is running.")
	bia.want(403, "GET", "/ptah/api/admin/ai/models", nil)
}

func TestChatFiles(t *testing.T) {
	client := aiApp(t, "ollama", "PTAH_AI_ATTACH_MAX_KB", "1", "PTAH_AI_ATTACH_MAX_FILES", "2")
	fake := httpclienttest.New(client).Respond("*", httpclienttest.JSON(map[string]any{"message": map[string]any{"content": "Read"}}))
	ana := as(t, client, 1)
	send := func(files ...webtest.File) *webtest.Response {
		return ana.client.WithHeader("Accept", "application/json").Upload("/ptah/api/admin/ai/chat/messages", url.Values{"message": {"read"}}, files...)
	}
	note := webtest.File{Field: "attachments[]", Name: "note.txt", Content: []byte("caf\xe9")}
	for name, files := range map[string][]webtest.File{
		"a.pdf was refused: the provider ollama cannot receive documents": {{Field: "attachments[]", Name: "a.pdf", Content: []byte("%PDF")}},
		"a.exe is not an accepted type":                                   {{Field: "attachments[]", Name: "a.exe", Content: []byte("MZ")}},
		"big.txt is over the 1 KB limit.":                                 {webtest.FakeFile("attachments[]", "big.txt", 2)},
		"At most 2 files per message.":                                    {note, note, note},
	} {
		if res := send(files...); res.Status != 422 || !strings.Contains(res.Body, name) {
			t.Errorf("%s: %d %s", name, res.Status, res.Body)
		}
	}
	if res := send(note, webtest.FakeImage("attachments[]", "p.png", 1, 1)); res.Status != 200 || !strings.Contains(res.Body, `"attachments":["note.txt","p.png"]`) {
		t.Fatal(res.Body)
	}
	fake.AssertSent(func(r *httpclienttest.Request) bool {
		body := string(r.Body)
		return strings.Contains(body, "note.txt (text file, content included below); p.png (image).") && strings.Contains(body, "café") && strings.Contains(body, `"images":["iVBOR`)
	})
}
