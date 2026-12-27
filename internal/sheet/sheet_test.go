package sheet

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

// The books come from PhpSpreadsheet. They begin at B2, have a blank row, two
// formulas, and more texts than one record of an XLS holds.
func TestBooks(t *testing.T) {
	for _, extension := range []string{"xlsx", "xls"} {
		data, err := os.ReadFile("testdata/book." + extension)
		if err != nil {
			t.Fatal(err)
		}
		rows, err := Read(data, extension)
		if err != nil || len(rows) != 1504 {
			t.Fatalf("%s: %d rows, %v", extension, len(rows), err)
		}
		for i, want := range [][]any{
			{"Código", "Preço", "Ativo", "Data", "Total"},
			{"A-1", 10.5, true, int64(46000), int64(21)},
			{nil, nil, nil, nil, "A-1!"},
			{"日本 – ação", int64(-3), false, 46000.5, int64(1000000)},
		} {
			if !reflect.DeepEqual(rows[i], want) {
				t.Errorf("%s row %d: got %#v, want %#v", extension, i, rows[i], want)
			}
		}
		if want := "linha longa número 1498 " + strings.Repeat("ã日", 20); rows[1502][0] != want {
			t.Errorf("%s: got %v", extension, rows[1502][0])
		}
		for _, size := range []int{0, 7, 600, len(data) / 2, len(data) - 100} {
			Read(data[:size], extension)
		}
		if _, err := Read(data[:len(data)/2], extension); err == nil {
			t.Errorf("%s: half a file must fail", extension)
		}
	}
}

func TestCSV(t *testing.T) {
	for source, want := range map[string][][]any{
		"\ufeffa;b\r\n1;\"x \"\"y\"\"; z\"\r\n\r\n;\n": {{"a", "b"}, {"1", `x "y"; z`}},
		"a,b\n1,2":         {{"a", "b"}, {"1", "2"}},
		"a\tb\n1\t":        {{"a", "b"}, {"1", ""}},
		"Pre\xe7o\n\x80 5": {{"Preço"}, {"€ 5"}},
		"":                 nil,
	} {
		rows, err := Read([]byte(source), "csv")
		if err != nil || len(rows) != len(want) || len(want) > 0 && !reflect.DeepEqual(rows, want) {
			t.Errorf("%q: got %#v, %v", source, rows, err)
		}
	}
	if _, err := Read(nil, "exe"); err == nil {
		t.Error("an unknown type must fail")
	}
}
