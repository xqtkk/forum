package handlers

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"forum/templates"
)

func TestLanguageChoice(t *testing.T) {
	for header, want := range map[string]string{
		"":                        langEN,
		"ru-RU,ru;q=0.9,en;q=0.8": langRU,
		"en-US,en;q=0.9,ru;q=0.8": langEN,
		"kk-KZ,kk;q=0.9":          langRU,
		"de-DE,de;q=0.9":          langEN,
		"de;q=1,ru;q=0.5":         langRU,
		"en;q=0.3, ru;q=0.7":      langRU,
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.Header.Set("Accept-Language", header)
		if got := requestLang(r); got != want {
			t.Errorf("%q: got %s, want %s", header, got, want)
		}
	}
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("Accept-Language", "ru")
	r.AddCookie(&http.Cookie{Name: langCookie, Value: "en"})
	if requestLang(r) != langEN {
		t.Fatal("the switch must win over the browser")
	}
}

func TestRussianPluralsAndPatterns(t *testing.T) {
	for n, want := range map[int]string{1: "голос", 2: "голоса", 5: "голосов", 11: "голосов", 21: "голос", 22: "голоса", 112: "голосов"} {
		if got := plural(langRU, n, "vote"); got != want {
			t.Errorf("%d: %s", n, got)
		}
	}
	if plural(langEN, 2, "reply") != "replies" || plural(langEN, 1, "vote") != "vote" {
		t.Fatal("English plurals")
	}
	if got := translate(langRU, "That code is not right. 3 tries left."); got != "Код неверный. Осталось попыток: 3." {
		t.Fatalf("pattern: %q", got)
	}
	if translate(langRU, "Something nobody translated") != "Something nobody translated" {
		t.Fatal("missing text must stay as it is")
	}
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	if got := relativeTimeIn(langRU, now.Add(-3*time.Minute), now); got != "3 минуты назад" {
		t.Fatalf("relative: %q", got)
	}
	if got := relativeTimeIn(langRU, time.Date(2026, 3, 8, 0, 0, 0, 0, time.UTC), now); got != "8 марта" {
		t.Fatalf("date: %q", got)
	}
}

func TestPagesInRussian(t *testing.T) {
	testDB(t)
	addUser(t, "ru@example.test", "ru_user", "user")
	cookie := loginCookie(t, "ru@example.test")
	render := func(h http.HandlerFunc, path string, c *http.Cookie) string {
		r := httptest.NewRequest("GET", "https://localhost:4000"+path, nil)
		r.Header.Set("Accept-Language", "ru-RU,ru")
		if c != nil {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		Localize(h).ServeHTTP(w, r)
		return w.Body.String()
	}
	home := render(HomeHandler, "/", cookie)
	if !strings.Contains(home, `<html lang="ru">`) || !strings.Contains(home, "Свежие обсуждения") || !strings.Contains(home, ">EN</a>") {
		t.Fatal("home page is not in Russian")
	}
	if page := render(LoginHandler, "/login", nil); !strings.Contains(page, "С возвращением") {
		t.Fatal("login page is not in Russian")
	}
	if page := render(PostHandler, "/post?id=999", cookie); !strings.Contains(page, "Пост не найден") {
		t.Fatal("error message is not translated")
	}
	// The switch sets a cookie and returns to the page it was pressed on.
	r := httptest.NewRequest("GET", "https://localhost:4000/lang?set=en", nil)
	r.Header.Set("Referer", "https://localhost:4000/post?id=3")
	w := httptest.NewRecorder()
	LangHandler(w, r)
	if w.Header().Get("Location") != "/post?id=3" || !strings.Contains(w.Header().Get("Set-Cookie"), "lang=en") {
		t.Fatalf("switch: %s %s", w.Header().Get("Location"), w.Header().Get("Set-Cookie"))
	}
	r = httptest.NewRequest("GET", "https://localhost:4000/lang?set=ru", nil)
	r.Header.Set("Referer", "https://evil.example/phish")
	w = httptest.NewRecorder()
	LangHandler(w, r)
	if w.Header().Get("Location") != "/" {
		t.Fatal("switch followed another site's address")
	}
}

// Every text a template asks to translate has a Russian version, so new
// English text does not slip into the Russian interface unnoticed.
func TestEveryTemplateTextIsTranslated(t *testing.T) {
	notWords := map[string]bool{"k7qm-x3vd": true, "you@example.com": true, "UTC": true, "ID": true, "Google": true, "GitHub": true, "Discord": true, "Switch to English": true}
	literal := regexp.MustCompile(`\{\{t ("(?:[^"\\]|\\.)*")`)
	var missing []string
	fs.WalkDir(templates.Files, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".html") {
			return err
		}
		body, _ := fs.ReadFile(templates.Files, path)
		for _, m := range literal.FindAllStringSubmatch(string(body), -1) {
			text, err := strconv.Unquote(m[1])
			if err != nil {
				t.Fatalf("%s: %s", path, m[1])
			}
			if _, ok := ruText[text]; !ok && !notWords[text] {
				missing = append(missing, path+": "+text)
			}
		}
		return nil
	})
	if len(missing) > 0 {
		t.Fatalf("%d texts have no Russian version:\n%s", len(missing), strings.Join(missing, "\n"))
	}
}
