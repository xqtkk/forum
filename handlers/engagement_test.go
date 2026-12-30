package handlers

import (
	"forum/database"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestAnswersViewsNewMarksAndMutes(t *testing.T) {
	testDB(t)
	asker := addUser(t, "ask@example.test", "asker", "user")
	helper := addUser(t, "help@example.test", "helper", "user")
	askC, helpC := loginCookie(t, "ask@example.test"), loginCookie(t, "help@example.test")
	db, _ := database.OpenDB()
	defer db.Close()
	db.Exec("UPDATE users SET created_at='2020-01-01 00:00:00'")
	db.Exec("INSERT INTO posts(title,content,author_id,status,created_at) VALUES('How to cook rice?','Help',?,'published','2026-01-01 00:00:00')", asker)
	// The asker opens the post (a view), then a reply arrives.
	getPage(PostHandler, "/post?id=1", askC)
	getPage(PostHandler, "/post?id=1", askC)
	var views int
	db.QueryRow("SELECT views FROM posts WHERE id=1").Scan(&views)
	if views != 1 {
		t.Fatalf("views counted %d times for one reader within an hour", views)
	}
	db.Exec("UPDATE post_visits SET seen_at='2026-01-01 00:00:00'")
	submit(PostHandler, "/post?id=1&action=comment", url.Values{"content": {"Rinse it first"}}, helpC)
	feed := getPage(HomeHandler, "/", askC).Body.String()
	if !strings.Contains(feed, `+1</span>`) {
		t.Fatal("feed does not show one new comment")
	}
	page := getPage(PostHandler, "/post?id=1", askC).Body.String()
	if !strings.Contains(page, "comment-new") {
		t.Fatal("new comment not marked")
	}
	if strings.Contains(getPage(PostHandler, "/post?id=1", askC).Body.String(), "comment-new") {
		t.Fatal("mark should go after the next visit")
	}
	// Only the asker (or staff) picks the answer; the helper is told.
	if w := submit(PostHandler, "/post?id=1&action=answer", url.Values{"comment": {"1"}}, helpC); w.Code != 403 {
		t.Fatalf("helper chose the answer: %d", w.Code)
	}
	submit(PostHandler, "/post?id=1&action=answer", url.Values{"comment": {"1"}}, askC)
	var solved, told int
	db.QueryRow("SELECT COALESCE(solved_comment_id,0) FROM posts WHERE id=1").Scan(&solved)
	db.QueryRow("SELECT COUNT(*) FROM notifications WHERE user_id=? AND notification_type='Your comment was marked as the answer'", helper).Scan(&told)
	if solved != 1 || told != 1 {
		t.Fatalf("answer %d, told %d", solved, told)
	}
	if !strings.Contains(getPage(PostHandler, "/post?id=1", helpC).Body.String(), "comment-answer") || !strings.Contains(getPage(HomeHandler, "/", helpC).Body.String(), "flag-solved") {
		t.Fatal("answer not shown")
	}
	submit(PostHandler, "/post?id=1&action=unanswer", url.Values{}, askC)
	db.QueryRow("SELECT COALESCE(solved_comment_id,0) FROM posts WHERE id=1").Scan(&solved)
	if solved != 0 {
		t.Fatal("unanswer failed")
	}
	// The asker turns off comment notifications: the next one is dropped.
	form := url.Values{}
	for _, g := range database.MuteGroups {
		if g.Key != "comments" {
			form.Set("notify_"+g.Key, "on")
		}
	}
	submit(NotificationSettingsHandler, "/account/notifications", form, askC)
	before := 0
	db.QueryRow("SELECT COUNT(*) FROM notifications WHERE user_id=? AND notification_type='You received a comment'", asker).Scan(&before)
	submit(PostHandler, "/post?id=1&action=comment", url.Values{"content": {"Use less water"}}, helpC)
	after := 0
	db.QueryRow("SELECT COUNT(*) FROM notifications WHERE user_id=? AND notification_type='You received a comment'", asker).Scan(&after)
	if after != before {
		t.Fatal("a muted notification arrived")
	}
	if !strings.Contains(getPage(SettingsHandler, "/settings", askC).Body.String(), `name="notify_replies" checked`) {
		t.Fatal("settings lost the other choices")
	}
	// Popular this week and search in comments and people.
	db.Exec("UPDATE posts SET created_at=datetime('now') WHERE id=1")
	if !strings.Contains(getPage(HomeHandler, "/", nil).Body.String(), "trending-title") {
		t.Fatal("no popular list")
	}
	if page := getPage(SearchHandler, "/search?in=comments&q=rinse", nil).Body.String(); !strings.Contains(page, "#comment-1") {
		t.Fatal("comment search")
	}
	if page := getPage(SearchHandler, "/search?in=people&q=@help", nil).Body.String(); !strings.Contains(page, "/profile?id=") || !strings.Contains(page, "helper") {
		t.Fatal("people search")
	}
	w := httptest.NewRecorder()
	SearchHandler(w, httptest.NewRequest("GET", "/search?in=posts&q=rice", nil))
	if w.Header().Get("Location") != "/?q=rice" {
		t.Fatal("posts tab goes to the feed")
	}
}
