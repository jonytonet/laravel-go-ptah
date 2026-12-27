package sheet

import (
	"bytes"
	"encoding/binary"
	"math"
	"unicode/utf16"

	"golang.org/x/text/encoding/charmap"
)

// An XLS file is a small file system (OLE) with a stream of records (BIFF8).
// Only the records with values matter here. A read outside the file panics,
// and Read turns that into an error.

var le = binary.LittleEndian

const lastSector = 0xFFFFFFF0

// oleStream returns the first stream with one of the names.
func oleStream(data []byte, names ...string) ([]byte, error) {
	if !bytes.HasPrefix(data, []byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}) || len(data) < 512 {
		return nil, errCorrupt
	}
	size, small := 1<<(le.Uint16(data[30:])&15), 1<<(le.Uint16(data[32:])&15)
	sector := func(n uint32) []byte { from := 512 + int(n)*size; return data[from:min(from+size, len(data))] }
	numbers := func(data []byte) (out []uint32) {
		for i := 0; i+4 <= len(data); i += 4 {
			out = append(out, le.Uint32(data[i:]))
		}
		return out
	}

	// The table of sectors: its first parts are in the header, and the others in
	// a chain of their own.
	parts := numbers(data[76:512])
	for next, seen := le.Uint32(data[68:]), 0; next < lastSector && seen < len(data)/size; seen++ {
		more := numbers(sector(next))
		parts, next = append(parts, more[:len(more)-1]...), more[len(more)-1]
	}
	var fat []uint32
	for _, n := range parts {
		if n < lastSector {
			fat = append(fat, numbers(sector(n))...)
		}
	}
	chain := func(n uint32) (out []byte) {
		for seen := 0; n < lastSector; n = fat[n] {
			if seen++; seen > len(fat) {
				panic(errCorrupt)
			}
			out = append(out, sector(n)...)
		}
		return out
	}

	directory := chain(le.Uint32(data[48:]))
	var root []byte
	for _, name := range names {
		for i := 0; i+128 <= len(directory); i += 128 {
			entry := directory[i : i+128]
			if i == 0 {
				root = entry
			}
			length := int(le.Uint16(entry[64:]))
			if length < 2 || length > 64 || utf16Text(entry[:length-2]) != name {
				continue
			}
			first, total := le.Uint32(entry[116:]), int(le.Uint32(entry[120:]))
			if total >= int(le.Uint32(data[56:])) {
				return chain(first)[:total], nil
			}
			// A short stream lives in the small sectors of the root.
			smallFAT, content := numbers(chain(le.Uint32(data[60:]))), chain(le.Uint32(root[116:]))
			var out []byte
			for seen := 0; first < lastSector && seen <= len(smallFAT); seen++ {
				out, first = append(out, content[int(first)*small:int(first+1)*small]...), smallFAT[first]
			}
			return out[:total], nil
		}
	}
	return nil, errCorrupt
}

func utf16Text(data []byte) string {
	units := make([]uint16, len(data)/2)
	for i := range units {
		units[i] = le.Uint16(data[2*i:])
	}
	return string(utf16.Decode(units))
}

const (
	recordFormula  = 0x06
	recordEOF      = 0x0A
	recordContinue = 0x3C
	recordSheet    = 0x85
	recordMulRK    = 0xBD
	recordSST      = 0xFC
	recordLabelSST = 0xFD
	recordNumber   = 0x203
	recordLabel    = 0x204
	recordBool     = 0x205
	recordString   = 0x207
	recordRK       = 0x27E
)

func readXLS(data []byte) ([][]any, error) {
	stream, err := oleStream(data, "Workbook", "Book")
	if err != nil {
		return nil, err
	}
	var shared []string
	start := -1
	for at := 0; at+4 <= len(stream); {
		kind, body, next := nextRecord(stream, at)
		switch kind {
		case recordSheet:
			if start < 0 && body[5] == 0 {
				start = int(le.Uint32(body))
			}
		case recordSST:
			segments := [][]byte{body}
			for next+4 <= len(stream) && le.Uint16(stream[next:]) == recordContinue {
				_, body, next = nextRecord(stream, next)
				segments = append(segments, body)
			}
			shared = sharedStrings(segments)
		}
		if at = next; kind == recordEOF {
			break
		}
	}
	if start < 0 {
		return nil, nil
	}

	var g grid
	row, column := 0, 0
	for at := start; at+4 <= len(stream); {
		kind, body, next := nextRecord(stream, at)
		at = next
		if kind == recordEOF {
			break
		}
		if kind == recordString {
			r := textReader{segments: [][]byte{body[2:]}}
			g.set(row, column, r.text(int(le.Uint16(body))))
			continue
		}
		if len(body) < 6 {
			continue
		}
		at, col := int(le.Uint16(body)), int(le.Uint16(body[2:]))
		value := body[min(6, len(body)):]
		switch kind {
		case recordNumber:
			g.set(at, col, number(math.Float64frombits(le.Uint64(value))))
		case recordRK:
			g.set(at, col, number(rk(le.Uint32(value))))
		case recordMulRK:
			for i := 4; i+6 <= len(body)-2; i += 6 {
				g.set(at, col+(i-4)/6, number(rk(le.Uint32(body[i+2:]))))
			}
		case recordLabelSST:
			g.set(at, col, shared[le.Uint32(value)])
		case recordLabel:
			r := textReader{segments: [][]byte{value[2:]}}
			g.set(at, col, r.text(int(le.Uint16(value))))
		case recordBool:
			if value[1] == 0 {
				g.set(at, col, value[0] == 1)
			}
		case recordFormula:
			if le.Uint16(value[6:]) != 0xFFFF {
				g.set(at, col, number(math.Float64frombits(le.Uint64(value))))
			} else if value[0] == 0 {
				// The text comes in the next record.
				row, column = at, col
			} else if value[0] == 1 {
				g.set(at, col, value[2] == 1)
			}
		}
	}
	return g.table()
}

func nextRecord(stream []byte, at int) (kind uint16, body []byte, next int) {
	size := int(le.Uint16(stream[at+2:]))
	return le.Uint16(stream[at:]), stream[at+4 : at+4+size], at + 4 + size
}

// rk is a number packed in 30 bits.
func rk(packed uint32) float64 {
	var f float64
	if packed&2 != 0 {
		f = float64(int32(packed) >> 2)
	} else {
		f = math.Float64frombits(uint64(packed&^3) << 32)
	}
	if packed&1 != 0 {
		f /= 100
	}
	return f
}

// textReader reads texts that may go on in the next segment, which begins
// with the width of the characters again.
type textReader struct {
	segments [][]byte
	at       int
}

func (r *textReader) bytes(n int) []byte {
	var out []byte
	for len(out) < n {
		if r.at == len(r.segments[0]) {
			r.segments, r.at = r.segments[1:], 0
		}
		take := min(n-len(out), len(r.segments[0])-r.at)
		out = append(out, r.segments[0][r.at:r.at+take]...)
		r.at += take
	}
	return out
}

func (r *textReader) text(length int) string {
	flags := r.bytes(1)[0]
	runs, extra := 0, 0
	if flags&8 != 0 {
		runs = int(le.Uint16(r.bytes(2)))
	}
	if flags&4 != 0 {
		extra = int(le.Uint32(r.bytes(4)))
	}
	out := ""
	for wide := flags&1 != 0; ; {
		width := 1
		if wide {
			width = 2
		}
		take := min(length, (len(r.segments[0])-r.at)/width)
		piece := r.segments[0][r.at : r.at+take*width]
		r.at += take * width
		if wide {
			out += utf16Text(piece)
		} else {
			text, _ := charmap.ISO8859_1.NewDecoder().Bytes(piece)
			out += string(text)
		}
		if length -= take; length == 0 {
			break
		}
		r.segments, r.at = r.segments[1:], 0
		wide = r.bytes(1)[0]&1 != 0
	}
	r.bytes(4*runs + extra)
	return out
}

func sharedStrings(segments [][]byte) []string {
	r := &textReader{segments: segments}
	count := int(le.Uint32(r.bytes(8)[4:]))
	var out []string
	for range count {
		out = append(out, r.text(int(le.Uint16(r.bytes(2)))))
	}
	return out
}
