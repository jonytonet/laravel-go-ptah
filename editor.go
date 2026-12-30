package ptah

import (
	"maps"
	"slices"
	"strings"
)

// The visual editor of a config keeps no state between requests: the client
// holds the document and sends it with every click. A request reads the stored
// config, puts the document over it, runs one action, and answers the new
// document.

// editorLists are the lists of a document, and where the config has them.
var editorLists = []string{"columns", "customFilters", "conditionStyles", "joins", "notificationRules"}

// editorSettings are the single settings of a document and their defaults. The
// type of a default is the type of the setting.
var editorSettings = []struct {
	name  string
	value any
}{
	{"displayName", ""}, {"displayNameSingular", ""}, {"displayNameGender", "m"}, {"configLinkLinha", ""}, {"urlFiltersTitle", ""}, {"tabsText", ""}, {"chartsText", ""},
	{"tableClass", ""}, {"theadClass", ""}, {"uiCompactMode", false}, {"uiStickyHeader", true}, {"uiCopyCell", true},
	{"groupBy", ""}, {"groupBreak", ""}, {"groupBreakPeriod", ""}, {"detailModel", ""}, {"detailForeignKey", ""}, {"detailTitle", ""},
	{"cacheEnabled", true}, {"cacheTtl", int64(300)},
	{"exportAsyncThreshold", int64(1000)}, {"exportMaxRows", int64(10000)}, {"exportOrientation", "landscape"},
	{"broadcastEnabled", false}, {"broadcastChannel", ""}, {"broadcastEvent", ""}, {"broadcastType", "public"}, {"broadcastPerCompany", false},
	{"featureImport", false}, {"featureImportMode", "create"}, {"featureImportKey", ""}, {"featureFormDraft", false}, {"featureConflictCheck", true}, {"featureCompare", false},
	{"featureHistory", true}, {"featureAttachments", true}, {"kanbanField", ""}, {"calendarStart", ""}, {"calendarEnd", ""},
	{"permissionCreate", ""}, {"permissionEdit", ""}, {"permissionDelete", ""}, {"permissionExport", ""}, {"permissionRestore", ""},
	{"permissionIdentifier", ""}, {"showCreateButton", true}, {"showEditButton", true}, {"showDeleteButton", true}, {"showTrashButton", true},
	{"hookBeforeCreate", ""}, {"hookAfterCreate", ""}, {"hookBeforeUpdate", ""}, {"hookAfterUpdate", ""}, {"hookBeforeDelete", ""}, {"hookAfterDelete", ""},
}

var breakPeriods = []string{"day", "month", "year"}

type editor struct {
	// entity is the name of the model in the config, or of the table.
	entity   string
	lists    map[string][]any
	settings map[string]any
	// form and editing are the open form of the section an action belongs to;
	// editing is the index it changes, or -1.
	form    map[string]any
	editing int64
	// draftDefault is Config.FormDraft, conflictDefault Config.ConflictCheck, and
	// compareDefault Config.Compare;
	// hasID is false for a table without id.
	draftDefault, conflictDefault, compareDefault, hasID bool
	// yes and no are the texts of a new boolean column.
	yes, no string
	// joinProblem is the table addJoin refused, for having it already.
	joinProblem string
}

// orElse is value unless it is nil: ?? in PHP.
func orElse(value, fallback any) any {
	if value == nil {
		return fallback
	}
	return value
}

// orNull is text ?: null.
func orNull(text string) any {
	if phpEmpty(text) {
		return nil
	}
	return text
}

// plainText is the text of a scalar; false and collections are empty.
func plainText(m map[string]any, key string) string {
	if on, ok := m[key].(bool); ok && !on {
		return ""
	}
	return scalarText(m[key])
}

// intValue is (int) $value.
func intValue(v any) int64 {
	if n, ok := intOf(v); ok {
		return n
	}
	return int64(floatOf(v))
}

// merged is array_merge.
func merged(a, b map[string]any) map[string]any {
	out := object{}
	maps.Copy(out, a)
	maps.Copy(out, b)
	return out
}

func oneOf(text string, valid []string) string {
	if slices.Contains(valid, text) {
		return text
	}
	return ""
}

// newEditor opens the stored config, which is nil for a new screen.
func newEditor(table string, stored map[string]any, draftDefault, conflictDefault, compareDefault, hasID bool) *editor {
	ed := &editor{entity: modelOfTable(table), lists: map[string][]any{}, settings: object{}, editing: -1, draftDefault: draftDefault, conflictDefault: conflictDefault, compareDefault: compareDefault, hasID: hasID}
	for _, s := range editorSettings {
		ed.settings[s.name] = s.value
	}
	for _, name := range editorLists {
		ed.lists[name] = []any{}
	}
	if stored != nil {
		ed.load(stored)
	}
	return ed
}

// modelOfTable is OrderItem for order_items.
func modelOfTable(table string) string {
	var name strings.Builder
	for part := range strings.SplitSeq(singular(table), "_") {
		name.WriteString(ucfirst(part))
	}
	return name.String()
}

func (ed *editor) text(name string) string { return scalarText(ed.settings[name]) }

func (ed *editor) defaultIdentifier() string {
	return "page" + ed.entity[strings.LastIndexAny(ed.entity, `\/`)+1:]
}

func (ed *editor) load(cfg map[string]any) {
	if crud, ok := cfg["crud"].(string); ok && crud != "" {
		ed.entity = crud
	}

	totals := map[string]any{}
	for _, item := range itemsOf(at(cfg, "totalizadores", "columns")) {
		if !phpEmpty(at(item, "field")) {
			totals[textAt(item, "field")] = scalarText(orElse(at(item, "aggregate"), "sum"))
		}
	}
	for _, item := range itemsOf(cfg["cols"]) {
		c := maps.Clone(asMap(item))
		if c == nil {
			ed.lists["columns"] = append(ed.lists["columns"], item)
			continue
		}
		// The options are one text in the editor: label;value;;label;value.
		if isCollection(c["colsSelect"]) {
			var options []string
			for _, o := range selectOptions(c["colsSelect"], optionOrder(c)) {
				options = append(options, o.label+";"+o.value)
			}
			c["colsSelect"] = strings.Join(options, ";;")
		}
		for _, key := range []string{"colsSelectOrder", "totalizadorFormat", "totalizadorLabel"} {
			delete(c, key)
		}
		aggregate, on := totals[plainText(c, "colsNomeFisico")]
		c["totalizadorEnabled"], c["totalizadorType"] = on, orElse(aggregate, "sum")
		ed.lists["columns"] = append(ed.lists["columns"], c)
	}
	for name, stored := range map[string]any{
		"customFilters": cfg["customFilters"], "conditionStyles": cfg["contitionStyles"], "joins": cfg["joins"], "notificationRules": at(cfg, "notifications", "rules"),
	} {
		ed.lists[name] = append(ed.lists[name], itemsOf(stored)...)
	}

	// section reads one object of the config.
	section := func(name string) func(key string) any {
		values := asMap(cfg[name])
		return func(key string) any { return values[key] }
	}
	set := func(name string, value any) { ed.settings[name] = value }
	copyText := func(from map[string]any, names map[string]string) {
		for name, key := range names {
			set(name, plainText(from, key))
		}
	}
	copyText(cfg, map[string]string{
		"displayName": "displayName", "displayNameSingular": "displayNameSingular", "configLinkLinha": "configLinkLinha", "tableClass": "tableClass",
		"theadClass": "theadClass", "groupBy": "groupBy", "groupBreak": "groupBreak",
	})
	if plainText(cfg, "displayNameGender") == "f" {
		set("displayNameGender", "f")
	}
	title, _ := cfg["urlFiltersTitle"].(string)
	set("urlFiltersTitle", title)
	set("tabsText", tabsText(cfg["tabs"]))
	set("chartsText", chartsText(cfg["charts"]))
	set("groupBreakPeriod", oneOf(plainText(cfg, "groupBreakPeriod"), breakPeriods))

	imports := asMap(cfg["importConfig"])
	set("featureImport", !phpEmpty(imports["enabled"]))
	if plainText(imports, "mode") == "upsert" {
		set("featureImportMode", "upsert")
	}
	copyText(imports, map[string]string{"featureImportKey": "key"})
	set("featureHistory", !isBoolFalse(section("history")("enabled")))
	set("featureAttachments", !isBoolFalse(section("attachments")("enabled")))
	draft := section("formDraft")("enabled")
	set("featureFormDraft", draft == true || draft == nil && ed.draftDefault)
	conflicts := section("conflictCheck")("enabled")
	set("featureConflictCheck", conflicts != nil && !phpEmpty(conflicts) || conflicts == nil && ed.conflictDefault)
	compare := section("compare")("enabled")
	set("featureCompare", compare != nil && !phpEmpty(compare) || compare == nil && ed.compareDefault)
	copyText(asMap(cfg["kanbanConfig"]), map[string]string{"kanbanField": "field"})
	copyText(asMap(cfg["calendarConfig"]), map[string]string{"calendarStart": "start", "calendarEnd": "end"})

	cacheOf, export, ui := section("cacheStrategy"), section("exportConfig"), section("uiPreferences")
	set("cacheEnabled", !phpEmpty(orElse(cacheOf("enabled"), true)))
	set("cacheTtl", intValue(orElse(cacheOf("ttl"), int64(300))))
	set("exportAsyncThreshold", intValue(orElse(export("asyncThreshold"), int64(1000))))
	set("exportMaxRows", intValue(orElse(export("maxRows"), int64(10000))))
	set("exportOrientation", scalarText(orElse(export("orientation"), "landscape")))
	set("uiCompactMode", !phpEmpty(ui("compactMode")))
	set("uiStickyHeader", !phpEmpty(orElse(ui("stickyHeader"), true)))
	set("uiCopyCell", !phpEmpty(orElse(ui("copyCell"), true)))

	live := asMap(cfg["broadcast"])
	copyText(live, map[string]string{"broadcastChannel": "channel", "broadcastEvent": "event"})
	set("broadcastEnabled", !phpEmpty(live["enabled"]))
	set("broadcastPerCompany", !phpEmpty(live["perCompany"]))
	// Whoever turns it on now starts private; who already had it on keeps what
	// they had.
	set("broadcastType", "private")
	if !phpEmpty(live["enabled"]) {
		set("broadcastType", broadcastKind(live))
	}

	if details := itemsOf(cfg["masterDetail"]); len(details) > 0 {
		copyText(asMap(details[0]), map[string]string{"detailModel": "model", "detailForeignKey": "foreignKey", "detailTitle": "title"})
	}
	for _, name := range hookNames {
		declared := section("lifecycleHooks")(lowerFirst(name))
		if m := asMap(declared); m != nil {
			declared = orElse(m["handler"], m["code"])
		}
		text, _ := declared.(string)
		set("hook"+name, text)
	}

	permissions := asMap(cfg["permissions"])
	copyText(permissions, map[string]string{
		"permissionCreate": "create", "permissionEdit": "edit", "permissionDelete": "delete", "permissionExport": "export", "permissionRestore": "restore",
	})
	for _, name := range showButtons {
		set(name, !phpEmpty(orElse(permissions[name], true)))
	}
	set("permissionIdentifier", scalarText(orElse(orElse(permissions["permissionIdentifier"], permissions["identifier"]), ed.defaultIdentifier())))
}

var (
	hookNames   = []string{"BeforeCreate", "AfterCreate", "BeforeUpdate", "AfterUpdate", "BeforeDelete", "AfterDelete"}
	showButtons = []string{"showCreateButton", "showEditButton", "showDeleteButton", "showTrashButton"}
)

func lowerFirst(text string) string { return strings.ToLower(text[:1]) + text[1:] }

// document is what the client edits.
func (ed *editor) document() object {
	doc := object{"settings": ed.settings}
	for _, name := range editorLists {
		items := []any{}
		for _, item := range ed.lists[name] {
			// An empty object of PHP arrives as an empty list.
			if list, ok := item.([]any); ok && len(list) == 0 {
				item = object{}
			}
			items = append(items, item)
		}
		doc[name] = items
	}
	return doc
}

// apply puts a checked document over the state. A missing key keeps its value.
func (ed *editor) apply(document map[string]any) {
	for _, name := range editorLists {
		if items, ok := document[name].([]any); ok {
			ed.lists[name] = slices.Clone(items)
		}
	}
	settings := asMap(document["settings"])
	for _, s := range editorSettings {
		value, given := settings[s.name]
		if !given {
			continue
		}
		switch s.value.(type) {
		case bool:
			value = truthyFilter(value)
		case int64:
			value = intValue(value)
		default:
			value = scalarText(value)
		}
		ed.settings[s.name] = value
	}
}

func (ed *editor) hints() object {
	names := []any{}
	add := func(name string) {
		if !slices.Contains(names, any(name)) {
			names = append(names, name)
		}
	}
	idAllowed := ed.hasID
	for _, item := range ed.lists["columns"] {
		c := asMap(item)
		name := plainText(c, "colsNomeFisico")
		restricted := !phpEmpty(c["colsPermission"])
		if name == "id" && restricted {
			idAllowed = false
		}
		if name != "" && plainText(c, "colsTipo") != "action" && !restricted {
			add(name)
		}
	}
	if idAllowed {
		add("id")
	}
	return object{"placeholders": names, "traitMissing": false}
}

type editorAction struct {
	// argument is index, order, or empty.
	argument string
	// indexed is false for the sections that only add and remove.
	indexed bool
	run     func(ed *editor, index int64, order []any)
}

func (ed *editor) closeForm() { ed.form, ed.editing = object{}, -1 }

// item is the object at index in a list; nil when the index is out of range.
func (ed *editor) item(list string, index int64) map[string]any {
	if index < 0 || index >= int64(len(ed.lists[list])) {
		return nil
	}
	if m := asMap(ed.lists[list][index]); m != nil {
		return m
	}
	return object{}
}

func (ed *editor) remove(list string, index int64) {
	if index >= 0 && index < int64(len(ed.lists[list])) {
		ed.lists[list] = slices.Delete(ed.lists[list], int(index), int(index)+1)
	}
}

// store replaces the item being edited, or adds one.
func (ed *editor) store(list string, item map[string]any) {
	if ed.item(list, ed.editing) != nil {
		ed.lists[list][ed.editing] = item
	} else {
		ed.lists[list] = append(ed.lists[list], item)
	}
	ed.closeForm()
}

func editItem(list string) func(ed *editor, index int64, _ []any) {
	return func(ed *editor, index int64, _ []any) {
		if item := ed.item(list, index); item != nil {
			ed.form, ed.editing = maps.Clone(item), index
		}
	}
}

// removeItem closes the form when it was editing the removed item.
func removeItem(list string) func(ed *editor, index int64, _ []any) {
	return func(ed *editor, index int64, _ []any) {
		ed.remove(list, index)
		if ed.editing == index {
			ed.closeForm()
		}
	}
}

func addSimple(list string) func(ed *editor, _ int64, _ []any) {
	return func(ed *editor, _ int64, _ []any) {
		if !phpEmpty(ed.form["field"]) {
			ed.lists[list] = append(ed.lists[list], ed.form)
			ed.form = object{}
		}
	}
}

func cancel(ed *editor, _ int64, _ []any) { ed.closeForm() }

// editorActions are the buttons of the editor.
var editorActions = map[string]editorAction{
	"addField":  {"", true, func(ed *editor, _ int64, _ []any) { ed.addField() }},
	"editField": {"index", true, editItem("columns")},
	"updateField": {"", true, func(ed *editor, _ int64, _ []any) {
		if ed.item("columns", ed.editing) != nil {
			ed.store("columns", ed.resolveJoins(ed.form))
		}
	}},
	"cancelEditField": {"", true, cancel},
	"removeField":     {"index", true, func(ed *editor, index int64, _ []any) { ed.remove("columns", index) }},
	"moveFieldUp":     {"index", true, func(ed *editor, index int64, _ []any) { ed.swap(index-1, index) }},
	"moveFieldDown":   {"index", true, func(ed *editor, index int64, _ []any) { ed.swap(index, index+1) }},
	"reorderFields":   {"order", true, func(ed *editor, _ int64, order []any) { ed.reorder(order) }},

	"addAction": {"", true, func(ed *editor, _ int64, _ []any) { ed.addAction() }},
	"editAction": {"index", true, func(ed *editor, index int64, _ []any) {
		if plainText(ed.item("columns", index), "colsTipo") == "action" {
			editItem("columns")(ed, index, nil)
		}
	}},
	"cancelEditAction": {"", true, cancel},
	"removeAction":     {"index", true, removeItem("columns")},

	"addJoin": {"", true, func(ed *editor, _ int64, _ []any) { ed.addJoin() }},
	"editJoin": {"index", true, func(ed *editor, index int64, _ []any) {
		j := ed.item("joins", index)
		if j == nil {
			return
		}
		var lines []string
		for _, selected := range itemsOf(j["select"]) {
			lines = append(lines, plainText(asMap(selected), "column")+":"+plainText(asMap(selected), "alias"))
		}
		ed.editing = index
		ed.form = object{
			"type": orElse(j["type"], "left"), "table": orElse(j["table"], ""), "first": orElse(j["first"], ""), "second": orElse(j["second"], ""),
			"distinct": orElse(j["distinct"], false), "selectRaw": strings.Join(lines, "\n"),
		}
	}},
	"cancelEditJoin": {"", true, cancel},
	"removeJoin":     {"index", true, removeItem("joins")},

	"addNotificationRule":        {"", true, func(ed *editor, _ int64, _ []any) { ed.addRule() }},
	"editNotificationRule":       {"index", true, editItem("notificationRules")},
	"cancelEditNotificationRule": {"", true, cancel},
	"removeNotificationRule":     {"index", true, removeItem("notificationRules")},

	"addCustomFilter":      {"", false, addSimple("customFilters")},
	"removeCustomFilter":   {"index", false, func(ed *editor, index int64, _ []any) { ed.remove("customFilters", index) }},
	"addConditionStyle":    {"", false, addSimple("conditionStyles")},
	"removeConditionStyle": {"index", false, func(ed *editor, index int64, _ []any) { ed.remove("conditionStyles", index) }},
}

func (ed *editor) swap(a, b int64) {
	if list := ed.lists["columns"]; a >= 0 && b < int64(len(list)) {
		list[a], list[b] = list[b], list[a]
	}
}

func (ed *editor) addField() {
	if phpEmpty(ed.form["colsNomeFisico"]) {
		return
	}
	defaults := object{
		"colsTipo": "text", "colsGravar": true, "colsRequired": false, "colsAlign": "text-start", "colsIsFilterable": true, "colsFilterMultiple": false,
		"colsNomeLogico": ucfirst(plainText(ed.form, "colsNomeFisico")),
		"colsRenderer":   "", "colsRendererBadges": []any{}, "colsRendererCurrency": "BRL", "colsRendererCents": false, "colsRendererDecimals": int64(2),
		"colsRendererMaxChars": int64(50), "colsRendererLinkTemplate": "", "colsRendererLinkLabel": "", "colsRendererLinkNewTab": false,
		"colsRendererBoolTrue": ed.yes, "colsRendererBoolFalse": ed.no, "colsRendererImageWidth": int64(40),
		"colsMask": "", "colsMaskTransform": "", "colsRelacaoNested": "", "colsRelacaoLink": "", "colsRepeater": "", "colsPivotTable": "", "colsPivotForeign": "", "colsPivotRelated": "", "colsValidations": []any{}, "colsSDTipo": "model", "colsSDInitWithData": true,
		"colsCellStyle": "", "colsCellClass": "", "colsCellIcon": "", "colsMinWidth": "",
	}
	ed.lists["columns"] = append(ed.lists["columns"], ed.resolveJoins(merged(defaults, ed.form)))
	ed.form = object{}
}

// sameWord reports a table and a relation that are the same word, one of them
// in the plural.
func sameWord(table, relation string) bool {
	return table == relation+"s" || strings.TrimRight(table, "s") == relation || table == plural(relation) || singular(table) == relation
}

// resolveJoins fills colsSource of a column that comes from a join, and stops
// the form from writing it.
func (ed *editor) resolveJoins(field map[string]any) map[string]any {
	field = maps.Clone(field)
	joins := ed.lists["joins"]
	if len(joins) == 0 {
		return field
	}
	columnOf, aliasOf := map[string]string{}, map[string]string{}
	var tables []string
	for _, j := range joins {
		tables = append(tables, plainText(asMap(j), "table"))
		for _, item := range itemsOf(at(j, "select")) {
			alias, column := strings.TrimSpace(plainText(asMap(item), "alias")), strings.TrimSpace(plainText(asMap(item), "column"))
			if !phpEmpty(alias) && !phpEmpty(column) {
				columnOf[alias], aliasOf[column] = column, alias
			}
		}
	}
	from := func(source string) { field["colsSource"], field["colsGravar"] = source, false }

	// item.brand.name: the last relation names the table.
	source := plainText(field, "colsSource")
	if parts := strings.Split(source, "."); len(parts) > 2 {
		relation, column := parts[len(parts)-2], parts[len(parts)-1]
		if i := slices.IndexFunc(tables, func(t string) bool { return t == relation || sameWord(t, relation) }); i >= 0 {
			source = tables[i] + "." + column
			from(source)
			if alias, ok := aliasOf[source]; ok {
				field["colsNomeFisico"] = alias
			}
		}
	}
	// The name is an alias of a join.
	if column, ok := columnOf[plainText(field, "colsNomeFisico")]; ok {
		field["colsGravar"] = false
		if !strings.Contains(source, ".") {
			field["colsSource"] = column
		}
	}
	// brand.name is brands.name.
	if relation, column, dotted := strings.Cut(source, "."); dotted && !strings.Contains(column, ".") && !slices.Contains(tables, relation) {
		if i := slices.IndexFunc(tables, func(t string) bool { return sameWord(t, relation) }); i >= 0 {
			from(tables[i] + "." + column)
		}
	}
	return field
}

// reorder takes the new order. When it names only the columns, the actions
// stay where they are.
func (ed *editor) reorder(order []any) {
	fields := ed.lists["columns"]
	var moved []any
	seen := map[int64]bool{}
	for _, item := range order {
		i := intValue(item)
		seen[i] = true
		if i >= 0 && i < int64(len(fields)) {
			moved = append(moved, fields[i])
		}
	}
	if len(moved) == len(fields) {
		ed.lists["columns"] = moved
		return
	}
	isAction := func(item any) bool { return at(item, "colsTipo") == "action" }
	columns := 0
	for _, item := range fields {
		if !isAction(item) {
			columns++
		}
	}
	if len(moved) != columns || slices.ContainsFunc(moved, isAction) || len(seen) != len(order) {
		return
	}
	for i, item := range fields {
		if !isAction(item) {
			fields[i], moved = moved[0], moved[1:]
		}
	}
}

func (ed *editor) addAction() {
	if phpEmpty(ed.form["colsNomeLogico"]) {
		return
	}
	action := object{"actionType": "link", "actionValue": "", "actionIcon": "bx bx-link", "actionColor": "primary", "actionPermission": ""}
	for key, value := range ed.form {
		if value != nil && value != "" {
			action[key] = value
		}
	}
	ed.store("columns", merged(action, object{"colsNomeFisico": "id", "colsTipo": "action", "colsGravar": false, "colsRequired": false, "colsIsFilterable": false}))
}

func (ed *editor) addJoin() {
	trimmed := func(key string) string { return strings.TrimSpace(plainText(ed.form, key)) }
	table := trimmed("table")
	if phpEmpty(table) {
		return
	}
	if ed.editing < 0 && slices.ContainsFunc(ed.lists["joins"], func(j any) bool { return plainText(asMap(j), "table") == table }) {
		ed.joinProblem = table
		return
	}
	selected := []any{}
	for line := range strings.SplitSeq(plainText(ed.form, "selectRaw"), "\n") {
		column, alias, named := strings.Cut(strings.TrimSpace(line), ":")
		column, alias = strings.TrimSpace(column), strings.TrimSpace(alias)
		if !named {
			alias = strings.ReplaceAll(column, ".", "_")
		}
		if !phpEmpty(column) {
			selected = append(selected, object{"column": column, "alias": alias})
		}
	}
	ed.store("joins", object{
		"type": orElse(ed.form["type"], "left"), "table": table, "first": trimmed("first"), "second": trimmed("second"),
		"distinct": !phpEmpty(ed.form["distinct"]), "select": selected,
	})
}

func (ed *editor) addRule() {
	rule := object{
		"audience": orElse(ed.form["audience"], "user"), "type": orElse(ed.form["type"], "info"), "notifySelf": !phpEmpty(ed.form["notifySelf"]),
	}
	for _, key := range []string{"event", "title", "audienceValue", "body", "url", "category", "icon", "actionLabel"} {
		rule[key] = strings.TrimSpace(plainText(ed.form, key))
	}
	if !phpEmpty(rule["event"]) && !phpEmpty(rule["title"]) {
		ed.store("notificationRules", rule)
	}
}

// editedOptions reads label;value;;label;value.
func editedOptions(raw string) []option {
	var out []option
	for pair := range strings.SplitSeq(raw, ";;") {
		if label, value, ok := strings.Cut(pair, ";"); ok && label != "" {
			if i := slices.IndexFunc(out, func(o option) bool { return o.label == label }); i >= 0 {
				out[i].value = value
			} else {
				out = append(out, option{label, value})
			}
		}
	}
	return out
}

// preview is the form the document describes.
func (ed *editor) preview() object {
	labels := map[string]string{}
	for _, item := range ed.lists["columns"] {
		if name := at(item, "colsNomeFisico"); isScalar(name) {
			if _, known := labels[scalarText(name)]; !known {
				labels[scalarText(name)] = scalarText(orElse(at(item, "colsNomeLogico"), name))
			}
		}
	}
	fields := []any{}
	for _, item := range ed.lists["columns"] {
		c := asMap(item)
		if !ptahBool(c["colsGravar"]) || c["colsTipo"] == "action" {
			continue
		}
		var options []option
		switch x := c["colsSelect"].(type) {
		case string:
			if c["colsTipo"] == "select" {
				options = editedOptions(x)
			}
		case map[string]any:
			for _, label := range storedKeys(x) {
				options = append(options, option{label, scalarText(x[label])})
			}
		case []any:
			for _, value := range x {
				options = append(options, option{scalarText(value), scalarText(value)})
			}
		}
		listed := []any{}
		for _, o := range options {
			listed = append(listed, object{"label": o.label, "value": o.value})
		}
		field := plainText(c, "colsNomeFisico")
		var help, dependsOn, dependsOnLabel, placeholder any
		if isScalar(c["colsHelpText"]) {
			help = textAt(c, "colsHelpText")
		}
		if name := textAt(c, "colsSDDependsOn"); name != "" {
			dependsOn, dependsOnLabel = name, name
			if label, ok := labels[name]; ok {
				dependsOnLabel = label
			}
		}
		if text := textAt(c, "colsSDPlaceholder"); text != "" {
			placeholder = text
		}
		fields = append(fields, object{
			"field": field, "label": scalarText(orElse(c["colsNomeLogico"], field)), "type": scalarText(orElse(c["colsTipo"], "text")),
			"required": ptahBool(c["colsRequired"]), "help": help, "block": strings.TrimSpace(textAt(c, "colsFormBlock")), "computed": !phpEmpty(c["colsOnChange"]),
			"mask": textAt(c, "colsMask"), "options": listed, "dependsOn": dependsOn, "dependsOnLabel": dependsOnLabel, "placeholder": placeholder,
			"lazy": isBoolFalse(c["colsSDInitWithData"]),
		})
	}
	return object{"title": ed.text("displayName"), "fields": fields}
}

// build is what the editor saves. A key it does not know keeps its value.
func (ed *editor) build(existing map[string]any) map[string]any {
	out := merged(existing, nil)
	// over changes some keys of an object and keeps the others.
	over := func(name string, values object) { out[name] = merged(asMap(existing[name]), values) }
	on := func(name string) bool { return ed.settings[name] == true }

	for _, name := range []string{"displayName", "configLinkLinha", "tableClass", "theadClass", "displayNameGender"} {
		out[name] = ed.text(name)
	}
	if out["displayNameGender"] != "f" {
		out["displayNameGender"] = "m"
	}
	for _, name := range []string{"displayNameSingular", "urlFiltersTitle"} {
		out[name] = emptyAsNil(strings.TrimSpace(ed.text(name)))
	}
	// A text nobody touched keeps what is stored, whatever it cannot say of it.
	if text := strings.TrimSpace(ed.text("tabsText")); text != strings.TrimSpace(tabsText(existing["tabs"])) {
		out["tabs"] = parseTabs(text)
	}
	if text := strings.TrimSpace(ed.text("chartsText")); text != strings.TrimSpace(chartsText(existing["charts"])) {
		out["charts"] = parseCharts(text)
	}
	out["crud"] = orElse(existing["crud"], ed.entity)
	out["groupBy"], out["groupBreak"] = orNull(ed.text("groupBy")), orNull(ed.text("groupBreak"))
	out["groupBreakPeriod"] = orNull(oneOf(ed.text("groupBreakPeriod"), breakPeriods))

	mode := "create"
	if ed.text("featureImportMode") == "upsert" {
		mode = "upsert"
	}
	over("importConfig", object{"enabled": on("featureImport"), "mode": mode, "key": emptyAsNil(ed.text("featureImportKey"))})
	out["history"], out["attachments"] = object{"enabled": on("featureHistory")}, object{"enabled": on("featureAttachments")}
	draft := asMap(existing["formDraft"])
	if _, decided := draft["enabled"]; decided || on("featureFormDraft") != ed.draftDefault {
		over("formDraft", object{"enabled": on("featureFormDraft")})
	} else if len(draft) == 0 {
		out["formDraft"] = nil
	}
	out["conflictCheck"] = nil
	if _, decided := asMap(existing["conflictCheck"])["enabled"]; decided || on("featureConflictCheck") != ed.conflictDefault {
		out["conflictCheck"] = object{"enabled": on("featureConflictCheck")}
	}
	out["compare"] = nil
	if _, decided := asMap(existing["compare"])["enabled"]; decided || on("featureCompare") != ed.compareDefault {
		out["compare"] = object{"enabled": on("featureCompare")}
	}
	out["kanbanConfig"], out["calendarConfig"] = nil, nil
	if field := ed.text("kanbanField"); field != "" {
		over("kanbanConfig", object{"field": field})
	}
	if start := ed.text("calendarStart"); start != "" {
		over("calendarConfig", object{"start": start, "end": emptyAsNil(ed.text("calendarEnd"))})
	}

	out["cols"], out["totalizadores"] = ed.storedColumns(), ed.storedTotals(asMap(existing["totalizadores"]))
	out["customFilters"], out["contitionStyles"], out["joins"] = ed.lists["customFilters"], ed.lists["conditionStyles"], ed.lists["joins"]
	out["notifications"] = object{"rules": ed.lists["notificationRules"]}

	permissions := object{"permissionIdentifier": orElse(orNull(ed.text("permissionIdentifier")), ed.defaultIdentifier())}
	for _, action := range []string{"Create", "Edit", "Delete", "Export", "Restore"} {
		permissions[strings.ToLower(action)] = orNull(ed.text("permission" + action))
	}
	for _, name := range showButtons {
		permissions[name] = on(name)
	}
	over("permissions", permissions)
	delete(asMap(out["permissions"]), "identifier")

	out["cacheStrategy"] = object{"enabled": on("cacheEnabled"), "ttl": ed.settings["cacheTtl"], "tags": orElse(at(existing, "cacheStrategy", "tags"), []any{})}
	over("exportConfig", object{
		"enabled": true, "asyncThreshold": ed.settings["exportAsyncThreshold"], "maxRows": ed.settings["exportMaxRows"], "orientation": ed.text("exportOrientation"),
		"formats": []any{"excel", "pdf"}, "chunkSize": int64(500), "notificationChannel": "database",
		"asyncExport": merged(object{"enabled": false, "excel": true, "pdf": false}, asMap(at(existing, "exportConfig", "asyncExport"))),
	})
	over("uiPreferences", object{
		"compactMode": on("uiCompactMode"), "stickyHeader": on("uiStickyHeader"), "copyCell": on("uiCopyCell"),
		"highlightOnHover": orElse(at(existing, "uiPreferences", "highlightOnHover"), true),
	})
	kind := ed.text("broadcastType")
	if _, known := broadcastPrefixes[kind]; !known {
		kind = "public"
	}
	out["broadcast"] = object{
		"enabled": on("broadcastEnabled"), "channel": orNull(ed.text("broadcastChannel")), "event": orNull(ed.text("broadcastEvent")), "type": kind,
		"perCompany": on("broadcastPerCompany"),
	}

	out["masterDetail"] = nil
	if model, key := ed.text("detailModel"), ed.text("detailForeignKey"); !phpEmpty(model) && !phpEmpty(key) {
		details := []any{object{"model": model, "foreignKey": key, "title": orNull(ed.text("detailTitle"))}}
		// The editor shows the first detail; the others stay.
		if stored := itemsOf(existing["masterDetail"]); len(stored) > 1 {
			details = append(details, stored[1:]...)
		}
		out["masterDetail"] = details
	}
	hooks := object{}
	for _, name := range hookNames {
		hooks[lowerFirst(name)] = orNull(ed.text("hook" + name))
	}
	out["lifecycleHooks"] = hooks
	return out
}

func emptyAsNil(text string) any {
	if text == "" {
		return nil
	}
	return text
}

// storedTotals are the totals of the columns, and those of fields the editor
// does not have.
func (ed *editor) storedTotals(existing map[string]any) map[string]any {
	var fields []string
	columns := []any{}
	for _, item := range ed.lists["columns"] {
		c := asMap(item)
		name := plainText(c, "colsNomeFisico")
		if name == "" {
			continue
		}
		fields = append(fields, name)
		if !phpEmpty(c["totalizadorEnabled"]) {
			columns = append(columns, object{"field": name, "aggregate": strings.ToLower(scalarText(orElse(c["totalizadorType"], "sum")))})
		}
	}
	for _, item := range itemsOf(existing["columns"]) {
		if name := plainText(asMap(item), "field"); !phpEmpty(name) && !slices.Contains(fields, name) {
			columns = append(columns, item)
		}
	}
	return merged(existing, object{"enabled": len(columns) > 0, "columns": columns})
}

func (ed *editor) storedColumns() []any {
	out := []any{}
	for _, item := range ed.lists["columns"] {
		c := maps.Clone(asMap(item))
		if c == nil {
			out = append(out, item)
			continue
		}
		for _, key := range []string{"totalizadorEnabled", "totalizadorType", "totalizadorFormat", "totalizadorLabel"} {
			delete(c, key)
		}
		if raw, ok := c["colsSelect"].(string); ok && c["colsTipo"] == "select" {
			// jsonb sorts the keys of an object, so the order goes beside it.
			options, order := object{}, []any{}
			for _, o := range editedOptions(raw) {
				options[o.label] = o.value
				order = append(order, o.value)
			}
			c["colsSelect"], c["colsSelectOrder"] = options, order
		}
		if permission, ok := c["colsPermission"].(string); ok && strings.TrimSpace(permission) == "" {
			delete(c, "colsPermission")
		}
		if c["colsTipo"] == "searchdropdown" || c["colsTipo"] == "manytomany" {
			canonicalLookup(c)
		}
		out = append(out, c)
	}
	return out
}

// canonicalLookup copies the old names of the keys of a searchdropdown to the
// current ones.
func canonicalLookup(c map[string]any) {
	if mode := c["colsSDMode"]; phpEmpty(c["colsSDTipo"]) && (mode == "model" || mode == "service") {
		c["colsSDTipo"] = mode
	}
	for name, old := range map[string]string{"colsSDValor": "colsSDValueField", "colsSDLabel": "colsSDLabelField", "colsSDOrder": "colsSDOrderBy"} {
		if phpEmpty(c[name]) && !phpEmpty(c[old]) {
			c[name] = c[old]
		}
	}
	if c["colsSDTipo"] == "service" && !phpEmpty(c["colsSDService"]) && !phpEmpty(c["colsSDServiceMethod"]) {
		c["colsSDModel"] = strings.TrimRight(plainText(c, "colsSDService"), `\/`) + `\` + plainText(c, "colsSDServiceMethod")
	}
}
