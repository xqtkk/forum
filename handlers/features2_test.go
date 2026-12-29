package handlers

import (
	"fmt"
	"forum/database"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestSuspendedUserCanReadButNotWrite(t *testing.T) {
	testDB(t)
	addUser(t, "boss3@example.test", "boss_three", "admin")
	bad := addUser(t, "bad@example.test", "bad_actor", "user")
	other := addUser(t, "other@example.test", "other_one", "user")
	db, _ := database.OpenDB()
	database.CreatePost(db, "Open post", "Text", other, []int{1}, "2026-01-01 00:00:00", "")
	db.Close()
	admin := loginCookie(t, "boss3@example.test")
	if w := submit(UserListHandler, fmt.Sprintf("/users?action=ban&id=%d", bad), url.Values{"duration": {"7d"}}, admin); w.Code != 303 {
		t.Fatalf("ban: %d %s", w.Code, w.Body.String())
	}
	cookie := loginCookie(t, "bad@example.test")
	if w := getPage(PostHandler, "/post?id=1", cookie); w.Code != 200 || !strings.Contains(w.Body.String(), "Your account is suspended") {
		t.Fatalf("suspended user cannot read or sees no banner: %d", w.Code)
	}
	for _, path := range []string{"/post?id=1&action=like", "/post?id=1&action=comment", "/post?id=1&action=bookmark"} {
		if w := submit(PostHandler, path, url.Values{"content": {"hi"}}, cookie); w.Code != 403 {
			t.Fatalf("%s allowed while suspended: %d", path, w.Code)
		}
	}
	if w := getPage(CreatePostHandler, "/create-post", cookie); w.Code != 403 {
		t.Fatalf("create form open while suspended: %d", w.Code)
	}
	if w := submit(SubmitPromotionRequestHandler, "/submit-promotion-request", url.Values{"reason": {"pls"}}, cookie); w.Code != 403 {
		t.Fatalf("role request while suspended: %d", w.Code)
	}
	if w := submit(UserListHandler, fmt.Sprintf("/users?action=unban&id=%d", bad), url.Values{}, admin); w.Code != 303 {
		t.Fatalf("unban: %d", w.Code)
	}
	if w := submit(PostHandler, "/post?id=1&action=comment", url.Values{"content": {"back again"}}, cookie); w.Code != 303 {
		t.Fatalf("comment after unban: %d", w.Code)
	}
	user := loginCookie(t, "other@example.test")
	if w := submit(UserListHandler, fmt.Sprintf("/users?action=ban&id=%d", bad), url.Values{"duration": {"7d"}}, user); w.Code != 403 {
		t.Fatalf("regular user banned someone: %d", w.Code)
	}
}

func TestBookmarksPageAndCommentPaging(t *testing.T) {
	testDB(t)
	owner := addUser(t, "pager@example.test", "pager", "user")
	db, _ := database.OpenDB()
	database.CreatePost(db, "Busy thread", "Text", owner, []int{1}, "2026-01-01 00:00:00", "")
	for i := 0; i < 25; i++ {
		database.AddComment(db, 1, owner, fmt.Sprintf("comment number %02d", i))
	}
	database.AddReply(db, 1, owner, 25, "late reply")
	db.Close()
	cookie := loginCookie(t, "pager@example.test")
	w := getPage(PostHandler, "/post?id=1", cookie)
	body := w.Body.String()
	if strings.Count(body, `class="comment-item"`) != 20 || !strings.Contains(body, "Show more comments · 5 more threads") || !strings.Contains(body, "comments=40") {
		t.Fatalf("first page: %d comments", strings.Count(body, `class="comment-item"`))
	}
	if !strings.Contains(body, "Comments · 26") {
		t.Fatal("total comment count missing")
	}
	w = getPage(PostHandler, "/post?id=1&comment=26", cookie)
	if !strings.Contains(w.Body.String(), "late reply") {
		t.Fatal("linked reply not shown")
	}
	if w = submit(PostHandler, "/post?id=1&action=bookmark", url.Values{}, cookie); w.Code != 303 {
		t.Fatalf("bookmark: %d", w.Code)
	}
	if w = getPage(BookmarksHandler, "/bookmarks", cookie); !strings.Contains(w.Body.String(), "Busy thread") {
		t.Fatal("bookmark page empty")
	}
}

func TestRelativeTimeAndParsing(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	cases := map[time.Duration]string{30 * time.Second: "just now", 5 * time.Minute: "5 minutes ago", time.Hour: "1 hour ago", 30 * time.Hour: "yesterday", 72 * time.Hour: "3 days ago"}
	for d, want := range cases {
		if got := relativeTime(now.Add(-d), now); got != want {
			t.Fatalf("%v: %q want %q", d, got, want)
		}
	}
	if got := relativeTime(time.Date(2025, 3, 1, 0, 0, 0, 0, time.UTC), now); got != "1 Mar 2025" {
		t.Fatalf("old date %q", got)
	}
	for _, s := range []string{"2026-12-29 06:59:47", "2026-12-29T06:59:47Z", "2026-12-29 11:59:47+05:00"} {
		got, ok := parseUTC(s)
		if !ok || got.Format("15:04") != "06:59" {
			t.Fatalf("%q parsed as %v", s, got)
		}
	}
	if !strings.Contains(string(timeTag("2026-12-29 06:59:47")), `datetime="2026-12-29T06:59:47Z"`) {
		t.Fatal("time tag missing ISO datetime")
	}
	if formatUTC(database.PermanentBan) != "further notice" {
		t.Fatal("permanent ban text")
	}
}
