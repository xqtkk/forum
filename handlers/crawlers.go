package handlers

import (
	"encoding/xml"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
)

// RobotsHandler tells search engines what to skip: personal and admin
// pages have nothing for them.
func RobotsHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	var b strings.Builder
	b.WriteString("User-agent: *\n")
	for _, p := range []string{"/settings", "/account/", "/messages", "/notifications", "/bookmarks", "/my-posts", "/liked-posts", "/activity-page",
		"/moderation", "/reports", "/requests", "/categories", "/users", "/audit", "/stats", "/banned-words", "/login", "/register", "/lang", "/search"} {
		b.WriteString("Disallow: " + p + "\n")
	}
	b.WriteString("\nSitemap: " + baseURL() + "/sitemap.xml\n")
	fmt.Fprint(w, b.String())
}

type sitemapURL struct {
	Loc     string `xml:"loc"`
	LastMod string `xml:"lastmod,omitempty"`
}

type sitemapSet struct {
	XMLName xml.Name     `xml:"urlset"`
	NS      string       `xml:"xmlns,attr"`
	URLs    []sitemapURL `xml:"url"`
}

// SitemapHandler lists the feed, the categories and the newest published
// posts for search engines.
func SitemapHandler(w http.ResponseWriter, r *http.Request) {
	db, release, err := requestDB(r)
	if err != nil {
		http.Error(w, "Database error", http.StatusInternalServerError)
		return
	}
	defer release()
	base := baseURL()
	set := sitemapSet{NS: "http://www.sitemaps.org/schemas/sitemap/0.9", URLs: []sitemapURL{{Loc: base + "/"}}}
	if rows, err := db.Query("SELECT id FROM categories ORDER BY id"); err == nil {
		for rows.Next() {
			var id int
			if rows.Scan(&id) == nil {
				set.URLs = append(set.URLs, sitemapURL{Loc: fmt.Sprintf("%s/?category_id=%d", base, id)})
			}
		}
		rows.Close()
	}
	rows, err := db.Query(`SELECT id,COALESCE(updated_at,created_at) FROM posts WHERE status='published' ORDER BY created_at DESC LIMIT 5000`)
	if err != nil {
		http.Error(w, "Database error", http.StatusInternalServerError)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id int
		var changed string
		if err = rows.Scan(&id, &changed); err != nil {
			http.Error(w, "Database error", http.StatusInternalServerError)
			return
		}
		u := sitemapURL{Loc: fmt.Sprintf("%s/post?id=%d", base, id)}
		if t, ok := parseUTC(changed); ok {
			u.LastMod = t.Format("2006-01-02")
		}
		set.URLs = append(set.URLs, u)
	}
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	fmt.Fprint(w, xml.Header)
	enc := xml.NewEncoder(w)
	enc.Indent("", " ")
	_ = enc.Encode(set)
}

// SecurityTxtHandler publishes how to report a vulnerability (RFC 9116).
// SECURITY_CONTACT sets the address; otherwise the forum's sender address
// is used.
func SecurityTxtHandler(w http.ResponseWriter, r *http.Request) {
	contact := strings.TrimSpace(os.Getenv("SECURITY_CONTACT"))
	if contact == "" {
		from := os.Getenv("SMTP_FROM")
		if start, end := strings.Index(from, "<"), strings.Index(from, ">"); start >= 0 && end > start {
			from = from[start+1 : end]
		}
		contact = strings.TrimSpace(from)
	}
	if contact == "" {
		http.NotFound(w, r)
		return
	}
	if !strings.Contains(contact, ":") {
		contact = "mailto:" + contact
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprintf(w, "Contact: %s\nExpires: %s\nPreferred-Languages: ru, en\nCanonical: %s/.well-known/security.txt\n",
		contact, time.Now().UTC().AddDate(1, 0, 0).Truncate(24*time.Hour).Format(time.RFC3339), baseURL())
}
