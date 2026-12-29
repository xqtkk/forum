package handlers

import (
	"strings"
	"testing"
)

func TestRichTextFormatting(t *testing.T) {
	ids := map[string]int{"alice": 3}
	cases := map[string]string{
		"**bold** and *it*":               "<strong>bold</strong> and <em>it</em>",
		"use `go test` @alice":            `use <code>go test</code> <a class="mention" href="/profile?id=3">@alice</a>`,
		"```\n<b>x</b>\n```":              `<pre class="code-block"><code>&lt;b&gt;x&lt;/b&gt;</code></pre>`,
		"see https://go.dev/doc?a=1&b=2.": `see <a href="https://go.dev/doc?a=1&amp;b=2" rel="nofollow noopener noreferrer" target="_blank">https://go.dev/doc?a=1&amp;b=2</a>.`,
		"2*3*4 and a * b *":               "2*3*4 and a * b *",
		"`**not bold**`":                  "<code>**not bold**</code>",
		"mail me@alice.com":               "mail me@alice.com",
	}
	for in, want := range cases {
		if got := string(renderMentions(in, ids)); got != want {
			t.Errorf("%q\n got  %s\n want %s", in, got, want)
		}
	}
}

func TestRichTextIsSafe(t *testing.T) {
	attacks := []string{
		`<script>alert(1)</script>`,
		`https://x.test/"onmouseover="alert(1)`,
		`https://x.test/'><img src=x onerror=alert(1)>`,
		`javascript:alert(1)`,
		"**<img src=x onerror=alert(1)>**",
		"`</code><script>alert(1)</script>`",
	}
	for _, in := range attacks {
		got := string(renderMentions(in, nil))
		if strings.Contains(got, "<script") || strings.Contains(got, "<img") || strings.Contains(got, `"onmouseover`) || strings.Contains(got, `href="javascript`) {
			t.Fatalf("unsafe output for %q: %s", in, got)
		}
	}
	if got := plainText("**Hi** `there` *you*"); got != "Hi there you" {
		t.Fatalf("plainText: %q", got)
	}
}
