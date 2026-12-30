package handlers

import (
	"context"
	"encoding/json"
	"forum/database"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestScheduledPosts(t *testing.T) {
	testDB(t)
	author := addUser(t, "sched@example.test", "scheduler", "user")
	reader := addUser(t, "fan@example.test", "fan", "user")
	authorC, readerC := loginCookie(t, "sched@example.test"), loginCookie(t, "fan@example.test")
	db, _ := database.OpenDB()
	defer db.Close()
	db.Exec("UPDATE users SET created_at='2020-01-01 00:00:00'")
	database.ToggleSubscription(db, reader, "user", author)
	// The author is at UTC+5: getTimezoneOffset gives -300.
	local := time.Now().UTC().Add(5*time.Hour + 2*time.Hour).Format("2006-01-02T15:04")
	w := httptest.NewRecorder()
	CreatePostHandler(w, multipartRequest(t, "/create-post", map[string]string{"title": "Later", "content": "Soon", "category_ids": "1", "publish_at": local, "tz_offset": "-300"}, nil, authorC))
	if w.Code != 302 || !strings.HasPrefix(w.Header().Get("Location"), "/post?id=") {
		t.Fatalf("schedule: %d %s", w.Code, w.Body.String())
	}
	var status, at string
	db.QueryRow("SELECT status,publish_at FROM posts WHERE id=1").Scan(&status, &at)
	want := time.Now().UTC().Add(2 * time.Hour).Format("2006-01-02 15:04")
	if status != "scheduled" || !strings.HasPrefix(at, want) {
		t.Fatalf("status %s at %s, want %s", status, at, want)
	}
	if strings.Contains(getPage(HomeHandler, "/", readerC).Body.String(), "Later") || getPage(PostHandler, "/post?id=1", readerC).Code != 404 {
		t.Fatal("a scheduled post is visible early")
	}
	if !strings.Contains(getPage(PostHandler, "/post?id=1", authorC).Body.String(), "scheduled-banner") {
		t.Fatal("the author does not see the schedule")
	}
	if n, _ := database.PublishDue(db, time.Now()); n != 0 {
		t.Fatal("published too early")
	}
	if n, _ := database.PublishDue(db, time.Now().Add(3*time.Hour)); n != 1 {
		t.Fatal("not published when due")
	}
	var told int
	db.QueryRow("SELECT COUNT(*) FROM notifications WHERE user_id=? AND notification_type='New post by someone you follow'", reader).Scan(&told)
	if told != 1 || !strings.Contains(getPage(HomeHandler, "/", readerC).Body.String(), "Later") {
		t.Fatalf("after publishing: told %d", told)
	}
	if _, ok, _ := parsePublishAt("2000-01-01T10:00", "0", time.Now()); ok {
		t.Fatal("a past time scheduled a post")
	}
	if _, _, err := parsePublishAt(time.Now().AddDate(0, 0, 90).Format("2006-01-02T15:04"), "0", time.Now()); err == nil {
		t.Fatal("90 days ahead accepted")
	}
}

func TestWeeklyDigestAndExport(t *testing.T) {
	testDB(t)
	t.Setenv("FORUM_DEV_MAIL", "1")
	mailDir := t.TempDir()
	t.Setenv("FORUM_MAIL_DIR", mailDir)
	reader := addUser(t, "digest@example.test", "digester", "user")
	writer := addUser(t, "writer@example.test", "writer", "user")
	readerC := loginCookie(t, "digest@example.test")
	db, _ := database.OpenDB()
	defer db.Close()
	db.Exec("UPDATE users SET digest_weekly=1, email_verified=1, lang='ru' WHERE id=?", reader)
	database.ToggleSubscription(db, reader, "user", writer)
	db.Exec("INSERT INTO posts(title,content,author_id,status,created_at) VALUES('Fresh news','text',?,'published',datetime('now'))", writer)
	if n, err := SendDueDigests(context.Background(), db, time.Now()); err != nil || n != 1 {
		t.Fatalf("digest sent %d: %v", n, err)
	}
	files, _ := filepath.Glob(filepath.Join(mailDir, "*.eml"))
	if len(files) != 1 {
		t.Fatalf("%d mails", len(files))
	}
	mail, _ := os.ReadFile(files[0])
	if !strings.Contains(string(mail), "Fresh news") || !strings.Contains(string(mail), "Subject: =?utf-8?b?") || !strings.Contains(string(mail), "Новые посты") {
		t.Fatalf("digest mail:\n%s", mail)
	}
	if n, _ := SendDueDigests(context.Background(), db, time.Now()); n != 0 {
		t.Fatal("digest sent twice in a week")
	}
	// Export: everything about the member, nothing about others.
	db.Exec("INSERT INTO comments(post_id,user_id,content) VALUES(1,?,'my comment')", reader)
	database.SendMessage(db, reader, writer, "private hello")
	w := getPage(ExportHandler, "/account/export", readerC)
	if w.Code != 200 || !strings.Contains(w.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("export: %d", w.Code)
	}
	var data map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil {
		t.Fatal(err)
	}
	profile := data["profile"].(map[string]interface{})
	if profile["username"] != "digester" || len(data["comments"].([]interface{})) != 1 || len(data["messages"].([]interface{})) != 1 {
		t.Fatalf("export content: %v", data)
	}
	if strings.Contains(w.Body.String(), "writer@example.test") {
		t.Fatal("export leaks another member's email")
	}
}
