package handlers

import (
	"fmt"
	"strings"
	"testing"

	"forum/database"
)

func TestFeedMarksHotPosts(t *testing.T) {
	testDB(t)
	author := addUser(t, "hot@example.test", "hot_user", "user")
	db, _ := database.OpenDB()
	defer db.Close()
	// Post 1 has enough comments today, post 2 is one short, and post 3 has
	// plenty, but all of them are old.
	for id, comments := range map[int]struct {
		n   int
		age string
	}{1: {database.HotComments, "-2 hours"}, 2: {database.HotComments - 1, "-2 hours"}, 3: {database.HotComments * 2, "-2 days"}} {
		if _, err := db.Exec("INSERT INTO posts(id,title,content,author_id,category_id) VALUES(?,?,'Content',?,1)", id, fmt.Sprintf("Post %d", id), author); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < comments.n; i++ {
			if _, err := db.Exec("INSERT INTO comments(post_id,user_id,content,created_at) VALUES(?,?,'Hi',datetime('now',?))", id, author, comments.age); err != nil {
				t.Fatal(err)
			}
		}
	}
	posts, err := database.GetFeed(db, database.FeedQuery{})
	if err != nil || len(posts) != 3 {
		t.Fatalf("feed: %d posts, %v", len(posts), err)
	}
	for _, p := range posts {
		if p.Hot != (p.ID == 1) {
			t.Errorf("post %d: hot = %v", p.ID, p.Hot)
		}
	}
	if n := strings.Count(getPage(HomeHandler, "/", nil).Body.String(), `class="hot-badge"`); n != 1 {
		t.Fatalf("%d hot badges on the page", n)
	}
}

func TestQuietCategoriesFoldUnderMore(t *testing.T) {
	testDB(t)
	author := addUser(t, "cat@example.test", "cat_user", "user")
	db, _ := database.OpenDB()
	defer db.Close()
	if strings.Contains(getPage(HomeHandler, "/", nil).Body.String(), "more-categories") {
		t.Fatal("two categories need no folding")
	}
	for i := 0; i < 10; i++ {
		if _, err := db.Exec("INSERT INTO categories(name) VALUES(?)", fmt.Sprintf("Extra %d", i)); err != nil {
			t.Fatal(err)
		}
	}
	var last int
	db.QueryRow("SELECT id FROM categories WHERE name='Extra 9'").Scan(&last)
	// Two posts: one through the category list, one with the old single
	// category; a pending one does not count.
	for i, status := range []string{"published", "published", "pending"} {
		if _, err := db.Exec("INSERT INTO posts(id,title,content,author_id,category_id,status) VALUES(?,'T','Content',?,?,?)", i+1, author, last, status); err != nil {
			t.Fatal(err)
		}
	}
	db.Exec("INSERT INTO post_categories(post_id,category_id) VALUES(1,?)", last)
	counts, err := database.CategoryCounts(db, 0)
	if err != nil || counts[last] != 2 {
		t.Fatalf("counts %v, %v", counts, err)
	}
	body := getPage(HomeHandler, "/", nil).Body.String()
	fold := strings.Index(body, `<details class="more-categories">`)
	if fold < 0 || strings.Index(body, "Extra 9") > fold || strings.Index(body, "Extra 8") < fold {
		t.Fatalf("the busiest category must stay in sight and quiet ones fold (at %d)", fold)
	}
	// The chosen category is never hidden.
	var quiet int
	db.QueryRow("SELECT id FROM categories WHERE name='Extra 8'").Scan(&quiet)
	if !strings.Contains(getPage(HomeHandler, fmt.Sprintf("/?category_id=%d", quiet), nil).Body.String(), `<details class="more-categories" open>`) {
		t.Fatal("the list must be open when the chosen category is inside")
	}
}
