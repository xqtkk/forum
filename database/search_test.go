package database

import (
	"path/filepath"
	"testing"
)

func TestSearchFindsWordStartsAndRanksTitles(t *testing.T) {
	t.Setenv("FORUM_DB_PATH", filepath.Join(t.TempDir(), "s.db"))
	db, err := InitDB()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.Exec("INSERT OR IGNORE INTO categories(name) VALUES('General')")
	if err = CreateUser(db, "a@x.test", "writer", "Goodpass1!", "user"); err != nil {
		t.Fatal(err)
	}
	var author, category int
	db.QueryRow("SELECT id FROM users WHERE username='writer'").Scan(&author)
	db.QueryRow("SELECT MIN(id) FROM categories").Scan(&category)
	add := func(title, content string) int {
		if err := CreatePost(db, title, content, author, []int{category}, "", ""); err != nil {
			t.Fatal(err)
		}
		var id int
		db.QueryRow("SELECT MAX(id) FROM posts").Scan(&id)
		return id
	}
	body := add("Про погоду", "Сегодня видел котиков у метро")
	title := add("Котики в Сеуле", "Где их искать")
	add("Rust или Go?", "Сравним языки")
	edited := add("Старое название", "без зверей")
	if _, err = db.Exec("UPDATE posts SET title='Кот на крыше' WHERE id=?", edited); err != nil {
		t.Fatal(err)
	}
	posts, err := GetFeed(db, FeedQuery{Search: "кот", Sort: SortRelevant})
	if err != nil {
		t.Fatal(err)
	}
	ids := map[int]bool{}
	for _, p := range posts {
		ids[p.ID] = true
	}
	// SQLite's LIKE folds case for Latin letters only, so the fallback
	// misses "Котики"; FTS5 (unicode61) folds Cyrillic too.
	if !SearchIndexReady() {
		if !ids[body] {
			t.Fatalf("LIKE fallback: %+v", posts)
		}
		return
	}
	if len(posts) != 3 || !ids[body] || !ids[title] || !ids[edited] {
		t.Fatalf("search for кот: %+v", posts)
	}
	if SearchIndexReady() && posts[len(posts)-1].ID != body {
		t.Fatalf("a match only in the text should rank after title matches: %d", posts[len(posts)-1].ID)
	}
	// Operators typed by someone are only text.
	if _, err = GetFeed(db, FeedQuery{Search: `"OR NEAR( * -`, Sort: SortRelevant}); err != nil {
		t.Fatalf("FTS syntax leaked: %v", err)
	}
	if _, err = db.Exec("DELETE FROM posts WHERE id=?", title); err != nil {
		t.Fatal(err)
	}
	if posts, _ = GetFeed(db, FeedQuery{Search: "сеуле"}); len(posts) != 0 {
		t.Fatal("deleted post still found")
	}
	t.Logf("full-text index in use: %v", SearchIndexReady())
}
