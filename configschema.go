package ptah

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Whoever writes a config goes through saveConfig, so the editor and the
// commands refuse the same mistakes with the same words.

var (
	configKinds = []string{
		"text", "textarea", "richtext", "repeater", "number", "date", "datetime", "select", "searchdropdown", "manytomany", "boolean", "file", "image", "color", "time",
		"datetime-local", "range", "email", "url", "tel", "password",
	}
	configRenderers = []string{
		"text", "badge", "pill", "boolean", "money", "date", "datetime", "link", "image", "truncate", "number", "filesize", "duration",
		"code", "color", "progress", "rating", "qrcode",
	}
	configActions    = []string{"link", "livewire", "javascript"}
	configConditions = []string{"==", "!=", ">", "<", ">=", "<=", "*"}
	configJoins      = []string{"inner", "left", "right"}
	configFormats    = []string{"excel", "pdf"}
)

// configError is a config that was refused.
type configError struct {
	message string
	// path is where the mistake is, such as $.cols[2].colsTipo.
	path string
	// The rest is what the commands show around the message.
	section, field, actual, expected, suggestion string
	options                                      []string
}

func (e *configError) Error() string { return e.message }

func invalidOption(section, path, field string, actual any, valid []string, what string) *configError {
	return &configError{
		message: fmt.Sprintf("Invalid %s \"%s\" for field \"%s\". Valid types: %s", what, messageText(actual), field, strings.Join(valid, ", ")),
		path:    path, section: section, field: field, actual: messageText(actual), options: valid,
	}
}

func missingField(section, path, field string) *configError {
	return &configError{message: fmt.Sprintf("Required field \"%s\" is missing in section \"%s\"", field, section), path: path, section: section, field: field}
}

func missingDependency(path, field, dependency string) *configError {
	return &configError{
		message: fmt.Sprintf("Field \"%s\" requires \"%s\" to be configured", field, dependency), path: path, section: "cols", field: field,
		suggestion: fmt.Sprintf("Configure '%s' before using '%s'", dependency, field),
	}
}

func invalidType(section, path, field string, actual any, expected, suggestion string) *configError {
	return &configError{
		message: fmt.Sprintf("Field \"%s\" has invalid type %s, expected %s", field, phpType(actual), expected),
		path:    path, section: section, field: field, actual: messageText(actual), expected: expected, suggestion: suggestion,
	}
}

func phpType(v any) string {
	switch v.(type) {
	case nil:
		return "NULL"
	case bool:
		return "boolean"
	case int64:
		return "integer"
	case float64:
		return "double"
	case string:
		return "string"
	}
	return "array"
}

func messageText(v any) string {
	switch v.(type) {
	case []any, map[string]any:
		return "Array"
	case bool, nil:
		return phpString(v)
	}
	return scalarText(v)
}

// itemsOf are the items of a list, or the values of an object.
func itemsOf(v any) []any {
	if list := asList(v); list != nil {
		return list
	}
	var out []any
	m := asMap(v)
	for _, key := range storedKeys(m) {
		out = append(out, m[key])
	}
	return out
}

func isCollection(v any) bool { return asList(v) != nil || asMap(v) != nil }

func among(v any, valid []string) bool {
	text, ok := v.(string)
	return ok && slices.Contains(valid, text)
}

// checkConfig returns the first mistake of a config, or nil. hasTable reports
// the tables of the database.
func checkConfig(config map[string]any, hasTable func(name string) (bool, error)) (*configError, error) {
	for i, item := range itemsOf(config["cols"]) {
		c := asMap(item)
		if c == nil {
			continue
		}
		problem := checkColumn(c, fmt.Sprintf("$.cols[%d]", i))
		if c["colsTipo"] == "action" {
			if problem = checkAction(c, ""); problem != nil {
				problem.path = fmt.Sprintf("$.cols[%d]", i)
			}
		}
		if problem != nil {
			return problem, nil
		}
	}
	for i, item := range itemsOf(config["actions"]) {
		if a := asMap(item); a != nil {
			if problem := checkAction(a, fmt.Sprintf("$.actions[%d]", i)); problem != nil {
				return problem, nil
			}
		}
	}
	for i, item := range itemsOf(config["customFilters"]) {
		if firstTruthy(asMap(item), "field", "colsFilterField", "colsNomeFisico") == "" {
			return missingField("customFilters", fmt.Sprintf("$.customFilters[%d].field", i), "field"), nil
		}
	}
	for i, item := range itemsOf(config["styles"]) {
		rule := asMap(item)
		if styleRule(rule) == nil {
			field, _ := firstPresent(rule, "field", "colsNomeFisico")
			given, _ := firstPresent(rule, "condition", "colsOperator")
			return invalidOption("styles", fmt.Sprintf("$.styles[%d]", i), scalarText(field), given, configConditions, "style condition"), nil
		}
	}
	if problem, err := checkJoinList(itemsOf(config["joins"]), hasTable); problem != nil || err != nil {
		return problem, err
	}
	if problem := cmp.Or(checkTabs(config["tabs"]), checkCharts(config["charts"])); problem != nil {
		return problem, nil
	}
	if general := asMap(config["general"]); general != nil {
		if problem := checkGeneral(general); problem != nil {
			return problem, nil
		}
	}
	return checkExport(asMap(config["exportConfig"])), nil
}

func checkAction(a map[string]any, path string) *configError {
	if phpEmpty(a["colsNomeLogico"]) {
		return missingField("actions", path+".colsNomeLogico", "colsNomeLogico")
	}
	if kind := a["actionType"]; kind != nil && !among(kind, configActions) {
		return invalidOption("actions", path+".actionType", textAt(a, "colsNomeLogico"), kind, configActions, "column type")
	}
	return nil
}

func checkColumn(c map[string]any, path string) *configError {
	if phpEmpty(c["colsNomeFisico"]) {
		return missingField("cols", path+".colsNomeFisico", "colsNomeFisico")
	}
	field := textAt(c, "colsNomeFisico")
	if kind := c["colsTipo"]; kind != nil && kind != "" {
		switch {
		case !among(kind, configKinds) && !isPluginKind(textAt(c, "colsTipo")):
			return invalidOption("cols", path+".colsTipo", field, kind, configKinds, "column type")
		case kind == "select" && phpEmpty(c["colsSelect"]):
			return missingDependency(path+".colsSelect", field, "colsSelect")
		case kind == "repeater":
			switch fields, problem := parseRepeater(c["colsRepeater"]); {
			case problem != "":
				return &configError{message: fmt.Sprintf("The list \"%s\" has a mistake: %s", field, problem), path: path + ".colsRepeater", section: "cols", field: field}
			case len(fields) == 0:
				return missingDependency(path+".colsRepeater", field, "colsRepeater")
			}
		case kind == "manytomany":
			if missing, ok := isLinksColumn(c); !ok {
				return missingDependency(path+"."+missing, field, missing)
			}
		case kind == "searchdropdown" && phpEmpty(c["colsSDModel"]) && phpEmpty(c["colsSDService"]):
			return missingDependency(path, field, "colsSDModel or colsSDService")
		}
	}
	if renderer := c["colsRenderer"]; renderer != nil && renderer != "" {
		if !among(renderer, configRenderers) {
			return invalidOption("cols", path+".colsRenderer", field, renderer, configRenderers, "renderer")
		}
		if (renderer == "badge" || renderer == "pill") && phpEmpty(c["colsRendererBadges"]) {
			return &configError{
				message: fmt.Sprintf("Renderer \"%s\" requires configuration field \"colsRendererBadges\"", renderer), path: path + ".colsRendererBadges",
				section: "cols", field: "renderer", actual: scalarText(renderer), suggestion: "Add 'colsRendererBadges' to column configuration",
			}
		}
	}
	if mask := c["colsMask"]; mask != nil {
		if _, ok := mask.(string); !ok {
			return invalidType("cols", path+".colsMask", "colsMask", mask, "string", `Use a single mask value like "money" or "cpf", not an array`)
		}
	}
	return nil
}

func checkJoinList(joins []any, hasTable func(name string) (bool, error)) (*configError, error) {
	var used []string
	for i, item := range joins {
		path := fmt.Sprintf("$.joins[%d]", i)
		j := asMap(item)
		given := func(keys ...string) any {
			for _, key := range keys {
				if j[key] != nil {
					return j[key]
				}
			}
			return nil
		}
		_, current := j["table"]
		name, kind := given("table", "colsTable"), given("type", "colsTipo")
		required := []string{"first", "second"}
		if phpEmpty(name) {
			return missingField("joins", path+".table", "table"), nil
		}
		if _, legacy := j["colsTable"]; legacy && !current {
			required = nil
		}
		for _, key := range required {
			if phpEmpty(j[key]) {
				return missingField("joins", path+"."+key, key), nil
			}
		}
		if kind != nil && !slices.Contains(configJoins, strings.ToLower(messageText(kind))) {
			return invalidOption("joins", path+".type", "JOIN", kind, configJoins, "column type"), nil
		}
		table := scalarText(name)
		if slices.Contains(used, table) {
			return &configError{
				message: fmt.Sprintf("Duplicate configuration for \"table\" with value \"%s\"", table), path: path + ".table",
				section: "joins", field: "table", actual: table, suggestion: fmt.Sprintf("Table '%s' is already used in another JOIN", table),
			}, nil
		}
		used = append(used, table)
		if exists, err := hasTable(table); err != nil {
			return nil, err
		} else if !exists {
			return &configError{
				message: fmt.Sprintf("Invalid JOIN configuration for table \"%s\": Table does not exist in database", table), path: path + ".table",
				section: "joins", field: "joins", actual: table,
			}, nil
		}
	}
	return nil, nil
}

func checkGeneral(settings map[string]any) *configError {
	for _, x := range []struct {
		key                  string
		least                int64
		expected, suggestion string
	}{
		{"itemsPerPage", 1, "positive integer", "Use a value between 5 and 100"},
		{"cacheTime", 0, "non-negative integer", "Use seconds (e.g., 300 for 5 minutes)"},
	} {
		if n, ok := intOf(settings[x.key]); settings[x.key] != nil && (!ok || n < x.least) {
			return invalidType("general", "", x.key, settings[x.key], x.expected, x.suggestion)
		}
	}
	for _, key := range []string{"cacheEnabled", "paginationEnabled", "exportEnabled", "broadcastEnabled"} {
		if v := settings[key]; v != nil && !isBool(v) {
			return invalidType("general", "", key, v, "boolean", "")
		}
	}
	return nil
}

func checkExport(export map[string]any) *configError {
	if v := export["enabled"]; v != nil && !isBool(v) {
		return invalidType("exportConfig", "", "enabled", v, "boolean", "")
	}
	if n, ok := intOf(export["maxRows"]); export["maxRows"] != nil && (!ok || n <= 0) {
		return invalidType("exportConfig", "", "maxRows", export["maxRows"], "positive integer", "Use a positive integer, e.g. 5000")
	}
	if formats := export["formats"]; formats != nil {
		if !isCollection(formats) {
			return invalidType("exportConfig", "", "formats", formats, "array", "")
		}
		for _, format := range itemsOf(formats) {
			if !among(format, configFormats) {
				return invalidOption("exportConfig", "", "formats", format, configFormats, "column type")
			}
		}
	}
	if async := export["asyncExport"]; async != nil {
		if !isCollection(async) {
			return invalidType("exportConfig", "", "asyncExport", async, "array", "")
		}
		for _, flag := range []string{"enabled", "excel", "pdf"} {
			if v := asMap(async)[flag]; v != nil && !isBool(v) {
				return invalidType("exportConfig", "", "asyncExport."+flag, v, "boolean", "")
			}
		}
	}
	return nil
}

// saveConfig checks a config and writes it for a table and a route. The
// *configError says why it was refused.
func saveConfig(ctx context.Context, table, route string, config map[string]any) error {
	c := newCatalog("", nil)
	problem, err := checkConfig(config, func(name string) (bool, error) { return c.hasTable(ctx, name) })
	if err != nil {
		return failed("checking a config", err)
	}
	if problem != nil {
		return problem
	}
	return writeConfig(ctx, table, route, config)
}

// writeConfig writes a config that was already checked.
func writeConfig(ctx context.Context, table, route string, config map[string]any) error {
	keepOptionOrder(config)
	_, err := execute(ctx, frag(`insert into crud_configs (model, route, config, created_at, updated_at)
		values (?, ?, ?::jsonb, current_timestamp, current_timestamp)
		on conflict (model, route) do update set config = excluded.config, updated_at = excluded.updated_at`, table, route, string(encodeJSON(config))))
	if err != nil {
		return failed("saving the config of "+strconv.Quote(table), err)
	}
	forgetConfigs(ctx)
	return nil
}

// rewriteConfig changes a config that is stored already.
func rewriteConfig(ctx context.Context, id int64, config map[string]any) error {
	keepOptionOrder(config)
	_, err := execute(ctx, frag("update crud_configs set config = ?::jsonb, updated_at = current_timestamp where id = ?", string(encodeJSON(config)), id))
	if err != nil {
		return failed("rewriting a config", err)
	}
	forgetConfigs(ctx)
	return nil
}

// keepOptionOrder writes the order of the options of each select beside them:
// jsonb sorts the keys of an object.
func keepOptionOrder(config map[string]any) {
	for _, section := range []string{"cols", "customFilters"} {
		for _, item := range asList(config[section]) {
			entry := asMap(item)
			options := asMap(entry["colsSelect"])
			if len(options) < 2 || entry["colsSelectOrder"] != nil {
				continue
			}
			order := []any{}
			for _, o := range selectOptions(options, optionOrder(entry)) {
				order = append(order, o.value)
			}
			entry["colsSelectOrder"] = order
		}
	}
}

// storedConfig is a row of crud_configs.
type storedConfig struct {
	id           int64
	table, route string
	config       map[string]any
}

// label names the config in the output of the commands.
func (s *storedConfig) label() string {
	if s.route == "" {
		return s.table
	}
	return s.table + " @" + s.route
}

func storedConfigs(ctx context.Context) ([]storedConfig, error) {
	rows, err := selectRecords(ctx, frag("select id, model, route, config from crud_configs order by model, route"))
	if err != nil {
		return nil, failed("reading the configs", err)
	}
	out := make([]storedConfig, len(rows))
	for i, row := range rows {
		id, _ := intOf(row["id"])
		out[i] = storedConfig{id: id, table: textAt(row, "model"), route: textAt(row, "route"), config: asMap(row["config"])}
	}
	return out, nil
}

// tableOfModel is order_items for OrderItem or App\Models\OrderItem.
func tableOfModel(model string) string { return plural(snake(shortClass(model))) }

func shortClass(name string) string {
	name = strings.Trim(strings.TrimSpace(name), `\/`)
	return name[strings.LastIndexAny(name, `\/`)+1:]
}

// resolveTable finds the table someone means by the key of a screen, a table,
// or the model of a config of ptah PHP; empty when there is none.
func (p *Ptah) resolveTable(ctx context.Context, c *catalog, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", nil
	}
	if s := p.screens.find(name); s != nil {
		return s.table, nil
	}
	if exists, err := c.hasTable(ctx, name); err != nil || exists {
		return name, err
	}
	stored, err := storedConfigs(ctx)
	if err != nil {
		return "", err
	}
	var candidates []string
	for _, s := range stored {
		if crud := textAt(s.config, "crud"); crud != "" && shortClass(crud) == shortClass(name) {
			candidates = append(candidates, s.table)
		}
	}
	for _, table := range append(candidates, tableOfModel(name)) {
		if exists, err := c.hasTable(ctx, table); err != nil || exists {
			return table, err
		}
	}
	return "", nil
}
