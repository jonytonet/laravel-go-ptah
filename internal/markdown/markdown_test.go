package markdown

import "testing"

func TestRender(t *testing.T) {
	for source, want := range map[string]string{
		"  ":                        "",
		"**a**\nb":                  "<p><strong>a</strong><br />\nb</p>\n",
		"- a\n- b":                  "<ul>\n<li>a</li>\n<li>b</li>\n</ul>\n",
		"x <b>y</b>":                "<p>x &lt;b&gt;y&lt;/b&gt;</p>\n",
		"<script>alert(1)</script>": "&lt;script&gt;alert(1)&lt;/script&gt;",
		"[x](javascript:alert(1))":  "<p>x</p>\n",
		"[x](java&#115;cript:a)":    "<p>x</p>\n",
		"<javascript:alert(1)>":     "<p>javascript:alert(1)</p>\n",
		"![x](data:image/png,a)":    "<p>x</p>\n",
		"[x](https://a.test)":       "<p><a href=\"https://a.test\">x</a></p>\n",
		"\"a\" & b":                 "<p>\"a\" &amp; b</p>\n",
		"|a|b|\n|:-|-|\n|1|2|":      "<table><thead><tr><th style=\"text-align: left\">a</th><th>b</th></tr></thead><tbody>\n<tr><td style=\"text-align: left\">1</td><td>2</td></tr>\n</tbody></table>\n",
		"~~a~~":                     "<p><del>a</del></p>\n",
	} {
		if got := Render(source); got != want {
			t.Errorf("Render(%q) = %q, want %q", source, got, want)
		}
	}
}
