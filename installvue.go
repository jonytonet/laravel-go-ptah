package ptah

import "strings"

// The packages of the Vue stack. The ones of React stay: the pages of the
// skeleton that the developer did not remove still use them.
var vueDependencies = [][2]string{{"@inertiajs/vue3", "^3.8.0"}, {"@vitejs/plugin-vue", "^6.1.1"}, {"vue", "^3.5.0"}}

// replaced applies pairs of old and new text, and says whether the result has
// what it needs.
func replaced(text, needs string, pairs ...string) (string, bool) {
	text = strings.NewReplacer(pairs...).Replace(text)
	return text, strings.Contains(text, needs)
}

func vueRootView(html string) (string, bool) {
	html, ok := replaced(html, `"resources/js/app.ts"`, `"resources/js/app.tsx"`, `"resources/js/app.ts"`, `.Component ".tsx"`, `.Component ".vue"`)
	lines := strings.SplitAfter(html, "\n")
	kept := lines[:0]
	for _, line := range lines {
		if strings.TrimSpace(line) != "{{viteReactRefresh}}" {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, ""), ok && strings.Contains(html, `.Component ".vue"`)
}

func vueViteConfig(code string) (string, bool) {
	return replaced(code, "@vitejs/plugin-vue",
		"import react from '@vitejs/plugin-react';", "import vue from '@vitejs/plugin-vue';", "react(),", "vue(),",
		"'resources/js/app.tsx'", "'resources/js/app.ts'", "dedupe: ['react', 'react-dom']", "dedupe: ['vue']")
}

func vueTypes(code string) (string, bool) {
	if strings.Contains(code, "resources/js/**/*.vue") {
		return code, true
	}
	return replaced(code, "resources/js/**/*.vue", `"resources/js/**/*.tsx"`, `"resources/js/**/*.tsx", "resources/js/**/*.vue"`)
}

// vueFrontend turns the React frontend of the skeleton into a Vue one.
func (p *project) vueFrontend() error {
	for _, file := range []struct {
		name, manual string
		edit         func(text string) (string, bool)
	}{
		{rootViewFile, `load it with {{vite "resources/js/app.ts" (print "resources/js/pages/" .Component ".vue")}}, without {{viteReactRefresh}}`, vueRootView},
		{"vite.config.ts", "use vue() from @vitejs/plugin-vue, with the input resources/js/app.ts", vueViteConfig},
		{"tsconfig.json", "add resources/js/**/*.vue to include", vueTypes},
	} {
		ok := false
		err := p.change(file.name, "the Vue stack", func(text string) string {
			var after string
			if after, ok = file.edit(text); !ok {
				return text
			}
			return after
		})
		if err != nil {
			return err
		}
		if !ok {
			p.console.Warnf("%s is not the one of the skeleton: %s.", file.name, file.manual)
		}
	}
	return nil
}
