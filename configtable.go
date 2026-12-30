package ptah

import (
	"fmt"
	"strings"

	"go.laravel.com/console"
)

// showConfigTables is ptah:config --list. It reads the old names of the keys
// too, so an old config shows what it has.
func showConfigTables(c *console.Console, config map[string]any, table string) {
	first := func(values ...any) any {
		for _, v := range values {
			if v != nil {
				return v
			}
		}
		return nil
	}
	text := func(fallback string, values ...any) string {
		if v := first(values...); v != nil {
			return phpString(v)
		}
		return fallback
	}
	yes := func(fallback bool, values ...any) string {
		v := first(values...)
		if v == nil && fallback || isTrue(v) || v == "yes" || v == "Y" {
			return "Yes"
		}
		return "No"
	}
	show := func(title string, headers []string, rows [][]string) {
		if len(rows) > 0 {
			c.NewLine()
			c.Markup("<fg=green;options=bold>" + title + "</>")
			c.Table(headers, rows)
		}
	}
	// section numbers the rows in the title.
	section := func(title string, headers []string, rows [][]string) {
		show(fmt.Sprintf("%s (%d)", title, len(rows)), headers, rows)
	}
	rowsOf := func(list any, row func(item map[string]any) []string) (rows [][]string) {
		for _, item := range itemsOf(list) {
			if m := asMap(item); m != nil {
				if cells := row(m); cells != nil {
					rows = append(rows, cells)
				}
			}
		}
		return rows
	}

	c.NewLine()
	c.Markup("<fg=cyan;options=bold>Configuration for: " + console.Escape(table) + "</>")
	cache, export, permissions := asMap(config["cacheStrategy"]), asMap(config["exportConfig"]), asMap(config["permissions"])
	ttl := "N/A"
	if v := first(cache["ttl"], config["cacheTtl"]); !phpEmpty(v) {
		ttl = phpString(v) + "s"
	}
	show("GENERAL SETTINGS", []string{"Setting", "Value"}, [][]string{
		{"Display Name", text("N/A", config["displayName"])},
		{"Permission Identifier", text("-", permissions["permissionIdentifier"], config["permissionIdentifier"])},
		{"Cache Enabled", yes(false, cache["enabled"], config["cacheEnabled"])},
		{"Cache TTL", ttl},
		{"Export Max Rows", text("N/A", export["maxRows"], config["exportMaxRows"])},
		{"Orientation", text("N/A", export["orientation"], config["pdfOrientation"])},
		{"Paper Size", text("N/A", export["paperSize"], config["pdfPaperSize"])},
	})

	columns := first(config["cols"], config["formEditFields"])
	section("COLUMNS", []string{"Field", "Type", "Label", "In list", "Form", "Required", "Filterable", "Renderer", "Mask"}, rowsOf(columns, func(f map[string]any) []string {
		if f["colsTipo"] == "action" {
			return nil
		}
		return []string{
			text("", f["colsNomeFisico"]), text("text", f["colsTipo"]), text("", f["colsNomeLogico"]), yes(true, f["colsVisibleList"], f["colsVisivel"]),
			yes(false, f["colsGravar"]), yes(false, f["colsRequired"], f["colsRequerido"]), yes(false, f["colsIsFilterable"], f["colsFilterable"]),
			text("-", f["colsRenderer"]), text("-", f["colsMask"]),
		}
	}))

	actionRow := func(a map[string]any) []string {
		return []string{
			text("", a["colsNomeLogico"]), text("", a["actionType"]), text("", a["actionValue"]),
			text("-", a["actionIcon"]), text("-", a["actionColor"]), text("-", a["actionPermission"]),
		}
	}
	actions := rowsOf(columns, func(a map[string]any) []string {
		if a["colsTipo"] != "action" {
			return nil
		}
		return actionRow(a)
	})
	if actions == nil {
		actions = rowsOf(config["crudActions"], actionRow)
	}
	section("CUSTOM ACTIONS", []string{"Name", "Type", "Value", "Icon", "Color", "Permission"}, actions)

	filters := rowsOf(columns, func(f map[string]any) []string {
		if f["colsTipo"] == "action" || yes(false, f["colsIsFilterable"], f["colsFilterable"]) == "No" {
			return nil
		}
		return []string{text("", f["colsNomeFisico"]), text("text", f["colsFilterType"], f["colsTipo"]), text("", f["colsNomeLogico"]), "column", text("-", f["colsRelacao"], f["whereHas"])}
	})
	filters = append(filters, rowsOf(config["customFilters"], func(f map[string]any) []string {
		return []string{text("", f["field"]), text("text", f["colsFilterType"], f["type"]), text("", f["label"]), "custom", text("-", f["whereHas"])}
	})...)
	section("FILTERS", []string{"Field", "Type", "Label", "Kind", "Relation"}, filters)

	section("CONDITIONAL STYLES", []string{"Field", "Condition", "Value", "Style"}, rowsOf(first(config["contitionStyles"], config["conditionStyles"], config["customRowStyles"]), func(s map[string]any) []string {
		if rule := styleRule(s); rule != nil {
			s = rule
		}
		css := []rune(text("", s["style"]))
		if len(css) > 50 {
			css = append(css[:50:50], []rune("...")...)
		}
		return []string{text("", s["field"]), text("", s["condition"]), text("", s["value"]), string(css)}
	}))

	section("JOINS", []string{"Type", "Table", "ON Clause", "Select", "Distinct"}, rowsOf(first(config["joins"], config["leftJoins"]), func(j map[string]any) []string {
		selected := "-"
		if list := asList(j["select"]); len(list) > 0 {
			var names []string
			for _, item := range list {
				names = append(names, textAt(item, "column")+" AS "+textAt(item, "alias"))
			}
			selected = strings.Join(names, ", ")
		} else if list == nil {
			selected = text("-", j["select"])
		}
		return []string{strings.ToUpper(text("left", j["type"])), text("", j["table"]), text("", j["first"]) + " = " + text("", j["second"]), selected, yes(false, j["distinct"])}
	}))

	for _, x := range []struct{ title, column, text string }{
		{"TABS", "Tab", tabsText(config["tabs"])}, {"CHARTS", "Chart", chartsText(config["charts"])},
	} {
		if x.text == "" {
			continue
		}
		var rows [][]string
		for line := range strings.SplitSeq(x.text, "\n") {
			rows = append(rows, []string{line})
		}
		section(x.title, []string{x.column}, rows)
	}

	var gates [][]string
	for _, g := range []struct{ title, action, oldGate, button, oldButton string }{
		{"Create", "create", "gateCreate", "showCreateButton", "btnNewVisible"}, {"Edit", "edit", "gateEdit", "showEditButton", "btnEditVisible"},
		{"Delete", "delete", "gateDelete", "showDeleteButton", "btnDeleteVisible"}, {"Export", "export", "", "", ""},
		{"Restore", "restore", "", "showTrashButton", "btnTrashVisible"},
	} {
		ability, visible := text("", permissions[g.action], config[g.oldGate]), "-"
		if ability == "" {
			ability = "-"
		}
		if g.button != "" {
			visible = yes(true, permissions[g.button], config[g.oldButton])
		}
		gates = append(gates, []string{g.title, ability, visible})
	}
	show("PERMISSIONS", []string{"Action", "Gate", "Button Visible"}, gates)
}
