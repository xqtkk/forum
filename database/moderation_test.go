package database

import (
	"database/sql"
	"testing"
)

func seedUsers(t *testing.T, db *sql.DB) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO users(id,email,username,password,role) VALUES
		(1,'admin@example.test','boss','!test','admin'),
		(2,'mod@example.test','watcher','!test','moderator'),
		(3,'new@example.test','newbie','!test','user'),
		(4,'old@example.test','veteran','!test','user');
		INSERT INTO categories(id,name) VALUES(1,'General'),(2,'Tech');`); err != nil {
		t.Fatal(err)
	}
}

func notices(t *testing.T, db *sql.DB, user int, kind string) int {
	t.Helper()
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM notifications WHERE user_id=? AND notification_type=?", user, kind).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestPremoderationModes(t *testing.T) {
	db := freshDB(t)
	seedUsers(t, db)
	for i := 0; i < NewcomerPostLimit; i++ {
		if err := CreatePost(db, "Old", "Text", 4, []int{1}, "2026-01-01 00:00:00", ""); err != nil {
			t.Fatal(err)
		}
	}
	want := map[string][4]string{ // admin, moderator, newcomer, veteran
		PremodOff: {StatusPublished, StatusPublished, StatusPublished, StatusPublished},
		PremodNew: {StatusPublished, StatusPublished, StatusPending, StatusPublished},
		PremodAll: {StatusPublished, StatusPublished, StatusPending, StatusPending},
	}
	for mode, statuses := range want {
		if err := SetPremoderationMode(db, mode); err != nil {
			t.Fatal(err)
		}
		for i, status := range statuses {
			got, err := NewPostStatus(db, i+1)
			if err != nil || got != status {
				t.Fatalf("mode %s user %d: got %s want %s (%v)", mode, i+1, got, status, err)
			}
		}
	}
	if err := SetPremoderationMode(db, "sometimes"); err == nil {
		t.Fatal("unknown mode accepted")
	}
}

func TestApproveAndRejectQueuedPosts(t *testing.T) {
	db := freshDB(t)
	seedUsers(t, db)
	id, err := CreatePostWithStatus(db, "Hello", "hi @watcher", 3, []int{1}, "2026-01-01 00:00:00", "", StatusPending)
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := CountFeed(db, FeedQuery{}); n != 0 {
		t.Fatal("pending post is in the feed")
	}
	if notices(t, db, 2, "You were mentioned in a post") != 0 {
		t.Fatal("mention notified before approval")
	}
	if err = ApprovePost(db, id); err != nil {
		t.Fatal(err)
	}
	if n, _ := CountFeed(db, FeedQuery{}); n != 1 || notices(t, db, 3, "Your post was approved") != 1 || notices(t, db, 2, "You were mentioned in a post") != 1 {
		t.Fatal("approval did not publish or notify")
	}
	if err = ApprovePost(db, id); err == nil {
		t.Fatal("approved twice")
	}
	id2, _ := CreatePostWithStatus(db, "Spam", "Text", 3, []int{1}, "2026-01-01 00:00:00", "", StatusPending)
	if err = RejectPost(db, id2); err != nil {
		t.Fatal(err)
	}
	var left int
	db.QueryRow("SELECT COUNT(*) FROM posts WHERE id=?", id2).Scan(&left)
	if left != 0 || notices(t, db, 3, "Your post was not approved by a moderator") != 1 {
		t.Fatal("rejection did not delete or notify")
	}
}

func TestReportsAreAnsweredToModerators(t *testing.T) {
	db := freshDB(t)
	seedUsers(t, db)
	CreatePost(db, "Bad", "Text", 3, []int{1}, "2026-01-01 00:00:00", "")
	CreatePost(db, "Fine", "Text", 3, []int{1}, "2026-01-01 00:00:00", "")
	if err := ReportPost(db, 1, 2, "rude"); err == nil {
		t.Fatal("report without a valid reason accepted")
	}
	if err := ReportPost(db, 1, 2, "obscene"); err != nil {
		t.Fatal(err)
	}
	if err := ReportPost(db, 2, 2, "irrelevant"); err != nil {
		t.Fatal(err)
	}
	var reason string
	db.QueryRow("SELECT reason FROM reports WHERE post_id=1").Scan(&reason)
	if reason != "obscene" {
		t.Fatalf("reason %q", reason)
	}
	if err := DeletePost(db, 1); err != nil {
		t.Fatal(err)
	}
	if err := DismissReports(db, 2); err != nil {
		t.Fatal(err)
	}
	if notices(t, db, 2, "Your report was resolved: the post was deleted") != 1 || notices(t, db, 2, "Your report was reviewed: the post stays") != 1 {
		t.Fatal("moderator did not get the answers")
	}
	var open int
	db.QueryRow("SELECT COUNT(*) FROM reports WHERE status='open'").Scan(&open)
	if open != 0 {
		t.Fatal("reports left open")
	}
}

func TestPromotionDecisionsNotifyTheUser(t *testing.T) {
	db := freshDB(t)
	seedUsers(t, db)
	db.Exec("INSERT INTO promotion_requests(id,user_id,reason,status) VALUES(1,3,'pls','pending'),(2,4,'pls','pending')")
	if err := ApprovePromotionRequest(db, 1); err != nil {
		t.Fatal(err)
	}
	if err := DenyPromotionRequest(db, 2); err != nil {
		t.Fatal(err)
	}
	if notices(t, db, 3, "Your moderator request was approved") != 1 || notices(t, db, 4, "Your moderator request was declined") != 1 {
		t.Fatal("promotion answers missing")
	}
	if err := DenyPromotionRequest(db, 2); err == nil {
		t.Fatal("answered the same request twice")
	}
}

func TestFeedSearchSortAndCounts(t *testing.T) {
	db := freshDB(t)
	seedUsers(t, db)
	CreatePost(db, "Go tips", "Use 100% coverage", 3, []int{1}, "2026-01-01 00:00:01", "")
	CreatePost(db, "Cats", "Furry friends", 3, []int{2}, "2026-01-01 00:00:02", "")
	CreatePost(db, "Dogs", "Good boys_and girls", 3, []int{2}, "2026-01-01 00:00:03", "")
	db.Exec("UPDATE posts SET liked=5 WHERE title='Cats'")
	AddComment(db, 1, 4, "one")
	AddComment(db, 1, 4, "two")
	titles := func(q FeedQuery) []string {
		posts, err := GetFeed(db, q)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, p := range posts {
			out = append(out, p.Title)
		}
		return out
	}
	eq := func(got []string, want ...string) bool {
		if len(got) != len(want) {
			return false
		}
		for i := range got {
			if got[i] != want[i] {
				return false
			}
		}
		return true
	}
	if got := titles(FeedQuery{}); !eq(got, "Dogs", "Cats", "Go tips") {
		t.Fatalf("newest: %v", got)
	}
	if got := titles(FeedQuery{Sort: SortTop}); got[0] != "Cats" {
		t.Fatalf("top: %v", got)
	}
	if got := titles(FeedQuery{Sort: SortDiscussed}); got[0] != "Go tips" {
		t.Fatalf("discussed: %v", got)
	}
	if got := titles(FeedQuery{Search: "FURRY"}); !eq(got, "Cats") {
		t.Fatalf("search: %v", got)
	}
	// % and _ are matched literally, not as wildcards.
	if got := titles(FeedQuery{Search: "100%"}); !eq(got, "Go tips") {
		t.Fatalf("percent: %v", got)
	}
	if got := titles(FeedQuery{Search: "s_a"}); !eq(got, "Dogs") {
		t.Fatalf("underscore: %v", got)
	}
	cat := 2
	if n, _ := CountFeed(db, FeedQuery{CategoryID: &cat, Search: "o"}); n != 1 {
		t.Fatalf("category + search count %d", n)
	}
	posts, _ := GetFeed(db, FeedQuery{Search: "Go tips"})
	if posts[0].CommentCount != 2 || posts[0].Edited {
		t.Fatalf("counts: %+v", posts[0])
	}
}

func TestEditsNotifyOnlyNewMentions(t *testing.T) {
	db := freshDB(t)
	seedUsers(t, db)
	CreatePost(db, "Post", "hello @watcher", 3, []int{1}, "2026-01-01 00:00:00", "")
	if notices(t, db, 2, "You were mentioned in a post") != 1 {
		t.Fatal("post mention not notified")
	}
	if err := EditPost(db, "Post", "hello @watcher and @veteran", []int{1}, "2026-01-02 00:00:00", 1, ""); err != nil {
		t.Fatal(err)
	}
	if notices(t, db, 2, "You were mentioned in a post") != 1 || notices(t, db, 4, "You were mentioned in a post") != 1 {
		t.Fatal("edit re-notified old mention or missed the new one")
	}
	AddComment(db, 1, 4, "nice @boss")
	if err := UpdateComment(db, 1, 4, "nice @boss and @newbie"); err != nil {
		t.Fatal(err)
	}
	if notices(t, db, 1, "You were mentioned") != 1 {
		t.Fatal("comment edit re-notified an old mention")
	}
	if notices(t, db, 3, "You were mentioned") != 1 {
		t.Fatal("comment edit missed the newly mentioned user")
	}
	post, _ := GetPostByID(db, 1)
	if !post.Edited || !post.Comments[0].Edited {
		t.Fatal("edited flags missing")
	}
	if err := CheckCategories(db, nil); err == nil {
		t.Fatal("post without category accepted")
	}
	if err := CheckCategories(db, []int{1, 99}); err == nil {
		t.Fatal("unknown category accepted")
	}
}
