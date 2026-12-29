package database

import (
	"testing"
	"time"
)

func TestBansAndRoleChanges(t *testing.T) {
	db := freshDB(t)
	seedUsers(t, db) // 1 admin, 2 moderator, 3 newbie, 4 veteran
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	if err := BanUser(db, 2, "7d", now); err == nil {
		t.Fatal("a moderator was suspended")
	}
	if err := BanUser(db, 1, "forever", now); err == nil {
		t.Fatal("the administrator was suspended")
	}
	if err := BanUser(db, 3, "1h", now); err == nil {
		t.Fatal("unknown duration accepted")
	}
	if err := BanUser(db, 3, "7d", now); err != nil {
		t.Fatal(err)
	}
	var until string
	db.QueryRow("SELECT banned_until FROM users WHERE id=3").Scan(&until)
	if until != "2027-01-05 10:00:00" {
		t.Fatalf("until %q", until)
	}
	if err := SetModerator(db, 3, true); err == nil {
		t.Fatal("a suspended user was promoted")
	}
	if err := BanUser(db, 4, "forever", now); err != nil {
		t.Fatal(err)
	}
	db.QueryRow("SELECT banned_until FROM users WHERE id=4").Scan(&until)
	if until != PermanentBan {
		t.Fatalf("permanent until %q", until)
	}
	if err := UnbanUser(db, 3); err != nil {
		t.Fatal(err)
	}
	if err := UnbanUser(db, 3); err == nil {
		t.Fatal("lifted a suspension twice")
	}
	if notices(t, db, 3, "Your account was suspended") != 1 || notices(t, db, 3, "Your suspension was lifted") != 1 {
		t.Fatal("suspension notices missing")
	}
	if err := SetModerator(db, 3, true); err != nil {
		t.Fatal(err)
	}
	if err := SetModerator(db, 3, false); err != nil {
		t.Fatal(err)
	}
	if notices(t, db, 3, "You are now a moderator") != 1 || notices(t, db, 3, "You are no longer a moderator") != 1 {
		t.Fatal("role change notices missing")
	}
}

func TestBookmarks(t *testing.T) {
	db := freshDB(t)
	seedUsers(t, db)
	CreatePost(db, "Keep me", "Text", 3, []int{1}, "2026-01-01 00:00:01", "")
	CreatePostWithStatus(db, "Queued", "Text", 3, []int{1}, "2026-01-01 00:00:02", "", StatusPending)
	if on, err := ToggleBookmark(db, 4, 1); err != nil || !on {
		t.Fatalf("bookmark: %v %v", on, err)
	}
	if on, _ := ToggleBookmark(db, 4, 2); on {
		t.Fatal("bookmarked a pending post")
	}
	posts, err := BookmarkedPosts(db, 4)
	if err != nil || len(posts) != 1 || posts[0].Title != "Keep me" {
		t.Fatalf("bookmarks: %+v %v", posts, err)
	}
	post, _ := GetPostByID(db, 1, 4)
	if !post.Bookmarked {
		t.Fatal("post page does not know it is bookmarked")
	}
	if on, _ := ToggleBookmark(db, 4, 1); on {
		t.Fatal("second toggle did not remove the bookmark")
	}
	if posts, _ = BookmarkedPosts(db, 4); len(posts) != 0 {
		t.Fatal("bookmark not removed")
	}
}
