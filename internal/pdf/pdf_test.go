package pdf

import (
	"bytes"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestWrap(t *testing.T) {
	for _, x := range []struct {
		text  string
		width float64
		want  []string
	}{
		{"short", 30, []string{"short"}},
		{"a\r\nb\rc", 30, []string{"a", "b", "c"}},
		{"one two", 6, []string{"one", "two"}},
	} {
		if got := wrap(regular, 7, x.text, x.width); !slices.Equal(got, x.want) {
			t.Errorf("wrap(%q): got %q, want %q", x.text, got, x.want)
		}
	}
	long := wrap(regular, 7, strings.Repeat("word ", 80), 28)
	if len(long) != maxLines || !strings.HasSuffix(long[maxLines-1], "...") {
		t.Errorf("a long text: got %q", long)
	}
	if got := wrap(regular, 7, strings.Repeat("x", 60), 18); len(got) < 2 {
		t.Errorf("a word wider than the column was not broken: %q", got)
	}
	if got := encode("Ração € П"); got != "Ra\xe7\xe3o \x80 ?" {
		t.Errorf("encode: got %q", got)
	}
}

func TestDocument(t *testing.T) {
	d := New(true, 6.75, "Page {p} of {nb}")
	d.Title("Orders", "Date", "Limited")
	d.StartTable([]string{"CODE", "NAME"}, []float64{d.UsableWidth() / 3, d.UsableWidth() * 2 / 3})
	for i := range 400 {
		d.Row([]string{fmt.Sprint("ORD-", i), "Ração (premium)"})
	}
	d.Totals("Totals", [][2]string{{"Total", "1.00"}})
	file := d.Finish("Orders")
	pages := len(d.pages)
	if pages < 4 || !bytes.Contains(file, []byte(fmt.Sprintf("/Count %d", pages))) || !bytes.Contains(file, []byte(fmt.Sprintf("Page %d of %d", pages, pages))) {
		t.Fatalf("got %d pages", pages)
	}
	// Every offset of the table points at its object.
	_, tail, _ := bytes.Cut(file, []byte("xref\n0 "))
	for id, line := range strings.Split(string(tail), "\n")[1:d.next] {
		if id == 0 {
			continue
		}
		offset, err := strconv.Atoi(line[:10])
		if err != nil || !bytes.HasPrefix(file[offset:], []byte(fmt.Sprintf("%d 0 obj", id))) {
			t.Fatalf("object %d is not at %q", id, line)
		}
	}
}
