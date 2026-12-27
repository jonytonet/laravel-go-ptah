package sheet

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"path"
	"strconv"
	"strings"
)

// maxPart is how much of one part of the file is read: a small zip can hold a
// huge file.
const maxPart = 200 << 20

type richText struct {
	Text string `xml:"t"`
	Runs []struct {
		Text string `xml:"t"`
	} `xml:"r"`
}

func (r richText) String() string {
	text := r.Text
	for _, run := range r.Runs {
		text += run.Text
	}
	return text
}

func readXLSX(data []byte) ([][]any, error) {
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	part := func(name string, into any) error {
		for _, file := range archive.File {
			if !strings.EqualFold(strings.TrimPrefix(file.Name, "/"), name) {
				continue
			}
			content, err := file.Open()
			if err != nil {
				return err
			}
			defer content.Close()
			limited := &io.LimitedReader{R: content, N: maxPart}
			if err := xml.NewDecoder(limited).Decode(into); err != nil {
				if limited.N <= 0 {
					return errors.New("the sheet is too large")
				}
				return err
			}
			return nil
		}
		return errMissing
	}

	var workbook struct {
		Sheets []struct {
			ID string `xml:"http://schemas.openxmlformats.org/officeDocument/2006/relationships id,attr"`
		} `xml:"sheets>sheet"`
	}
	var relations struct {
		List []struct {
			ID     string `xml:"Id,attr"`
			Target string `xml:"Target,attr"`
		} `xml:"Relationship"`
	}
	if err := part("xl/workbook.xml", &workbook); err != nil {
		return nil, err
	}
	if err := part("xl/_rels/workbook.xml.rels", &relations); err != nil {
		return nil, err
	}
	if len(workbook.Sheets) == 0 {
		return nil, nil
	}
	name := "xl/worksheets/sheet1.xml"
	for _, relation := range relations.List {
		if relation.ID == workbook.Sheets[0].ID {
			if name = strings.TrimPrefix(relation.Target, "/"); name == relation.Target {
				name = path.Join("xl", relation.Target)
			}
		}
	}
	var shared struct {
		Items []richText `xml:"si"`
	}
	if err := part("xl/sharedStrings.xml", &shared); err != nil && !errors.Is(err, errMissing) {
		return nil, err
	}
	var sheet struct {
		Rows []struct {
			Number int `xml:"r,attr"`
			Cells  []struct {
				Ref    string   `xml:"r,attr"`
				Type   string   `xml:"t,attr"`
				Value  *string  `xml:"v"`
				Inline richText `xml:"is"`
			} `xml:"c"`
		} `xml:"sheetData>row"`
	}
	if err := part(name, &sheet); err != nil {
		return nil, err
	}

	var g grid
	previous := 0
	for _, row := range sheet.Rows {
		if row.Number == 0 {
			row.Number = previous + 1
		}
		previous = row.Number
		column := -1
		for _, cell := range row.Cells {
			column++
			if at := columnOf(cell.Ref); at >= 0 {
				column = at
			}
			if cell.Type == "inlineStr" {
				g.set(row.Number, column, cell.Inline.String())
				continue
			}
			if cell.Value == nil {
				continue
			}
			g.set(row.Number, column, cellValue(cell.Type, *cell.Value, shared.Items))
		}
	}
	return g.table()
}

var errMissing = errors.New("a part of the file is missing")

func cellValue(kind, text string, shared []richText) any {
	switch kind {
	case "s":
		if i, err := strconv.Atoi(text); err == nil && i >= 0 && i < len(shared) {
			return shared[i].String()
		}
		return nil
	case "b":
		return text == "1"
	case "str", "e", "d":
		return text
	}
	f, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return text
	}
	return number(f)
}

// columnOf is the position of B7: 1; -1 without letters.
func columnOf(ref string) int {
	n := 0
	for _, c := range ref {
		if c < 'A' || c > 'Z' {
			break
		}
		if n = n*26 + int(c-'A') + 1; n > 16384 {
			return -1
		}
	}
	return n - 1
}
