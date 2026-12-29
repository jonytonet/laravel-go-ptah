package ptah

import (
	"strings"
	"testing"
)

// The same pairs run in the PHP and Rust ports.
func TestRichTextKeepsOnlyTheAllowedTags(t *testing.T) {
	const a = `target="_blank" rel="noopener noreferrer"`
	for from, to := range map[string]string{
		"<div>a <b>b</b> <i>c</i></div>":                                       "<p>a <strong>b</strong> <em>c</em></p>",
		`<p class="x" onclick='go(">")' style=color:red>a</p>`:                 "<p>a</p>",
		`a<script>alert("</p>")</script >b<SCRIPT>x`:                           "ab",
		"<img src=x onerror=alert(1)>a<svg onload=alert(1)><b>x</b></svg>":     "a",
		"a<!-- <b> -->b<!--":                                                   "ab",
		"1 < 2 & 3 > 2 <b":                                                     "1 &lt; 2 &amp; 3 &gt; 2 &lt;b",
		"&lt;b&gt; &amp;amp; &#60;i&#62; &x":                                   "&lt;b&gt; &amp;amp; &#60;i&#62; &amp;x",
		"<ul><li>a<li><b>b</ul>c</i>":                                          "<ul><li>a</li><li><strong>b</strong></li></ul>c",
		"<li>a</li>":                                                           "<p>a</p>",
		"<p>a<p>b<h1>c</h1>":                                                   "<p>a</p><p>b</p><h2>c</h2>",
		"<b>a<i>b</b>c</i>":                                                    "<strong>a<em>b</em></strong>c",
		`<a data-href="/no" HREF = "https://x.io/?a=1&b=2" onclick=go()>x</a>`: `<a href="https://x.io/?a=1&amp;b=2" ` + a + `>x</a>`,
		"<a href=/x>x</a>":                                                     `<a href="/x" ` + a + `>x</a>`,
		`<a href="javascript:alert(1)">x</a>`:                                  "x",
		"<a href=\"java&#115;cript:alert(1)\">x</a><a href=\" java\tscript:alert(1)\">y</a>": "xy",
		`<a href='/"><script>x'>x</a>`: `<a href="/&quot;&gt;&lt;script&gt;x" ` + a + `>x</a>`,
		`<a href="/a">a<a href="/b">b`: `<a href="/a" ` + a + `>a</a><a href="/b" ` + a + `>b</a>`,
		`<p title="a>b`:                "<p>b</p>",
		"<p><br></p><p>&nbsp;</p>":     "",
	} {
		if got := cleanRichText(from); got != to {
			t.Errorf("%s\n got %s\nwant %s", from, got, to)
		}
		if again := cleanRichText(to); again != to {
			t.Errorf("cleaning twice changes %s to %s", to, again)
		}
	}
	if got := richText("<h2>Ol&aacute;, voc&ecirc;</h2><ul><li>a</li><li><b>b</b></li></ul>1 &lt; 2"); got != "Olá, você a b 1 < 2" {
		t.Error(got)
	}
	if got := richTextInline(strings.Repeat("á", 130), false); got != strings.Repeat("á", 120)+"…" {
		t.Error(got)
	}
}

// The same pairs run in the PHP and Rust ports.
func TestTheCellKeepsBoldItalicAndUnderline(t *testing.T) {
	long := "<p>" + strings.Repeat("a", 116) + " <b>bold tail</b></p>"
	for from, to := range map[string]string{
		"<blockquote><p>Cobrar na segunda. <strong>teste</strong></p></blockquote>":               "Cobrar na segunda. <strong>teste</strong>",
		"<h2>T</h2><ul><li>a</li><li><i>b</i></li></ul><p><s>c</s> <a href='/x'><u>d</u></a></p>": "T a <em>b</em> c <u>d</u>",
		"<b> a <i>b</i> </b>c<b> </b>":                      "<strong>a <em>b</em></strong> c",
		"bo<b>ld</b><br><u>x&nbsp;y</u>":                    "bo<strong>ld</strong> <u>x y</u>",
		`<b onclick=x>1 &lt; 2 & "3"</b><script>x</script>`: "<strong>1 &lt; 2 &amp; &quot;3&quot;</strong>",
		long: strings.Repeat("a", 116) + " <strong>bol</strong>…",
		"<b>" + strings.Repeat("é", 119) + "</b> <u>x</u>": "<strong>" + strings.Repeat("é", 119) + "</strong>…",
		"<p> </p>": "",
	} {
		if got := richTextInline(from, false); got != to {
			t.Errorf("%s\n got %s\nwant %s", from, got, to)
		}
	}
	if got := richTextInline(long, true); !strings.HasSuffix(got, "<strong>bold tail</strong>") {
		t.Error(got)
	}
}
