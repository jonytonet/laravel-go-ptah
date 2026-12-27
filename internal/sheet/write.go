package sheet

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// Writer writes an XLSX file with one sheet, row by row. Text is always text:
// a value that starts with = never becomes a formula.
type Writer struct {
	file bytes.Buffer
	zip  *zip.Writer
	out  io.Writer
	row  int
	err  error
}

const xmlHeader = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n"

var workbookParts = [][2]string{
	{"[Content_Types].xml", `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/><Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/><Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/></Types>`},
	{"_rels/.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`},
	{"xl/workbook.xml", `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="Worksheet" sheetId="1" r:id="rId1"/></sheets></workbook>`},
	{"xl/_rels/workbook.xml.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/><Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/></Relationships>`},
	// Style 1 is the header: bold, size 12, on E2E8F0.
	{"xl/styles.xml", `<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><fonts count="2"><font><sz val="11"/><name val="Calibri"/><family val="2"/></font><font><b/><sz val="12"/><name val="Calibri"/><family val="2"/></font></fonts><fills count="3"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill><fill><patternFill patternType="solid"><fgColor rgb="FFE2E8F0"/><bgColor indexed="64"/></patternFill></fill></fills><borders count="1"><border><left/><right/><top/><bottom/><diagonal/></border></borders><cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs><cellXfs count="2"><xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/><xf numFmtId="0" fontId="1" fillId="2" borderId="0" xfId="0" applyFont="1" applyFill="1"/></cellXfs><cellStyles count="1"><cellStyle name="Normal" xfId="0" builtinId="0"/></cellStyles></styleSheet>`},
}

// NewWriter starts a file. widths are in characters, one per header.
func NewWriter(headers []string, widths []int) *Writer {
	w := &Writer{}
	w.zip = zip.NewWriter(&w.file)
	for _, part := range workbookParts {
		w.part(part[0])
		w.write(xmlHeader + part[1])
	}
	w.part("xl/worksheets/sheet1.xml")
	w.write(xmlHeader + `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">`)
	if len(widths) > 0 {
		w.write("<cols>")
		for i, width := range widths {
			w.write(fmt.Sprintf(`<col min="%d" max="%[1]d" width="%d" customWidth="1"/>`, i+1, width))
		}
		w.write("</cols>")
	}
	w.write("<sheetData>")
	cells := make([]any, len(headers))
	for i, header := range headers {
		cells[i] = header
	}
	w.cells(cells, ` s="1"`)
	return w
}

func (w *Writer) part(name string) {
	if w.err == nil {
		w.out, w.err = w.zip.Create(name)
	}
}

func (w *Writer) write(text string) {
	if w.err == nil {
		_, w.err = io.WriteString(w.out, text)
	}
}

// Row adds a row: a float64 is a number, a string is text, and nil is empty.
func (w *Writer) Row(cells []any) { w.cells(cells, "") }

func (w *Writer) cells(cells []any, style string) {
	w.row++
	var out strings.Builder
	fmt.Fprintf(&out, `<row r="%d">`, w.row)
	for i, cell := range cells {
		at := columnName(i) + strconv.Itoa(w.row)
		switch x := cell.(type) {
		case float64:
			fmt.Fprintf(&out, `<c r="%s"%s><v>%s</v></c>`, at, style, strconv.FormatFloat(x, 'g', -1, 64))
		case string:
			// 32,767 characters is what a cell of Excel holds.
			if text := []rune(x); len(text) > 32767 {
				x = string(text[:32767])
			}
			fmt.Fprintf(&out, `<c r="%s"%s t="inlineStr"><is><t xml:space="preserve">`, at, style)
			// EscapeText replaces what XML cannot hold, such as control characters.
			if err := xml.EscapeText(&out, []byte(x)); err != nil && w.err == nil {
				w.err = err
			}
			out.WriteString("</t></is></c>")
		}
	}
	w.write(out.String() + "</row>")
}

// Finish returns the file.
func (w *Writer) Finish() ([]byte, error) {
	w.write("</sheetData></worksheet>")
	if err := w.zip.Close(); w.err == nil {
		w.err = err
	}
	return w.file.Bytes(), w.err
}

// columnName is A for 0, Z for 25, and AA for 26.
func columnName(i int) string {
	name := ""
	for i++; i > 0; i = (i - 1) / 26 {
		name = string(rune('A'+(i-1)%26)) + name
	}
	return name
}
