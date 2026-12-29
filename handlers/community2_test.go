package handlers

import (
	"encoding/json"
	"forum/database"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func jsonRequest(h http.HandlerFunc, method, path string, values url.Values, cookie *http.Cookie) *httptest.ResponseRecorder {
	var body *strings.Reader
	if values != nil {
		body = strings.NewReader(values.Encode())
	} else {
		body = strings.NewReader("")
	}
	r := httptest.NewRequest(method, "https://localhost:4000"+path, body)
	r.Header.Set("Accept", "application/json")
	r.Header.Set("Origin", "https://localhost:4000")
	if values != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	r.AddCookie(cookie)
	w := httptest.NewRecorder()
	h(w, r)
	return w
}

func TestLiveMessagesAndBlocking(t *testing.T) {
	testDB(t)
	ann := addUser(t, "ann2@example.test", "ann2", "user")
	bob := addUser(t, "bob2@example.test", "bob2", "user")
	annC, bobC := loginCookie(t, "ann2@example.test"), loginCookie(t, "bob2@example.test")
	db, _ := database.OpenDB()
	defer db.Close()
	// Old accounts are not limited as newcomers.
	db.Exec("UPDATE users SET created_at='2020-01-01 00:00:00'")
	w := jsonRequest(MessagesHandler, "POST", "/messages?with="+itoa(bob), url.Values{"body": {"hello"}, "after": {"0"}}, annC)
	var got struct {
		Messages []struct {
			ID   int
			Mine bool
			Body string
		}
		Error string
	}
	json.Unmarshal(w.Body.Bytes(), &got)
	if w.Code != 200 || len(got.Messages) != 1 || !got.Messages[0].Mine || got.Messages[0].Body != "hello" {
		t.Fatalf("send: %d %s", w.Code, w.Body.String())
	}
	first := got.Messages[0].ID
	w = jsonRequest(MessagesHandler, "GET", "/messages?with="+itoa(ann)+"&after=0", nil, bobC)
	json.Unmarshal(w.Body.Bytes(), &got)
	if len(got.Messages) != 1 || got.Messages[0].Mine {
		t.Fatalf("poll: %s", w.Body.String())
	}
	if n, _ := database.UnreadMessages(db, bob); n != 0 {
		t.Fatal("polling marks messages read")
	}
	w = jsonRequest(MessagesHandler, "GET", "/messages?with="+itoa(ann)+"&after="+itoa(first), nil, bobC)
	json.Unmarshal(w.Body.Bytes(), &got)
	if len(got.Messages) != 0 {
		t.Fatal("after= returns only newer messages")
	}
	// Bob blocks Ann: no messages either way, her posts and comments go away for him.
	db.Exec("INSERT INTO posts(title,content,author_id,status) VALUES('Ann post','text',?,'published')", ann)
	db.Exec("INSERT INTO comments(post_id,user_id,content) VALUES(1,?,'Ann comment')", ann)
	submit(BlockHandler, "/block?id="+itoa(ann), url.Values{"next": {"/"}}, bobC)
	if !database.HasBlocked(db, bob, ann) {
		t.Fatal("not blocked")
	}
	w = jsonRequest(MessagesHandler, "POST", "/messages?with="+itoa(bob), url.Values{"body": {"still there?"}}, annC)
	json.Unmarshal(w.Body.Bytes(), &got)
	if w.Code != 422 || got.Error == "" {
		t.Fatalf("blocked member sent a message: %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(getPage(HomeHandler, "/", bobC).Body.String(), "Ann post") {
		t.Fatal("feed shows a blocked member's post")
	}
	if !strings.Contains(getPage(HomeHandler, "/", annC).Body.String(), "Ann post") {
		t.Fatal("the author no longer sees her own post")
	}
	if page := getPage(PostHandler, "/post?id=1", bobC).Body.String(); !strings.Contains(page, "hidden-comment") {
		t.Fatal("blocked member's comment is not folded away")
	}
	if !strings.Contains(getPage(SettingsHandler, "/settings", bobC).Body.String(), "ann2") {
		t.Fatal("settings do not list the block")
	}
	submit(BlockHandler, "/block?id="+itoa(ann), url.Values{}, bobC)
	if database.HasBlocked(db, bob, ann) {
		t.Fatal("unblock failed")
	}
	if w := submit(BlockHandler, "/block?id="+itoa(bob), url.Values{}, bobC); w.Code != 422 {
		t.Fatalf("blocked self: %d", w.Code)
	}
}

func TestSpamRules(t *testing.T) {
	testDB(t)
	addUser(t, "admin9@example.test", "admin9", "admin")
	fresh := addUser(t, "fresh@example.test", "fresh", "user")
	adminC, freshC := loginCookie(t, "admin9@example.test"), loginCookie(t, "fresh@example.test")
	// Banned words: whole words, any case, in comments and posts.
	submit(BannedWordsHandler, "/banned-words", url.Values{"action": {"add"}, "word": {"казино, spam"}}, adminC)
	db, _ := database.OpenDB()
	defer db.Close()
	if words, _ := database.BannedWords(db); len(words) != 2 {
		t.Fatalf("words: %v", words)
	}
	if database.CheckWords(db, "Лучшее КАЗИНО тут") == nil || database.CheckWords(db, "SPAM!") == nil {
		t.Fatal("banned word passed")
	}
	if database.CheckWords(db, "казиноман и spammer") != nil {
		t.Fatal("part of a longer word was blocked")
	}
	db.Exec("INSERT INTO posts(title,content,author_id,status) VALUES('Post','text',1,'published')")
	if w := submit(PostHandler, "/post?id=1&action=comment", url.Values{"content": {"заходите в казино"}}, freshC); w.Code != 422 {
		t.Fatalf("comment with a banned word: %d", w.Code)
	}
	if w := submit(BannedWordsHandler, "/banned-words", url.Values{"action": {"add"}, "word": {"x"}}, freshC); w.Code != 403 {
		t.Fatalf("a member edited the word list: %d", w.Code)
	}
	submit(BannedWordsHandler, "/banned-words", url.Values{"action": {"remove"}, "word": {"spam"}}, adminC)
	if database.CheckWords(db, "spam") != nil {
		t.Fatal("removed word still blocks")
	}
	// A day-old account writes at most 20 comments an hour.
	for i := 0; i < 20; i++ {
		if w := submit(PostHandler, "/post?id=1&action=comment", url.Values{"content": {"hi " + itoa(i)}}, freshC); w.Code != 303 && w.Code != 302 {
			t.Fatalf("comment %d: %d", i, w.Code)
		}
	}
	if w := submit(PostHandler, "/post?id=1&action=comment", url.Values{"content": {"one more"}}, freshC); w.Code != 422 {
		t.Fatalf("newcomer limit: %d", w.Code)
	}
	db.Exec("UPDATE users SET created_at='2020-01-01 00:00:00' WHERE id=?", fresh)
	if w := submit(PostHandler, "/post?id=1&action=comment", url.Values{"content": {"one more"}}, freshC); w.Code == 422 {
		t.Fatal("old account limited")
	}
	// The registration trap: a filled hidden field creates no account.
	submit(RegisterHandler, "/register", url.Values{"email": {"bot@example.test"}, "username": {"botty"}, "password": {"Goodpass1!"}, "website": {"http://spam"}}, nil)
	var n int
	db.QueryRow("SELECT COUNT(*) FROM users WHERE username='botty'").Scan(&n)
	if n != 0 {
		t.Fatal("a bot registered")
	}
}
