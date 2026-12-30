package handlers

import (
	"fmt"
	"html/template"
	"regexp"
	"strconv"
	"strings"
)

// Light formatting for posts and comments, built on escaped text so that no
// user-written HTML ever reaches the page:
//
//	**bold**  *italic*  `inline code`  ```code block``` (```go … ``` highlights)
//	> quoted lines
//	http(s) links become clickable, @user links to the profile.
//
// Line breaks are kept by CSS (white-space: pre-wrap).
var (
	codeBlockPattern  = regexp.MustCompile("(?s)```(?:([A-Za-z0-9+#-]{1,15})[ \\t]*\\n|\\n)?(.*?)```")
	inlineCodePattern = regexp.MustCompile("`([^`\\n]+)`")
	// Runs on escaped text: stop at any entity except &amp; so quotes and
	// angle brackets never become part of a link.
	linkPattern   = regexp.MustCompile(`https?://(?:[^\s&<]|&amp;)+`)
	boldPattern   = regexp.MustCompile(`\*\*([^\s*](?:[^*\n]*[^\s*])?)\*\*`)
	italicPattern = regexp.MustCompile(`(^|[^*\w])\*([^\s*](?:[^*\n]*[^\s*])?)\*`)
	// Same rule as database.FindMentions, applied to escaped text.
	escapedMentionPattern = regexp.MustCompile(`(^|[^A-Za-z0-9_@&#;])@([A-Za-z0-9_]{3,20})\b`)
	placeholderPattern    = regexp.MustCompile("\x00(\\d+)\x00")
	markerPattern         = regexp.MustCompile("```|\\*\\*|`")
)

// renderMentions renders text with formatting, links and @mentions of the
// users in ids (lower-cased username → ID).
func renderMentions(text string, ids map[string]int) template.HTML {
	// Browsers send text boxes with CRLF line ends.
	text = strings.ReplaceAll(text, "\r\n", "\n")
	var out strings.Builder
	last := 0
	for _, m := range codeBlockPattern.FindAllStringSubmatchIndex(text, -1) {
		out.WriteString(renderQuotes(text[last:m[0]], ids))
		label, lang := "", ""
		if m[2] >= 0 {
			label = text[m[2]:m[3]]
			lang = codeLanguageName(label)
		}
		code := strings.TrimRight(text[m[4]:m[5]], "\n")
		if lang != "" {
			out.WriteString(`<pre class="code-block" data-lang="` + template.HTMLEscapeString(strings.ToLower(label)) + `"><code>` + highlightCode(code, lang) + `</code></pre>`)
		} else {
			if label != "" {
				// Not a language after all: the word was the first line of code.
				code = label + "\n" + code
			}
			out.WriteString(`<pre class="code-block"><code>` + template.HTMLEscapeString(code) + `</code></pre>`)
		}
		last = m[1]
	}
	out.WriteString(renderQuotes(text[last:], ids))
	return template.HTML(out.String())
}

// renderQuotes turns runs of lines starting with "> " into a blockquote.
func renderQuotes(text string, ids map[string]int) string {
	if !strings.Contains(text, ">") {
		return renderInline(text, ids)
	}
	var out, plain strings.Builder
	var quote []string
	flushPlain := func() {
		if plain.Len() > 0 {
			out.WriteString(renderInline(plain.String(), ids))
			plain.Reset()
		}
	}
	flushQuote := func() {
		if len(quote) > 0 {
			out.WriteString(`<blockquote class="text-quote">` + renderInline(strings.Join(quote, "\n"), ids) + `</blockquote>`)
			quote = nil
		}
	}
	lines := strings.SplitAfter(text, "\n")
	for _, line := range lines {
		body := strings.TrimRight(line, "\r\n")
		if rest, ok := strings.CutPrefix(body, ">"); ok {
			flushPlain()
			quote = append(quote, strings.TrimPrefix(rest, " "))
			continue
		}
		// The line break right after a quote is the quote's own.
		if len(quote) > 0 {
			flushQuote()
			if body == "" && line != "" {
				continue
			}
		}
		plain.WriteString(line)
	}
	flushQuote()
	flushPlain()
	return out.String()
}

func renderInline(text string, ids map[string]int) string {
	var out strings.Builder
	last := 0
	for _, m := range inlineCodePattern.FindAllStringSubmatchIndex(text, -1) {
		out.WriteString(renderPlain(text[last:m[0]], ids))
		out.WriteString("<code>" + template.HTMLEscapeString(text[m[2]:m[3]]) + "</code>")
		last = m[1]
	}
	out.WriteString(renderPlain(text[last:], ids))
	return out.String()
}

func renderPlain(text string, ids map[string]int) string {
	s := template.HTMLEscapeString(text)
	var saved []string
	keep := func(html string) string {
		saved = append(saved, html)
		return fmt.Sprintf("\x00%d\x00", len(saved)-1)
	}
	s = linkPattern.ReplaceAllStringFunc(s, func(link string) string {
		trail := ""
		for len(link) > 0 && strings.ContainsRune(".,;:!?)", rune(link[len(link)-1])) {
			trail = link[len(link)-1:] + trail
			link = link[:len(link)-1]
		}
		return keep(`<a href="`+link+`" rel="nofollow noopener noreferrer" target="_blank">`+link+`</a>`) + trail
	})
	s = escapedMentionPattern.ReplaceAllStringFunc(s, func(match string) string {
		parts := escapedMentionPattern.FindStringSubmatch(match)
		id, ok := ids[strings.ToLower(parts[2])]
		if !ok {
			return match
		}
		return parts[1] + keep(`<a class="mention" href="/profile?id=`+strconv.Itoa(id)+`">@`+parts[2]+`</a>`)
	})
	s = boldPattern.ReplaceAllString(s, "<strong>$1</strong>")
	s = italicPattern.ReplaceAllString(s, "$1<em>$2</em>")
	return placeholderPattern.ReplaceAllStringFunc(s, func(p string) string {
		i, _ := strconv.Atoi(strings.Trim(p, "\x00"))
		return saved[i]
	})
}

// quotePrefix finds "> " at the start of a line.
var quotePrefix = regexp.MustCompile(`(?m)^> ?`)

// plainText drops formatting markers, for short excerpts.
func plainText(text string) string {
	text = quotePrefix.ReplaceAllString(text, "")
	text = markerPattern.ReplaceAllString(text, "")
	return italicPattern.ReplaceAllString(text, "$1$2")
}
