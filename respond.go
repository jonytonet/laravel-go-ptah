package ptah

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"

	"go.laravel.com/web"
)

// ordered is an object whose keys a person sees in the order they were
// created, such as the names of the saved filters.
type ordered struct {
	keys   []string
	values map[string]any
}

func (o *ordered) set(key string, value any) {
	if o.values == nil {
		o.values = map[string]any{}
	}
	if _, known := o.values[key]; !known {
		o.keys = append(o.keys, key)
	}
	o.values[key] = value
}

// orderedOf takes pairs of key and value.
func orderedOf(pairs ...any) (out ordered) {
	for i := 0; i+1 < len(pairs); i += 2 {
		out.set(pairs[i].(string), pairs[i+1])
	}
	return out
}

func (o ordered) MarshalJSON() ([]byte, error) { return encodeJSON(o), nil }

func (o *ordered) remove(key string) {
	delete(o.values, key)
	o.keys = slices.DeleteFunc(o.keys, func(k string) bool { return k == key })
}

// keysAt returns the keys of a nested object in the order the document has
// them, which decoding to a map loses.
func keysAt(data []byte, path ...string) []string {
	for _, key := range path {
		var object map[string]json.RawMessage
		if json.Unmarshal(data, &object) != nil {
			return nil
		}
		data = object[key]
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if token, err := dec.Token(); err != nil || token != json.Delim('{') {
		return nil
	}
	var keys []string
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return keys
		}
		keys = append(keys, key.(string))
		var skipped json.RawMessage
		if dec.Decode(&skipped) != nil {
			return keys
		}
	}
	return keys
}

// encodeJSON writes canonical values. Objects keep the order of storedKeys, so
// a response is the same every time.
func encodeJSON(v any) []byte {
	var out bytes.Buffer
	writeJSON(&out, v)
	return out.Bytes()
}

func writeJSON(out *bytes.Buffer, v any) {
	object := func(keys []string, values map[string]any) {
		out.WriteByte('{')
		for i, key := range keys {
			if i > 0 {
				out.WriteByte(',')
			}
			writeJSON(out, key)
			out.WriteByte(':')
			writeJSON(out, values[key])
		}
		out.WriteByte('}')
	}
	switch x := v.(type) {
	case map[string]any:
		object(storedKeys(x), x)
	case ordered:
		object(x.keys, x.values)
	case []any:
		out.WriteByte('[')
		for i, item := range x {
			if i > 0 {
				out.WriteByte(',')
			}
			writeJSON(out, item)
		}
		out.WriteByte(']')
	case []string:
		writeJSON(out, listOf(x))
	default:
		enc := json.NewEncoder(out)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(v); err != nil {
			// Only canonical values get here; an infinite float is the exception.
			out.WriteString("null")
			return
		}
		out.Truncate(out.Len() - 1)
	}
}

func listOf[T any](items []T) []any {
	out := make([]any, len(items))
	for i, item := range items {
		out[i] = item
	}
	return out
}

// object is a JSON object of a response.
type object = map[string]any

func respond(v any) *web.Response { return web.JSON(json.RawMessage(encodeJSON(v))) }

func unprocessable(v any) *web.Response {
	return respond(v).WithStatus(http.StatusUnprocessableEntity)
}

// requestBody reads the JSON object of a request; any other body is an empty
// object.
func requestBody(r *web.Request) map[string]any {
	raw, err := r.JSON[json.RawMessage]()
	if err != nil {
		return map[string]any{}
	}
	body, _ := decodeJSON(raw)
	if m := asMap(body); m != nil {
		return m
	}
	return map[string]any{}
}

func requestQuery(r *web.Request) map[string]any { return parseQuery(r.URL.RawQuery) }

func failed(format string, err error) error { return fmt.Errorf("ptah: "+format+": %w", err) }
