package ptah

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
)

// Record holds the fields of a row or of a form, by column name.
//
// Its values are canonical: nil, bool, int64, float64, string, []any, and
// map[string]any. JSON read by the engine and rows read from the database both
// come in this shape, so a comparison never depends on where a value came from.
type Record = map[string]any

// decodeJSON reads one JSON document into canonical values. Integers stay
// int64: a float64 would lose the last digits of a large id.
func decodeJSON(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("ptah: unexpected data after the JSON document")
	}
	return canonical(v), nil
}

// canonical converts v, in place where it can, to the types [Record] documents.
func canonical(v any) any {
	switch x := v.(type) {
	case json.Number:
		if n, err := strconv.ParseInt(x.String(), 10, 64); err == nil {
			return n
		}
		if f, err := x.Float64(); err == nil {
			return f
		}
		return x.String()
	case int:
		return int64(x)
	case int32:
		return int64(x)
	case int16:
		return int64(x)
	case float32:
		return float64(x)
	case []any:
		for i := range x {
			x[i] = canonical(x[i])
		}
		return x
	case map[string]any:
		for k := range x {
			x[k] = canonical(x[k])
		}
		return x
	}
	return v
}

// scalarText is Scalar::text of ptah PHP: a boolean is "1" or "0", text and
// numbers are themselves, and anything else is empty.
func scalarText(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return jsonFloat(x)
	case bool:
		if x {
			return "1"
		}
		return "0"
	}
	return ""
}

// jsonFloat writes a float as its JSON does: 12.0 keeps the ".0".
func jsonFloat(f float64) string {
	if math.IsInf(f, 0) || math.IsNaN(f) {
		return ""
	}
	if f == math.Trunc(f) && math.Abs(f) < 1e16 {
		return strconv.FormatFloat(f, 'f', 1, 64)
	}
	return strconv.FormatFloat(f, 'g', -1, 64)
}

func isScalar(v any) bool {
	switch v.(type) {
	case string, int64, float64, bool:
		return true
	}
	return false
}

func asMap(v any) map[string]any { m, _ := v.(map[string]any); return m }

func asList(v any) []any { l, _ := v.([]any); return l }

// at walks nested objects; nil when a step is missing.
func at(v any, path ...string) any {
	for _, key := range path {
		v = asMap(v)[key]
	}
	return v
}

// textAt is the text of a key; empty when it is missing or not a scalar.
func textAt(v any, key string) string { return scalarText(asMap(v)[key]) }

// storedKeys returns the keys in the order PostgreSQL keeps them in a jsonb
// object: shorter keys first, then byte order. Go randomizes map iteration,
// and a person sees this order in the options of a select, so everything that
// walks a config goes through here.
func storedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b string) int {
		return cmp.Or(cmp.Compare(len(a), len(b)), cmp.Compare(a, b))
	})
	return keys
}

func intOf(v any) (int64, bool) {
	n, ok := v.(int64)
	return n, ok
}

// isFalse reports the values ptah accepts to turn a key off: false, "N", 0.
func isFalse(v any) bool {
	switch x := v.(type) {
	case bool:
		return !x
	case string:
		return x == "N" || x == "n" || x == "false" || x == "0"
	case int64:
		return x == 0
	}
	return false
}

// isTrue reports the values ptah accepts to turn a key on: true, "S", 1.
func isTrue(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return x == "S" || x == "s" || x == "true" || x == "1"
	case int64:
		return x == 1
	}
	return false
}

// ptahBool is the strict ptahBool of ptah PHP: true, "S", 1, "1".
func ptahBool(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return x == "S" || x == "1"
	case int64:
		return x == 1
	}
	return false
}

// truthyFilter is filter_var(..., FILTER_VALIDATE_BOOLEAN).
func truthyFilter(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case int64:
		return x == 1
	case string:
		switch strings.ToLower(strings.TrimSpace(x)) {
		case "1", "true", "on", "yes":
			return true
		}
	}
	return false
}

// flagOn is permissionFlagOn: a missing flag is on.
func flagOn(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case bool:
		return x
	}
	switch strings.ToLower(strings.TrimSpace(scalarText(v))) {
	case "false", "0", "no", "off":
		return false
	}
	return true
}

// phpEmpty is PHP's empty(): null, false, 0, 0.0, "", "0", [] and {}.
func phpEmpty(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case bool:
		return !x
	case int64:
		return x == 0
	case float64:
		return x == 0
	case string:
		return x == "" || x == "0"
	case []any:
		return len(x) == 0
	case map[string]any:
		return len(x) == 0
	}
	return false
}
