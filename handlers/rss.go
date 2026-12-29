package handlers

import (
	"encoding/xml"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type rssItem struct {
	Title       string `xml:"title"`
	Link        string `xml:"link"`
	GUID        string `xml:"guid"`
	Description string `xml:"description"`
	Author      string `xml:"dc:creator"`
	Category    string `xml:"category,omitempty"`
	PubDate     string `xml:"pubDate"`
}

type rssDocument struct {
	XMLName xml.Name `xml:"rss"`
	Version string   `xml:"version,attr"`
	DC      string   `xml:"xmlns:dc,attr"`
	Channel struct {
		Title       string    `xml:"title"`
		Link        string    `xml:"link"`
		Description string    `xml:"description"`
		Items       []rssItem `xml:"item"`
	} `xml:"channel"`
}

// RSSHandler publishes the 20 newest published posts, optionally of one
// category, as an RSS 2.0 feed for feed readers.
func RSSHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		ErrorHandler(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	db, release, err := requestDB(r)
	if err != nil {
		http.Error(w, "Database error", http.StatusInternalServerError)
		return
	}
	defer release()
	base := baseURL()
	doc := rssDocument{Version: "2.0", DC: "http://purl.org/dc/elements/1.1/"}
	doc.Channel.Title, doc.Channel.Link, doc.Channel.Description = "Forum", base+"/", "New discussions on the forum"
	query := `SELECT p.id,p.title,p.content,COALESCE(u.username,''),CAST(p.created_at AS TEXT),
		COALESCE((SELECT group_concat(c.name, ', ') FROM post_categories pc JOIN categories c ON c.id=pc.category_id WHERE pc.post_id=p.id),'')
		FROM posts p LEFT JOIN users u ON u.id=p.author_id WHERE p.status='published'`
	var args []interface{}
	if id, err := strconv.Atoi(r.URL.Query().Get("category_id")); err == nil && id > 0 {
		var name string
		if err = db.QueryRow("SELECT name FROM categories WHERE id=?", id).Scan(&name); err != nil {
			http.Error(w, "Unknown category", http.StatusNotFound)
			return
		}
		doc.Channel.Title = "Forum · " + name
		doc.Channel.Link = fmt.Sprintf("%s/?category_id=%d", base, id)
		query += " AND EXISTS(SELECT 1 FROM post_categories pc WHERE pc.post_id=p.id AND pc.category_id=?)"
		args = append(args, id)
	}
	rows, err := db.Query(query+" ORDER BY p.created_at DESC, p.id DESC LIMIT 20", args...)
	if err != nil {
		http.Error(w, "Database error", http.StatusInternalServerError)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id int
		var title, content, author, created, categories string
		if err = rows.Scan(&id, &title, &content, &author, &created, &categories); err != nil {
			http.Error(w, "Database error", http.StatusInternalServerError)
			return
		}
		link := fmt.Sprintf("%s/post?id=%d", base, id)
		text := []rune(strings.Join(strings.Fields(plainText(content)), " "))
		if len(text) > 400 {
			text = append(text[:397], '…')
		}
		when := time.Now()
		if t, ok := parseUTC(created); ok {
			when = t
		}
		doc.Channel.Items = append(doc.Channel.Items, rssItem{Title: title, Link: link, GUID: link, Description: string(text), Author: author, Category: categories, PubDate: when.UTC().Format(time.RFC1123Z)})
	}
	if err = rows.Err(); err != nil {
		http.Error(w, "Database error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	_, _ = w.Write([]byte(xml.Header))
	enc := xml.NewEncoder(w)
	enc.Indent("", "  ")
	_ = enc.Encode(doc)
}
