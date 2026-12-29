package ptah

import (
	"reflect"
	"strings"
	"testing"
)

const repeaterFields = "product=Product,required\nqty=Quantity,number; unit=Unit,select(Box=box|can)\nday,date; ok=Checked,boolean"

func repeaterColumn(extra map[string]any) *column {
	return &column{field: "parts", label: "Parts", kind: "repeater", raw: merged(object{"colsRepeater": repeaterFields}, extra)}
}

func TestRepeaterDefinition(t *testing.T) {
	want := []repeaterField{
		{"product", "Product", "text", true, nil}, {"qty", "Quantity", "number", false, nil},
		{"unit", "Unit", "select", false, []option{{label: "Box", value: "box"}, {label: "can", value: "can"}}},
		{"day", "Day", "date", false, nil}, {"ok", "Checked", "boolean", false, nil},
	}
	if got, problem := parseRepeater(repeaterFields); problem != "" || !reflect.DeepEqual(got, want) {
		t.Errorf("%q %+v", problem, got)
	}
	for bad, says := range map[string]string{
		"1a": "not a valid name", "a;a": "is repeated", "a,money": `"money" of "a" is not known`, "a,select": "needs its options", "a,select()": "needs its options",
	} {
		if _, problem := parseRepeater(bad); !strings.Contains(problem, says) {
			t.Errorf("%s: %q", bad, problem)
		}
	}
	if got, _ := parseRepeater("ok;1a"); len(got) != 1 {
		t.Error("a wrong field stays out")
	}
}

// The same pairs run in the PHP and Rust ports.
func TestRepeaterLines(t *testing.T) {
	row := func(pairs ...any) any {
		out := map[string]any{"product": nil, "qty": nil, "unit": nil, "day": nil, "ok": false}
		for i := 0; i < len(pairs); i += 2 {
			out[pairs[i].(string)] = pairs[i+1]
		}
		return out
	}
	c := repeaterColumn(nil)
	for given, want := range map[string][]any{
		`null`: {}, `{"product":"A"}`: {}, `"[{"`: {}, `"[{\"product\":\" A \"}]"`: {row("product", "A")},
		`[{"qty":"1.234,50"},{"qty":3.0},{"qty":"007"},{"qty":"-0.5"},{"qty":"x"},{"qty":"1234567890123456"}]`: {
			row("qty", 1234.5), row("qty", int64(3)), row("qty", int64(7)), row("qty", -0.5), row("qty", "x"), row("qty", "1234567890123456"),
		},
		`[{"day":"2026-02-28T10:00"},{"day":"2026-02-30"},{"day":"28/02/2026"}]`: {row("day", "2026-02-28"), row("day", "2026-02-30"), row("day", "28/02/2026")},
		`[{"ok":"true"},{"ok":1},{"ok":"0"},{"ok":false}]`:                       {row("ok", true), row("ok", true)},
		`[[],"x",null,{"admin":1},{"product":" "},{"product":["a"]}]`:            {},
	} {
		value, err := decodeJSON([]byte(given))
		if err != nil {
			t.Fatal(err)
		}
		if got := c.repeaterRows(value); !reflect.DeepEqual(got, want) {
			t.Errorf("%s\n got %v\nwant %v", given, got, want)
		}
	}
}

func TestRepeaterProblem(t *testing.T) {
	p := New()
	p.locale = "en"
	const ok = `{"product":"A","qty":1,"unit":"box","day":"2026-01-31"}`
	for _, x := range []struct {
		rows     string
		extra    map[string]any
		required bool
		says     string
	}{
		{"[" + ok + "]", nil, false, ""}, {"[]", object{"colsRepeaterMin": int64(2)}, false, ""}, {"[]", nil, true, "Parts is required."},
		{"[" + ok + "]", object{"colsRepeaterMin": "2"}, false, "Parts needs at least 2 lines."},
		{"[" + ok + "," + ok + "]", object{"colsRepeaterMax": int64(1)}, false, "Parts takes at most 1 lines."},
		{"[" + ok + `,{"qty":1}]`, nil, false, "Line 2: Product is required."},
		{`[{"product":"A","qty":"x"}]`, nil, false, "Line 1: Quantity must be a numeric value."},
		{`[{"product":"A","day":"2026-02-30"}]`, nil, false, "Line 1: Day"}, {`[{"product":"A","unit":"bag"}]`, nil, false, "Line 1: "},
	} {
		c := repeaterColumn(x.extra)
		c.required = x.required
		if got := p.repeaterProblem(c, c.repeaterRows(x.rows)); got != x.says && (x.says == "" || !strings.HasPrefix(got, x.says)) {
			t.Errorf("%s: %q, want %q", x.rows, got, x.says)
		}
	}
	c := repeaterColumn(nil)
	if got := c.repeaterText(`[{"product":"A","qty":1.50,"unit":"box","day":"2026-01-31","ok":true},{"product":"B"}]`); got != "A, 1.5, Box, 31/01/2026, Checked; B" {
		t.Error(got)
	}
}
