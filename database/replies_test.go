package database

import "testing"

func TestRepliesThreadNotifyAndCascade(t *testing.T) {
	db := freshDB(t)
	if _, err := db.Exec(`INSERT INTO users(id,email,username,password,role) VALUES
		(1,'owner@example.test','owner','!test','user'),
		(2,'alice@example.test','alice','!test','user'),
		(3,'bob@example.test','bob','!test','user');
		INSERT INTO posts(id,title,content,author_id) VALUES(1,'Title','Content',1),(2,'Other','Content',1);`); err != nil {
		t.Fatal(err)
	}
	if err := AddComment(db, 1, 2, "Top comment by alice"); err != nil {
		t.Fatal(err)
	}
	if err := AddReply(db, 1, 3, 1, "Bob replies"); err != nil {
		t.Fatal(err)
	}
	// A reply to a reply is attached to the same top-level comment.
	if err := AddReply(db, 1, 2, 2, "@bob alice answers"); err != nil {
		t.Fatal(err)
	}
	var parent int
	if err := db.QueryRow("SELECT parent_id FROM comments WHERE id=3").Scan(&parent); err != nil || parent != 1 {
		t.Fatalf("nested reply not flattened: parent=%d err=%v", parent, err)
	}
	if err := AddReply(db, 2, 3, 1, "wrong post"); err == nil {
		t.Fatal("reply to a comment of another post was accepted")
	}
	if err := AddReply(db, 1, 3, 999, "missing"); err == nil {
		t.Fatal("reply to a missing comment was accepted")
	}
	var aliceReplies, bobReplies, ownerNotices int
	db.QueryRow("SELECT COUNT(*) FROM notifications WHERE user_id=2 AND notification_type='You received a reply'").Scan(&aliceReplies)
	db.QueryRow("SELECT COUNT(*) FROM notifications WHERE user_id=3 AND notification_type='You received a reply'").Scan(&bobReplies)
	db.QueryRow("SELECT COUNT(*) FROM notifications WHERE user_id=1").Scan(&ownerNotices)
	if aliceReplies != 1 || bobReplies != 1 || ownerNotices != 3 {
		t.Fatalf("notifications: alice=%d bob=%d owner=%d", aliceReplies, bobReplies, ownerNotices)
	}
	post, err := GetPostByID(db, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(post.Comments) != 1 || len(post.Comments[0].Replies) != 2 {
		t.Fatalf("threading wrong: %+v", post.Comments)
	}
	if _, err := db.Exec("DELETE FROM comments WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	var left int
	db.QueryRow("SELECT COUNT(*) FROM comments WHERE post_id=1").Scan(&left)
	if left != 0 {
		t.Fatalf("replies survived parent deletion: %d", left)
	}
}
