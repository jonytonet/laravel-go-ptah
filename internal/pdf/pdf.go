// Package pdf draws the exported listing: a title, a table whose header repeats
// on every page, a box of totals, and "Page X of Y".
//
// It uses the base fonts of PDF, which only have the characters of cp1252;
// any other becomes a question mark.
package pdf

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

	"golang.org/x/text/encoding/charmap"
)

const (
	// maxLines is how many lines a cell has before it ends in "...".
	maxLines   = 4
	margin     = 10.0
	padX, padY = 1.2, 1.0
	// point is a millimeter in the unit of PDF.
	point = 72 / 25.4
)

type face struct {
	name   string
	widths *[256]int
}

var regular, bold = face{"F1", &regularWidths}, face{"F2", &boldWidths}

type color [3]int

var (
	ink    = color{15, 23, 42}
	body   = color{30, 41, 59}
	slate  = color{100, 116, 139}
	border = color{203, 213, 225}
	rule   = color{226, 232, 240}
	stripe = color{248, 250, 252}
)

// Document is a PDF being drawn. Sizes are in millimeters from the top left,
// except those of fonts, in points.
type Document struct {
	out           bytes.Buffer
	offsets       map[int]int
	next          int
	width, height float64
	size, line    float64
	pageText      string
	pages         []int
	current       *bytes.Buffer
	y             float64
	widths        []float64
	headers       []string
	rows          int
}

// New starts an A4 document. pageText is the footer, with {p} and {nb}.
func New(landscape bool, size float64, pageText string) *Document {
	d := &Document{
		// 1 is the catalog, 2 the page tree, 3 and 4 the fonts, 5 the info.
		next: 6, offsets: map[int]int{}, width: 210, height: 297, size: size, line: size * 0.3528 * 1.4, pageText: pageText, y: margin,
	}
	if landscape {
		d.width, d.height = d.height, d.width
	}
	d.out.WriteString("%PDF-1.7\n%\x80\x80\x80\x80\n")
	return d
}

// UsableWidth is the width a table fills.
func (d *Document) UsableWidth() float64 { return d.width - 2*margin }

func encode(text string) string {
	var out strings.Builder
	for _, r := range text {
		if b, ok := charmap.Windows1252.EncodeRune(r); ok {
			out.WriteByte(b)
		} else {
			out.WriteByte('?')
		}
	}
	return out.String()
}

func measure(f face, size float64, text string) float64 {
	units := 0
	for i := range len(text) {
		units += f.widths[text[i]]
	}
	return float64(units) * size / 1000 / point
}

func (d *Document) object(id int, content string) {
	d.offsets[id] = d.out.Len()
	fmt.Fprintf(&d.out, "%d 0 obj\n%s\nendobj\n", id, content)
}

func (d *Document) alloc() int { d.next++; return d.next - 1 }

func (d *Document) stream(content []byte, dictionary string) int {
	id := d.alloc()
	d.object(id, fmt.Sprintf("<< /Length %d%s >>\nstream\n%s\nendstream", len(content), dictionary, content))
	return id
}

func (d *Document) closePage() {
	if d.current == nil {
		return
	}
	var packed bytes.Buffer
	w := zlib.NewWriter(&packed)
	w.Write(d.current.Bytes())
	w.Close()
	d.pages = append(d.pages, d.stream(packed.Bytes(), " /Filter /FlateDecode"))
	d.current = nil
}

func (d *Document) addPage() {
	d.closePage()
	d.current, d.y = &bytes.Buffer{}, margin
}

func number(n float64) string {
	text := strings.TrimRight(strconv.FormatFloat(n, 'f', 4, 64), "0")
	return strings.TrimSuffix(text, ".")
}

// draw writes operands and an operator to the page.
func (d *Document) draw(operator string, operands ...float64) {
	drawTo(d.current, operator, operands...)
}

func drawTo(out *bytes.Buffer, operator string, operands ...float64) {
	for _, n := range operands {
		out.WriteString(number(n) + " ")
	}
	out.WriteString(operator + "\n")
}

func (c color) operands() []float64 {
	return []float64{float64(c[0]) / 255, float64(c[1]) / 255, float64(c[2]) / 255}
}

func (d *Document) stroke(c color, width float64) {
	d.draw("RG", c.operands()...)
	d.draw("w", width*point)
}

func (d *Document) fill(x, y, w, h float64, c color) {
	d.draw("rg", c.operands()...)
	d.draw("re", x*point, (d.height-y-h)*point, w*point, h*point)
	d.draw("f")
}

func (d *Document) rule(y, width float64) {
	d.draw("m", margin*point, (d.height-y)*point)
	d.draw("l", (margin+width)*point, (d.height-y)*point)
	d.draw("S")
}

var escapes = strings.NewReplacer(`\`, `\\`, "(", `\(`, ")", `\)`, "\r", `\r`, "\n", `\n`)

// textTo draws one line of cp1252 text on the baseline y.
func (d *Document) textTo(out *bytes.Buffer, x, y float64, f face, size float64, c color, text string) {
	if text == "" {
		return
	}
	drawTo(out, "rg", c.operands()...)
	out.WriteString("BT\n/" + f.name + " " + number(size) + " Tf\n")
	drawTo(out, "Td", x*point, (d.height-y)*point)
	out.WriteString("(" + escapes.Replace(text) + ") Tj\nET\n")
}

// cell draws one line inside a box, on the left or on the right.
func (d *Document) cell(x, y, w, h float64, f face, size float64, c color, text string, right bool) {
	text = encode(text)
	left := x + 1
	if right {
		left = x + w - 1 - measure(f, size, text)
	}
	d.textTo(d.current, left, baseline(y, h, size), f, size, c, text)
}

func baseline(y, h, size float64) float64 { return y + h/2 + 0.3*size/point }

// Title opens the first page. notice is empty for none.
func (d *Document) Title(title, meta, notice string) {
	d.addPage()
	width := d.UsableWidth()
	d.cell(margin, d.y, width, 7, bold, 14, ink, title, false)
	d.y += 7
	d.cell(margin, d.y, width, 5, regular, 7, slate, meta, false)
	d.y += 5
	if notice != "" {
		d.fill(margin, d.y+0.5, width, 5, color{255, 251, 235})
		d.cell(margin, d.y+0.5, width, 5, regular, 7, color{146, 64, 14}, notice, false)
		d.y += 6
	}
	d.stroke(slate, 0.5)
	d.rule(d.y+1, width)
	d.y += 4
}

// StartTable draws the header. The widths add up to UsableWidth.
func (d *Document) StartTable(headers []string, widths []float64) {
	d.widths, d.headers = widths, make([]string, len(headers))
	for i, header := range headers {
		d.headers[i] = encode(header)
	}
	d.header()
}

func (d *Document) bottom() float64 { return d.height - 15 }

func (d *Document) tableWidth() float64 {
	total := 0.0
	for _, w := range d.widths {
		total += w
	}
	return total
}

// wrapRow returns the lines of each cell and the height of the tallest one.
func (d *Document) wrapRow(f face, cells []string) (lines [][]string, height float64) {
	most := 1
	for i, width := range d.widths {
		cell := []string{""}
		if i < len(cells) {
			cell = wrap(f, d.size, cells[i], width-2*padX)
		}
		lines, most = append(lines, cell), max(most, len(cell))
	}
	return lines, float64(most)*d.line + 2*padY
}

func (d *Document) header() {
	lines, height := d.wrapRow(bold, d.headers)
	height++
	width := d.tableWidth()
	d.fill(margin, d.y, width, height, color{241, 245, 249})
	d.cells(lines, bold, ink)
	d.y += height
	d.stroke(border, 0.4)
	d.rule(d.y, width)
	d.rows = 0
}

// Row adds a row, on a new page when it does not fit in this one.
func (d *Document) Row(cells []string) {
	encoded := make([]string, len(cells))
	for i, cell := range cells {
		encoded[i] = encode(cell)
	}
	lines, height := d.wrapRow(regular, encoded)
	if d.y+height > d.bottom() {
		d.addPage()
		d.header()
	}
	width := d.tableWidth()
	if d.rows%2 == 1 {
		d.fill(margin, d.y, width, height, stripe)
	}
	d.rows++
	d.cells(lines, regular, body)
	d.y += height
	d.stroke(rule, 0.2)
	d.rule(d.y, width)
}

func (d *Document) cells(lines [][]string, f face, c color) {
	x := margin
	for i, cell := range lines {
		for n, line := range cell {
			d.textTo(d.current, x+padX, d.y+padY+float64(n)*d.line+d.line*0.72, f, d.size, c, line)
		}
		x += d.widths[i]
	}
}

// Totals draws the box of totals: a label and a value each.
func (d *Document) Totals(heading string, items [][2]string) {
	const rowHeight = 6.0
	height := 10 + float64(len(items))*rowHeight
	d.y += 8
	if d.y+height > d.bottom() {
		d.addPage()
	}
	width := d.UsableWidth()
	d.fill(margin, d.y, width, height, stripe)
	d.stroke(border, 0.2)
	d.draw("re", margin*point, (d.height-d.y-height)*point, width*point, height*point)
	d.draw("S")
	left, inner := margin+3, width-6
	d.cell(left, d.y+2, inner, 6, bold, 10, ink, heading, false)
	d.y += 8
	for _, item := range items {
		d.cell(left, d.y, inner*0.7, rowHeight, regular, 8, color{71, 85, 105}, item[0], false)
		d.cell(left+inner*0.7, d.y, inner*0.3, rowHeight, bold, 9, ink, item[1], true)
		d.y += rowHeight
	}
}

// wrap breaks cp1252 text into lines no wider than limit.
func wrap(f face, size float64, text string, limit float64) []string {
	fits := func(text string) bool { return measure(f, size, text) <= limit }
	if !strings.ContainsAny(text, "\r\n") && fits(text) {
		return []string{text}
	}
	var lines []string
	for paragraph := range strings.SplitSeq(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text), "\n") {
		line := ""
		for word := range strings.SplitSeq(paragraph, " ") {
			candidate := word
			if line != "" {
				candidate = line + " " + word
			}
			if fits(candidate) {
				line = candidate
				continue
			}
			if line != "" {
				lines = append(lines, line)
			}
			// A word wider than the column breaks anywhere.
			for len(word) > 1 && !fits(word) {
				n := 1
				for n < len(word) && fits(word[:n+1]) {
					n++
				}
				lines, word = append(lines, word[:n]), word[n:]
			}
			line = word
		}
		lines = append(lines, line)
		if len(lines) > maxLines {
			break
		}
	}
	if len(lines) <= maxLines {
		return lines
	}
	last := strings.TrimRight(lines[maxLines-1], " ")
	for last != "" && !fits(last+"...") {
		last = last[:len(last)-1]
	}
	return append(slices.Clone(lines[:maxLines-1]), last+"...")
}

// Finish writes the footers and returns the file.
func (d *Document) Finish(title string) []byte {
	if d.current == nil && len(d.pages) == 0 {
		d.addPage()
	}
	d.closePage()
	var kids strings.Builder
	for i, content := range d.pages {
		text := encode(strings.NewReplacer("{p}", strconv.Itoa(i+1), "{nb}", strconv.Itoa(len(d.pages))).Replace(d.pageText))
		var footer bytes.Buffer
		x := margin + (d.UsableWidth()-measure(regular, 8, text))/2
		d.textTo(&footer, x, baseline(d.height-10, 5, 8), regular, 8, color{148, 163, 184}, text)
		foot, page := d.stream(footer.Bytes(), ""), d.alloc()
		d.object(page, fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %s %s] /Contents [%d 0 R %d 0 R] /Resources << /Font << /F1 3 0 R /F2 4 0 R >> >> >>",
			number(d.width*point), number(d.height*point), content, foot))
		fmt.Fprintf(&kids, "%d 0 R ", page)
	}
	d.object(1, "<< /Type /Catalog /Pages 2 0 R >>")
	d.object(2, fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.TrimSpace(kids.String()), len(d.pages)))
	for id, name := range map[int]string{3: "Helvetica", 4: "Helvetica-Bold"} {
		d.object(id, "<< /Type /Font /Subtype /Type1 /BaseFont /"+name+" /Encoding /WinAnsiEncoding >>")
	}
	d.object(5, "<< /Creator (Ptah) /Title "+unicodeText(title)+" >>")

	start := d.out.Len()
	fmt.Fprintf(&d.out, "xref\n0 %d\n0000000000 65535 f \n", d.next)
	for id := 1; id < d.next; id++ {
		fmt.Fprintf(&d.out, "%010d 00000 n \n", d.offsets[id])
	}
	fmt.Fprintf(&d.out, "trailer\n<< /Size %d /Root 1 0 R /Info 5 0 R >>\nstartxref\n%d\n%%%%EOF\n", d.next, start)
	return d.out.Bytes()
}

func unicodeText(text string) string {
	var out strings.Builder
	out.WriteString("<FEFF")
	for _, unit := range utf16.Encode([]rune(text)) {
		fmt.Fprintf(&out, "%04X", unit)
	}
	return out.String() + ">"
}
