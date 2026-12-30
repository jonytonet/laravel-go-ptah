package ptah

import (
	"slices"
	"strings"
)

// schema describes the screen to the client.
func (e *engine) schema() object {
	columns, filters, bulk := []any{}, []any{}, []any{}
	for _, c := range e.visibleColumns() {
		columns = append(columns, object{
			"field": c.field, "label": c.label, "type": c.kind, "renderer": orNil(c.renderer), "align": orNil(c.align), "sortBy": orNil(e.sortKey(c)),
		})
	}
	for _, c := range e.cfg.cols {
		if c.filterable && !e.hidden(c.field) {
			filters = append(filters, object{"field": c.field, "label": c.label, "type": c.kind, "options": optionList(c.options)})
		}
	}
	for _, action := range e.bulkActions() {
		var icon any
		if v, ok := action["icon"]; ok {
			icon = iconClass(scalarText(v))
		}
		name := textAt(action, "action")
		bulk = append(bulk, object{"action": name, "label": firstFilled(textAt(action, "label"), name), "icon": icon, "confirm": action["confirm"]})
	}
	exporting := e.exportEnabled()
	out := object{
		"title": e.cfg.title, "titleSingular": e.cfg.titleSingular, "key": "id", "columns": columns,
		"form": e.app.formFields(e.cfg), "filters": filters,
		"permissions": object{
			"canRead": true, "canCreate": e.perms.create, "canUpdate": e.perms.update, "canDelete": e.perms.delete,
			"canRestore": e.perms.restore, "canExport": e.perms.export,
		},
		"bulkActions": bulk, "selectable": e.perms.delete || len(bulk) > 0 || e.compareEnabled(),
		"export":      object{"enabled": exporting, "formats": listOf(e.cfg.exportFormats())},
		"trash":       e.cfg.allows("restore") && e.cfg.softDeletes(),
		"defaults":    object{"sort": e.sort, "direction": e.direction, "per_page": e.pageSize()},
		"preferences": e.preferences(), "features": e.features(), "broadcast": e.listener(),
	}
	if tabs := e.tabSchema(); tabs != nil {
		out["tabs"] = tabs
	}
	if charts := e.chartSchema(); charts != nil {
		out["charts"] = charts
	}
	return out
}

func orNil(text string) any {
	if text == "" {
		return nil
	}
	return text
}

// optionList is null for a column without options.
func optionList(options []option) any {
	if options == nil {
		return nil
	}
	out := []any{}
	for _, o := range options {
		out = append(out, object{"label": o.label, "value": o.value})
	}
	return out
}

// features are what else is on in the screen for this person.
func (e *engine) features() object {
	copyCell, set := asMap(e.cfg.raw["uiPreferences"])["copyCell"]
	out := object{
		"history": e.historyEnabled(), "attachments": e.attachmentsEnabled(), "attachmentsWrite": e.attachmentsWritable(), "import": e.importEnabled(),
		"kanban": e.kanbanEnabled(), "calendar": e.calendarEnabled(), "formDraft": e.draftEnabled(), "masterDetail": !phpEmpty(e.cfg.raw["masterDetail"]), "quickDates": true, "advancedSearch": true,
		"responsiveCards": e.app.cfg.ResponsiveCards, "copyCell": !set || !phpEmpty(copyCell), "undoDelete": e.cfg.softDeletes(),
		"filterModal": e.app.cfg.FilterPanel == "modal", "rowActionsMerged": e.app.cfg.RowActions != "columns",
	}
	if e.compareEnabled() {
		out["compare"] = true
	}
	return out
}

func (cfg *screenConfig) exportFormats() []string {
	wanted := []string{"excel"}
	switch x := at(cfg.raw, "exportConfig", "formats").(type) {
	case []any:
		wanted = nil
		for _, item := range x {
			wanted = append(wanted, scalarText(item))
		}
	case string:
		wanted = strings.FieldsFunc(x, func(r rune) bool { return r == ',' || r == ' ' })
	}
	var out []string
	for _, format := range []string{"excel", "pdf"} {
		if slices.Contains(wanted, format) {
			out = append(out, format)
		}
	}
	return out
}

// formType turns a boolean that cannot be null into a switch.
func (c *column) formType() string {
	if c.kind == "boolean" && !c.nullable && c.dataType != "" {
		return "switch"
	}
	return c.kind
}

// emptyIsNull reports whether a masked field left empty is stored as null.
func (c *column) emptyIsNull() bool {
	if c.text("colsMask") == "" && strings.TrimSpace(c.text("colsMaskTransform")) == "" {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(c.text("colsMaskEmpty"))) {
	case "null":
		return true
	case "zero":
		return false
	}
	return c.nullable && c.dataType != ""
}

func (p *Ptah) formFields(cfg *screenConfig) []any {
	out := []any{}
	for _, c := range cfg.form() {
		field := object{
			"field": c.field, "label": c.label, "type": c.formType(), "required": cfg.fieldIsRequired(c), "readonly": !c.editable,
			"options": optionList(c.options), "mask": orNil(strings.TrimSpace(c.text("colsMask"))), "placeholder": orNil(c.placeholder),
			"help": orNil(c.help), "block": orNil(c.block), "accept": c.accept(), "lookup": cfg.dropdown(c), "emptyNull": c.emptyIsNull(),
			"maskPatterns": nil, "maskPlaceholder": nil, "inputMode": nil, "maxLength": nil,
		}
		if m := p.mask(c.text("colsMask")); m != nil {
			if len(m.Patterns) > 0 {
				field["maskPatterns"] = m.Patterns
			}
			field["maskPlaceholder"], field["inputMode"], field["maxLength"] = m.placeholder(), m.inputMode(), m.maxLength()
		}
		if c.isRepeater() {
			field["repeater"] = c.repeaterSchema()
		}
		out = append(out, field)
	}
	return out
}

func (cfg *screenConfig) dropdown(c *column) any {
	if c.kind != "searchdropdown" && !c.isLinks() {
		return nil
	}
	parent := c.text("colsSDDependsOn")
	label := parent
	if found := cfg.find(parent); found != nil {
		label = found.label
	}
	return object{"placeholder": orNil(c.text("colsSDPlaceholder")), "startList": c.startList(), "dependsOn": orNil(parent), "dependsOnLabel": orNil(label)}
}

func (c *column) startList() string {
	if c.text("colsSDStartList") == "top" {
		return "top"
	}
	return "bottom"
}
