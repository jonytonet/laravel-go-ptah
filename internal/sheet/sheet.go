// Package sheet reads the first sheet of a CSV, XLSX, or XLS file.
package sheet

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
)

// Extensions are the files Read takes.
var Extensions = []string{"csv", "txt", "xlsx", "xls"}

// errCorrupt is a file that is not what its extension says.
var errCorrupt = errors.New("the file is corrupt")

// Read returns the rows that have some value. A cell is nil, a string, a bool,
// an int64, or a float64; a date is the serial number Excel stores.
func Read(data []byte, extension string) (rows [][]any, err error) {
	// The offsets in a binary file come from the file.
	defer func() {
		if recover() != nil {
			rows, err = nil, errCorrupt
		}
	}()
	switch extension {
	case "csv", "txt":
		rows = readCSV(data)
	case "xlsx":
		rows, err = readXLSX(data)
	case "xls":
		rows, err = readXLS(data)
	default:
		return nil, fmt.Errorf("unknown file type %q", extension)
	}
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(rows, func(row []any) bool { return !slices.ContainsFunc(row, filled) }), nil
}

func filled(cell any) bool {
	text, isText := cell.(string)
	return cell != nil && (!isText || strings.TrimSpace(text) != "")
}

// number turns 12.0 into an integer.
func number(f float64) any {
	if f == math.Trunc(f) && math.Abs(f) < 9e15 {
		return int64(f)
	}
	return f
}

// grid places cells by position, and drops the empty columns before the first
// used one.
type grid struct {
	rows  map[int]map[int]any
	first int
}

const maxCells = 5_000_000

func (g *grid) set(row, column int, value any) {
	if value == nil {
		return
	}
	if g.rows == nil {
		g.rows, g.first = map[int]map[int]any{}, column
	}
	if g.rows[row] == nil {
		g.rows[row] = map[int]any{}
	}
	g.rows[row][column] = value
	g.first = min(g.first, column)
}

func (g *grid) table() ([][]any, error) {
	last, cells := 0, 0
	for _, row := range g.rows {
		for column := range row {
			last = max(last, column)
		}
	}
	if cells = (last - g.first + 1) * len(g.rows); cells > maxCells {
		return nil, errors.New("the sheet is too large")
	}
	var numbers []int
	for i := range g.rows {
		numbers = append(numbers, i)
	}
	slices.Sort(numbers)
	var out [][]any
	for _, i := range numbers {
		row := make([]any, last-g.first+1)
		for column, value := range g.rows[i] {
			row[column-g.first] = value
		}
		out = append(out, row)
	}
	return out, nil
}

// readCSV reads what Excel saves in Brazil too: semicolons and Windows-1252.
// Two quotes inside quotes are one.
func readCSV(data []byte) [][]any {
	text := strings.TrimPrefix(string(data), "\ufeff")
	if !utf8.ValidString(text) {
		text, _ = charmap.Windows1252.NewDecoder().String(text)
	}
	first := strings.TrimLeft(text, "\r\n")
	if i := strings.IndexAny(first, "\r\n"); i >= 0 {
		first = first[:i]
	}
	delimiter, commas := ',', strings.Count(first, ",")
	if strings.Count(first, ";") > commas {
		delimiter = ';'
	} else if strings.Count(first, "\t") > commas {
		delimiter = '\t'
	}

	var rows [][]any
	var row []any
	var field strings.Builder
	quoted, started := false, false
	endField := func() { row = append(row, field.String()); field.Reset() }
	runes := []rune(text)
	for i := 0; i < len(runes); i++ {
		c := runes[i]
		next := rune(0)
		if i+1 < len(runes) {
			next = runes[i+1]
		}
		started = true
		switch {
		case quoted && c == '"' && next == '"':
			field.WriteRune('"')
			i++
		case quoted && c == '"':
			quoted = false
		case quoted:
			field.WriteRune(c)
		case c == '"' && field.Len() == 0:
			quoted = true
		case c == delimiter:
			endField()
		case c == '\r' || c == '\n':
			if c == '\r' && next == '\n' {
				i++
			}
			endField()
			rows, row, started = append(rows, row), nil, false
		default:
			field.WriteRune(c)
		}
	}
	if started {
		endField()
		rows = append(rows, row)
	}
	return rows
}
