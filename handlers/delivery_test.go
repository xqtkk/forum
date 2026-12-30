package handlers

import (
	"compress/gzip"
	"encoding/xml"
	"forum/database"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCompressionAndCaching(t *testing.T) {
	page := Compress(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, strings.Repeat("<p>hello</p>", 200))
	}))
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("Accept-Encoding", "gzip, br")
	w := httptest.NewRecorder()
	page.ServeHTTP(w, r)
	if w.Header().Get("Content-Encoding") != "gzip" || w.Body.Len() > 500 {
		t.Fatalf("page not compressed: %q %d", w.Header().Get("Content-Encoding"), w.Body.Len())
	}
	zr, _ := gzip.NewReader(w.Body)
	body, _ := io.ReadAll(zr)
	if !strings.HasPrefix(string(body), "<p>hello</p>") {
		t.Fatal("compressed body is wrong")
	}
	image := Compress(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write([]byte("\x89PNG...."))
	}))
	w = httptest.NewRecorder()
	image.ServeHTTP(w, r)
	if w.Header().Get("Content-Encoding") != "" {
		t.Fatal("an image was compressed again")
	}
	r = httptest.NewRequest("GET", "/notifications/stream", nil)
	r.Header.Set("Accept-Encoding", "gzip")
	w = httptest.NewRecorder()
	page.ServeHTTP(w, r)
	if w.Header().Get("Content-Encoding") != "" {
		t.Fatal("the event stream was compressed")
	}
	static := StaticCache(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	for path, want := range map[string]string{"/static/app.css?v=10": "immutable", "/uploads/abc.png": "immutable", "/static/sw.js": "max-age=3600"} {
		w = httptest.NewRecorder()
		static.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if !strings.Contains(w.Header().Get("Cache-Control"), want) {
			t.Errorf("%s: %s", path, w.Header().Get("Cache-Control"))
		}
	}
}

func TestRobotsSitemapSecurityTxt(t *testing.T) {
	testDB(t)
	t.Setenv("PUBLIC_BASE_URL", "https://forum.example")
	w := httptest.NewRecorder()
	RobotsHandler(w, httptest.NewRequest("GET", "/robots.txt", nil))
	if !strings.Contains(w.Body.String(), "Disallow: /messages") || !strings.Contains(w.Body.String(), "Sitemap: https://forum.example/sitemap.xml") {
		t.Fatalf("robots: %s", w.Body.String())
	}
	addUser(t, "map@example.test", "mapper", "user")
	db, err := database.OpenDB()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.Exec("INSERT INTO posts(title,content,author_id,status) VALUES('Public','x',1,'published'),('Hidden','x',1,'pending')")
	w = httptest.NewRecorder()
	SitemapHandler(w, httptest.NewRequest("GET", "/sitemap.xml", nil))
	var set sitemapSet
	if err := xml.Unmarshal(w.Body.Bytes(), &set); err != nil {
		t.Fatal(err)
	}
	joined := w.Body.String()
	if !strings.Contains(joined, "https://forum.example/post?id=1") || strings.Contains(joined, "post?id=2") {
		t.Fatalf("sitemap: %s", joined)
	}
	t.Setenv("SECURITY_CONTACT", "security@forum.example")
	w = httptest.NewRecorder()
	SecurityTxtHandler(w, httptest.NewRequest("GET", "/.well-known/security.txt", nil))
	if !strings.Contains(w.Body.String(), "Contact: mailto:security@forum.example") || !strings.Contains(w.Body.String(), "Expires: ") {
		t.Fatalf("security.txt: %s", w.Body.String())
	}
}
