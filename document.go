package ptah

import (
	"context"
	"html"
	"html/template"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/cookie"
	"go.laravel.com/view"
	"go.laravel.com/vite"
	"go.laravel.com/web"
)

// The HTML document: the appearance of the person goes in <html> before any
// JavaScript runs, so a page never flashes in the other theme.

const (
	appearanceCookie = "ptah_appearance"
	packagePrimary   = "#5b21b6"
)

// BrandConfig is how the package looks in an application.
type BrandConfig struct {
	// Logo and LogoDark are the paths or URLs of the logo, in the light and in
	// the dark theme. PTAH_BRAND_LOGO and PTAH_BRAND_LOGO_DARK set them.
	Logo, LogoDark string
	// Primary, Success, Danger, Warn, and Dark are the CSS colors of the theme.
	// PTAH_COLOR_PRIMARY and the like set them.
	Primary, Success, Danger, Warn, Dark string
}

func brandFrom(env *config.Env) BrandConfig {
	return BrandConfig{
		Logo: env.String("PTAH_BRAND_LOGO", ""), LogoDark: env.String("PTAH_BRAND_LOGO_DARK", ""),
		Primary: env.String("PTAH_COLOR_PRIMARY", packagePrimary), Success: env.String("PTAH_COLOR_SUCCESS", "#10b981"),
		Danger: env.String("PTAH_COLOR_DANGER", "#ef4444"), Warn: env.String("PTAH_COLOR_WARN", "#f59e0b"), Dark: env.String("PTAH_COLOR_DARK", "#1e293b"),
	}
}

var themeColor = regexp.MustCompile(`^[A-Za-z0-9#(),.%/ -]{1,64}$`)

// custom reports a primary color other than the one of the package.
func (b BrandConfig) custom() bool {
	primary := strings.ToLower(strings.TrimSpace(b.Primary))
	return primary != packagePrimary && themeColor.MatchString(primary)
}

func brandAsset(path string) any {
	path = strings.TrimSpace(path)
	switch {
	case path == "" || strings.ContainsAny(path, "\"<> ") || strings.HasPrefix(strings.ToLower(path), "javascript:"):
		return nil
	case strings.HasPrefix(path, "http://"), strings.HasPrefix(path, "https://"), strings.HasPrefix(path, "/"):
		return path
	}
	return "/" + path
}

// logos are the URLs of the logos; the dark one only exists with the other.
func (b BrandConfig) logos() (logo, dark any) {
	if logo = brandAsset(b.Logo); logo != nil {
		dark = brandAsset(b.LogoDark)
	}
	return logo, dark
}

// The appearance: a mode and one choice per axis.

var (
	appearanceAxes    = []string{"light", "dark", "accent", "text", "density", "fontsize"}
	appearanceChoices = map[string][]string{
		"light": {"puro", "papel", "nevoa"}, "dark": {"carvao", "grafite", "meianoite"},
		"accent": {"azul", "violeta", "ciano", "verde", "teal", "ambar", "vermelho", "rosa", "cinza"},
		"text":   {"suave", "neutra", "forte"}, "density": {"compacta", "confortavel", "espacosa"}, "fontsize": {"pequena", "normal", "grande"},
	}
	appearanceDefaults = object{"light": "puro", "dark": "grafite", "accent": "azul", "text": "neutra", "density": "confortavel", "fontsize": "normal"}
	accentColors       = object{
		"azul": "#1d4ed8", "violeta": "#6d28d9", "ciano": "#0e7490", "verde": "#047857", "teal": "#0f766e", "ambar": "#92400e",
		"vermelho": "#b91c1c", "rosa": "#be185d", "cinza": "#475569",
	}
)

// brandAccent is the color of the application, when it has one.
const brandAccent = "marca"

func (p *Ptah) choicesOf(axis string) []string {
	if axis == "accent" && p.cfg.Brand.custom() {
		return append([]string{brandAccent}, appearanceChoices[axis]...)
	}
	return appearanceChoices[axis]
}

func (p *Ptah) defaultAppearance() object {
	out := merged(appearanceDefaults, nil)
	if p.cfg.Brand.custom() {
		out["accent"] = brandAccent
	}
	return out
}

// appearanceOf replaces what is not a choice by the default.
func (p *Ptah) appearanceOf(raw any) object {
	out := p.defaultAppearance()
	out["mode"] = emptyAsNil(oneOf(textAt(raw, "mode"), []string{"light", "dark"}))
	for _, axis := range appearanceAxes {
		if value := oneOf(textAt(raw, axis), p.choicesOf(axis)); value != "" {
			out[axis] = value
		}
	}
	return out
}

// appearancePayload is the appearance with everything the profile draws.
func (p *Ptah) appearancePayload(theme object) object {
	choices, labels, titles, swatches := object{}, object{}, object{}, merged(accentColors, nil)
	for _, axis := range appearanceAxes {
		names := object{}
		for _, choice := range p.choicesOf(axis) {
			names[choice] = p.t("profile_appearance_" + axis + "_" + choice)
		}
		choices[axis], labels[axis], titles[axis] = listOf(p.choicesOf(axis)), names, p.t("profile_appearance_"+axis+"_label")
	}
	labels["_axis"] = titles
	if p.cfg.Brand.custom() {
		swatches[brandAccent] = strings.TrimSpace(p.cfg.Brand.Primary)
	}
	return merged(theme, object{"choices": choices, "labels": labels, "swatches": swatches})
}

// storedAppearance is nil when the person never chose one.
func (p *Ptah) storedAppearance(ctx context.Context, user int64) (object, error) {
	raw, err := preference(ctx, user, "theme")
	if err != nil || len(asMap(raw)) == 0 {
		return nil, err
	}
	return p.appearanceOf(raw), nil
}

func appearanceCookieOf(theme object) *http.Cookie {
	return cookie.Forever(appearanceCookie, string(encodeJSON(theme)))
}

// pageDocument is what the request says about the page it will receive: the
// appearance of the last person who logged in here, and where they came from.
type pageDocument struct {
	cookie, back string
}

type documentKey struct{}

func shareDocument(r *web.Request, next web.Next) *web.Response {
	doc := pageDocument{cookie: r.CookieValue(appearanceCookie)}
	if from := r.Header.Get("Referer"); from != r.FullURL() && (from == r.Root() || strings.HasPrefix(from, r.Root()+"/")) {
		doc.back = from
	}
	return next(r.WithContext(context.WithValue(r.Context(), documentKey{}, doc)))
}

// documentTheme is the appearance the person saved, or the one of the cookie.
func (p *Ptah) documentTheme(ctx context.Context, doc pageDocument) object {
	if user, known := userKey(auth.ID(ctx)); known && p.accounts != nil {
		theme, err := p.storedAppearance(ctx, user)
		if err != nil {
			slog.WarnContext(ctx, "ptah: the appearance was not read", "error", err)
		}
		if theme != nil {
			return theme
		}
	}
	saved, _ := decodeJSON([]byte(doc.cookie))
	return p.appearanceOf(saved)
}

func (p *Ptah) htmlLang() string { return strings.ReplaceAll(p.locale, "_", "-") }

func (p *Ptah) htmlAttributes(theme object) template.HTMLAttr {
	out := `lang="` + p.htmlLang() + `"`
	for _, axis := range appearanceAxes {
		out += ` data-ptah-` + axis + `="` + html.EscapeString(textAt(theme, axis)) + `"`
	}
	switch theme["mode"] {
	case "dark":
		out += ` data-ptah-mode="dark" class="ptah-dark dark" style="color-scheme: dark"`
	case "light":
		out += ` data-ptah-mode="light"`
	}
	return template.HTMLAttr(out)
}

func nonceAttribute(ctx context.Context) string {
	if nonce := vite.CSPNonce(ctx); nonce != "" {
		return ` nonce="` + html.EscapeString(nonce) + `"`
	}
	return ""
}

// themeScript applies the mode before the page is drawn: the one of the
// server, or the last one of this browser.
func themeScript(mode any, nonce string) string {
	server := "null"
	if text := scalarText(mode); text != "" {
		server = "'" + text + "'"
	}
	return "<script" + nonce + ">(function(){try{var s=" + server + ",d;if(s==='dark'||s==='light'){d=s==='dark';localStorage.setItem('ptah_dark_mode',d);}" +
		"else{d=localStorage.getItem('ptah_dark_mode')==='true';}var h=document.documentElement;h.classList.toggle('ptah-dark',d);" +
		"h.classList.toggle('dark',d);h.style.colorScheme=d?'dark':'light';}catch(e){}})();</script>"
}

func (p *Ptah) themeStyles(ctx context.Context) string {
	brand, root := p.cfg.Brand, ""
	for _, color := range [][2]string{{"primary", brand.Primary}, {"success", brand.Success}, {"danger", brand.Danger}, {"warn", brand.Warn}, {"dark", brand.Dark}} {
		value := strings.TrimSpace(color[1])
		if !themeColor.MatchString(value) {
			continue
		}
		root += "--color-" + color[0] + ":" + value + ";"
		if color[0] == "primary" {
			root += "--color-primary-light:color-mix(in srgb,var(--color-primary) 14%,#ffffff);--color-primary-dark:color-mix(in srgb,var(--color-primary) 82%,#000000);"
		}
	}
	nonce := nonceAttribute(ctx)
	return `<link rel="stylesheet" href="` + html.EscapeString(view.VendorAsset(ctx, "ptah", "ptah-tokens.css")) + `"` + nonce +
		`><style id="ptah-theme-colors"` + nonce + `>:root{` + root + `}</style>`
}

// viewFuncs are the functions of the templates: the document of an application
// calls ptahAttributes in <html>, and ptahHead in <head>.
func (p *Ptah) viewFuncs(ctx context.Context) template.FuncMap {
	doc, _ := ctx.Value(documentKey{}).(pageDocument)
	theme := sync.OnceValue(func() object { return p.documentTheme(ctx, doc) })
	return template.FuncMap{
		"ptahAttributes": func() template.HTMLAttr { return p.htmlAttributes(theme()) },
		"ptahHead": func() template.HTML {
			return template.HTML(themeScript(theme()["mode"], nonceAttribute(ctx)) + p.themeStyles(ctx))
		},
		"ptahStyles": func() template.HTML { return template.HTML(p.themeStyles(ctx)) },
		"ptahError":  func(page web.ErrorPage) errorPage { return p.errorPage(ctx, page) },
		"ptahText":   func(key string) string { return p.t(key) },
		"ptahLocale": func() string { return p.locale },
		"ptahHome":   func() string { return p.home() },
		"ptahBack":   func() string { return firstFilled(doc.back, p.home()) },
	}
}

// errorPage is what the page of an error shows.
type errorPage struct {
	web.ErrorPage
	App, Code, Heading, Body string
}

func (p *Ptah) errorPage(ctx context.Context, page web.ErrorPage) errorPage {
	out := errorPage{ErrorPage: page, App: config.From(ctx).App.Name, Code: strconv.Itoa(page.Status)}
	heading, body := "error_"+out.Code+"_title", "error_"+out.Code+"_body"
	if page.Status == http.StatusForbidden {
		heading = "error_403_heading"
	}
	// A status without a text in the catalog shows the message of the framework.
	if out.Heading = p.t(heading); out.Heading == heading {
		out.Heading = page.Message
	}
	if out.Body = p.t(body); out.Body == body {
		out.Body = ""
	}
	return out
}
