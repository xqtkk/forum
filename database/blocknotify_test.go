package database

import "testing"

func TestNoNotificationsFromBlockedMembers(t *testing.T) {
	db := freshDB(t)
	if _, err := db.Exec(`INSERT INTO users(id,email,username,password,role) VALUES(1,'a@example.test','reader','!','user'),(2,'b@example.test','rude','!','user');
		INSERT OR IGNORE INTO categories(id,name) VALUES(1,'General');
		INSERT INTO posts(id,title,content,author_id) VALUES(1,'Reader post','text',1),(2,'Other post','text',2),(3,'News','text',2);
		INSERT INTO post_categories(post_id,category_id) VALUES(3,1);
		INSERT INTO comments(id,post_id,user_id,content) VALUES(1,2,1,'reader comment');
		INSERT INTO subscriptions(user_id,kind,target_id) VALUES(1,'category',1),(1,'post',2);
		DELETE FROM notifications`); err != nil {
		t.Fatal(err)
	}
	// Everything the rude member can do that tells the reader something.
	steps := map[string]func() error{
		"post in a followed category":  func() error { return NotifyNewPost(db, 3) },
		"mention in a post":            func() error { return CreatePost(db, "Hi", "hello @reader", 2, nil, "2026-01-01 00:00:00", "") },
		"comment on the reader's post": func() error { return AddComment(db, 1, 2, "text") },
		"reply":                        func() error { return AddReply(db, 2, 2, 1, "text") },
		"mention in a comment":         func() error { return AddComment(db, 2, 2, "hello @reader") },
		"comment on a followed post":   func() error { return AddComment(db, 2, 2, "text") },
	}
	for _, blocked := range []bool{false, true} {
		if blocked {
			if _, err := ToggleBlock(db, 1, 2); err != nil {
				t.Fatal(err)
			}
		}
		for name, step := range steps {
			db.Exec("DELETE FROM notifications")
			if err := step(); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			var told int
			db.QueryRow("SELECT COUNT(*) FROM notifications WHERE user_id=1").Scan(&told)
			if (told == 0) != blocked {
				t.Errorf("%s, blocked %v: %d notifications", name, blocked, told)
			}
		}
	}
}
