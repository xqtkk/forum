package handlers

import (
	"forum/database"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// searchTabs are the links above any search result: posts live in the
// feed, comments and people on /search.
func searchTabs(search, active string) []map[string]interface{} {
	q := url.QueryEscape(search)
	return []map[string]interface{}{
		{"Label": "Posts", "URL": "/?q=" + q, "Active": active == "posts"},
		{"Label": "Comments", "URL": "/search?in=comments&q=" + q, "Active": active == "comments"},
		{"Label": "People", "URL": "/search?in=people&q=" + q, "Active": active == "people"},
	}
}

// SearchHandler finds comments or members.
func SearchHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		ErrorHandler(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	v := currentViewer(r)
	search := strings.TrimSpace(r.URL.Query().Get("q"))
	if r := []rune(search); len(r) > 100 {
		search = string(r[:100])
	}
	in := r.URL.Query().Get("in")
	if in != "comments" && in != "people" {
		http.Redirect(w, r, "/?q="+url.QueryEscape(search), http.StatusSeeOther)
		return
	}
	db, release, err := requestDB(r)
	if err != nil {
		ErrorHandler(w, "Database error", http.StatusInternalServerError)
		return
	}
	defer release()
	data, err := pageData(db, v)
	if err != nil {
		ErrorHandler(w, "Unable to load the page", http.StatusInternalServerError)
		return
	}
	data["Search"], data["In"], data["SearchTabs"] = search, in, searchTabs(search, in)
	if in == "comments" {
		hits, err := database.SearchComments(db, search, v.ID, 50)
		if err != nil {
			ErrorHandler(w, "Unable to search", http.StatusInternalServerError)
			return
		}
		data["Comments"] = hits
	} else {
		hits, err := database.SearchPeople(db, search, 50)
		if err != nil {
			ErrorHandler(w, "Unable to search", http.StatusInternalServerError)
			return
		}
		data["People"] = hits
	}
	renderPage(w, "search.html", data)
}

// Visitors who are not signed in count once an hour per address and post.
var (
	viewsMu   sync.Mutex
	viewsSeen = map[string]time.Time{}
)

func firstViewThisHour(ip string, postID int) bool {
	key := ip + "|" + strconv.Itoa(postID)
	now := time.Now()
	viewsMu.Lock()
	defer viewsMu.Unlock()
	if len(viewsSeen) > 50000 {
		for k, t := range viewsSeen {
			if now.Sub(t) > time.Hour {
				delete(viewsSeen, k)
			}
		}
	}
	if t, ok := viewsSeen[key]; ok && now.Sub(t) < time.Hour {
		return false
	}
	viewsSeen[key] = now
	return true
}
