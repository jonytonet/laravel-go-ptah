package ptah

import (
	"context"
	"slices"
	"strings"

	"go.laravel.com/console"
)

// The choices of the wizard. The engine accepts more; these are the common
// ones.
var (
	wizardAligns  = []string{"text-start", "text-center", "text-end"}
	wizardBadges  = []string{"green", "yellow", "red", "blue", "indigo", "purple", "pink", "gray"}
	wizardCoins   = []string{"BRL", "USD", "EUR"}
	wizardNone    = []string{"none"}
	wizardMasks   = []string{"money_brl", "money_usd", "percent", "cpf", "cnpj", "rg", "pis", "ncm", "ean13", "phone", "cep", "plate", "credit_card", "date", "datetime", "time", "integer", "uppercase", "custom_regex"}
	wizardStores  = []string{"money_to_float", "digits_only", "plate_clean", "date_br_to_iso", "date_iso_to_br", "uppercase", "lowercase", "trim"}
	wizardTotals  = []string{"sum", "avg", "count", "min", "max"}
	wizardColors  = []string{"primary", "success", "danger", "warning", "info", "secondary"}
	wizardFilters = []string{"text", "number", "date", "select"}
	wizardCompare = []string{"=", "!=", ">", "<", ">=", "<=", "LIKE"}
	wizardGroups  = []string{"SUM", "COUNT", "AVG", "MAX", "MIN"}
	wizardRules   = []struct{ name, title string }{
		{"email", "Valid email"}, {"url", "Valid URL"}, {"integer", "Integer number"}, {"numeric", "Numeric"}, {"cpf", "Valid CPF"},
		{"cnpj", "Valid CNPJ"}, {"phone", "Valid phone"}, {"alpha", "Letters only"}, {"alphanum", "Letters and numbers"},
	}
)

// wizard asks the questions of ptah:config. After an error, such as Ctrl+C,
// every question answers nothing at once, so only runWizard looks at err.
type wizard struct {
	ctx context.Context
	c   *console.Console
	err error
}

func (w *wizard) ask(question, fallback string) string {
	if w.err != nil {
		return ""
	}
	var answer string
	answer, w.err = w.c.Ask(w.ctx, question, console.Default(fallback))
	return answer
}

func (w *wizard) number(question, fallback string) int64 {
	return intValue(strings.TrimSpace(w.ask(question, fallback)))
}

func (w *wizard) confirm(question string, fallback bool) bool {
	if w.err != nil {
		return false
	}
	var yes bool
	yes, w.err = w.c.Confirm(w.ctx, question, fallback)
	return yes && w.err == nil
}

func (w *wizard) choose(question string, choices []string, fallback string) string {
	if w.err != nil {
		return ""
	}
	if !slices.Contains(choices, fallback) {
		fallback = choices[0]
	}
	var answer string
	answer, w.err = w.c.Choice(w.ctx, question, choices, console.Default(fallback))
	return answer
}

// options asks for the options of a select.
func (w *wizard) options() []option {
	w.c.Info("Enter the options:")
	var out []option
	for w.confirm("Add option?", true) {
		value := w.ask("Value", "")
		if value == "" {
			break
		}
		out = append(out, option{w.ask("Label", ucfirst(value)), value})
	}
	return out
}

// form fills one item: it shows the answers, and asks again, with them as the
// defaults, until the person keeps them. fill returns false to give up.
func (w *wizard) form(title, keep string, fill func(before map[string]any, item *ordered) bool) map[string]any {
	var before map[string]any
	for w.err == nil {
		w.c.NewLine()
		w.c.Info(title)
		item := ordered{}
		if !fill(before, &item) || w.err != nil {
			return nil
		}
		var rows [][]string
		for _, key := range item.keys {
			text := phpString(item.values[key])
			if on, ok := item.values[key].(bool); ok && !on {
				text = "false"
			} else if ok {
				text = "true"
			}
			rows = append(rows, []string{key, text})
		}
		w.c.Table([]string{"Property", "Value"}, rows)
		if w.confirm(keep, true) {
			return item.values
		}
		before = item.values
	}
	return nil
}

// named asks for the field without which an item is nothing.
func (w *wizard) named(question, problem string, before map[string]any, item *ordered, key string) string {
	name := w.ask(question, textAt(before, key))
	if name == "" && w.err == nil {
		w.c.Warn(problem)
	}
	item.set(key, name)
	return name
}

// earlier is what the person answered before, or a default.
func earlier(before map[string]any, key, fallback string) string {
	if v := before[key]; v != nil {
		return scalarText(v)
	}
	return fallback
}

func earlierFlag(before map[string]any, key string, fallback bool) bool {
	if on, ok := before[key].(bool); ok {
		return on
	}
	return fallback
}

func runWizard(ctx context.Context, c *console.Console, draft *configDraft, table string, sections []string) error {
	w := &wizard{ctx: ctx, c: c}
	c.Infof("Configuring %s", table)

	// each repeats a form; the first question opens the section.
	each := func(section, open, again string, one func() bool) {
		if !slices.Contains(sections, section) || open != "" && !w.confirm(open, false) {
			return
		}
		// Without a person to answer, an empty form would come back forever.
		for w.confirm(again, true) && (one() || c.Input != nil) {
			for _, warning := range draft.warnings {
				c.Warn(warning)
			}
			draft.warnings = nil
		}
	}
	each("columns", "", "Configure a column?", func() bool {
		column := w.column()
		if column != nil {
			c.Successf("Column '%s' %s.", textAt(column, "colsNomeFisico"), draft.putColumn(column, nil))
		}
		return column != nil
	})
	each("actions", "Configure custom actions?", "Add an action?", func() bool {
		action := w.action()
		if action != nil {
			c.Successf("Action '%s' %s.", textAt(action, "actionLabel"), draft.putAction(action))
		}
		return action != nil
	})
	each("filters", "Configure custom filters?", "Add a filter?", func() bool {
		filter := w.filter()
		if filter != nil {
			rule := filterRule(filter)
			if order := filter["colsSelectOrder"]; order != nil {
				rule["colsSelectOrder"] = order
			}
			draft.add("customFilters", rule)
			c.Successf("Filter '%s' added.", textAt(rule, "field"))
		}
		return filter != nil
	})
	each("styles", "Configure conditional styles?", "Add a style rule?", func() bool {
		rule := w.style()
		if rule != nil {
			draft.add("contitionStyles", rule)
			c.Success("Style rule added.")
		}
		return rule != nil
	})
	each("joins", "Configure table JOINs?", "Add a JOIN?", func() bool {
		join := w.join()
		if join != nil {
			draft.add("joins", join)
			c.Successf("JOIN with '%s' added.", textAt(join, "table"))
		}
		return join != nil
	})
	if slices.Contains(sections, "general") && w.confirm("Configure general settings?", true) {
		w.settings(draft.config)
	}
	if slices.Contains(sections, "permissions") && w.confirm("Configure permissions?", false) {
		draft.config["permissions"] = w.permissions(asMap(draft.config["permissions"]))
	}
	return w.err
}

func (w *wizard) column() map[string]any {
	return w.form("Column", "Save this column configuration?", func(before map[string]any, item *ordered) bool {
		field := w.named("Field name (physical column)", "Field name is required.", before, item, "colsNomeFisico")
		if field == "" {
			return false
		}
		item.set("colsNomeLogico", w.ask("Label (display name)", earlier(before, "colsNomeLogico", fieldLabel(field))))
		kind := w.choose("Column type", configKinds, textAt(before, "colsTipo"))
		item.set("colsTipo", kind)
		item.set("colsAlign", w.choose("Text alignment", wizardAligns, textAt(before, "colsAlign")))
		width := strings.TrimSpace(w.ask("Column min-width (such as 120px or 20%; blank for none)", textAt(before, "colsMinWidth")))
		if strings.EqualFold(width, "auto") {
			width = ""
		}
		item.set("colsMinWidth", width)
		item.set("colsPlaceholder", w.ask("Placeholder text", textAt(before, "colsPlaceholder")))
		item.set("colsHelpText", w.ask("Help text", textAt(before, "colsHelpText")))
		item.set("colsDefaultValue", w.ask("Default value", textAt(before, "colsDefaultValue")))
		for _, flag := range []struct {
			key, question string
			fallback      bool
		}{
			{"colsGravar", "Save to database?", true}, {"colsRequired", "Required field?", false}, {"colsIsFilterable", "Filterable?", true},
			{"colsVisibleList", "Visible in list?", true}, {"colsEditableForm", "Editable in form?", true},
		} {
			item.set(flag.key, w.confirm(flag.question, earlierFlag(before, flag.key, flag.fallback)))
		}
		if kind == "select" {
			w.storeOptions(item)
		}
		if w.confirm("Configure renderer options?", true) {
			w.renderer(before, item)
		}
		if (kind == "text" || kind == "number") && w.confirm("Configure input mask?", false) {
			if mask := w.choose("Input mask", slices.Concat(wizardNone, wizardMasks), "none"); mask != "none" {
				if strings.Contains(mask, "money") {
					item.set("colsMaskTransform", w.choose("Transform on save", wizardStores, "money_to_float"))
				}
				item.set("colsMask", mask)
			}
		}
		if w.confirm("Add validation rules?", true) {
			item.set("colsValidations", w.rules())
		}
		if (kind == "searchdropdown" || strings.HasSuffix(field, "_id")) && w.confirm("Configure relation?", true) {
			name := studly(strings.TrimSuffix(field, "_id"))
			item.set("colsRelacao", w.ask("Relation name", lowerFirst(name)))
			item.set("colsRelacaoExibe", w.ask("Display column of the related model", "name"))
		}
		if kind == "searchdropdown" {
			item.set("colsSDModel", w.ask("Search table/model", textAt(before, "colsSDModel")))
			item.set("colsSDLabel", w.ask("Display column", "name"))
			item.set("colsSDValor", w.ask("Value column", "id"))
			item.set("colsSDFilters", w.ask(`Static filters as JSON (optional, such as [{"field":"active","value":"S"}])`, ""))
			item.set("colsSDOrder", w.ask("ORDER BY", "name ASC"))
			item.set("colsSDLimit", w.number("Search result limit", "20"))
			item.set("colsSDInitWithData", w.confirm("Load the list before typing?", true))
		}
		if kind == "number" && w.confirm("Add to totalizer?", false) {
			item.set("totalizadorType", w.choose("Totalizer function", wizardTotals, "sum"))
		}
		return true
	})
}

func (w *wizard) storeOptions(item *ordered) {
	options, order := storedOptions(w.options())
	item.set("colsSelect", options)
	if order != nil {
		item.set("colsSelectOrder", order)
	}
}

func (w *wizard) renderer(before map[string]any, item *ordered) {
	renderer := w.choose("Renderer type", configRenderers, textAt(before, "colsRenderer"))
	item.set("colsRenderer", renderer)
	switch renderer {
	case "badge", "pill":
		badges := []any{}
		for w.confirm("Add badge color mapping?", true) {
			value := w.ask("Value", "")
			if value == "" {
				break
			}
			badges = append(badges, object{"value": value, "color": w.choose("Color", wizardBadges, "green"), "label": w.ask("Label", titleCase(value))})
		}
		item.set("colsRendererBadges", badges)
	case "money":
		item.set("colsRendererCurrency", w.choose("Currency", wizardCoins, "BRL"))
		item.set("colsRendererDecimals", w.number("Decimal places", "2"))
	case "number":
		item.set("colsRendererDecimals", w.number("Decimal places", "0"))
	case "link":
		item.set("colsRendererLinkTemplate", w.ask("Link URL pattern (%value% or %field% for the values)", ""))
		item.set("colsRendererLinkNewTab", w.confirm("Open in a new tab?", false))
	case "image":
		item.set("colsRendererImageWidth", w.ask("Image width", "50px"))
		item.set("colsRendererImageHeight", w.ask("Image height", "auto"))
	case "truncate":
		item.set("colsRendererMaxChars", w.number("Max characters", "50"))
	case "date":
		item.set("colsRendererFormat", w.ask("Date format", "d/m/Y"))
	case "datetime":
		item.set("colsRendererFormat", w.ask("Datetime format", "d/m/Y H:i:s"))
	}
}

func (w *wizard) rules() []any {
	rules := []any{}
	for _, rule := range wizardRules {
		if w.confirm("  "+rule.title+"?", false) {
			rules = append(rules, rule.name)
		}
	}
	if w.confirm("Add custom validation rules?", false) {
		for rule := range strings.SplitSeq(w.ask("Rules separated by | (such as minLength:3|unique:products,sku)", ""), "|") {
			if rule = strings.TrimSpace(rule); rule != "" && !slices.Contains(rules, any(rule)) {
				rules = append(rules, rule)
			}
		}
	}
	return rules
}

func (w *wizard) action() map[string]any {
	return w.form("Action", "Save this action?", func(before map[string]any, item *ordered) bool {
		name := w.named("Action name (such as approve)", "Action name is required.", before, item, "actionName")
		if name == "" {
			return false
		}
		item.set("actionLabel", w.ask("Action label", earlier(before, "actionLabel", ucfirst(name))))
		item.set("actionType", w.choose("Action type", configActions, earlier(before, "actionType", "livewire")))
		item.set("actionValue", w.ask("Action value (method name, URL, or JavaScript)", earlier(before, "actionValue", name)))
		item.set("actionIcon", w.ask("Icon class (such as bx-check)", textAt(before, "actionIcon")))
		item.set("actionColor", w.choose("Button color", wizardColors, textAt(before, "actionColor")))
		ask, message := w.confirm("Require confirmation?", earlierFlag(before, "actionConfirm", false)), ""
		if ask {
			message = w.ask("Confirmation message", firstFilled(textAt(before, "actionConfirmMessage"), "Are you sure you want to "+name+"?"))
		}
		item.set("actionConfirm", ask)
		item.set("actionConfirmMessage", message)
		item.set("actionPermission", w.ask("Required permission (optional)", textAt(before, "actionPermission")))
		return true
	})
}

func (w *wizard) filter() map[string]any {
	return w.form("Filter", "Save this filter?", func(before map[string]any, item *ordered) bool {
		field := w.named("Filter field name", "Field name is required.", before, item, "field")
		if field == "" {
			return false
		}
		item.set("label", w.ask("Filter label", earlier(before, "label", ucfirst(field))))
		kind := w.choose("Filter type", wizardFilters, textAt(before, "colsFilterType"))
		item.set("colsFilterType", kind)
		item.set("operator", w.choose("Comparison operator", wizardCompare, textAt(before, "operator")))
		if kind == "select" {
			w.storeOptions(item)
		}
		if w.confirm("Filter through relation (whereHas)?", false) {
			item.set("whereHas", w.ask("Relation name", textAt(before, "whereHas")))
			item.set("field_relation", w.ask("Field in related table", earlier(before, "field_relation", field)))
			if group := w.choose("Aggregate function (optional)", slices.Concat(wizardNone, wizardGroups), "none"); group != "none" {
				item.set("aggregate", group)
			}
		}
		return true
	})
}

func (w *wizard) style() map[string]any {
	return w.form("Row style", "Save this style rule?", func(before map[string]any, item *ordered) bool {
		if w.named("Field to check", "Field name is required.", before, item, "field") == "" {
			return false
		}
		item.set("condition", w.choose("Comparison operator", configConditions, textAt(before, "condition")))
		item.set("value", w.ask("Comparison value", textAt(before, "value")))
		var css strings.Builder
		add := func(property, value string) {
			if value != "" {
				css.WriteString(property + strings.TrimRight(value, ";") + ";")
			}
		}
		// The second time, the whole style is there to edit.
		if before == nil {
			add("background:", w.ask("Background color (such as #FFE or red)", ""))
			add("color:", w.ask("Text color", ""))
			add("font-weight:", w.choose("Font weight", []string{"normal", "bold", "lighter", "bolder"}, "normal"))
		}
		add("", w.ask("Custom CSS properties (such as border:2px solid red)", textAt(before, "style")))
		item.set("style", css.String())
		return true
	})
}

func (w *wizard) join() map[string]any {
	return w.form("JOIN", "Save this JOIN configuration?", func(before map[string]any, item *ordered) bool {
		table := w.named("Table to join", "Table name is required.", before, item, "table")
		if table == "" {
			return false
		}
		item.set("type", w.choose("JOIN type", []string{"left", "inner"}, textAt(before, "type")))
		item.set("first", w.ask("Left table column", textAt(before, "first")))
		item.set("second", w.ask("Right table column (joined table)", earlier(before, "second", table+".id")))
		item.set("distinct", w.confirm("Use DISTINCT?", earlierFlag(before, "distinct", false)))
		item.set("select", parseJoinSelect(w.ask("Columns of the joined table, as column:alias separated by commas (such as suppliers.name:supplier_name)", "")))
		return true
	})
}

func (w *wizard) settings(config map[string]any) {
	current := func(fallback string, path ...string) string {
		if v := at(config, path...); v != nil {
			return scalarText(v)
		}
		return fallback
	}
	if title := w.ask("Screen title (displayName)", textAt(config, "displayName")); title != "" {
		config["displayName"] = title
	}
	setAt(config, "uiPreferences.perPage", w.number("Default rows per page", current("25", "uiPreferences", "perPage")))
	setAt(config, "uiPreferences.compactMode", w.confirm("Compact rows by default?", at(config, "uiPreferences", "compactMode") == true))
	export := w.confirm("Enable export?", at(config, "exportConfig", "enabled") == true)
	setAt(config, "exportConfig.enabled", export)
	if export && w.err == nil {
		var formats []string
		formats, w.err = w.c.MultiChoice(w.ctx, "Export formats (comma-separated)", configFormats, console.Defaults("excel"))
		setAt(config, "exportConfig.formats", listOf(formats))
		setAt(config, "exportConfig.orientation", w.choose("PDF orientation", []string{"landscape", "portrait"}, current("", "exportConfig", "orientation")))
		setAt(config, "exportConfig.maxRows", w.number("Maximum exportable rows", current("10000", "exportConfig", "maxRows")))
	}
}

func (w *wizard) permissions(current map[string]any) map[string]any {
	out := merged(current, nil)
	for _, action := range []string{"create", "edit", "delete", "export", "restore"} {
		if w.confirm("Set permission for '"+action+"' action?", false) {
			out[action] = w.ask("Permission string", earlier(current, action, action+".resource"))
		}
	}
	if w.confirm("Add custom permission?", false) {
		for w.err == nil {
			key := w.ask("Permission key (or empty to finish)", "")
			if key == "" {
				break
			}
			out[key] = w.ask("Permission string", "")
		}
	}
	return out
}
