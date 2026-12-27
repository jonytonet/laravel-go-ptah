package ptah

import (
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// maxQueryDepth is deeper than any screen sends.
const maxQueryDepth = 8

// parseQuery reads a query string as PHP's parse_str does: filters[status]=a,
// f[id][]=1, advanced[0][field]=name. The @ptah-ui/kit sends the state of a
// listing that way.
func parseQuery(query string) map[string]any {
	root := map[string]any{}
	for pair := range strings.SplitSeq(query, "&") {
		if pair == "" {
			continue
		}
		rawKey, rawValue, _ := strings.Cut(pair, "=")
		base, path, ok := splitQueryKey(unescapeQuery(rawKey))
		if !ok {
			continue
		}
		insertQuery(root, append([]string{base}, path...), unescapeQuery(rawValue))
	}
	return asMap(listify(root))
}

func unescapeQuery(raw string) string {
	if text, err := url.QueryUnescape(raw); err == nil {
		return strings.ToValidUTF8(text, "\uFFFD")
	}
	// A stray % stays as it is, as PHP leaves it.
	var out strings.Builder
	for i := 0; i < len(raw); i++ {
		if raw[i] == '%' && i+2 < len(raw) {
			if n, err := strconv.ParseUint(raw[i+1:i+3], 16, 8); err == nil {
				out.WriteByte(byte(n))
				i += 2
				continue
			}
		}
		if raw[i] == '+' {
			out.WriteByte(' ')
			continue
		}
		out.WriteByte(raw[i])
	}
	return strings.ToValidUTF8(out.String(), "\uFFFD")
}

// splitQueryKey splits name[a][b][] into name and [a b ""].
func splitQueryKey(key string) (string, []string, bool) {
	open := strings.IndexByte(key, '[')
	if open < 0 {
		return key, nil, key != ""
	}
	if open == 0 {
		return "", nil, false
	}
	var path []string
	for rest := key[open:]; strings.HasPrefix(rest, "["); {
		end := strings.IndexByte(rest, ']')
		if end < 0 {
			break
		}
		path = append(path, rest[1:end])
		rest = rest[end+1:]
	}
	return key[:open], path, len(path) <= maxQueryDepth
}

func insertQuery(into map[string]any, path []string, value string) {
	key := path[0]
	if key == "" {
		key = nextQueryIndex(into)
	}
	if len(path) == 1 {
		into[key] = value
		return
	}
	child, ok := into[key].(map[string]any)
	if !ok {
		child = map[string]any{}
		into[key] = child
	}
	insertQuery(child, path[1:], value)
}

func nextQueryIndex(m map[string]any) string {
	next := uint64(0)
	for k := range m {
		if n, err := strconv.ParseUint(k, 10, 32); err == nil && n >= next {
			next = n + 1
		}
	}
	return strconv.FormatUint(next, 10)
}

// listify turns objects whose keys are 0..n into lists.
func listify(v any) any {
	m, ok := v.(map[string]any)
	if !ok {
		return v
	}
	for k := range m {
		m[k] = listify(m[k])
	}
	if len(m) == 0 {
		return m
	}
	list := make([]any, len(m))
	for i := range list {
		item, ok := m[strconv.Itoa(i)]
		if !ok {
			return m
		}
		list[i] = item
	}
	return list
}

// queryOrder returns the first keys inside name, as in f[status], in the order
// the query string has them. parseQuery returns a map, which has no order.
func queryOrder(query, name string) []string {
	var out []string
	for pair := range strings.SplitSeq(query, "&") {
		key, _, _ := strings.Cut(pair, "=")
		base, path, ok := splitQueryKey(unescapeQuery(key))
		if ok && base == name && len(path) > 0 && !slices.Contains(out, path[0]) {
			out = append(out, path[0])
		}
	}
	return out
}
