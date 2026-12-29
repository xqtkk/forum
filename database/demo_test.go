package database

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadDemoOnce(t *testing.T) {
	db := freshDB(t)
	notes := filepath.Join(t.TempDir(), "demo-users.txt")
	now := time.Date(2026, 12, 29, 8, 0, 0, 0, time.UTC)
	loaded, err := LoadDemo(db, notes, now)
	if err != nil || !loaded {
		t.Fatalf("load: %v %v", loaded, err)
	}
	count := func(q string) (n int) { db.QueryRow(q).Scan(&n); return }
	if count("SELECT COUNT(*) FROM users WHERE email LIKE '%@demo.forum.local'") != 10 || count("SELECT COUNT(*) FROM posts") != 30 || count("SELECT COUNT(*) FROM comments") < 100 {
		t.Fatal("demo rows missing")
	}
	if n := count("SELECT COUNT(*) FROM posts p WHERE liked != (SELECT COUNT(*) FROM post_reactions r WHERE r.post_id=p.id AND reaction_type='like')"); n != 0 {
		t.Fatalf("%d posts with wrong like counters", n)
	}
	if n := count("SELECT COUNT(*) FROM comments c JOIN comments p ON p.id=c.parent_id WHERE p.parent_id IS NOT NULL OR p.post_id!=c.post_id"); n != 0 {
		t.Fatalf("%d replies point at a reply or another post", n)
	}
	if n := count("SELECT COUNT(*) FROM comments WHERE created_at > '2026-12-29 08:00:00'"); n != 0 {
		t.Fatalf("%d comments dated in the future", n)
	}
	if again, err := LoadDemo(db, notes, now); err != nil || again {
		t.Fatalf("second load: %v %v", again, err)
	}
	if count("SELECT COUNT(*) FROM posts") != 30 {
		t.Fatal("demo data loaded twice")
	}
	var hash string
	db.QueryRow("SELECT password FROM users WHERE username='artem_ib'").Scan(&hash)
	if ComparePassword(hash, "wrong") == nil {
		t.Fatal("demo account accepts any password")
	}
	note, _ := os.ReadFile(notes)
	password := strings.TrimPrefix(strings.Split(string(note), "\n")[1], "Password: ")
	if ComparePassword(hash, password) != nil {
		t.Fatal("password in the notes file does not sign in")
	}
}
