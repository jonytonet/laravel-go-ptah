package ptah

import (
	"context"
	"strings"
	"testing"
)

const brokenConfig = `{
	"cols": [
		{"colsNomeFisico": "a", "colsNomeFisco": 1, "colsValidations": ["unique:nope,a", "unique:Product,sku"], "colsHelper": "bogus"},
		{"colsNomeFisico": "s", "colsTipo": "select", "colsSelect": "b:B,a:A"},
		{"colsNomeFisico": "broken", "colsTipo": "select", "colsSelect": {"A": {"x": 1}}},
		{"colsNomeFisico": "v", "colsPermission": "contracts::value"},
		{"colsNomeFisico": "w", "colsPermission": "none"},
		{"colsNomeFisico": "sd", "colsTipo": "searchdropdown", "colsSDLimit": "0", "colsSDMaskOne": "weird", "colsSDValueField": "id",
			"colsSDFilters": "{x", "colsSDArraySearch": "a;b", "colsSDTipo": "service", "colsSDModel": "Nobody\\x"},
		{"colsNomeFisico": "ok", "colsTipo": "searchdropdown", "colsSDTipo": "service", "colsSDModel": "App\\Breeds\\active"}
	],
	"lifecycleHooks": {"beforeCreate": "@App\\Hooks\\X", "afterCreate": null},
	"bulkActions": [{"action": "bill", "method": "App\\Billing@bill"}, {"action": "x", "method": "Other@y"}],
	"permissions": {"identifier": "pageX"},
	"styles": [{"field": "a", "condition": "==", "value": 1, "style": "color:red"}],
	"actions": [{"actionName": "Open", "actionType": "link"}],
	"itemsPerPage": 50, "theme": "dark",
	"contitionStyles": [{"nothing": 1}],
	"filters": [{"colsFilterField": "a"}],
	"notifications": {"rules": [{"audience": "role", "audienceValue": "Sales", "title": "x"}, {"audience": "user", "audienceValue": "9", "title": ""},
		{"audience": "user", "audienceValue": ""}, {"audience": "role", "audienceValue": "finance", "title": "x"}]}
}`

func TestAuditConfig(t *testing.T) {
	p := New().BulkHandler("Billing", func(context.Context, []any, string, string) error { return nil }).
		LookupSource("Breeds", func(context.Context, string, string) ([]LookupItem, error) { return nil, nil })
	objects, qualified := grantMaps([]Record{{"obj_key": "value", "section": "main", "slug": "contracts"}}, true)
	facts := &configFacts{
		tables: map[string]bool{"products": true}, objects: objects, qualified: qualified,
		roles: map[string]bool{"finance": true}, users: map[string]bool{"1": true},
	}
	audit := func(config map[string]any, fix bool) (string, bool) {
		findings, changed := p.auditConfig(facts, "x", config, fix)
		var out []string
		for _, f := range findings {
			out = append(out, f.level+" "+f.text)
		}
		return strings.Join(out, "\n"), changed
	}

	found, changed := audit(stored(t, brokenConfig), false)
	if changed {
		t.Error("an audit without fix changed the config")
	}
	for _, want := range []string{
		"warning unknown column key [x] a.colsNomeFisco: nothing reads it; did you mean colsNomeFisico?",
		"warning unique rule not enforced [x] a: 'unique:nope,a'", "warning unknown colsHelper [x] a", "error hook not run [x] beforeCreate",
		"error bulk action without a handler [x] 'x': 'Other'", "error old permission key [x]", "warning select outside the map of label to value [x] cols.s",
		"error unreadable select [x] cols.broken", "error old list 'styles' [x]", "error old list 'filters' [x]", "error old list 'actions' [x]",
		"warning old settings [x]: itemsPerPage, theme", "warning unusable row style [x] #0", "warning unknown column permission [x] w: 'none'",
		"invalid colsSDLimit [x] sd", "unknown mask [x] sd", "old key [x] sd: 'colsSDValueField'", "malformed colsSDFilters [x] sd", "unsafe search column [x] sd: 'a;b'",
		"error searchdropdown: service without a source [x] sd", "unknown role [x] #0", "unknown user [x] #1", "empty title [x] #1", "audience without a value [x] #2",
	} {
		if !strings.Contains(found, want) {
			t.Errorf("missing: %s", want)
		}
	}
	for _, wrong := range []string{"unique:Product", "'App\\Billing'", "contracts::value", "[x] ok", "#3", "afterCreate"} {
		if strings.Contains(found, wrong) {
			t.Errorf("unexpected finding about %s", wrong)
		}
	}

	config := stored(t, brokenConfig)
	if found, changed = audit(config, true); !changed || !strings.Contains(found, "fixed ") {
		t.Errorf("nothing was fixed:\n%s", found)
	}
	holds(t, "fixed", config, map[string]string{
		"permissions": `{"permissionIdentifier":"pageX"}`, "uiPreferences": `{"perPage":50}`, "styles": "null", "filters": "null", "actions": "null", "theme": "null",
	})
	cols := asList(config["cols"])
	holds(t, "select", asMap(cols[1]), map[string]string{"colsSelect": `{"A":"a","B":"b"}`, "colsSelectOrder": `["b","a"]`})
	holds(t, "unreadable", asMap(cols[2]), map[string]string{"colsSelect": `{"A":{"x":1}}`})
	holds(t, "lookup", asMap(cols[5]), map[string]string{"colsSDValor": `"id"`})
	if len(cols) != 8 || textAt(cols[7], "colsNomeLogico") != "Open" || len(asList(config["contitionStyles"])) != 2 {
		t.Errorf("the old lists did not move: %s", encodeJSON(config))
	}
	if found, changed = audit(config, true); changed {
		t.Errorf("the second fix changed something:\n%s", found)
	}
}
