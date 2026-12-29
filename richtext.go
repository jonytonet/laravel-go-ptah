package ptah

import (
	"html"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The formatted text of a colsTipo "richtext" column.
//
// cleanRichText does not filter the HTML it receives: it writes a new one. The
// text goes out escaped, and only the tags of richTags go out, without the
// attributes they came with. So nothing that is not on the list gets through,
// whatever trick the source has.

// richTags are what comes in, and what goes out.
var richTags = map[string]string{
	"p": "p", "div": "p", "br": "br",
	"strong": "strong", "b": "strong", "em": "em", "i": "em", "u": "u", "s": "s", "strike": "s", "del": "s",
	"h1": "h2", "h2": "h2", "h3": "h3", "h4": "h3", "h5": "h3", "h6": "h3",
	"ul": "ul", "ol": "ol", "li": "li", "blockquote": "blockquote", "a": "a",
}

// richDropped leave with what is inside them.
var richDropped = []string{"script", "style", "template", "iframe", "noscript", "object", "svg", "math", "title", "textarea", "select", "xmp", "noembed", "noframes"}

const (
	richMaxDepth = 100
	richLetters  = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
	richSpace    = " \t\n\r\f"
	richExcerpt  = 120
)

var (
	richControls = regexp.MustCompile(`[\x00-\x08\x0B\x0C\x0E-\x1F\x7F]`)
	richInHref   = regexp.MustCompile(`[\x00-\x1F\x7F]`)
	richAnd      = regexp.MustCompile(`&(?:(?:#[0-9]{1,7}|#[xX][0-9a-fA-F]{1,6}|[A-Za-z][A-Za-z0-9]{1,31});)?`)
	richAddress  = regexp.MustCompile(`(?i)^(?:https?://|mailto:|tel:|/|#)`)
	richBreaks   = regexp.MustCompile(`<(?:br|/?(?:p|h2|h3|ul|ol|li|blockquote))>`)
	richAnyTag   = regexp.MustCompile(`<[^>]*>`)
	richParts    = regexp.MustCompile(`<(/?)([a-z0-9]+)[^>]*>|[^<]+`)
)

// cleanRichText is the same text with only the allowed tags; "" when there is
// no text in it.
func cleanRichText(source string) string {
	var out strings.Builder
	var stack []string
	closeTo := func(tag string) {
		for len(stack) > 0 {
			open := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			out.WriteString("</" + open + ">")
			if open == tag {
				return
			}
		}
	}
	closes := true
	for i := 0; i < len(source); {
		if source[i] != '<' {
			next := len(source)
			if n := strings.IndexByte(source[i:], '<'); n >= 0 {
				next = i + n
			}
			out.WriteString(escapeRichText(source[i:next]))
			i = next
			continue
		}
		if strings.HasPrefix(source[i:], "<!--") {
			end := strings.Index(source[i+4:], "-->")
			if end < 0 {
				break
			}
			i += end + 7
			continue
		}
		start := i + 1
		closing := start < len(source) && source[start] == '/'
		if closing {
			start++
		}
		var first byte
		if start < len(source) {
			first = source[start]
		}
		isTag := first != 0 && strings.IndexByte(richLetters, first) >= 0
		end := -1
		if isTag || first == '!' || first == '?' {
			if closes {
				end = richTagEnd(source, start)
			}
			closes = end >= 0
		}
		if end < 0 {
			out.WriteString("&lt;")
			i++
			continue
		}
		i = end + 1
		if !isTag {
			continue
		}

		rest := strings.TrimLeft(source[start:end], richLetters+"0123456789")
		name := strings.ToLower(source[start : end-len(rest)])
		if slices.Contains(richDropped, name) {
			if !closing {
				i = richCloses(source, i, name)
			}
			continue
		}
		tag, known := richTags[name]
		switch {
		case !known:
			continue
		case closing:
			if slices.Contains(stack, tag) {
				closeTo(tag)
			}
			continue
		case tag == "br":
			out.WriteString("<br>")
			continue
		case len(stack) >= richMaxDepth:
			continue
		}

		attributes := ""
		if tag == "a" {
			href, ok := richHref(rest)
			if !ok {
				continue
			}
			attributes = ` href="` + href + `" target="_blank" rel="noopener noreferrer"`
			if slices.Contains(stack, "a") {
				closeTo("a")
			}
		} else if tag == "li" && !slices.Contains(stack, "ul") && !slices.Contains(stack, "ol") {
			tag = "p"
		}
		if slices.Contains([]string{"p", "h2", "h3", "ul", "ol", "li", "blockquote"}, tag) {
			// A block ends the paragraph before it, and an item the one before it.
		blocks:
			for n := len(stack) - 1; n >= 0; n-- {
				switch open := stack[n]; {
				case tag == "li" && open == "li":
					closeTo(open)
					break blocks
				case open == "p" || open == "h2" || open == "h3":
					closeTo(open)
					if tag != "li" {
						break blocks
					}
				case slices.Contains([]string{"ul", "ol", "li", "blockquote"}, open):
					break blocks
				}
			}
		}
		stack = append(stack, tag)
		out.WriteString("<" + tag + attributes + ">")
	}
	closeTo("")
	if text := out.String(); plainRichText(text) != "" {
		return text
	}
	return ""
}

// richText is the text in one line, without any tag: what the export and the
// history show.
func richText(source string) string { return plainRichText(cleanRichText(source)) }

// richTextInline is the text in one line with only bold, italic, and underline:
// what the cell of the listing shows. The limit counts the letters, not the tags.
func richTextInline(source string, whole bool) string {
	clean := cleanRichText(source)
	cut := !whole && utf8.RuneCountInString(plainRichText(clean)) > richExcerpt
	var out strings.Builder
	var marks, open []string
	size, space := 0, false
parts:
	for _, part := range richParts.FindAllStringSubmatch(clean, -1) {
		switch part[2] {
		case "":
		case "s", "a":
			continue
		case "strong", "em", "u":
			if part[1] == "" {
				marks = append(marks, part[2])
			} else {
				marks = marks[:len(marks)-1]
			}
			continue
		default:
			space = true
			continue
		}
		for rest := html.UnescapeString(part[0]); rest != ""; {
			word := strings.TrimLeftFunc(rest, unicode.IsSpace)
			space = space || len(word) < len(rest)
			rest = ""
			if end := strings.IndexFunc(word, unicode.IsSpace); end >= 0 {
				word, rest = word[:end], word[end:]
			}
			if word == "" {
				break
			}
			gap := ""
			if space && size > 0 {
				gap = " "
			}
			if cut {
				if size+len(gap) >= richExcerpt {
					break parts
				}
				letters := []rune(word)
				word = string(letters[:min(len(letters), richExcerpt-size-len(gap))])
			}
			// The marks close and open around the words, never around a space alone.
			same := 0
			for same < min(len(open), len(marks)) && open[same] == marks[same] {
				same++
			}
			for _, mark := range slices.Backward(open[same:]) {
				out.WriteString("</" + mark + ">")
			}
			out.WriteString(gap)
			for _, mark := range marks[same:] {
				out.WriteString("<" + mark + ">")
			}
			open = slices.Clone(marks)
			out.WriteString(escapeHTML(word))
			size += len(gap) + utf8.RuneCountInString(word)
			space = false
		}
	}
	for _, mark := range slices.Backward(open) {
		out.WriteString("</" + mark + ">")
	}
	if cut {
		out.WriteString("…")
	}
	return out.String()
}

func plainRichText(clean string) string {
	text := richAnyTag.ReplaceAllString(richBreaks.ReplaceAllString(clean, " "), "")
	return strings.Join(strings.Fields(html.UnescapeString(text)), " ")
}

// richTagEnd is where the tag ends: a > inside quotes does not end it, unless
// the quote never closes.
func richTagEnd(source string, from int) int {
	for i := from; i < len(source); i++ {
		if source[i] == '>' {
			return i
		}
		if source[i] == '"' || source[i] == '\'' {
			quote := strings.IndexByte(source[i+1:], source[i])
			if quote < 0 {
				break
			}
			i += quote + 1
		}
	}
	if end := strings.IndexByte(source[from:], '>'); end >= 0 {
		return from + end
	}
	return -1
}

// richCloses is where the closing tag of name starts, or the end of source.
func richCloses(source string, from int, name string) int {
	for i := from; ; i++ {
		n := strings.Index(source[min(i, len(source)):], "</")
		if n < 0 {
			return len(source)
		}
		i += n
		if after := source[i+2:]; len(after) >= len(name) && strings.EqualFold(after[:len(name)], name) {
			return i
		}
	}
}

// richHref is the escaped address of a link; false when it is not one this
// text may have.
func richHref(attributes string) (string, bool) {
	for {
		attributes = strings.TrimLeft(attributes, richSpace+"/")
		if attributes == "" {
			return "", false
		}
		size := strings.IndexAny(attributes, richSpace+"/=")
		if size < 0 {
			size = len(attributes)
		}
		size = max(size, 1)
		name := strings.ToLower(attributes[:size])
		attributes = attributes[size:]
		value, given := strings.CutPrefix(strings.TrimLeft(attributes, richSpace), "=")
		if !given {
			continue
		}
		value = strings.TrimLeft(value, richSpace)
		if value != "" && (value[0] == '"' || value[0] == '\'') {
			value, attributes, _ = strings.Cut(value[1:], value[:1])
		} else {
			size := strings.IndexAny(value, richSpace)
			if size < 0 {
				size = len(value)
			}
			value, attributes = value[:size], value[size:]
		}
		if name != "href" {
			continue
		}
		value = strings.Trim(richInHref.ReplaceAllString(value, ""), " ")
		if !richAddress.MatchString(value) {
			return "", false
		}
		return strings.ReplaceAll(escapeRichText(value), `"`, "&quot;"), true
	}
}

// escapeRichText escapes a text and keeps the entities it already has.
func escapeRichText(text string) string {
	text = richAnd.ReplaceAllStringFunc(richControls.ReplaceAllString(text, ""), func(found string) string {
		if found == "&" {
			return "&amp;"
		}
		return found
	})
	return strings.NewReplacer("<", "&lt;", ">", "&gt;").Replace(text)
}

// tidy writes the formatted texts and the lines of a form again: on opening,
// since another person or an import wrote the record, and on saving, since the
// browser wrote the field. In a new record nil is a field nobody filled in.
func (cfg *screenConfig) tidy(data map[string]any, known bool) {
	for _, c := range cfg.form() {
		if value, given := data[c.field]; given && c.isRepeater() && (known || value != nil) {
			data[c.field] = c.repeaterRows(value)
		}
		if value, given := data[c.field]; given && c.isLinks() && (known || value != nil) {
			data[c.field] = linkItems(value)
		}
		if text, ok := data[c.field].(string); ok && c.kind == "richtext" {
			data[c.field] = cleanRichText(text)
		}
	}
}
