package handlers

import (
	"fmt"
	"forum/database"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func getPage(handler http.HandlerFunc, path string, cookie *http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", "https://localhost:4000"+path, nil)
	if cookie != nil {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	handler(w, r)
	return w
}

func TestPendingPostsAreHiddenUntilApproved(t *testing.T) {
	testDB(t)
	author := addUser(t, "fresh@example.test", "fresh_user", "user")
	addUser(t, "stranger@example.test", "stranger", "user")
	addUser(t, "keeper@example.test", "keeper_mod", "moderator")
	db, _ := database.OpenDB()
	id, err := database.CreatePostWithStatus(db, "Queued title", "Queued text", author, []int{1}, "2026-01-01 00:00:00", "", database.StatusPending)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/post?id=%d", id)
	if w := getPage(PostHandler, path, nil); w.Code != 404 {
		t.Fatalf("guest saw a pending post: %d", w.Code)
	}
	if w := getPage(PostHandler, path, loginCookie(t, "stranger@example.test")); w.Code != 404 {
		t.Fatalf("another user saw a pending post: %d", w.Code)
	}
	authorCookie := loginCookie(t, "fresh@example.test")
	if w := getPage(PostHandler, path, authorCookie); w.Code != 200 || !strings.Contains(w.Body.String(), "Awaiting moderator approval") {
		t.Fatalf("author does not see the pending note: %d", w.Code)
	}
	if w := submit(PostHandler, path+"&action=comment", url.Values{"content": {"early"}}, authorCookie); w.Code != 403 {
		t.Fatalf("comment on a pending post: %d", w.Code)
	}
	if w := getPage(HomeHandler, "/", nil); strings.Contains(w.Body.String(), "Queued title") {
		t.Fatal("pending post in the feed")
	}
	mod := loginCookie(t, "keeper@example.test")
	if w := getPage(ModerationHandler, "/moderation", mod); w.Code != 200 || !strings.Contains(w.Body.String(), "Queued title") {
		t.Fatalf("queue does not list the post: %d", w.Code)
	}
	if w := submit(ModerationHandler, "/moderation?action=mode", url.Values{"mode": {"all"}}, mod); w.Code != 403 {
		t.Fatalf("moderator changed the pre-moderation mode: %d", w.Code)
	}
	if w := submit(ModerationHandler, fmt.Sprintf("/moderation?action=approve&id=%d", id), url.Values{}, mod); w.Code != 303 {
		t.Fatalf("approve: %d", w.Code)
	}
	if w := getPage(HomeHandler, "/", nil); !strings.Contains(w.Body.String(), "Queued title") {
		t.Fatal("approved post missing from the feed")
	}
	if w := getPage(ModerationHandler, "/moderation", authorCookie); w.Code != 403 {
		t.Fatalf("regular user opened the queue: %d", w.Code)
	}
}

func TestAdminSwitchesPremoderationAndPostsQueue(t *testing.T) {
	testDB(t)
	addUser(t, "chief2@example.test", "chief_two", "admin")
	addUser(t, "rookie@example.test", "rookie", "user")
	admin := loginCookie(t, "chief2@example.test")
	if w := submit(ModerationHandler, "/moderation?action=mode", url.Values{"mode": {"new"}}, admin); w.Code != 303 {
		t.Fatalf("admin could not change mode: %d", w.Code)
	}
	rookie := loginCookie(t, "rookie@example.test")
	r := multipartRequest(t, "/create-post", map[string]string{"title": "Rookie post", "content": "Hello", "category_ids": "1"}, nil, rookie)
	w := httptest.NewRecorder()
	CreatePostHandler(w, r)
	if w.Code != 302 || !strings.HasPrefix(w.Header().Get("Location"), "/post?id=") {
		t.Fatalf("queued post should open its own page: %d %s", w.Code, w.Header().Get("Location"))
	}
	db, _ := database.OpenDB()
	defer db.Close()
	var status string
	db.QueryRow("SELECT status FROM posts WHERE title='Rookie post'").Scan(&status)
	if status != database.StatusPending {
		t.Fatalf("status %q", status)
	}
}

func TestFeedSearchAndSortLinks(t *testing.T) {
	testDB(t)
	owner := addUser(t, "writer2@example.test", "writer_two", "user")
	db, _ := database.OpenDB()
	database.CreatePost(db, "Alpha <b>post</b>", "first", owner, []int{1}, "2026-01-01 00:00:01", "")
	database.CreatePost(db, "Beta", "second", owner, []int{2}, "2026-01-01 00:00:02", "")
	db.Close()
	w := getPage(HomeHandler, "/?q=alpha&sort=top", nil)
	body := w.Body.String()
	if w.Code != 200 || !strings.Contains(body, "<mark>Alpha</mark> &lt;b&gt;post&lt;/b&gt;") || strings.Contains(body, ">Beta<") {
		t.Fatalf("search results wrong: %d", w.Code)
	}
	if !strings.Contains(body, `href="/?category_id=2&amp;q=alpha&amp;sort=top"`) {
		t.Fatal("category links drop search or sort")
	}
	if w := getPage(HomeHandler, "/?sort=whatever", nil); w.Code != 200 {
		t.Fatalf("unknown sort: %d", w.Code)
	}
}
