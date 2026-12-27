package ptah

import (
	"cmp"
	"math"
	"slices"
	"strings"
)

// aggregate computes a total row by row, with the rules of SQL: nulls do not
// count, and the sum of nothing is zero. The subtotals of a break use it.
type aggregate struct {
	kind    string
	sum     float64
	count   int64
	numbers int64
	best    any
}

// newAggregate is nil for a name that is not an aggregate.
func newAggregate(name string) *aggregate {
	name = strings.ToLower(strings.TrimSpace(name))
	if !slices.Contains(aggregateFunctions, name) {
		return nil
	}
	return &aggregate{kind: name}
}

func (a *aggregate) push(v any) {
	if !isScalar(v) {
		return
	}
	a.count++
	number := isNumeric(v)
	if number {
		a.numbers++
		a.sum += floatOf(v)
	}
	if a.kind != "min" && a.kind != "max" {
		return
	}
	order := 0
	switch {
	case a.best == nil:
		a.best = v
		return
	case number && isNumeric(a.best):
		order = cmp.Compare(floatOf(v), floatOf(a.best))
	default:
		order = cmp.Compare(scalarText(v), scalarText(a.best))
	}
	if a.kind == "min" && order < 0 || a.kind == "max" && order > 0 {
		a.best = v
	}
}

// value is nil when there is nothing to show.
func (a *aggregate) value() any {
	switch a.kind {
	case "sum":
		return shortNumber(a.sum)
	case "count":
		return a.count
	case "avg":
		if a.numbers == 0 {
			return nil
		}
		return shortNumber(math.Round(a.sum/float64(a.numbers)*100) / 100)
	}
	if isNumeric(a.best) {
		return shortNumber(floatOf(a.best))
	}
	return a.best
}

// shortNumber is an int64 when the number is whole.
func shortNumber(n float64) any {
	if n == math.Trunc(n) && math.Abs(n) < 9e15 {
		return int64(n)
	}
	return n
}
