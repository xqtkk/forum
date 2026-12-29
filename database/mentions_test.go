package database

import "testing"

func TestFindMentions(t *testing.T) {
	cases := map[string][]string{
		"@alice hi":                 {"alice"},
		"hi @alice, and @bob_2!":    {"alice", "bob_2"},
		"mail me at me@alice.com":   nil,
		"@ab too short, @@double":   nil,
		"(@alice) @alice":           {"alice", "alice"},
		"@abcdefghijklmnopqrstuvwx": nil,
	}
	for text, want := range cases {
		got := FindMentions(text)
		if len(got) != len(want) {
			t.Fatalf("%q: got %v want %v", text, got, want)
		}
		for i := range got {
			if got[i].Name != want[i] || text[got[i].Start:got[i].End] != "@"+want[i] {
				t.Fatalf("%q: got %+v want %v", text, got[i], want[i])
			}
		}
	}
}

func TestMentionNotificationsAndQuotes(t *testing.T) {
	db := freshDB(t)
	if _, err := db.Exec(`INSERT INTO users(id,email,username,password,role) VALUES
		(1,'owner@example.test','owner','!test','user'),
		(2,'alice@example.test','alice','!test','user'),
		(3,'bob@example.test','Bob','!test','user'),
		(4,'carol@example.test','carol','!test','user');
		INSERT INTO posts(id,title,content,author_id) VALUES(1,'Title','Content',1);`); err != nil {
		t.Fatal(err)
	}
	// alice mentions bob (case-insensitive), carol twice, herself and a stranger.
	if err := AddComment(db, 1, 2, "hey @bob and @carol @carol, also @alice and @nobody"); err != nil {
		t.Fatal(err)
	}
	count := func(user int, kind string) int {
		var n int
		db.QueryRow("SELECT COUNT(*) FROM notifications WHERE user_id=? AND notification_type=?", user, kind).Scan(&n)
		return n
	}
	if count(3, "You were mentioned") != 1 || count(4, "You were mentioned") != 1 || count(2, "You were mentioned") != 0 {
		t.Fatal("wrong mention notifications")
	}
	// bob replies to alice and mentions her: she gets only the reply notice.
	if err := AddReply(db, 1, 3, 1, "@alice sure"); err != nil {
		t.Fatal(err)
	}
	if count(2, "You received a reply") != 1 || count(2, "You were mentioned") != 0 {
		t.Fatal("parent author notified twice")
	}
	// carol answers bob's reply: her reply quotes bob's text.
	if err := AddReply(db, 1, 4, 2, "agreed"); err != nil {
		t.Fatal(err)
	}
	post, err := GetPostByID(db, 1)
	if err != nil {
		t.Fatal(err)
	}
	replies := post.Comments[0].Replies
	if len(replies) != 2 || replies[0].QuoteID != 0 || replies[1].QuoteID != 2 || replies[1].QuoteAuthor != "Bob" || replies[1].QuoteText != "@alice sure" {
		t.Fatalf("quotes wrong: %+v", replies)
	}
	// Deleting the quoted reply keeps the answer, without a quote.
	if _, err = db.Exec("DELETE FROM comments WHERE id=2"); err != nil {
		t.Fatal(err)
	}
	post, _ = GetPostByID(db, 1)
	if len(post.Comments[0].Replies) != 1 || post.Comments[0].Replies[0].QuoteID != 0 {
		t.Fatal("answer lost or quote kept after deleting quoted reply")
	}
}
