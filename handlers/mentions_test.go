package handlers

import "testing"

func TestRenderMentionsEscapesAndLinks(t *testing.T) {
	got := string(renderMentions(`<b>hi</b> @Alice & @ghost`, map[string]int{"alice": 7}))
	want := `&lt;b&gt;hi&lt;/b&gt; <a class="mention" href="/profile?id=7">@Alice</a> &amp; @ghost`
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}
