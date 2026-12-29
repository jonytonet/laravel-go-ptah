package ptah

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func parsed(t testing.TB, text string) any {
	t.Helper()
	v, err := decodeJSON([]byte(text))
	if err != nil {
		t.Fatalf("%s: %v", text, err)
	}
	return v
}

func testConfig(t testing.TB, config string) *screenConfig {
	t.Helper()
	columns := []tableColumn{{name: "id", dataType: "bigint"}, {name: "v", dataType: "text", nullable: true}, {name: "active", dataType: "boolean"}}
	return buildConfig(nil, NewScreen("t", "t"), columns, asMap(parsed(t, config)))
}

func testPtah(locale string) *Ptah {
	p := New()
	p.locale = locale
	return p
}

func TestCells(t *testing.T) {
	p := testPtah("pt_BR")
	for _, x := range []struct{ column, value, row, want string }{
		{`"colsRenderer": "money", "colsRendererCents": true`, `216050`, `{}`, "R$ 2.160,50"},
		{`"colsRenderer": "money", "colsRendererCurrency": "USD", "colsRendererDecimals": 0`, `"1234.5"`, `{}`, "$ 1,235"},
		{`"colsRenderer": "boolean", "colsRendererBoolTrue": "Ativo"`, `true`, `{}`, "~>Ativo</span>"},
		{`"colsRenderer": "boolean"`, `"N"`, `{}`, "~>Não</span>"},
		{`"colsRenderer": "number", "colsRendererDecimals": 1`, `"1234.56"`, `{}`, "1.234,6"},
		{`"colsRenderer": "date"`, `"2026-12-02"`, `{}`, "02/12/2026"},
		{`"colsRenderer": "datetime", "colsRendererFormat": "Y-m-d H\\h"`, `"2026-12-02T10:30:00Z"`, `{}`, "2026-12-02 10h"},
		{`"colsRenderer": "date"`, `"<img src=x>"`, `{}`, "&lt;img src=x&gt;"},
		{`"colsTipo": "text"`, `true`, `{}`, "1"},
		{`"colsTipo": "text"`, `false`, `{}`, ""},
		{`"colsRenderer": "link", "colsRendererLinkTemplate": "/clientes/%id%?q=%v%", "colsRendererLinkNewTab": true`, `"a\"b"`, `{"id": 7, "v": "a\"b"}`,
			`<a href="/clientes/7?q=a&quot;b" target="_blank" rel="noopener noreferrer" class="text-indigo-600 hover:text-indigo-800 hover:underline font-medium">a&quot;b</a>`},
		{`"colsRenderer": "link", "colsRendererLinkTemplate": "java\tscript:alert(1)"`, `"x"`, `{}`, `^<a href="#"`},
		{`"colsRenderer": "image"`, `"fotos/a.png"`, `{}`, `~src="/storage/fotos/a.png" width="40" height="40"`},
		{`"colsRenderer": "truncate", "colsRendererMaxChars": 3`, `"abcdef"`, `{}`, `<span title="abcdef" class="cursor-help">abc…</span>`},
		{`"colsRenderer": "progress", "colsRendererMax": 200`, `50`, `{}`, "~width:25%"},
		{`"colsRenderer": "filesize"`, `1536000`, `{}`, "1,5 MB"},
		{`"colsRenderer": "duration"`, `95`, `{}`, "1h 35min"},
		{`"colsRenderer": "color"`, `"#000;position:fixed"`, `{}`, "^<code"},
		{`"colsRenderer": "color"`, `"#ff5733"`, `{}`, "~background:#ff5733"},
		{`"colsRenderer": "rating", "colsRendererMax": 3`, `2.5`, `{}`, `~aria-label="2.5 of 3"`},
		{`"colsRenderer": "rating", "colsRendererMax": 3`, `2.5`, `{}`, "~inset(0 50% 0 0)"},
		{`"colsTipo": "select", "colsSelect": {"Ativo": "active"}`, `"active"`, `{}`, "Ativo"},
		{`"colsCellIcon": "bx-user", "colsCellClass": "font-bold", "colsCellStyle": "color: {{color}}"`, `"x"`, `{"color": "teal"}`,
			`<span style="color: teal" class="inline-flex items-center font-bold"><span class="bx bx-user mr-1"></span>x</span>`},
		{`"colsCellIcon": "bx-user", "colsCellStyle": "color: {{color}}"`, `"x"`, `{"color": "red;x:url(y)"}`, "!style="},
		{`"colsTipo": "password"`, `"hash"`, `{}`, "••••••"},
		{`"colsRenderer": "badge", "colsRendererBadges": [{"value": "paid", "label": "Pago", "color": "green", "icon": "bx bx-check"}]`, `"paid"`, `{}`, "~bg-green-50"},
		// A badge may name the label of the option, and a hex color goes in --pb.
		{`"colsTipo": "select", "colsRenderer": "badge", "colsSelect": {"Aberto": "open"}, "colsRendererBadges": [{"value": "Aberto", "label": "Em aberto", "color": "#f59e0b"}]`,
			`"open"`, `{}`, `~pc-hexbadge" style="--pb:#f59e0b"`},
		{`"colsRenderer": "badge", "colsRendererBadges": [{"value": "x", "color": "#fff;background:url(x)"}]`, `"x"`, `{}`, "!url(x)"},
		{`"colsRenderer": "badge"`, `"<x>"`, `{}`, "~&lt;x&gt;"},
	} {
		c := testConfig(t, `{"cols": [{"colsNomeFisico": "v", `+x.column+`}]}`).cols[0]
		got := p.cell(c, parsed(t, x.value), asMap(parsed(t, x.row)))
		ok := got == x.want
		switch {
		case strings.HasPrefix(x.want, "~"):
			ok = strings.Contains(got, x.want[1:])
		case strings.HasPrefix(x.want, "^"):
			ok = strings.HasPrefix(got, x.want[1:])
		case strings.HasPrefix(x.want, "!"):
			ok = !strings.Contains(got, x.want[1:])
		}
		if !ok {
			t.Errorf("%s of %s: got %s, want %s", x.column, x.value, got, x.want)
		}
	}
}

func TestLinkFilterText(t *testing.T) {
	p := testPtah("en")
	cfg := testConfig(t, `{"cols": [
		{"colsNomeFisico": "v", "colsTipo": "select", "colsRenderer": "badge", "colsRendererBadges": [{"value": "pending", "label": "Pending"}, {"value": "partial", "label": "Partial"}]},
		{"colsNomeFisico": "active", "colsRenderer": "boolean"}]}`)
	for _, x := range []struct{ field, op, items, want string }{
		{"v", "IN", `["pending", "partial", "overdue"]`, "Pending, Partial, overdue"},
		{"v", "NOT IN", `["partial"]`, "except Partial"},
		{"v", "!=", `["pending"]`, "except Pending"},
		{"active", "=", `["1"]`, "Yes"},
		{"active", "=", `[0]`, "No"},
		{"", "BETWEEN", `["10", "50"]`, "10 – 50"},
		{"", "LIKE", `["acme"]`, "contains acme"},
		{"", ">=", `[3]`, ">= 3"},
	} {
		if got := p.linkFilterText(cfg.find(x.field), x.op, asList(parsed(t, x.items))); got != x.want {
			t.Errorf("%s %s: got %q, want %q", x.op, x.items, got, x.want)
		}
	}
}

func TestRowStyleAndLink(t *testing.T) {
	cfg := testConfig(t, `{"cols": [{"colsNomeFisico": "id"}], "configLinkLinha": "/pets/%pet_id%?n=%name%", "contitionStyles": [
		{"field": "status", "condition": "==", "value": "late", "style": "background:#fee2e2"},
		{"colsNomeFisico": "total", "colsOperator": "gte", "colsValue": 1000, "colsCss": "font-weight:600"},
		{"field": "status", "condition": "LIKE", "value": "x", "style": "color:red"}]}`)
	for row, want := range map[string]any{
		`{"status": "late", "total": "5"}`: "background:#fee2e2", `{"status": "ok", "total": "1000.00"}`: "font-weight:600", `{"status": "ok", "total": "1"}`: nil,
	} {
		if got := cfg.rowStyle(asMap(parsed(t, row))); got != want {
			t.Errorf("style of %s: got %v, want %v", row, got, want)
		}
	}
	for row, want := range map[string]any{
		`{"id": 1, "pet_id": 42, "name": "V8 & raiva"}`: "/pets/42?n=V8%20%26%20raiva", `{"id": 1, "pet_id": false, "name": "x"}`: "/pets/0?n=x",
		`{"id": 1, "pet_id": null, "name": "x"}`: nil, `{"id": 1, "name": "x"}`: nil, `{"id": 1, "pet_id": "", "name": "x"}`: nil, `{"pet_id": 42, "name": "x"}`: nil,
	} {
		if got := cfg.rowLink(asMap(parsed(t, row))); got != want {
			t.Errorf("link of %s: got %v, want %v", row, got, want)
		}
	}
}

func TestRowActions(t *testing.T) {
	p := testPtah("en").ActionVisibility(`App\CanPay`, func(row Record) bool { return row["status"] == "open" })
	actions := func(text string) (out []map[string]any) {
		for _, a := range asList(parsed(t, text)) {
			out = append(out, asMap(a))
		}
		return out
	}
	out := p.rowActions(actions(`[
		{"colsNomeLogico": "Ver", "actionType": "link", "actionValue": "/x/%id%?n=%name%&p=%password%", "actionIcon": "bx-show", "actionConfirm": "sim"},
		{"colsNomeLogico": "JS", "actionType": "link", "actionValue": "javascript:alert(%id%)"},
		{"colsNomeLogico": "Bill", "actionType": "livewire", "actionValue": "bill", "actionColor": "success", "actionConfirm": true, "actionConfirmMessage": "Bill it?"},
		{"colsNomeLogico": "Hidden", "actionValue": "x", "actionVisibleWhen": "@App\\CanPay"},
		{"colsNomeLogico": "Off", "actionType": "livewire", "actionValue": "x", "actionVisibleWhen": "@Nope", "actionWhenHidden": "disable", "actionDisabledReason": "Paid"}]`),
		asMap(parsed(t, `{"id": 9, "name": "a b", "password": "x", "status": "paid"}`)))
	list := any(out)
	for path, want := range map[string]any{
		"0.value": "/x/9?n=a%20b&p=", "0.icon": "bx bx-show", "0.disabled": false, "0.reason": nil, "1.value": "#", "2.type": "action",
		"2.confirm": "Bill it?", "2.color": "success", "3.label": "Off", "3.disabled": true, "3.reason": "Paid", "3.value": "",
	} {
		i, key, _ := strings.Cut(path, ".")
		if got := asMap(asList(list)[int(i[0]-'0')])[key]; got != want {
			t.Errorf("%s: got %v, want %v", path, got, want)
		}
	}
}

func TestActionVisibleWhen(t *testing.T) {
	p := testPtah("en")
	row := asMap(parsed(t, `{"status": "open", "total": "10", "flag": true, "none": null}`))
	check := func(when string, want bool) {
		t.Helper()
		if got := p.actionVisible(map[string]any{"actionVisibleWhen": parsed(t, when)}, row); got != want {
			t.Errorf("%s: got %v", when, got)
		}
	}
	for _, x := range []struct {
		field, condition, value string
		want                    bool
	}{
		{"status", "==", `"open"`, true}, {"status", "==", `"paid"`, false}, {"status", "eq", `"open"`, true}, {"status", "!=", `"open"`, false},
		{"status", "ne", `"paid"`, true}, {"status", "*", `null`, true}, {"status", "always", `null`, true}, {"total", ">", `9`, true},
		{"total", ">", `10`, false}, {"total", "gte", `"10"`, true}, {"total", "<", `11`, true}, {"total", "lte", `10`, true}, {"total", "in", `[10]`, true},
		{"status", "in", `["open", "late"]`, true}, {"status", "in", `"paid, open"`, true}, {"status", "in", `"paid,late"`, false}, {"status", "in", `null`, false},
		{"status", "not_in", `"paid,late"`, true}, {"status", "nin", `"open"`, false}, {"status", " IN ", `["open"]`, true}, {"flag", "in", `["1"]`, true},
		{"status", "LIKE", `"o"`, false}, {"absent", "*", `null`, false}, {"none", "==", `""`, true},
	} {
		check(fmt.Sprintf(`[{"field": %q, "condition": %q, "value": %s}]`, x.field, x.condition, x.value), x.want)
	}
	for when, want := range map[string]bool{
		`null`: true, `[]`: true, `""`: true, `["x"]`: false, `5`: false, `"status == open"`: false, `[{"condition": "*"}]`: false,
		`{"field": "status", "value": "open"}`: true, `[{"colsNomeFisico": "status", "colsOperator": "in", "colsValue": ["open"]}]`: true,
		`[{"field": "status", "value": "open"}, {"field": "total", "condition": ">", "value": 50}]`: false,
	} {
		check(when, want)
	}
}

// The expected arguments are what PHP 8.3 parses.
func TestCellMethodArguments(t *testing.T) {
	row := asMap(parsed(t, `{"a": "A", "b": 2, "n": null, "z": 0, "f": false, "meta": {"city": "Recife"}}`))
	for call, want := range map[string]string{
		`F\m(%a%, %b%)`: `["A",2]`, `F\m()`: `[]`, `F\m(   )`: `[]`, `F\m(%a%, 'lit', 3)`: `["A","lit",3]`, `F\m(%n%, %z%, %f%, %missing%)`: `["",0,false,""]`,
		`F\m('a, b')`: `["'a","b'"]`, `F\m("a, b", c)`: `["a, b","c"]`, `F\m("a""b")`: `["a\"b"]`, `F\m("a\"b")`: `["a\\\"b"]`, `F\m("ab"cd, e)`: `["abcd","e"]`,
		`F\m("abc)`: `["abc"]`, `F\m(a,)`: `["a",""]`, `F\m("5", '5', 5, -2.5, 1e3, +7, 007, .5, 1., 0x1A)`: `[5,"5",5,-2.5,1000,7,7,0.5,1,"0x1A"]`,
		`F\m(x  ,  "q"z)`: `["x","qz"]`, `F\m("""a""")`: `["a"]`, `F\m('')`: `[""]`, `F\m(')`: `["'"]`, `App/Services\F\m(%meta.city%)`: `["Recife"]`,
		`F\m(%a%`: "", `noBackslash(%a%)`: "", `F\m-x(%a%)`: "", `f\M(% a %)`: `["% a %"]`,
	} {
		p := testPtah("en").CellMethod(`F\m`, func(args []any, _ Record) string { return string(encodeJSON(append([]any{}, args...))) })
		if got, _ := p.cellText(call, row); got != want {
			t.Errorf("%s: got %s, want %s", call, got, want)
		}
	}
	p := testPtah("en").CellMethod(`F\m`, func([]any, Record) string { panic("x") })
	if _, ok := p.cellText(`F\m()`, row); ok {
		t.Error("a panic must not reach the listing")
	}
}

func TestAggregates(t *testing.T) {
	for _, x := range []struct{ kind, values, want string }{
		{"count", `[7, 11, 15]`, "3"}, {"sum", `[7, 11, 15]`, "33"}, {"avg", `["10.00", "20.50", null]`, "15.25"}, {"min", `["10.5", 3, "2.25"]`, "2.25"},
		{"max", `[1, "12", null]`, "12"}, {"max", `["2026-01-02", "2026-11-30"]`, `"2026-11-30"`}, {"count", `[null, "", 0]`, "2"}, {"sum", `[]`, "0"}, {"avg", `[]`, "null"},
	} {
		a := newAggregate(x.kind)
		for _, v := range asList(parsed(t, x.values)) {
			a.push(v)
		}
		if got := string(encodeJSON(a.value())); got != x.want {
			t.Errorf("%s of %s: got %s, want %s", x.kind, x.values, got, x.want)
		}
	}
	if newAggregate("median") != nil {
		t.Error("median is not an aggregate")
	}
}

func TestCents(t *testing.T) {
	for text, want := range map[string]int64{
		`"2.160,00"`: 216000, `"R$ 2.160,00"`: 216000, `"2160"`: 216000, `"1,234.56"`: 123456, `"1.234"`: 123400, `"12.5"`: 1250, `"0,005"`: 1, `"-3,10"`: -310, `25`: 2500,
	} {
		if got, ok := toCents(parsed(t, text), ""); !ok || got != want {
			t.Errorf("%s: got %d %v, want %d", text, got, ok, want)
		}
	}
	for _, text := range []string{"abc", "1,"} {
		if _, ok := toCents(text, ""); ok {
			t.Errorf("%s is not an amount", text)
		}
	}
	if fromCents(216000) != "2160.00" || fromCents(-5) != "-0.05" {
		t.Error("fromCents")
	}
}

func TestMasks(t *testing.T) {
	p := testPtah("en").Mask("Phone", Mask{Patterns: []string{"(00) 0000-0000", "(00) 00000-0000"}, Store: "digits"}).Mask("plate", Mask{Patterns: []string{"AAA0A00"}, Store: "upper"})
	if p.mask("cpf") != nil {
		t.Error("a preset mask needs the preset")
	}
	phone, plate := p.mask("phone"), p.mask("plate")
	if phone.placeholder() != "(00) 00000-0000" || phone.inputMode() != "numeric" || fmt.Sprint(phone.maxLength()) != "15" || plate.inputMode() != "text" ||
		p.mask("decimal").inputMode() != "decimal" || p.mask("decimal").maxLength() != nil {
		t.Errorf("attributes: %v %v", phone, plate)
	}
	if phone.format("1133224455") != "(11) 3322-4455" || phone.format("11988887777") != "(11) 98888-7777" {
		t.Errorf("format: %s %s", phone.format("1133224455"), phone.format("11988887777"))
	}
	if phone.stored("(11) 98888-7777") != "11988887777" || plate.stored(" abc1d23 ") != "ABC1D23" {
		t.Error("stored")
	}
	p.presets = []string{"br"}
	if p.mask("cpf") == nil {
		t.Error("the br preset has cpf")
	}
	for text, want := range map[string]float64{"1.234,56": 1234.56, "1,234.56": 1234.56, "1,000": 1000} {
		if got := maskDecimal(text); got != want {
			t.Errorf("%s: %v", text, got)
		}
	}
	for _, x := range [][3]string{
		{"52998224725", "cpf", "529.982.247-25"}, {"11444777000161", "cnpj", "11.444.777/0001-61"}, {"12ABC34501DE35", "cnpj", "12.ABC.345/01DE-35"}, {"12ABC", "cnpj", "12ABC"}, {"11988887777", "phone", "(11) 9 8888-7777"},
		{"1133224455", "phone", "(11) 3322-4455"}, {"1234.5", "money", "R$ 1.234,50"}, {"123", "cpf", "123"},
	} {
		if got := labelMask(x[0], x[1]); got != x[2] {
			t.Errorf("label %s: got %s, want %s", x[1], got, x[2])
		}
	}
}

func TestWordsOfTheConvention(t *testing.T) {
	for _, x := range [][2]string{
		{snake("businessPartner"), "business_partner"}, {plural("customer"), "customers"}, {plural("category"), "categories"}, {singular("orders"), "order"},
		{singular("categories"), "category"}, {singular("boxes"), "box"}, {singular("addresses"), "address"},
	} {
		if x[0] != x[1] {
			t.Errorf("got %s, want %s", x[0], x[1])
		}
	}
}

func TestQuickRange(t *testing.T) {
	p := &Ptah{locale: "en"}
	today := time.Date(2026, 12, 2, 15, 0, 0, 0, time.UTC)
	for period, want := range map[string]string{"week": "2026-11-30", "lastMonth": "2026-11-01", "quarter": "2026-10-01", "last7": "2026-11-25"} {
		if from, _, ok := p.quickRange(period, today); !ok || from.Format(time.DateOnly) != want {
			t.Errorf("%s: got %v, want %s", period, from, want)
		}
	}
	if _, _, ok := p.quickRange("x", today); ok {
		t.Error("x is not a period")
	}
	// In Brazil the week starts on Sunday.
	p.locale = "pt_BR"
	for day, want := range map[int]string{2: "2026-11-29 2026-12-05", 6: "2026-12-06 2026-12-12"} {
		from, to, _ := p.quickRange("week", time.Date(2026, 12, day, 15, 0, 0, 0, time.UTC))
		if got := from.Format(time.DateOnly) + " " + to.Format(time.DateOnly); got != want {
			t.Errorf("day %d: got %s, want %s", day, got, want)
		}
	}
}

func TestLinkFilters(t *testing.T) {
	got := linkFilters(parsed(t, `{"status": "paid", "total": {"op": "between", "val": "10,50"}, "id": {"0": "1", "1": "2"}, "password": "x", "customer_id": {"op": "DROP", "val": "3"}}`),
		[]string{"status", "total", "id", "customer_id"})
	want := `{"id":{"op":"IN","val":["1","2"]},"total":{"op":"BETWEEN","val":["10","50"]},"status":{"op":"=","val":"paid"},"customer_id":{"op":"=","val":"3"}}`
	var a, b any
	_ = json.Unmarshal(encodeJSON(got), &a)
	_ = json.Unmarshal([]byte(want), &b)
	if fmt.Sprint(a) != fmt.Sprint(b) {
		t.Errorf("got %s", encodeJSON(got))
	}
}

func TestEncodeJSON(t *testing.T) {
	saved := ordered{}
	saved.set("b", int64(1))
	saved.set("a", "<x>&")
	got := string(encodeJSON(object{"saved": saved, "id": nil, "list": []any{1.5, true}}))
	if got != `{"id":null,"list":[1.5,true],"saved":{"b":1,"a":"<x>&"}}` {
		t.Errorf("got %s", got)
	}
	if keys := keysAt([]byte(got), "saved"); !slices.Equal(keys, []string{"b", "a"}) {
		t.Errorf("keys: %v", keys)
	}
}
