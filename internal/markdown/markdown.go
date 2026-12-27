// Package markdown turns the answers of the assistant into safe HTML.
package markdown

import (
	"bytes"
	"strings"
	"unicode"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

var converter = goldmark.New(
	goldmark.WithExtensions(extension.NewTable(extension.WithTableCellAlignMethod(extension.TableCellAlignStyle)), extension.Strikethrough, extension.TaskList),
	goldmark.WithParserOptions(parser.WithASTTransformers(util.Prioritized(unlink{}, 100))),
	goldmark.WithRendererOptions(html.WithHardWraps(), html.WithXHTML(), renderer.WithNodeRenderers(util.Prioritized(literalHTML{}, 100))),
)

// Render escapes the HTML of the text, and drops the links that run code.
func Render(source string) string {
	if strings.TrimSpace(source) == "" {
		return ""
	}
	var out bytes.Buffer
	if converter.Convert([]byte(source), &out) != nil {
		return ""
	}
	return compact(out.String())
}

// tags are written as the parser of laravel-rust-ptah does, so every version
// delivers the same HTML. The text has no tags: it was escaped.
var tags = strings.NewReplacer(
	"<table>\n<thead>\n<tr>\n", "<table><thead><tr>", "</th>\n", "</th>", "</tr>\n</thead>\n", "</tr></thead>", "<tr>\n", "<tr>", "</td>\n", "</td>",
	`<input checked="" disabled="" type="checkbox" /> `, "<input disabled=\"\" type=\"checkbox\" checked=\"\"/>\n",
	`<input disabled="" type="checkbox" /> `, "<input disabled=\"\" type=\"checkbox\"/>\n",
	"</tbody>\n</table>", "</tbody></table>", ` style="text-align:`, ` style="text-align: `,
)

// compact also leaves the quotes of the text as they are; only attributes need
// them escaped.
func compact(source string) string {
	var out strings.Builder
	rest := tags.Replace(source)
	for rest != "" {
		text, after, found := strings.Cut(rest, "<")
		out.WriteString(strings.ReplaceAll(text, "&quot;", `"`))
		if !found {
			break
		}
		tag, after, _ := strings.Cut(after, ">")
		out.WriteString("<" + tag + ">")
		rest = after
	}
	return out.String()
}

// unlink replaces an unsafe link or image by its text.
type unlink struct{}

func (unlink) Transform(document *ast.Document, reader text.Reader, _ parser.Context) {
	var unsafe []ast.Node
	_ = ast.Walk(document, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			switch n := node.(type) {
			case *ast.Link:
				if runsCode(n.Destination) {
					unsafe = append(unsafe, n)
				}
			case *ast.Image:
				if runsCode(n.Destination) {
					unsafe = append(unsafe, n)
				}
			case *ast.AutoLink:
				if runsCode(n.URL(reader.Source())) {
					unsafe = append(unsafe, n)
				}
			}
		}
		return ast.WalkContinue, nil
	})
	for _, node := range unsafe {
		parent := node.Parent()
		if link, ok := node.(*ast.AutoLink); ok {
			parent.InsertBefore(parent, node, ast.NewString(link.Label(reader.Source())))
		}
		for child := node.FirstChild(); child != nil; {
			next := child.NextSibling()
			parent.InsertBefore(parent, node, child)
			child = next
		}
		parent.RemoveChild(parent, node)
	}
}

func runsCode(link []byte) bool {
	clean := strings.ToLower(strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return -1
		}
		return r
	}, string(util.UnescapePunctuations(util.ResolveEntityNames(util.ResolveNumericReferences(link))))))
	for _, scheme := range []string{"javascript:", "data:", "vbscript:"} {
		if strings.HasPrefix(clean, scheme) {
			return true
		}
	}
	return false
}

// literalHTML shows the tags of the source instead of using them.
type literalHTML struct{}

func (literalHTML) RegisterFuncs(register renderer.NodeRendererFuncRegisterer) {
	register.Register(ast.KindRawHTML, func(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			writeEscaped(w, source, node.(*ast.RawHTML).Segments)
		}
		return ast.WalkSkipChildren, nil
	})
	register.Register(ast.KindHTMLBlock, func(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
		block := node.(*ast.HTMLBlock)
		if entering {
			writeEscaped(w, source, block.Lines())
		} else if block.HasClosure() {
			_, _ = w.Write(util.EscapeHTML(block.ClosureLine.Value(source)))
		}
		return ast.WalkContinue, nil
	})
}

func writeEscaped(w util.BufWriter, source []byte, lines *text.Segments) {
	for i := range lines.Len() {
		line := lines.At(i)
		_, _ = w.Write(util.EscapeHTML(line.Value(source)))
	}
}
