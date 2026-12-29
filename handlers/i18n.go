package handlers

import (
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// The interface speaks English or Russian. Templates wrap their text in
// {{t "..."}}; messages from handlers go through the same dictionary
// (translations_ru.go), keyed by the English text. Anything missing from
// the dictionary is shown in English, so nothing ever disappears.

const (
	langEN     = "en"
	langRU     = "ru"
	langCookie = "lang"
)

// russianReaders are languages whose speakers usually read Russian more
// easily than English; their browsers get the Russian interface by default.
var russianReaders = map[string]bool{"ru": true, "be": true, "kk": true, "ky": true, "uz": true, "tg": true}

// requestLang picks the language: the switch in the header (a cookie) wins,
// then the browser's language list.
func requestLang(r *http.Request) string {
	if c, err := r.Cookie(langCookie); err == nil && (c.Value == langEN || c.Value == langRU) {
		return c.Value
	}
	type choice struct {
		lang string
		q    float64
	}
	best := choice{langEN, -1}
	for _, part := range strings.Split(r.Header.Get("Accept-Language"), ",") {
		fields := strings.Split(strings.TrimSpace(part), ";")
		tag := strings.ToLower(strings.TrimSpace(fields[0]))
		if tag == "" {
			continue
		}
		q := 1.0
		for _, f := range fields[1:] {
			if v, ok := strings.CutPrefix(strings.TrimSpace(f), "q="); ok {
				if parsed, err := strconv.ParseFloat(v, 64); err == nil {
					q = parsed
				}
			}
		}
		base, _, _ := strings.Cut(tag, "-")
		lang := ""
		switch {
		case base == "en":
			lang = langEN
		case russianReaders[base]:
			lang = langRU
		}
		if lang != "" && q > best.q {
			best = choice{lang, q}
		}
	}
	return best.lang
}

// langWriter carries the request's language to code that only has the
// ResponseWriter (page rendering, error pages).
type langWriter struct {
	http.ResponseWriter
	lang string
}

func (w *langWriter) Lang() string { return w.lang }
func (w *langWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
func (w *langWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Localize decides the language of each request.
func Localize(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lang := requestLang(r)
		w.Header().Add("Vary", "Accept-Language, Cookie")
		next.ServeHTTP(&langWriter{ResponseWriter: w, lang: lang}, r)
	})
}

// langOf finds the language attached to a ResponseWriter, English if none.
func langOf(w http.ResponseWriter) string {
	for w != nil {
		if l, ok := w.(interface{ Lang() string }); ok {
			return l.Lang()
		}
		u, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			break
		}
		w = u.Unwrap()
	}
	return langEN
}

// LangHandler switches the language from the header link and returns to
// the page it was on.
func LangHandler(w http.ResponseWriter, r *http.Request) {
	lang := r.URL.Query().Get("set")
	if lang != langEN && lang != langRU {
		ErrorHandler(w, "Unknown language", http.StatusBadRequest)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: langCookie, Value: lang, Path: "/", MaxAge: 365 * 24 * 3600, Secure: secureRequest(r), SameSite: http.SameSiteLaxMode})
	// Remember the choice for emails, too.
	if v := currentViewer(r); v.LoggedIn {
		if db, release, err := requestDB(r); err == nil {
			_, _ = db.Exec("UPDATE users SET lang=? WHERE id=?", lang, v.ID)
			release()
		}
	}
	next := r.URL.Query().Get("next")
	if next == "" {
		// Back to the page the switch was pressed on, if it is ours.
		if ref, err := url.Parse(r.Referer()); err == nil && ref.Host == r.Host {
			next = ref.RequestURI()
		}
	}
	http.Redirect(w, r, localNext(next), http.StatusSeeOther)
}

type pattern struct {
	re *regexp.Regexp
	ru string
}

var ruPatterns = func() []pattern {
	var list []pattern
	for en, ru := range ruText {
		if !strings.Contains(en, "%d") && !strings.Contains(en, "%s") {
			continue
		}
		expr := regexp.QuoteMeta(en)
		expr = strings.NewReplacer("%d", `(\d+)`, "%s", `(.+?)`).Replace(expr)
		list = append(list, pattern{regexp.MustCompile("^" + expr + "$"), ru})
	}
	return list
}()

// translate returns the text in the language, filling %d and %s from args
// or, for a message built elsewhere, from the matching English pattern.
func translate(lang, text string, args ...interface{}) string {
	if lang == langRU {
		if ru, ok := ruText[text]; ok {
			if len(args) > 0 {
				return fmt.Sprintf(ru, args...)
			}
			return ru
		}
		if len(args) == 0 {
			for _, p := range ruPatterns {
				if m := p.re.FindStringSubmatch(text); m != nil {
					values := make([]interface{}, len(m)-1)
					for i, v := range m[1:] {
						values[i] = v
					}
					return fmt.Sprintf(strings.ReplaceAll(p.ru, "%d", "%s"), values...)
				}
			}
		}
	}
	if len(args) > 0 {
		return fmt.Sprintf(text, args...)
	}
	return text
}

// plural picks the word form for n: English has two, Russian three.
func plural(lang string, n int, one string) string {
	if lang == langRU {
		if forms, ok := ruPlurals[one]; ok {
			m10, m100 := n%10, n%100
			switch {
			case m10 == 1 && m100 != 11:
				return forms[0]
			case m10 >= 2 && m10 <= 4 && (m100 < 12 || m100 > 14):
				return forms[1]
			default:
				return forms[2]
			}
		}
	}
	if n == 1 {
		return one
	}
	if many, ok := enPlurals[one]; ok {
		return many
	}
	return one + "s"
}

var enPlurals = map[string]string{"reply": "replies", "person": "people", "earlier version": "earlier versions"}

var ruMonthsShort = [...]string{"янв", "фев", "мар", "апр", "мая", "июн", "июл", "авг", "сен", "окт", "ноя", "дек"}

var ruMonths = [...]string{"января", "февраля", "марта", "апреля", "мая", "июня", "июля", "августа", "сентября", "октября", "ноября", "декабря"}

func relativeTimeIn(lang string, t, now time.Time) string {
	if lang != langRU {
		return relativeTime(t, now)
	}
	d := now.Sub(t)
	if d < 0 {
		d = 0
	}
	ago := func(n int, unit string) string { return fmt.Sprintf("%d %s назад", n, plural(lang, n, unit)) }
	switch {
	case d < time.Minute:
		return "только что"
	case d < time.Hour:
		return ago(int(d.Minutes()), "minute")
	case d < 24*time.Hour:
		return ago(int(d.Hours()), "hour")
	case d < 48*time.Hour:
		return "вчера"
	case d < 30*24*time.Hour:
		return ago(int(d.Hours()/24), "day")
	}
	if t.Year() == now.Year() {
		return fmt.Sprintf("%d %s", t.Day(), ruMonths[t.Month()-1])
	}
	return fmt.Sprintf("%d %s %d", t.Day(), ruMonths[t.Month()-1], t.Year())
}

func formatUTCIn(lang, value string) string {
	if lang != langRU {
		return formatUTC(value)
	}
	t, ok := parseUTC(value)
	if !ok {
		return value
	}
	if t.Year() >= 9999 {
		return "дальнейшего решения"
	}
	return fmt.Sprintf("%d %s %d %s UTC", t.Day(), ruMonths[t.Month()-1], t.Year(), t.Format("15:04"))
}

// pageFuncs are the template functions that depend on the language.
func pageFuncs(lang string) template.FuncMap {
	return template.FuncMap{
		"lang": func() string { return lang },
		"t": func(text interface{}, args ...interface{}) string {
			return translate(lang, fmt.Sprint(text), args...)
		},
		// tn: {{tn .Count "vote"}} gives "3 votes" / "3 голоса".
		"tn": func(n interface{}, one string) string {
			count, _ := strconv.Atoi(fmt.Sprint(n))
			return fmt.Sprintf("%d %s", count, plural(lang, count, one))
		},
		"when": func(value interface{}) template.HTML {
			t, ok := parseUTC(value)
			if !ok {
				return ""
			}
			iso := t.Format(time.RFC3339)
			exact := formatUTCIn(lang, t.Format("2006-01-02 15:04:05"))
			return template.HTML(fmt.Sprintf(`<time class="when" datetime="%s" title="%s">%s</time>`,
				template.HTMLEscapeString(iso), template.HTMLEscapeString(exact), template.HTMLEscapeString(relativeTimeIn(lang, t, time.Now().UTC()))))
		},
		"until": func(value string) string { return formatUTCIn(lang, value) },
		// plural: the word alone, for "{{.N}} {{plural .N "thread"}}".
		"plural": func(n interface{}, one string) string {
			count, _ := strconv.Atoi(fmt.Sprint(n))
			return plural(lang, count, one)
		},
	}
}

// localized gives a freshly parsed page the functions for w's language.
func localized(w http.ResponseWriter, tmpl *template.Template) *template.Template {
	return tmpl.Funcs(pageFuncs(langOf(w)))
}
