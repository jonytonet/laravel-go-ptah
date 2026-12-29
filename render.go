package ptah

import (
	"fmt"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// The HTML of a cell, the style of a row, its actions, and its link. The markup
// is the one of ptah PHP, which @ptah-ui/kit styles; everything that comes from
// a record is escaped.

var escapeHTML = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#039;").Replace

// phpString is (string) $value: null and false are empty.
func phpString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case bool:
		if !x {
			return ""
		}
		return "1"
	case float64:
		return floatText(x)
	case []any, map[string]any:
		return string(encodeJSON(v))
	}
	return scalarText(v)
}

func floatAt(raw map[string]any, key string, fallback float64) float64 {
	if v, ok := raw[key]; ok {
		return floatOf(v)
	}
	return fallback
}

// textOr is the text of a key that exists, even when it is empty.
func textOr(raw map[string]any, key, fallback string) string {
	if v, ok := raw[key]; ok {
		return scalarText(v)
	}
	return fallback
}

// cell is the HTML of a value; for a relation, value is the one it shows.
func (p *Ptah) cell(c *column, value any, row Record) string {
	if c.kind == "password" {
		return "••••••"
	}
	if call := c.text("colsMetodoCustom"); call != "" {
		text, ok := p.cellText(call, row)
		switch {
		case !ok:
			return escapeHTML(phpString(value))
		case !phpEmpty(c.raw["colsMetodoRaw"]):
			return text
		}
		return escapeHTML(text)
	}

	renderer := c.renderer
	if renderer == "" {
		switch helper := c.text("colsHelper"); helper {
		case "dateFormat":
			renderer = "date"
		case "dateTimeFormat":
			renderer = "datetime"
		case "currencyFormat":
			renderer = "money"
		case "yesOrNot":
			renderer = "boolean"
		case "flagChannel":
			renderer = helper
		}
	}
	// These three look the label up themselves, from the raw value.
	if c.kind == "select" && renderer != "boolean" && renderer != "badge" && renderer != "pill" {
		if label, ok := c.optionLabel(value); ok {
			value = label
		}
	}
	// The list shows a formatted text in one line, with only bold, italic, and
	// underline. A renderer gets the text without any tag.
	inline, isInline := "", false
	if text, ok := value.(string); ok && c.kind == "richtext" {
		if renderer == "" {
			inline, isInline = richTextInline(text, c.whole), true
		}
		value = richText(text)
	}
	if c.isRepeater() {
		text := c.repeaterText(value)
		if !c.whole {
			text = shortText(text)
		}
		value = text
	}
	if c.isLinks() && renderer != "" {
		value = linkText(value)
	}
	var html string
	switch {
	case c.isLinks() && renderer == "":
		html = linkHTML(value, c.whole)
	case isInline:
		html = inline
	default:
		html = p.render(renderer, c, value, row)
	}

	icon, style, class := c.text("colsCellIcon"), c.text("colsCellStyle"), c.text("colsCellClass")
	if icon != "" {
		icon = `<span class="` + escapeHTML(iconClass(icon)) + ` mr-1"></span>`
	}
	if resolved, ok := fillStyle(style, row); ok && resolved != "" {
		style = ` style="` + escapeHTML(resolved) + `"`
	} else {
		style = ""
	}
	if class != "" {
		class = " " + escapeHTML(class)
	}
	if icon+style+class == "" {
		return html
	}
	if strings.Contains(inline, "<") {
		// Inside a flex box each tag would be an item, without the spaces between them.
		html = "<span>" + html + "</span>"
	}
	return "<span" + style + ` class="inline-flex items-center` + class + `">` + icon + html + "</span>"
}

func (p *Ptah) render(renderer string, c *column, value any, row Record) string {
	text := phpString(value)
	switch renderer {
	case "badge":
		return c.badge(value, "rounded-md px-2 py-0.5 text-xs font-medium")
	case "pill":
		return c.badge(value, "rounded-full px-2.5 py-0.5 text-xs font-semibold")
	case "boolean":
		return p.booleanCell(c, value)
	case "flagChannel":
		return p.flagCell(text)
	case "rating", "filesize", "duration", "progress", "number", "money", "code", "truncate":
		if text == "" {
			return ""
		}
	case "date", "datetime", "image", "color", "qrcode":
		if phpEmpty(value) {
			return ""
		}
	}
	number := floatOf(value)
	switch renderer {
	case "money":
		return c.money(number)
	case "date":
		return dateCell(text, firstFilled(strings.TrimSpace(c.text("colsRendererFormat")), "d/m/Y"))
	case "datetime":
		return dateCell(text, firstFilled(strings.TrimSpace(c.text("colsRendererFormat")), "d/m/Y H:i"))
	case "link":
		return p.linkCell(c, value, row)
	case "image":
		width := int64(floatAt(c.raw, "colsRendererImageWidth", 40))
		height := int64(floatAt(c.raw, "colsRendererImageHeight", float64(width)))
		return fmt.Sprintf(`<img src="%s" width="%d" height="%d" class="rounded object-cover inline-block" loading="lazy" />`, escapeHTML(uploadURL(text)), width, height)
	case "truncate":
		limit := max(0, int(floatAt(c.raw, "colsRendererMaxChars", 50)))
		if utf8.RuneCountInString(text) <= limit {
			return escapeHTML(text)
		}
		return `<span title="` + escapeHTML(text) + `" class="cursor-help">` + escapeHTML(string([]rune(text)[:limit])+"…") + "</span>"
	case "number":
		decimals := decimalsOf(c)
		if textOr(c.raw, "colsRendererLocale", "pt-BR") == "pt-BR" {
			return numberFormat(number, decimals, ",", ".")
		}
		return numberFormat(number, decimals, ".", ",")
	case "progress":
		return progressCell(number, floatAt(c.raw, "colsRendererMax", 100), c.text("colsRendererColor"))
	case "rating":
		return ratingCell(number, int(floatAt(c.raw, "colsRendererMax", 5)))
	case "color":
		return colorCell(text)
	case "code":
		return `<code class="text-xs font-mono bg-gray-100 text-gray-800 px-1.5 py-0.5 rounded border border-gray-200">` + escapeHTML(text) + "</code>"
	case "filesize":
		return fileSize(number)
	case "duration":
		return durationCell(int64(number), textOr(c.raw, "colsRendererDurationUnit", "minutes"))
	case "qrcode":
		size := int64(floatAt(c.raw, "colsRendererQrSize", 64))
		return fmt.Sprintf(`<span x-data x-init="$nextTick(() => { if(window.QRCode) new QRCode($el.querySelector('div'), {text: $el.dataset.qr, width:%d, height:%d, colorDark:'#1a1a1a', colorLight:'#fff'}); })" data-qr="%s"><div title="%[3]s"></div></span>`, size, size, escapeHTML(text))
	}
	return escapeHTML(p.shownText(c, text))
}

// optionLabel is the label colsSelect has for a value.
func (c *column) optionLabel(value any) (string, bool) {
	wanted := phpString(value)
	for _, o := range c.options {
		if o.value == wanted {
			return o.label, true
		}
	}
	return "", false
}

func badgeClass(color string) string {
	switch strings.ToLower(color) {
	case "green", "success":
		return "bg-green-50 text-green-700 ring-1 ring-inset ring-green-600/20"
	case "yellow", "warning":
		return "bg-yellow-50 text-yellow-800 ring-1 ring-inset ring-yellow-600/20"
	case "red", "danger":
		return "bg-red-50 text-red-700 ring-1 ring-inset ring-red-600/10"
	case "blue", "info":
		return "bg-blue-50 text-blue-700 ring-1 ring-inset ring-blue-700/10"
	case "indigo", "primary":
		return "bg-indigo-50 text-indigo-700 ring-1 ring-inset ring-indigo-700/10"
	case "purple":
		return "bg-purple-50 text-purple-700 ring-1 ring-inset ring-purple-700/10"
	case "pink":
		return "bg-pink-50 text-pink-700 ring-1 ring-inset ring-pink-700/10"
	}
	return "bg-gray-50 text-gray-600 ring-1 ring-inset ring-gray-500/10"
}

func (c *column) badge(value any, shape string) string {
	text := phpString(value)
	candidates := []string{strings.ToLower(text)}
	if label, ok := c.optionLabel(value); ok {
		text = label
		candidates = append(candidates, strings.ToLower(label))
	}
	var entry map[string]any
	for _, candidate := range candidates {
		for _, item := range asList(c.raw["colsRendererBadges"]) {
			if b := asMap(item); entry == nil && b != nil && strings.ToLower(textAt(b, "value")) == candidate {
				entry = b
			}
		}
	}
	color := firstFilled(textAt(entry, "color"), "gray")
	html := escapeHTML(textOr(entry, "label", text)) + "</span>"
	if icon := textAt(entry, "icon"); icon != "" {
		html = `<span class="` + escapeHTML(icon) + ` mr-1 text-[10px]"></span>` + html
	}
	open := `<span class="inline-flex items-center ` + shape + " "
	if strings.HasPrefix(color, "#") && isCSSColor(color) {
		return open + `pc-hexbadge" style="--pb:` + escapeHTML(color) + `">` + html
	}
	return open + badgeClass(color) + `">` + html
}

func (p *Ptah) booleanCell(c *column, value any) string {
	yes := false
	switch x := value.(type) {
	case bool:
		yes = x
	case int64:
		yes = x == 1
	case string:
		yes = slices.Contains([]string{"1", "S", "s", "true", "Y", "y"}, x)
	}
	label, color := textOr(c.raw, "colsRendererBoolFalse", p.t("bool_no")), "gray"
	if yes {
		label, color = textOr(c.raw, "colsRendererBoolTrue", p.t("bool_yes")), "green"
	}
	return `<span class="inline-flex items-center rounded-md px-2 py-0.5 text-xs font-medium ` + badgeClass(color) + `">` + escapeHTML(label) + "</span>"
}

func (p *Ptah) flagCell(text string) string {
	badge := func(style, key string) string {
		return `<span class="badge" style="background:` + style + `">` + p.t(key) + "</span>"
	}
	switch strings.ToUpper(text) {
	case "G":
		return badge("#28a745", "flag_green")
	case "Y":
		return badge("#ffc107;color:#000", "flag_yellow")
	case "R":
		return badge("#dc3545", "flag_red")
	}
	return escapeHTML(text)
}

func decimalsOf(c *column) int {
	return min(max(0, int(floatAt(c.raw, "colsRendererDecimals", 2))), 20)
}

func (c *column) money(value float64) string {
	if c.flag("colsRendererCents") {
		value /= 100
	}
	decimals := decimalsOf(c)
	switch c.text("colsRendererCurrency") {
	case "USD":
		return "$ " + numberFormat(value, decimals, ".", ",")
	case "EUR":
		return "€ " + numberFormat(value, decimals, ",", ".")
	}
	return "R$ " + numberFormat(value, decimals, ",", ".")
}

func dateCell(text, format string) string {
	if at, ok := parseDateTime(text); ok {
		text = dateFormat(at, format)
	}
	return escapeHTML(text)
}

func (p *Ptah) linkCell(c *column, value any, row Record) string {
	fill := func(template string) string {
		pairs := []string{"%value%", scalarText(value)}
		for _, key := range storedKeys(row) {
			if !slices.Contains(alwaysHidden, key) {
				pairs = append(pairs, "%"+key+"%", scalarText(row[key]))
			}
		}
		return strings.NewReplacer(pairs...).Replace(template)
	}
	label := phpString(value)
	if template := c.text("colsRendererLinkLabel"); template != "" {
		label = fill(template)
	} else if mask := c.text("colsMask"); mask != "" {
		label = p.mask(mask).format(label)
	}
	target := ""
	if !phpEmpty(c.raw["colsRendererLinkNewTab"]) {
		target = ` target="_blank" rel="noopener noreferrer"`
	}
	link := fill(textOr(c.raw, "colsRendererLinkTemplate", "#"))
	if link == "" || !isSafeURL(link) {
		link = "#"
	}
	return `<a href="` + escapeHTML(link) + `"` + target + ` class="text-indigo-600 hover:text-indigo-800 hover:underline font-medium">` + escapeHTML(label) + "</a>"
}

// uploadURL leaves an absolute URL alone; a path is in the public disk.
func uploadURL(value string) string {
	for _, prefix := range []string{"http://", "https://", "data:", "/"} {
		if value == "" || strings.HasPrefix(value, prefix) {
			return value
		}
	}
	return "/storage/" + value
}

func progressCell(value, limit float64, color string) string {
	percent := 0.0
	if limit > 0 {
		percent = min(math.Round(value*100/limit), 100)
	}
	bar := "bg-blue-600"
	if slices.Contains([]string{"green", "red", "yellow", "purple", "indigo"}, color) {
		bar = "bg-" + color + "-500"
	}
	text := floatText(percent)
	return `<div class="flex items-center gap-2"><div class="flex-1 h-2 bg-gray-200 rounded-full overflow-hidden"><div class="` + bar +
		` h-full rounded-full" style="width:` + text + `%"></div></div><span class="text-xs text-gray-600 tabular-nums w-9 text-right">` + text + "%</span></div>"
}

const (
	starTop    = "M9.049 2.927c.3-.921 1.603-.921 1.902 0l1.07 3.292a1 1 0 00.95.69h3.462c.969 0 1.371 1.24.588 1.81l-2.8 2.034a1 1 0 00-.364 1.118l1.07 3.292c.3.921-.755 1.688-1.54 1.118l-2.8-2.034a1 1 0 00-1.175 0"
	starBottom = "c-.784.57-1.838-.197-1.539-1.118l1.07-3.292a1 1 0 00-.364-1.118L2.98 8.72c-.783-.57-.38-1.81.588-1.81h3.461a1 1 0 00.951-.69l1.07-3.292z"
	star       = starTop + "l-2.8 2.034" + starBottom
	halfStar   = starTop + "L6.6 15.207" + starBottom
)

func ratingCell(score float64, limit int) string {
	var out strings.Builder
	fmt.Fprintf(&out, `<span class="inline-flex items-center gap-0.5" aria-label="%s of %d">`, floatText(score), limit)
	for i := 1; i <= min(limit, 100); i++ {
		color, path := "text-yellow-400", star+`"/>`
		if score < float64(i)-0.5 {
			color = "text-gray-300"
		} else if score < float64(i) {
			path = halfStar + `" clip-path="inset(0 50% 0 0)"/>`
		}
		out.WriteString(`<svg class="w-4 h-4 ` + color + `" fill="currentColor" viewBox="0 0 20 20"><path d="` + path + "</svg>")
	}
	return out.String() + "</span>"
}

func colorCell(text string) string {
	shown := escapeHTML(text)
	code := `<code class="text-xs font-mono text-gray-700">` + shown + "</code>"
	if !isCSSColor(text) {
		return code
	}
	return `<span class="inline-flex items-center gap-1.5"><span class="inline-block rounded border border-gray-300" style="width:16px;height:16px;background:` +
		shown + `;flex-shrink:0"></span>` + code + "</span>"
}

func fileSize(bytes float64) string {
	switch {
	case bytes < 1<<10:
		return numberFormat(bytes, 0, ",", ".") + " B"
	case bytes < 1<<20:
		return numberFormat(bytes/(1<<10), 1, ",", ".") + " KB"
	case bytes < 1<<30:
		return numberFormat(bytes/(1<<20), 1, ",", ".") + " MB"
	}
	return numberFormat(bytes/(1<<30), 2, ",", ".") + " GB"
}

func durationCell(n int64, unit string) string {
	seconds := n
	if unit != "seconds" {
		seconds *= 60
	}
	h, m, s := seconds/3600, seconds%3600/60, seconds%60
	switch {
	case h > 0 && unit != "seconds":
		return fmt.Sprintf("%dh %dmin", h, m)
	case h > 0:
		return fmt.Sprintf("%dh %dmin %ds", h, m, s)
	case m > 0 && s > 0:
		return fmt.Sprintf("%dmin %ds", m, s)
	case m > 0:
		return fmt.Sprintf("%dmin", m)
	}
	return fmt.Sprintf("%ds", s)
}

// firstTruthy is the text of the first key with a value.
func firstTruthy(rule map[string]any, keys ...string) string {
	for _, key := range keys {
		if !phpEmpty(rule[key]) {
			return scalarText(rule[key])
		}
	}
	return ""
}

func firstPresent(rule map[string]any, keys ...string) (any, bool) {
	for _, key := range keys {
		if v, ok := rule[key]; ok {
			return v, true
		}
	}
	return nil, false
}

// conditionNamed resolves the other names a condition has.
func conditionNamed(name string) string {
	switch name {
	case "eq", "=":
		return "=="
	case "ne":
		return "!="
	case "lt":
		return "<"
	case "gt":
		return ">"
	case "lte":
		return "<="
	case "gte":
		return ">="
	case "always", "any", "true":
		return "*"
	case "not_in", "nin":
		return "not in"
	}
	return name
}

// conditionMatches is false for a condition it does not know.
func conditionMatches(condition string, value, target any) bool {
	left, right := phpString(value), phpString(target)
	switch condition {
	case "*":
		return true
	case "==":
		return looseEqual(left, right)
	case "!=":
		return !looseEqual(left, right)
	case ">":
		return phpFloat(left) > phpFloat(right)
	case "<":
		return phpFloat(left) < phpFloat(right)
	case ">=":
		return phpFloat(left) >= phpFloat(right)
	case "<=":
		return phpFloat(left) <= phpFloat(right)
	case "in", "not in":
		var list []string
		switch x := target.(type) {
		case nil:
		case []any:
			for _, item := range x {
				list = append(list, phpString(item))
			}
		case string:
			for item := range strings.SplitSeq(x, ",") {
				list = append(list, strings.TrimSpace(item))
			}
		default:
			list = []string{right}
		}
		return slices.Contains(list, left) == (condition == "in")
	}
	return false
}

// looseEqual is == of PHP 8 between two texts.
func looseEqual(a, b string) bool {
	if isNumericText(a) && isNumericText(b) {
		return phpFloat(a) == phpFloat(b)
	}
	return a == b
}

// rowStyle is the style of the first rule that matches. contitionStyles is a
// typo that became the contract.
func (cfg *screenConfig) rowStyle(row Record) any {
	rules, ok := cfg.raw["contitionStyles"]
	if !ok {
		rules = cfg.raw["conditionStyles"]
	}
	for _, item := range asList(rules) {
		rule := asMap(item)
		field, style := firstTruthy(rule, "field", "colsNomeFisico", "styleField"), firstTruthy(rule, "style", "colsCss")
		condition := "=="
		if v, ok := firstPresent(rule, "condition", "colsOperator"); ok {
			condition = conditionNamed(scalarText(v))
		}
		value, known := row[field]
		if field == "" || style == "" || !known || condition == "in" || condition == "not in" {
			continue
		}
		target, _ := firstPresent(rule, "value", "colsValue")
		if !conditionMatches(condition, value, target) {
			continue
		}
		if resolved, ok := fillStyle(style, row); ok {
			if resolved == "" {
				return nil
			}
			return resolved
		}
	}
	return nil
}

// ruleMatches reads a rule of actionVisibleWhen. A field the row does not have
// and an unknown condition do not match.
func ruleMatches(rule map[string]any, row Record) bool {
	field := firstTruthy(rule, "field", "colsNomeFisico", "styleField")
	condition := "=="
	if v, ok := firstPresent(rule, "condition", "colsOperator"); ok {
		text, _ := v.(string)
		condition = conditionNamed(strings.ToLower(strings.TrimSpace(text)))
	}
	value, known := row[field]
	target, _ := firstPresent(rule, "value", "colsValue")
	return field != "" && known && conditionMatches(condition, value, target)
}

var (
	styleField = regexp.MustCompile(`\{\{\s*([A-Za-z_][A-Za-z0-9_]*)\s*\}\}`)
	styleValue = regexp.MustCompile(`^(#([0-9a-fA-F]{3}|[0-9a-fA-F]{4}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})|[A-Za-z]{2,24})$`)
	rowField   = regexp.MustCompile(`%([A-Za-z_][A-Za-z0-9_]*)%`)
)

// fillStyle puts columns in a style ({{color}}). A value that is neither a hex
// color nor a word drops the whole style: it could carry other CSS.
func fillStyle(style string, row Record) (string, bool) {
	valid := true
	style = styleField.ReplaceAllStringFunc(style, func(token string) string {
		value := ""
		switch x := row[styleField.FindStringSubmatch(token)[1]].(type) {
		case string:
			value = strings.TrimSpace(x)
		case int64:
			value = scalarText(x)
		}
		valid = valid && styleValue.MatchString(value)
		return value
	})
	return style, valid
}

// fillURL puts the encoded columns of a row in a URL (%id%). complete is false
// when one of them is empty; a hidden column always is.
func fillURL(template string, row Record) (link string, complete bool) {
	complete = true
	link = rowField.ReplaceAllStringFunc(template, func(token string) string {
		name, text := strings.Trim(token, "%"), ""
		if !slices.Contains(alwaysHidden, name) {
			text = scalarText(row[name])
		}
		complete = complete && text != ""
		return strings.ReplaceAll(url.QueryEscape(text), "+", "%20")
	})
	return link, complete
}

// rowLink is configLinkLinha for a row. An empty field, a row without an id, or
// an unsafe scheme leaves the row without a link.
func (cfg *screenConfig) rowLink(row Record) any {
	template, _ := cfg.raw["configLinkLinha"].(string)
	id := scalarText(row["id"])
	if strings.TrimSpace(template) == "" || id == "" || id == "0" {
		return nil
	}
	link, complete := fillURL(template, row)
	if !complete || !isSafeURL(link) {
		return nil
	}
	return link
}

// rowActions are the actions of a row, among those the person may run. One that
// actionVisibleWhen denies is left out, or comes disabled and without its value.
func (p *Ptah) rowActions(actions []map[string]any, row Record) []any {
	id := textOr(row, "id", "0")
	out := []any{}
	for _, action := range actions {
		kind := textOr(action, "actionType", "javascript")
		raw, _ := firstPresent(action, "actionValue", "actionCall")
		value := strings.ReplaceAll(scalarText(raw), "%id%", id)
		if value == "" {
			continue
		}
		visible := p.actionVisible(action, row)
		if !visible && textAt(action, "actionWhenHidden") != "disable" {
			continue
		}
		if kind == "link" {
			if value, _ = fillURL(value, row); !isSafeURL(value) {
				value = "#"
			}
		}
		var reason, icon any
		if !visible {
			value = ""
			reason = firstFilled(strings.TrimSpace(textAt(action, "actionDisabledReason")), p.t("row_action_unavailable"))
		}
		if name := iconClass(firstFilled(textAt(action, "actionIcon"), textAt(action, "actionIcone"))); name != "" {
			icon = name
		}
		if kind == "livewire" {
			kind = "action"
		}
		out = append(out, map[string]any{
			"label": textAt(action, "colsNomeLogico"), "type": kind, "value": value, "disabled": !visible, "reason": reason,
			"icon": icon, "color": textOr(action, "actionColor", "primary"), "confirm": p.actionConfirm(action),
		})
	}
	return out
}

// actionConfirm is the question before an action, or nil.
func (p *Ptah) actionConfirm(action map[string]any) any {
	confirm := action["actionConfirm"]
	if !ptahBool(confirm) && (isBool(confirm) || !slices.Contains([]string{"true", "yes", "sim"}, strings.ToLower(scalarText(confirm)))) {
		return nil
	}
	return firstFilled(strings.TrimSpace(textAt(action, "actionConfirmMessage")), p.t("row_action_confirm"))
}

// linkFilterText says a filter of a link in words, with the labels of the
// options.
func (p *Ptah) linkFilterText(c *column, op string, items []any) string {
	var labels []string
	for _, item := range items {
		if isScalar(item) {
			labels = append(labels, p.valueLabel(c, item))
		}
	}
	list := strings.Join(labels, ", ")
	switch op = strings.ToUpper(strings.TrimSpace(op)); op {
	case "!=", "<>", "NOT IN":
		return p.t("url_filter_except") + " " + list
	case "LIKE":
		return p.t("url_filter_contains") + " " + list
	case "NOT LIKE":
		return p.t("url_filter_not_contains") + " " + list
	case ">", ">=", "<", "<=":
		return op + " " + list
	case "BETWEEN":
		return strings.Join(labels, " – ")
	}
	return list
}

func (p *Ptah) valueLabel(c *column, value any) string {
	text := scalarText(value)
	if c == nil {
		return text
	}
	if c.renderer == "boolean" || c.kind == "boolean" || c.text("colsHelper") == "yesOrNot" {
		if slices.Contains([]string{"1", "true", "s", "yes", "sim"}, strings.ToLower(text)) {
			return p.t("bool_yes")
		}
		return p.t("bool_no")
	}
	for _, badge := range asList(c.raw["colsRendererBadges"]) {
		if label := textAt(badge, "label"); label != "" && textAt(badge, "value") == text {
			return label
		}
	}
	if label, ok := c.optionLabel(text); ok {
		return label
	}
	return text
}

// totalText writes a total of the footer. A count is never money.
func (p *Ptah) totalText(c *column, value any, amount, subtotal bool) string {
	number := floatOf(value)
	dec, thousands := p.t("number_dec_point"), p.t("number_thousands")
	switch {
	case amount && c != nil && c.renderer == "money":
		return c.money(number)
	case amount && c != nil && c.text("colsHelper") == "currencyFormat":
		return p.t("currency_prefix") + numberFormat(number, 2, dec, thousands)
	case subtotal:
		return strings.TrimSuffix(strings.TrimRight(numberFormat(number, 2, dec, thousands), "0"), dec)
	}
	return phpString(value)
}

// iconClass adds the bx a Boxicons name needs to show.
func iconClass(class string) string {
	class = strings.TrimSpace(class)
	words := strings.Fields(class)
	if slices.Contains(words, "bx") {
		return class
	}
	for _, word := range words {
		for _, prefix := range []string{"bx-", "bxs-", "bxl-"} {
			if len(word) > len(prefix) && strings.HasPrefix(word, prefix) {
				return "bx " + class
			}
		}
	}
	return class
}

var cssColor = regexp.MustCompile(`(?i)^(#([0-9a-f]{3}|[0-9a-f]{4}|[0-9a-f]{6}|[0-9a-f]{8})|(rgb|hsl)a?\(\s*[0-9.%]+([\s,/]+[0-9.%]+){2,3}\s*\)|[a-z]{3,20})$`)

func isCSSColor(value string) bool { return cssColor.MatchString(strings.TrimSpace(value)) }

var urlScheme = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9+.-]*):`)

// isSafeURL accepts a URL without a scheme, or with http, https, mailto, or
// tel. It reads the scheme as a browser does, which skips tabs and newlines.
func isSafeURL(link string) bool {
	link = strings.NewReplacer("\t", "", "\n", "", "\r", "").Replace(link)
	link = strings.TrimFunc(link, func(c rune) bool { return c <= ' ' })
	scheme := urlScheme.FindStringSubmatch(link)
	return scheme == nil || slices.Contains([]string{"http", "https", "mailto", "tel"}, strings.ToLower(scheme[1]))
}
