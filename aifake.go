package ptah

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// The fake provider answers without a network or a key, for the tests and for
// who is developing. PTAH_AI_FAKE_PROVIDER turns it on.

const composeRequest = "The tools below already ran in this turn"

func wordCount(text string) int64 { return max(int64(len(strings.Fields(text))), 1) }

var (
	fakeErrorCode = regexp.MustCompile(`fake:erro:(\d{3})`)
	fakeToolName  = regexp.MustCompile(`^[\p{L}\p{N}_-]*`)
	menuFillers   = []string{"a", "o", "as", "os", "tela", "de", "do", "da", "the", "screen"}
)

func (p *Ptah) fakeStep(ctx context.Context, ask aiAsk, stream bool, emit func(string)) (aiStep, error) {
	step, err := p.fakeAnswer(ask)
	if err != nil || step.text == "" {
		return step, err
	}
	if !stream {
		emit(step.text)
		return step, nil
	}
	for words := range slices.Chunk(strings.SplitAfter(step.text, " "), 3) {
		emit(strings.Join(words, ""))
		select {
		case <-ctx.Done():
			return step, ctx.Err()
		case <-time.After(40 * time.Millisecond):
		}
	}
	return step, nil
}

func (p *Ptah) fakeAnswer(ask aiAsk) (aiStep, error) {
	var last aiMessage
	var outputs []fakeResult
	var input int64
	for _, m := range ask.messages {
		input += wordCount(m.text)
		switch m.role {
		case "user":
			last, outputs = m, nil
		case "tool":
			outputs = append(outputs, fakeResult{m.tool, json.RawMessage(m.text)})
		}
	}
	portuguese, text, lower := p.locale == "pt_BR", last.text, foldText(last.text)
	pick := func(pt, en string) string {
		if portuguese {
			return pt
		}
		return en
	}
	answer := func(text string) (aiStep, error) {
		return aiStep{text: text, input: input, output: wordCount(text)}, nil
	}
	call := func(name string, arguments map[string]any) (aiStep, error) {
		return aiStep{calls: []aiCall{{"fake_" + name, name, arguments}}, input: input, output: 1}, nil
	}
	offered := func(name string) bool {
		return slices.ContainsFunc(ask.tools, func(spec aiToolSpec) bool { return spec.name == name })
	}
	has := func(words ...string) bool {
		return slices.ContainsFunc(words, func(word string) bool { return strings.Contains(lower, word) })
	}

	if code := fakeErrorCode.FindStringSubmatch(lower); code != nil {
		status, _ := strconv.Atoi(code[1])
		return aiStep{}, statusFailure(status, firstFilled(map[int]string{
			401: `{"error":{"message":"Invalid API key (fake)","type":"invalid_request_error"}}`,
			404: `{"error":{"message":"The model ` + "`fake-x`" + ` does not exist"}}`,
			429: `{"error":{"message":"Rate limit reached (fake)"}}`,
		}[status], `{"error":{"message":"Upstream failure (fake)"}}`))
	}
	if has("fake:vazio") {
		return answer("")
	}
	if strings.HasPrefix(text, composeRequest) {
		_, raw, _ := strings.Cut(text, "\n\n")
		_ = json.Unmarshal([]byte(raw), &outputs)
		return answer(fakeSummary(outputs, pick))
	}
	if outputs != nil {
		return answer(fakeSummary(outputs, pick))
	}
	for _, marker := range []string{"use a ferramenta ", "ferramenta ", "use the tool ", "tool "} {
		if _, rest, found := strings.Cut(text, marker); found {
			if name := fakeToolName.FindString(rest); offered(name) {
				_, raw, _ := strings.Cut(rest, "{")
				return call(name, callArguments("{"+raw))
			}
		}
	}
	if offered("find_menu") && has("onde fica", "onde esta", "where is", "menu", "como chego") {
		query := ""
		for _, question := range []string{"onde fica ", "onde esta ", "where is ", "como chego em ", "como chego na ", "como chego no "} {
			if _, rest, found := strings.Cut(lower, question); found {
				query = strings.NewReplacer("?", "", "!", "", ".", "").Replace(rest)
				break
			}
		}
		words := slices.DeleteFunc(strings.Fields(query), func(word string) bool { return slices.Contains(menuFillers, word) })
		return call("find_menu", object{"query": strings.Join(words, " ")})
	}
	spoken := strings.FieldsFunc(lower, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	if offered("getCurrentDateTime") && slices.ContainsFunc([]string{"data", "hora", "hoje", "dia da semana", "date", "time", "today"}, func(word string) bool {
		return slices.Contains(spoken, word) || has(" "+word)
	}) {
		return call("getCurrentDateTime", object{})
	}
	if offered("getSystemInfo") && has("sistema", "system") {
		return call("getSystemInfo", object{})
	}
	quoted := strings.ReplaceAll(text, "\n", "\n> ")
	out := pick("**Assistente de teste (fake)** — você escreveu:\n\n> "+quoted+"\n\nPosso:\n- dizer a **data e hora** (pergunte \"que dia é hoje?\");\n"+
		"- achar uma tela no menu (\"onde fica clientes?\");\n- chamar uma ferramenta (`use a ferramenta nome`).",
		"**Test assistant (fake)** — you wrote:\n\n> "+quoted+"\n\nI can:\n- tell the **date and time** (ask \"what day is today?\");\n"+
			"- find a screen in the menu (\"where is customers?\");\n- call a tool (`use the tool name`).")
	for _, part := range last.parts {
		if line, _, _ := strings.Cut(part.text, "\n"); strings.Contains(line, "anexou") || strings.Contains(line, "attached") {
			out += "\n\n" + line
			break
		}
	}
	return answer(out)
}

// fakeResult keeps the JSON of a tool, whose order the table repeats.
type fakeResult struct {
	Tool   string          `json:"tool"`
	Result json.RawMessage `json:"result"`
}

func fakeSummary(results []fakeResult, pick func(pt, en string) string) string {
	var out strings.Builder
	for _, item := range results {
		result, _ := decodeJSON(item.Result)
		out.WriteString(pick("Resultado de", "Result of") + " `" + firstFilled(item.Tool, "?") + "`:\n\n")
		fields := asMap(result)
		list, listed := fields["results"].([]any)
		switch {
		case fields["status"] == "awaiting_confirmation":
			out.WriteString(pick("Preparei a prévia acima. **Nada foi gravado**: clique em Confirmar para executar.",
				"I prepared the preview above. **Nothing was written**: click Confirm to run it."))
		case listed:
			for _, found := range list {
				out.WriteString("- **" + stringAt(found, "screen") + "**: " + stringAt(found, "path") + " (" + stringAt(found, "url") + ")\n")
			}
		case fields["found"] == int64(0):
			out.WriteString(pick("Não achei essa tela no menu.", "I could not find that screen in the menu."))
		case fields != nil:
			out.WriteString(pick("| Campo | Valor |\n|---|---|\n", "| Field | Value |\n|---|---|\n"))
			for _, key := range keysAt(item.Result) {
				out.WriteString("| " + key + " | " + strings.ReplaceAll(jsonText(fields[key]), "|", `\|`) + " |\n")
			}
		default:
			out.Write(encodeJSON(result))
		}
		out.WriteString("\n")
	}
	return strings.TrimRightFunc(out.String(), unicode.IsSpace)
}

// jsonText is a text as it is, and anything else as JSON.
func jsonText(v any) string {
	if text, ok := v.(string); ok {
		return text
	}
	return string(encodeJSON(v))
}
