package ptah

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// The options of ptah:config, such as --column="price:number:sortable", in the
// same small language of ptah PHP. The lists are also what ptah:docs shows.

// columnOptions are the short names a --column accepts, and the config key each
// one writes.
var columnOptions = []struct{ name, key string }{
	{"label", "colsNomeLogico"}, {"placeholder", "colsPlaceholder"}, {"default", "colsDefaultValue"}, {"align", "colsAlign"},
	{"renderer", "colsRenderer"}, {"mask", "colsMask"}, {"relation", "colsRelacao"}, {"relation_display", "colsRelacaoExibe"},
	{"relation_nested", "colsRelacaoNested"}, {"relation_link", "colsRelacaoLink"}, {"repeater", "colsRepeater"}, {"repeater_min", "colsRepeaterMin"}, {"repeater_max", "colsRepeaterMax"}, {"fill", "colsFill"},
	{"pivot", "colsPivotTable"}, {"pivot_foreign", "colsPivotForeign"}, {"pivot_related", "colsPivotRelated"}, {"min_width", "colsMinWidth"}, {"cell_style", "colsCellStyle"}, {"cell_class", "colsCellClass"},
	{"cell_icon", "colsCellIcon"}, {"source", "colsSource"}, {"method", "colsMetodoCustom"}, {"method_raw", "colsMetodoRaw"},
	{"order_by", "colsOrderBy"}, {"permission", "colsPermission"}, {"sd_mode", "colsSDMode"}, {"sd_model", "colsSDModel"},
	{"sd_service", "colsSDService"}, {"sd_service_method", "colsSDServiceMethod"}, {"sd_value", "colsSDValor"}, {"sd_label", "colsSDLabel"},
	{"sd_label_two", "colsSDLabelTwo"}, {"sd_order_by", "colsSDOrder"}, {"sd_limit", "colsSDLimit"}, {"sd_placeholder", "colsSDPlaceholder"},
	{"sd_filters", "colsSDFilters"}, {"sd_init_with_data", "colsSDInitWithData"}, {"sd_label_three", "colsSDLabelThree"},
	{"sd_mask_one", "colsSDMaskOne"}, {"sd_mask_two", "colsSDMaskTwo"}, {"sd_mask_three", "colsSDMaskThree"}, {"sd_start_list", "colsSDStartList"},
	{"sd_depends_on", "colsSDDependsOn"}, {"sd_filter_column", "colsSDFilterColumn"}, {"currency", "colsRendererCurrency"},
	{"cents", "colsRendererCents"}, {"decimals", "colsRendererDecimals"}, {"bool_true", "colsRendererBoolTrue"}, {"bool_false", "colsRendererBoolFalse"},
	{"link_template", "colsRendererLinkTemplate"}, {"link_label", "colsRendererLinkLabel"}, {"link_new_tab", "colsRendererLinkNewTab"},
	{"image_width", "colsRendererImageWidth"}, {"image_height", "colsRendererImageHeight"}, {"upload_path", "colsUploadPath"},
	{"upload_disk", "colsUploadDisk"}, {"upload_max_size", "colsUploadMaxSize"}, {"upload_allowed_types", "colsUploadAllowedTypes"},
	{"max_chars", "colsRendererMaxChars"}, {"locale", "colsRendererLocale"}, {"progress_max", "colsRendererMax"}, {"progress_color", "colsRendererColor"},
	{"rating_max", "colsRendererMax"}, {"duration_unit", "colsRendererDurationUnit"}, {"qr_size", "colsRendererQrSize"},
	{"mask_transform", "colsMaskTransform"}, {"mask_empty", "colsMaskEmpty"}, {"totalizer", "totalizadorType"}, {"totalizer_format", "totalizadorFormat"},
	{"totalizer_label", "totalizadorLabel"}, {"totalizer_enabled", "totalizadorEnabled"},
}

var (
	// columnStructured are the options whose value has a format of its own.
	columnStructured = []string{"validation", "options", "badges", "sd_array_search"}
	// columnModifiers are written alone, without a value.
	columnModifiers = []string{"required", "nullable", "readonly", "hidden", "sortable", "filterable", "not_filterable", "filter_multiple"}
	// columnHelpers are the values of colsHelper.
	columnHelpers = []string{"dateFormat", "dateTimeFormat", "currencyFormat", "yesOrNot", "flagChannel"}
	// columnKeys are the keys of a column that something reads.
	columnKeys = []string{
		"colsAlign", "colsCellClass", "colsCellIcon", "colsCellStyle", "colsCss", "colsDefaultValue", "colsEditableForm", "colsFill", "colsFilterMultiple",
		"colsFilterType", "colsFormBlock", "colsGravar", "colsHelpText", "colsHelper", "colsIsFilterable", "colsMask", "colsMaskEmpty",
		"colsMaskTransform", "colsMetodoCustom", "colsMetodoRaw", "colsMinWidth", "colsNomeFisico", "colsNomeLogico", "colsOnChange",
		"colsOperator", "colsOrderBy", "colsPermission", "colsPivotForeign", "colsPivotRelated", "colsPivotTable", "colsPlaceholder", "colsReadonly", "colsRelacao", "colsRelacaoBusca",
		"colsRelacaoExibe", "colsRelacaoLink", "colsRelacaoNested", "colsRenderer", "colsRendererBadges", "colsRendererBoolFalse", "colsRendererBoolTrue",
		"colsRendererColor", "colsRendererCents", "colsRendererCurrency", "colsRendererDecimals", "colsRendererDurationUnit",
		"colsRendererFormat", "colsRendererImageHeight", "colsRendererImageWidth", "colsRendererLinkLabel", "colsRendererLinkNewTab",
		"colsRendererLinkTemplate", "colsRendererLocale", "colsRendererMax", "colsRendererMaxChars", "colsRendererQrSize", "colsRepeater", "colsRepeaterMax", "colsRepeaterMin", "colsRequired",
		"colsReverse", "colsSDArraySearch", "colsSDDependsOn", "colsSDFilterColumn", "colsSDFilters", "colsSDInitWithData", "colsSDLabel",
		"colsSDLabelField", "colsSDLabelThree", "colsSDLabelTwo", "colsSDLimit", "colsSDMaskOne", "colsSDMaskThree", "colsSDMaskTwo",
		"colsSDMode", "colsSDModel", "colsSDOrder", "colsSDOrderBy", "colsSDPlaceholder", "colsSDService", "colsSDServiceMethod",
		"colsSDStartList", "colsSDTipo", "colsSDValor", "colsSDValueField", "colsSdLimit", "colsSdOrderBy", "colsSdSelectColumn", "colsSdTable",
		"colsSdValueColumn", "colsSearchable", "colsSelect", "colsSource", "colsTipo", "colsUploadAllowedTypes", "colsUploadDisk",
		"colsUploadMaxSize", "colsUploadPath", "colsValidations", "colsValue", "colsVisibleList", "colsSelectOrder",
	}
	// settingAliases are the short names a --set accepts.
	settingAliases = []struct{ name, path string }{
		{"itemsPerPage", "uiPreferences.perPage"}, {"perPage", "uiPreferences.perPage"}, {"compactMode", "uiPreferences.compactMode"},
		{"exportEnabled", "exportConfig.enabled"}, {"exportMaxRows", "exportConfig.maxRows"}, {"exportFormats", "exportConfig.formats"},
		{"exportOrientation", "exportConfig.orientation"}, {"pdfOrientation", "exportConfig.orientation"}, {"broadcastEnabled", "broadcast.enabled"},
		{"broadcastChannel", "broadcast.channel"}, {"broadcastEvent", "broadcast.event"},
	}
	// unreadSettings were documented once, and nothing ever read them.
	unreadSettings = []string{
		"cacheEnabled", "cacheTime", "cacheTtl", "paginationEnabled", "paginationOptions", "searchEnabled", "searchPlaceholder", "striped",
		"hover", "showRowNumbers", "softDeletes", "showTrashed", "pdfPaperSize", "theme",
	}
)

// fieldLabels are the labels of common Portuguese names, whose accents a
// column name does not have.
var fieldLabels = map[string]string{
	"nome": "Nome", "usuario": "Usuário", "usuarios": "Usuários", "email": "E-mail", "e_mail": "E-mail", "senha": "Senha", "cpf": "CPF",
	"cnpj": "CNPJ", "rg": "RG", "telefone": "Telefone", "celular": "Celular", "endereco": "Endereço", "cep": "CEP", "cidade": "Cidade",
	"estado": "Estado", "pais": "País", "bairro": "Bairro", "numero": "Número", "complemento": "Complemento", "descricao": "Descrição",
	"observacao": "Observação", "observacoes": "Observações", "situacao": "Situação", "status": "Status", "codigo": "Código", "preco": "Preço",
	"valor": "Valor", "estoque": "Estoque", "quantidade": "Quantidade", "data_nascimento": "Data de Nascimento", "razao_social": "Razão Social",
	"inscricao_estadual": "Inscrição Estadual", "ativo": "Ativo", "categoria": "Categoria",
}

// fieldLabel is the label of a new field: customer_id is Customer.
func fieldLabel(field string) string {
	name := strings.ToLower(strings.TrimSuffix(field, "_id"))
	if label, ok := fieldLabels[name]; ok {
		return label
	}
	words := strings.FieldsFunc(name, func(r rune) bool { return r == '_' })
	for i := range words {
		words[i] = ucfirst(words[i])
	}
	return strings.Join(words, " ")
}

// titleCase is ucwords(strtolower($text)).
func titleCase(text string) string {
	start := true
	return strings.Map(func(r rune) rune {
		first := start
		start = !unicode.IsLetter(r) && !unicode.IsNumber(r)
		if first {
			return unicode.ToUpper(r)
		}
		return unicode.ToLower(r)
	}, text)
}

// studly is Str::studly: confirm_message is ConfirmMessage.
func studly(text string) string {
	words := strings.FieldsFunc(text, func(r rune) bool { return r == '_' || r == '-' || r == ' ' })
	for i := range words {
		words[i] = ucfirst(words[i])
	}
	return strings.Join(words, "")
}

// typedValue reads true, false, and numbers from the command line.
func typedValue(text string) any {
	switch {
	case text == "true":
		return true
	case text == "false":
		return false
	case !isNumericText(text):
		return text
	}
	trimmed := strings.TrimSpace(text)
	if n, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
		return n
	}
	if f := phpFloat(trimmed); !math.IsInf(f, 0) {
		return f
	}
	return text
}

func typedOrNull(text string) any {
	if text == "null" {
		return nil
	}
	return typedValue(text)
}

func trimmedList(text string) []any {
	out := []any{}
	for item := range strings.SplitSeq(text, ",") {
		out = append(out, strings.TrimSpace(item))
	}
	return out
}

// definitionParts splits a definition at the colons. After the first two parts
// a value may have colons of its own: it goes on until the next key=value or
// one of the bare words.
func definitionParts(definition string, bare ...string) []string {
	var out []string
	open := false
	for i, part := range strings.Split(definition, ":") {
		starts := i >= 2 && strings.Contains(part, "=")
		if i >= 2 && open && !starts && !slices.Contains(bare, part) {
			out[len(out)-1] += ":" + part
			continue
		}
		out = append(out, part)
		open = starts
	}
	return out
}

var optionName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)

// parsedColumn is a --column. set has the keys the definition wrote, which are
// the only ones that change a column that exists.
type parsedColumn struct {
	column  map[string]any
	set     []string
	unknown []string
}

func parseColumn(definition string) parsedColumn {
	parts := definitionParts(definition, columnModifiers...)
	field, kind := parts[0], "text"
	if parts = parts[1:]; len(parts) > 0 {
		kind, parts = parts[0], parts[1:]
	}
	out := parsedColumn{
		column: map[string]any{
			"colsNomeFisico": field, "colsNomeLogico": fieldLabel(field), "colsTipo": kind, "colsAlign": "text-start", "colsGravar": true,
			"colsRequired": false, "colsIsFilterable": true, "colsVisibleList": true, "colsEditableForm": true,
		},
		set: []string{"colsNomeFisico", "colsTipo"},
	}
	for _, part := range parts {
		name, value, ok := strings.Cut(part, "=")
		if !ok {
			out.modify(name)
			continue
		}
		out.assign(name, value)
		if !knowsColumnOption(name) && !slices.Contains(out.unknown, name) {
			out.unknown = append(out.unknown, name)
		}
	}
	// A badge is a value and a label, which is what a select needs.
	if kind == "select" && phpEmpty(out.column["colsSelect"]) && !phpEmpty(out.column["colsRendererBadges"]) {
		out.options(badgeOptions(asList(out.column["colsRendererBadges"])))
	}
	return out
}

func (c *parsedColumn) put(key string, value any) {
	c.column[key] = value
	if !slices.Contains(c.set, key) {
		c.set = append(c.set, key)
	}
}

func (c *parsedColumn) options(options []option) {
	list, order := storedOptions(options)
	c.put("colsSelect", list)
	if order != nil {
		c.put("colsSelectOrder", order)
	}
}

func (c *parsedColumn) modify(modifier string) {
	switch modifier {
	case "required", "nullable":
		c.put("colsRequired", modifier == "required")
	case "readonly":
		c.put("colsGravar", false)
	case "hidden":
		c.put("colsVisibleList", false)
	case "sortable":
		c.put("colsOrderBy", c.column["colsNomeFisico"])
	case "filterable", "not_filterable":
		c.put("colsIsFilterable", modifier == "filterable")
	case "filter_multiple":
		c.put("colsFilterMultiple", true)
	}
}

func (c *parsedColumn) assign(name, value string) {
	key := columnOptionKey(name)
	switch {
	case name == "validation":
		rules := []any{}
		for rule := range strings.SplitSeq(value, "|") {
			rules = append(rules, strings.TrimSpace(rule))
		}
		c.put("colsValidations", rules)
	case name == "options":
		c.options(parseOptions(value))
	case name == "badges":
		c.put("colsRendererBadges", parseBadges(value))
	case name == "upload_allowed_types":
		c.put(key, trimmedList(value))
	case name == "sd_array_search":
		c.put("colsSDArraySearch", trimmedList(value))
	case key == "totalizadorType":
		c.put("totalizadorEnabled", true)
		c.put(key, value)
	default:
		c.put(key, typedValue(value))
	}
}

// columnOptionKey is the config key of an option; the name itself when it has
// no short name.
func columnOptionKey(name string) string {
	for _, o := range columnOptions {
		if o.name == name {
			return o.key
		}
	}
	return name
}

func knowsColumnOption(name string) bool {
	return columnOptionKey(name) != name || slices.Contains(columnStructured, name) || strings.HasPrefix(name, "cols") || strings.HasPrefix(name, "totalizador")
}

// parseOptions reads value:Label,value.
func parseOptions(text string) []option {
	var out []option
	for entry := range strings.SplitSeq(text, ",") {
		entry = strings.TrimSpace(entry)
		value, label, _ := strings.Cut(entry, ":")
		value, label = strings.TrimSpace(value), strings.TrimSpace(label)
		if value == "" || label == "" {
			value, label = entry, fieldLabel(entry)
		}
		if entry != "" {
			out = append(out, option{label, value})
		}
	}
	return out
}

// badgeOptions are the options of a select that has only badges.
func badgeOptions(badges []any) []option {
	var out []option
	for _, badge := range badges {
		if value := textAt(badge, "value"); value != "" {
			label := strings.TrimSpace(textAt(badge, "label"))
			if label == "" {
				label = fieldLabel(value)
			}
			out = append(out, option{label, value})
		}
	}
	return out
}

// storedOptions are colsSelect and colsSelectOrder: jsonb sorts the keys of an
// object, so the order of two or more goes beside it.
func storedOptions(options []option) (map[string]any, []any) {
	var labels ordered
	for _, o := range options {
		labels.set(o.label, o.value)
	}
	var order []any
	for _, label := range labels.keys {
		order = append(order, labels.values[label])
	}
	if len(order) < 2 {
		order = nil
	}
	return merged(labels.values, nil), order
}

// parseBadges reads value|color|label,value|color.
func parseBadges(text string) []any {
	out := []any{}
	for badge := range strings.SplitSeq(text, ",") {
		if parts := strings.SplitN(badge, "|", 3); len(parts) > 1 {
			label := titleCase(parts[0])
			if len(parts) == 3 {
				label = parts[2]
			}
			out = append(out, object{"value": parts[0], "color": parts[1], "label": label})
		}
	}
	return out
}

func levenshtein(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := range len(a) {
		diagonal := row[0]
		row[0] = i + 1
		for j := range len(b) {
			cost := diagonal
			if a[i] != b[j] {
				cost++
			}
			diagonal = row[j+1]
			row[j+1] = min(row[j+1]+1, row[j]+1, cost)
		}
	}
	return row[len(b)]
}

// suggestOption is the option someone meant by an unknown one: min_width= for
// min_widht. It is empty when none is close.
func suggestOption(name string) string {
	if slices.Contains(columnModifiers, name) {
		return ":" + name
	}
	needles := slices.Compact([]string{strings.ToLower(name), snake(name)})
	shared := func(a, b string) (n int) {
		for n < min(len(a), len(b)) && a[n] == b[n] {
			n++
		}
		return n
	}
	var names []string
	for _, o := range columnOptions {
		names = append(names, o.name)
	}
	best, score, gap := "", 3, math.MaxInt
	for _, candidate := range slices.Concat(names, columnStructured, columnModifiers) {
		for _, needle := range needles {
			s := levenshtein(needle, candidate)
			if len(needle) >= 4 && (strings.Contains(candidate, needle) || strings.Contains(needle, candidate)) {
				s = 0
			} else if shared(needle, candidate) >= 4 {
				s = 1
			}
			if g := max(len(candidate), len(needle)) - min(len(candidate), len(needle)); s < score || s == score && g < gap {
				best, score, gap = candidate, s, g
			}
		}
	}
	switch {
	case best == "":
		return ""
	case slices.Contains(columnModifiers, best):
		return ":" + best
	}
	return best + "="
}

// closestColumnKey is the key someone meant by one that nothing reads; empty
// when none is close.
func closestColumnKey(key string) string {
	best, distance := "", 4
	for _, known := range columnKeys {
		if d := levenshtein(strings.ToLower(key), strings.ToLower(known)); d < distance {
			best, distance = known, d
		}
	}
	return best
}

// parseAction reads name:type:value[:key=value...]. The value may have colons.
func parseAction(definition string) (map[string]any, error) {
	parts := strings.Split(definition, ":")
	if len(parts) < 3 {
		return nil, errors.New("Action syntax requires at least: name:type:value")
	}
	options := parts[2:]
	end := slices.IndexFunc(options, optionName.MatchString)
	if end < 0 {
		end = len(options)
	}
	action := object{
		"colsNomeLogico": parts[0], "colsTipo": "action", "actionType": parts[1], "actionValue": strings.Join(options[:end], ":"),
		"actionIcon": "", "actionColor": "primary", "actionPermission": "",
	}
	for _, part := range options[end:] {
		if name, value, ok := strings.Cut(part, "="); ok {
			action["action"+studly(name)] = value
		}
	}
	return action, nil
}

// actionColumn is an action as the listing reads it: a column of type action.
func actionColumn(action map[string]any) map[string]any {
	column := object{"actionType": "link", "actionValue": "", "actionIcon": "bx bx-link", "actionColor": "primary", "actionPermission": ""}
	for key, value := range action {
		if key != "actionName" && key != "actionLabel" && value != nil && value != "" {
			column[key] = value
		}
	}
	label := orElse(action["colsNomeLogico"], orElse(action["actionLabel"], action["actionName"]))
	return merged(column, object{
		"colsNomeLogico": scalarText(label), "colsNomeFisico": "id", "colsTipo": "action", "colsGravar": false, "colsRequired": false, "colsIsFilterable": false,
	})
}

func parseFilter(definition string) map[string]any {
	parts := definitionParts(definition)
	field, kind := parts[0], "text"
	if parts = parts[1:]; len(parts) > 0 {
		kind, parts = parts[0], parts[1:]
	}
	raw := object{"field": field, "label": titleCase(strings.ReplaceAll(field, "_", " ")), "colsFilterType": kind, "defaultOperator": "="}
	var order []any
	for _, part := range parts {
		if name, value, ok := strings.Cut(part, "="); ok && name == "options" {
			raw["colsSelect"], order = storedOptions(parseOptions(value))
		} else if ok {
			raw[name] = value
		}
	}
	rule := filterRule(raw)
	if rule == nil {
		return raw
	}
	if order != nil {
		rule["colsSelectOrder"] = order
	}
	return rule
}

// strayFilterParts are the parts of a --filter that parseFilter cannot use.
func strayFilterParts(definition string) []string {
	var out []string
	open := false
	for i, part := range strings.Split(definition, ":") {
		if i < 2 {
			continue
		}
		if strings.Contains(part, "=") {
			open = optionName.MatchString(part)
		}
		if !open {
			out = append(out, part)
		}
	}
	return out
}

// filterRule is a custom filter with the names the panel and the engine read;
// nil without a field.
func filterRule(filter map[string]any) map[string]any {
	field := firstTruthy(filter, "field", "colsFilterField", "colsNomeFisico")
	if field == "" {
		return nil
	}
	or := func(fallback string, keys ...string) string {
		if text := firstTruthy(filter, keys...); text != "" {
			return text
		}
		return fallback
	}
	kind, operator := or("text", "type", "colsFilterType"), or("=", "operator", "defaultOperator", "colsFilterOperator", "colsOperator")
	relation := or("", "colRelation", "field_relation")
	rule := object{
		"field": field, "label": or(ucfirst(strings.ReplaceAll(field, "_", " ")), "label", "colsFilterLabel", "colsNomeLogico"),
		"type": kind, "colsFilterType": kind, "operator": operator, "defaultOperator": operator, "whereHas": or("", "whereHas"),
		"colRelation": relation, "field_relation": relation, "aggregate": or("", "aggregate"), "logic": or("AND", "logic"),
	}
	for _, key := range []string{"colsSelect", "options"} {
		if v := filter[key]; v != nil && v != "" {
			rule[key] = v
		}
	}
	return rule
}

// styleRule is a row style with the names of today; nil when it can never
// apply.
func styleRule(rule map[string]any) map[string]any {
	field, style := firstTruthy(rule, "field", "colsNomeFisico", "styleField"), firstTruthy(rule, "style", "colsCss")
	condition := "=="
	if v, ok := firstPresent(rule, "condition", "colsOperator"); ok {
		condition = conditionNamed(scalarText(v))
	}
	if field == "" || style == "" || !slices.Contains(configConditions, condition) {
		return nil
	}
	value, _ := firstPresent(rule, "value", "colsValue")
	return object{"field": field, "condition": condition, "value": value, "style": style}
}

// parseStyle reads field:condition:value:css; with :style= before the css, the
// value may have colons.
func parseStyle(definition string) (map[string]any, error) {
	head, css, marked := strings.Cut(definition, ":style=")
	parts := strings.SplitN(head, ":", 3)
	if !marked {
		if parts = strings.SplitN(definition, ":", 4); len(parts) < 4 {
			return nil, errors.New("Style syntax requires: field:condition:value:style")
		}
		css = parts[3]
	} else if len(parts) < 3 {
		return nil, errors.New("Style syntax requires: field:condition:value:style=<css>")
	}
	rule := styleRule(object{"field": parts[0], "condition": parts[1], "value": parts[2], "style": css})
	if rule == nil {
		return nil, fmt.Errorf("Invalid style condition: %s. Valid conditions: %s", parts[1], strings.Join(configConditions, ", "))
	}
	return rule, nil
}

func parseJoin(definition string) (map[string]any, error) {
	parts := definitionParts(definition, "distinct")
	if len(parts) < 3 {
		return nil, errors.New("JOIN syntax requires at least: type:table:first=second")
	}
	join := object{"type": parts[0], "table": parts[1], "first": "", "second": "", "distinct": false, "select": []any{}}
	for _, part := range parts[2:] {
		name, value, ok := strings.Cut(part, "=")
		switch {
		case part == "distinct":
			join["distinct"] = true
		case ok && name == "distinct":
			join["distinct"] = oneOf(strings.ToLower(value), []string{"1", "true", "yes"}) != ""
		case ok && name == "select":
			join["select"] = parseJoinSelect(value)
		case optionName.MatchString(part):
			return nil, fmt.Errorf("JOIN option \"%s\" is not supported (only the ON pair, distinct and select=). A JOIN has no WHERE of its own: filter the screen instead.", name)
		case ok && join["first"] == "":
			join["first"], join["second"] = name, value
		}
	}
	return join, nil
}

// parseJoinSelect reads "table.column as alias", table.column:alias, or
// table.column, separated by commas.
func parseJoinSelect(text string) []any {
	out := []any{}
	for item := range strings.SplitSeq(text, ",") {
		if item = strings.TrimSpace(item); item == "" {
			continue
		}
		column, alias, _ := strings.Cut(item, ":")
		if i := strings.Index(strings.ToLower(item), " as "); i >= 0 {
			column, alias = item[:i], item[i+4:]
		}
		column, alias = strings.TrimSpace(column), strings.TrimSpace(alias)
		if alias == "" {
			alias = column[strings.LastIndex(column, ".")+1:]
		}
		out = append(out, object{"column": column, "alias": alias})
	}
	return out
}

// settingPath is where a --set writes; empty for a setting that nothing reads.
func settingPath(name string) string {
	if slices.Contains(unreadSettings, name) {
		return ""
	}
	for _, alias := range settingAliases {
		if alias.name == name {
			return alias.path
		}
	}
	return name
}

// settingValue is what a --set writes at a path.
func settingValue(path, text string) any {
	if path != "exportConfig.formats" {
		return typedOrNull(text)
	}
	return slices.DeleteFunc(trimmedList(text), func(v any) bool { return v == "" })
}

// setAt writes a value at a path such as uiPreferences.perPage, and creates the
// objects on the way.
func setAt(config map[string]any, path string, value any) {
	keys := strings.Split(path, ".")
	for _, key := range keys[:len(keys)-1] {
		next := asMap(config[key])
		if next == nil {
			next = object{}
			config[key] = next
		}
		config = next
	}
	config[keys[len(keys)-1]] = value
}
