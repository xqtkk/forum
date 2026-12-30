package handlers

import (
	"strings"
	"testing"
)

func TestCodeHighlighting(t *testing.T) {
	out := string(renderMentions("Look:\n```go\nfunc main() { // start\n\tx := \"<b>\" + 42\n}\n```\ndone", nil))
	for _, want := range []string{
		`<pre class="code-block" data-lang="go">`,
		`<span class="tok-kw">func</span> <span class="tok-fn">main</span>`,
		`<span class="tok-com">// start</span>`,
		`<span class="tok-str">&#34;&lt;b&gt;&#34;</span>`,
		`<span class="tok-num">42</span>`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %s in\n%s", want, out)
		}
	}
	if strings.Contains(out, "<b>") {
		t.Fatal("HTML inside code was not escaped")
	}
	// An unknown word after ``` is code, not a language.
	out = string(renderMentions("```hello\nworld```", nil))
	if !strings.Contains(out, "<code>hello\nworld</code>") {
		t.Fatalf("unknown label: %s", out)
	}
	// Old one-line blocks still work.
	if out = string(renderMentions("```x := 1```", nil)); !strings.Contains(out, "<code>x := 1</code>") {
		t.Fatalf("one-line block: %s", out)
	}
	// Aliases and SQL keywords in any case.
	out = string(renderMentions("```SQL\nSelect * FROM t -- all\n```", nil))
	if !strings.Contains(out, `<span class="tok-kw">Select</span>`) || !strings.Contains(out, `<span class="tok-com">-- all</span>`) {
		t.Fatalf("sql: %s", out)
	}
	out = string(renderMentions("```py\n'''doc''' # note\n```", nil))
	if !strings.Contains(out, `tok-com">#`) {
		t.Fatalf("python: %s", out)
	}
	// Block comments, unterminated strings and multibyte text never break.
	for _, src := range []string{"```js\n/* привет */ let s = 'нет конца\n```", "```c\n/* open", "```go\n\"\\\n```"} {
		_ = renderMentions(src, nil)
	}
}

func TestQuotes(t *testing.T) {
	out := string(renderMentions("> first line\n> **second**\nmy answer\n>not spaced", nil))
	want := `<blockquote class="text-quote">first line` + "\n" + `<strong>second</strong></blockquote>my answer` + "\n" + `<blockquote class="text-quote">not spaced</blockquote>`
	if out != want {
		t.Fatalf("got  %q\nwant %q", out, want)
	}
	// Escaped and not a quote in the middle of a line.
	if out = string(renderMentions("a > b <script>", nil)); out != "a &gt; b &lt;script&gt;" {
		t.Fatalf("%q", out)
	}
	if got := plainText("> quoted\nreply"); got != "quoted\nreply" {
		t.Fatalf("excerpt %q", got)
	}
}

func TestCRLFCodeBlock(t *testing.T) {
	out := string(renderMentions("```go\r\nfunc x() {}\r\n```", nil))
	if !strings.Contains(out, `data-lang="go"`) || !strings.Contains(out, `tok-kw">func`) {
		t.Fatalf("CRLF fence not highlighted: %s", out)
	}
}
