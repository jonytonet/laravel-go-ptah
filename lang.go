package ptah

import (
	"embed"
	"encoding/json"
	"slices"
	"strings"
)

// The texts are the catalog of ptah PHP (resources/lang), so every version says
// the same thing. ptah-go/tools/build-lang.py writes the files.
//
//go:embed lang/*.json
var langFiles embed.FS

var texts = map[string]map[string]string{"en": readTexts("en"), "pt_BR": readTexts("pt_BR")}

func readTexts(locale string) map[string]string {
	data, err := langFiles.ReadFile("lang/" + locale + ".json")
	if err != nil {
		panic(err)
	}
	var out map[string]string
	if err := json.Unmarshal(data, &out); err != nil {
		panic(err)
	}
	return out
}

// localeOf turns pt, pt-BR, and pt_BR into pt_BR, and the rest into en.
func localeOf(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	if raw == "pt" || strings.HasPrefix(raw, "pt_") || strings.HasPrefix(raw, "pt-") {
		return "pt_BR"
	}
	return "en"
}

// translate returns the text of key, with each :name replaced by the value
// that follows the name in pairs. An unknown key returns itself.
func translate(locale, key string, pairs ...string) string {
	text, ok := texts[locale][key]
	if !ok {
		return key
	}
	type pair struct{ name, value string }
	var list []pair
	for i := 0; i+1 < len(pairs); i += 2 {
		list = append(list, pair{pairs[i], pairs[i+1]})
	}
	// Longer names first, so :c does not eat the start of :count.
	slices.SortStableFunc(list, func(a, b pair) int { return len(b.name) - len(a.name) })
	for _, p := range list {
		text = strings.ReplaceAll(text, ":"+p.name, p.value)
	}
	return text
}
