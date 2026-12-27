package ptah

import (
	"reflect"
	"testing"
	"time"
)

func TestDecodeJSONKeepsLargeIntegers(t *testing.T) {
	v, err := decodeJSON([]byte(`{"id":9007199254740993,"n":1.5,"l":[1,"a",null,true]}`))
	want := map[string]any{"id": int64(9007199254740993), "n": 1.5, "l": []any{int64(1), "a", nil, true}}
	if err != nil || !reflect.DeepEqual(v, want) {
		t.Fatalf("got %#v, %v", v, err)
	}
	if _, err := decodeJSON([]byte(`{} {}`)); err == nil {
		t.Fatal("trailing data must be refused")
	}
}

func TestFlags(t *testing.T) {
	if !ptahBool("S") || ptahBool("true") || ptahBool("s") {
		t.Fatal("ptahBool is strict")
	}
	if !flagOn(nil) || flagOn("Off") || flagOn(int64(0)) || !flagOn("S") {
		t.Fatal("a missing permission flag is on")
	}
	if !isFalse("N") || isFalse(nil) || !isTrue("s") || !truthyFilter(" YES ") {
		t.Fatal("legacy booleans")
	}
	if !phpEmpty("0") || !phpEmpty([]any{}) || phpEmpty("0.0") {
		t.Fatal("empty()")
	}
}

func TestPHPNumbers(t *testing.T) {
	for in, want := range map[string]float64{"12abc": 12, "abc": 0, " -1.5e2x": -150, ".5": .5, "1e": 1, "": 0} {
		if got := phpFloat(in); got != want {
			t.Errorf("phpFloat(%q) = %v, want %v", in, got, want)
		}
	}
	for in, want := range map[string]bool{"1.5": true, " 7 ": true, "1e5": true, "1,5": false, "": false, ".": false, "0x1A": false} {
		if got := isNumericText(in); got != want {
			t.Errorf("isNumericText(%q) = %v", in, got)
		}
	}
	for _, c := range []struct {
		n    float64
		d    int
		want string
	}{{1234567.891, 2, "1.234.567,89"}, {-0.001, 2, "0,00"}, {1.005, 2, "1,01"}, {-1234.5, 0, "-1.235"}, {999, 0, "999"}} {
		if got := numberFormat(c.n, c.d, ",", "."); got != c.want {
			t.Errorf("numberFormat(%v, %d) = %q, want %q", c.n, c.d, got, c.want)
		}
	}
	if floatText(12) != "12" || floatText(12.5) != "12.5" || ucfirst("água") != "Água" {
		t.Fatal("text of values")
	}
}

func TestDates(t *testing.T) {
	want := time.Date(2026, 12, 2, 10, 30, 0, 0, time.UTC)
	for _, in := range []string{"2026-12-02 10:30:00", "2026-12-02T10:30:00Z", "2026-12-02T07:30:00-03:00", "2026-12-02 10:30"} {
		if got, ok := parseDateTime(in); !ok || !got.Equal(want) {
			t.Errorf("parseDateTime(%q) = %v, %v", in, got, ok)
		}
	}
	if got, ok := parseDateTime("02/12/2026"); !ok || got.Format(time.DateOnly) != "2026-12-02" {
		t.Error("Brazilian date")
	}
	if _, ok := parseDate("31/02/2026"); ok {
		t.Error("31/02 is not a date")
	}
	if got := dateFormat(want, `d/m/Y H:i \à\s D j M y g A G`); got != "02/12/2026 10:30 às Wed 2 Dec 26 10 AM 10" {
		t.Errorf("dateFormat = %q", got)
	}
	if monthName(3, "pt_BR") != "março" || monthName(3, "en") != "March" {
		t.Error("month names")
	}
}

func TestParseQueryLikePHP(t *testing.T) {
	got := parseQuery("a=1&filters[status][]=x&filters[status][]=y&advanced[0][field]=name&f[id]=3&s=a+b%20c&p=100%&[bad]=1&e=%C3%A9")
	want := map[string]any{
		"a": "1", "filters": map[string]any{"status": []any{"x", "y"}},
		"advanced": []any{map[string]any{"field": "name"}},
		"f":        map[string]any{"id": "3"}, "s": "a b c", "p": "100%", "e": "é",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %#v\nwant %#v", got, want)
	}
	if q := parseQuery("a[1]=x&a[2]=y"); !reflect.DeepEqual(q["a"], map[string]any{"1": "x", "2": "y"}) {
		t.Fatal("a sparse list stays an object")
	}
}
