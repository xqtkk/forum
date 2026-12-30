package handlers

import (
	"html/template"
	"strings"
	"unicode"
)

// Code blocks may name their language on the opening line (```go). The
// highlighter is a small tokenizer: comments, strings, numbers and keywords
// get a class, everything else stays plain. It never needs to be perfect —
// only readable — and it works on raw text, escaping as it writes.

type codeLanguage struct {
	keywords     map[string]bool
	lineComments []string
	blockComment [2]string
	quotes       string
}

func words(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(s) {
		m[w] = true
	}
	return m
}

var cLike = codeLanguage{lineComments: []string{"//"}, blockComment: [2]string{"/*", "*/"}, quotes: "\"'`"}

var codeLanguages = map[string]codeLanguage{
	"go":     {keywords: words("break case chan const continue default defer else fallthrough for func go goto if import interface map package range return select struct switch type var nil true false iota append len cap make new panic recover error string int int64 float64 bool byte rune any"), lineComments: cLike.lineComments, blockComment: cLike.blockComment, quotes: cLike.quotes},
	"js":     {keywords: words("async await break case catch class const continue debugger default delete do else export extends finally for from function if import in instanceof let new of return static super switch this throw try typeof var void while yield null undefined true false NaN"), lineComments: cLike.lineComments, blockComment: cLike.blockComment, quotes: cLike.quotes},
	"python": {keywords: words("and as assert async await break class continue def del elif else except finally for from global if import in is lambda nonlocal not or pass raise return try while with yield None True False self print len range"), lineComments: []string{"#"}, quotes: "\"'"},
	"c":      {keywords: words("auto break case char const continue default do double else enum extern float for goto if inline int long register return short signed sizeof static struct switch typedef union unsigned void volatile while NULL true false bool include define class public private protected virtual template typename namespace using new delete this std cout cin endl nullptr"), lineComments: cLike.lineComments, blockComment: cLike.blockComment, quotes: "\"'"},
	"java":   {keywords: words("abstract boolean break byte case catch char class continue default do double else enum extends final finally float for if implements import instanceof int interface long new null package private protected public return short static super switch this throw throws try void while true false var String"), lineComments: cLike.lineComments, blockComment: cLike.blockComment, quotes: "\"'"},
	"sql":    {keywords: words("select from where and or not insert into values update set delete create table index view drop alter add column primary key foreign references join left right inner outer on group by order having limit offset as distinct union all null is in like between case when then else end exists default unique integer text real blob begin commit rollback pragma"), lineComments: []string{"--"}, blockComment: cLike.blockComment, quotes: "'\""},
	"bash":   {keywords: words("if then else elif fi for while until do done case esac in function return export local echo exit set unset source cd sudo"), lineComments: []string{"#"}, quotes: "\"'"},
	"json":   {keywords: words("true false null"), quotes: "\""},
	"css":    {keywords: words("important"), blockComment: cLike.blockComment, quotes: "\"'"},
	"rust":   {keywords: words("as async await break const continue crate else enum extern false fn for if impl in let loop match mod move mut pub ref return self Self static struct super trait true type unsafe use where while Some None Ok Err String Vec"), lineComments: cLike.lineComments, blockComment: cLike.blockComment, quotes: "\""},
}

// languageAliases maps the names people type to a highlighter.
var languageAliases = map[string]string{
	"golang": "go", "javascript": "js", "ts": "js", "typescript": "js", "jsx": "js", "tsx": "js",
	"py": "python", "python3": "python", "cpp": "c", "c++": "c", "h": "c", "cs": "java", "csharp": "java",
	"kotlin": "java", "kt": "java", "sh": "bash", "shell": "bash", "zsh": "bash", "console": "bash",
	"sqlite": "sql", "postgres": "sql", "mysql": "sql", "rs": "rust", "scss": "css",
}

// codeLanguageName returns the canonical name for a fence label, or "".
func codeLanguageName(label string) string {
	label = strings.ToLower(strings.TrimSpace(label))
	if a, ok := languageAliases[label]; ok {
		label = a
	}
	if _, ok := codeLanguages[label]; ok {
		return label
	}
	return ""
}

// highlightCode returns escaped HTML for code in the given language.
func highlightCode(code, lang string) string {
	l, ok := codeLanguages[lang]
	if !ok {
		return template.HTMLEscapeString(code)
	}
	var out strings.Builder
	span := func(class, text string) {
		out.WriteString(`<span class="tok-` + class + `">` + template.HTMLEscapeString(text) + `</span>`)
	}
	src := []rune(code)
	n := len(src)
	hasPrefix := func(i int, p string) bool {
		return p != "" && strings.HasPrefix(string(src[i:min(n, i+len([]rune(p)))]), p)
	}
	for i := 0; i < n; {
		c := src[i]
		// Comments.
		matched := false
		for _, lc := range l.lineComments {
			if hasPrefix(i, lc) {
				j := i
				for j < n && src[j] != '\n' {
					j++
				}
				span("com", string(src[i:j]))
				i, matched = j, true
				break
			}
		}
		if matched {
			continue
		}
		if l.blockComment[0] != "" && hasPrefix(i, l.blockComment[0]) {
			j := i + len([]rune(l.blockComment[0]))
			for ; j < n; j++ {
				if hasPrefix(j, l.blockComment[1]) {
					j += len([]rune(l.blockComment[1]))
					break
				}
			}
			span("com", string(src[i:min(j, n)]))
			i = min(j, n)
			continue
		}
		// Strings (a backslash escapes the next character).
		if strings.ContainsRune(l.quotes, c) {
			j := i + 1
			for j < n && src[j] != c {
				if src[j] == '\\' {
					j++
				}
				if c != '`' && j < n && src[j] == '\n' {
					break
				}
				j++
			}
			j = min(j+1, n)
			span("str", string(src[i:j]))
			i = j
			continue
		}
		// Numbers.
		if unicode.IsDigit(c) && (i == 0 || !isWordRune(src[i-1])) {
			j := i
			for j < n && (isWordRune(src[j]) || src[j] == '.') {
				j++
			}
			span("num", string(src[i:j]))
			i = j
			continue
		}
		// Words: keywords, or a function name before "(".
		if isWordRune(c) {
			j := i
			for j < n && isWordRune(src[j]) {
				j++
			}
			w := string(src[i:j])
			switch {
			case l.keywords[w] || (lang == "sql" && l.keywords[strings.ToLower(w)]):
				span("kw", w)
			case j < n && src[j] == '(':
				span("fn", w)
			default:
				out.WriteString(template.HTMLEscapeString(w))
			}
			i = j
			continue
		}
		out.WriteString(template.HTMLEscapeString(string(c)))
		i++
	}
	return out.String()
}

func isWordRune(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) }
