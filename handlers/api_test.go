package handlers

import (
	"encoding/json"
	"forum/database"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

func apiCall(t *testing.T, method, path, token, body string) (int, map[string]interface{}, string) {
	t.Helper()
	r := httptest.NewRequest(method, "https://localhost:4000"+path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	// Through the same protection as the real server: no Origin header.
	ProtectRequests(http.HandlerFunc(APIHandler)).ServeHTTP(w, r)
	var out map[string]interface{}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out, w.Body.String()
}

var tokenPattern = regexp.MustCompile(`frm_[A-Za-z0-9_-]{43}`)

func makeToken(t *testing.T, cookie *http.Cookie, scope string) string {
	t.Helper()
	w := submit(APITokensHandler, "/account/api-tokens", url.Values{"action": {"create"}, "name": {"bot " + scope}, "scope": {scope}, "days": {"30"}}, cookie)
	token := tokenPattern.FindString(w.Body.String())
	if w.Code != 200 || token == "" {
		t.Fatalf("token page: %d", w.Code)
	}
	return token
}

func TestAPI(t *testing.T) {
	testDB(t)
	me := addUser(t, "api@example.test", "api_user", "user")
	other := addUser(t, "other@example.test", "api_other", "user")
	db, _ := database.OpenDB()
	defer db.Close()
	// Old enough to post without the newcomer queue.
	db.Exec("UPDATE users SET created_at='2020-01-01 00:00:00'")
	database.CreatePost(db, "First post", "Hello **world**", other, []int{1}, "2026-01-01 00:00:00", "")
	var postID int
	db.QueryRow("SELECT id FROM posts").Scan(&postID)
	database.AddComment(db, postID, other, "a comment")
	cookie := loginCookie(t, "api@example.test")
	read := makeToken(t, cookie, "read")
	write := makeToken(t, cookie, "write")
	var stored int
	db.QueryRow("SELECT COUNT(*) FROM api_tokens WHERE token_hash=?", read).Scan(&stored)
	if stored != 0 {
		t.Fatal("token stored in plain text")
	}

	if code, _, _ := apiCall(t, "GET", "/api/v1/me", "", ""); code != 401 {
		t.Fatalf("no token: %d", code)
	}
	if code, _, _ := apiCall(t, "GET", "/api/v1/me", "frm_nope", ""); code != 401 {
		t.Fatalf("bad token: %d", code)
	}
	code, out, _ := apiCall(t, "GET", "/api/v1/me", read, "")
	if code != 200 || out["username"] != "api_user" || out["token_can_write"] != false {
		t.Fatalf("me: %d %v", code, out)
	}
	code, out, _ = apiCall(t, "GET", "/api/v1/posts", read, "")
	if code != 200 || out["total"].(float64) != 1 {
		t.Fatalf("posts: %d %v", code, out)
	}
	first := out["posts"].([]interface{})[0].(map[string]interface{})
	if first["title"] != "First post" || first["excerpt"] != "Hello world" {
		t.Fatalf("post item %v", first)
	}
	code, out, _ = apiCall(t, "GET", "/api/v1/posts/"+itoa(postID), read, "")
	if code != 200 || len(out["comments"].([]interface{})) != 1 {
		t.Fatalf("post: %d %v", code, out)
	}
	// Reading tokens cannot write.
	if code, _, _ := apiCall(t, "POST", "/api/v1/posts/"+itoa(postID)+"/comments", read, `{"content":"hi"}`); code != 403 {
		t.Fatalf("read token wrote: %d", code)
	}
	code, out, body := apiCall(t, "POST", "/api/v1/posts/"+itoa(postID)+"/comments", write, `{"content":"from the API @api_other"}`)
	if code != 201 || out["id"] == nil {
		t.Fatalf("comment: %d %s", code, body)
	}
	code, _, _ = apiCall(t, "POST", "/api/v1/posts/"+itoa(postID)+"/comments", write, `{"sticker":"b:party"}`)
	if code != 201 {
		t.Fatalf("sticker comment: %d", code)
	}
	code, out, body = apiCall(t, "POST", "/api/v1/posts", write, `{"title":"Made by a script","content":"Body text","categories":[1]}`)
	if code != 201 || out["status"] != "published" {
		t.Fatalf("create post: %d %s", code, body)
	}
	for _, bad := range []string{`{"title":"x","content":"y","categories":[]}`, `{"title":"","content":"y","categories":[1]}`, `{"title":"x","content":"y","categories":[99]}`, `{"nonsense":1}`, `not json`} {
		if code, _, _ := apiCall(t, "POST", "/api/v1/posts", write, bad); code != 422 && code != 400 {
			t.Fatalf("%s accepted: %d", bad, code)
		}
	}
	// The other member sees the mention notification; I see the reply notification list.
	var mentions int
	db.QueryRow("SELECT COUNT(*) FROM notifications WHERE user_id=? AND notification_type='You were mentioned'", other).Scan(&mentions)
	if mentions != 1 {
		t.Fatal("mention through the API not notified")
	}
	code, _, body = apiCall(t, "GET", "/api/v1/notifications", read, "")
	if code != 200 || !strings.HasPrefix(strings.TrimSpace(body), "[") {
		t.Fatalf("notifications: %d %s", code, body)
	}
	if code, out, _ := apiCall(t, "GET", "/api/v1/users/"+itoa(other), read, ""); code != 200 || out["username"] != "api_other" {
		t.Fatalf("user: %d %v", code, out)
	}
	if code, _, _ := apiCall(t, "GET", "/api/v1/nothing", read, ""); code != 404 {
		t.Fatal("unknown endpoint")
	}
	// Suspended members can read but not write.
	db.Exec("UPDATE users SET banned_until='2999-01-01 00:00:00' WHERE id=?", me)
	if code, _, _ := apiCall(t, "POST", "/api/v1/posts/"+itoa(postID)+"/comments", write, `{"content":"hi"}`); code != 403 {
		t.Fatalf("suspended member wrote: %d", code)
	}
	db.Exec("UPDATE users SET banned_until=NULL WHERE id=?", me)
	// Revoked tokens stop working; another member cannot revoke mine.
	var id int
	db.QueryRow("SELECT id FROM api_tokens WHERE can_write=1").Scan(&id)
	otherCookie := loginCookie(t, "other@example.test")
	submit(APITokensHandler, "/account/api-tokens", url.Values{"action": {"revoke"}, "id": {itoa(id)}}, otherCookie)
	if code, _, _ := apiCall(t, "GET", "/api/v1/me", write, ""); code != 200 {
		t.Fatal("someone else revoked my token")
	}
	submit(APITokensHandler, "/account/api-tokens", url.Values{"action": {"revoke"}, "id": {itoa(id)}}, cookie)
	if code, _, _ := apiCall(t, "GET", "/api/v1/me", write, ""); code != 401 {
		t.Fatal("revoked token still works")
	}
	// Expired tokens too.
	db.Exec("UPDATE api_tokens SET expires_at='2000-01-01 00:00:00'")
	if code, _, _ := apiCall(t, "GET", "/api/v1/me", read, ""); code != 401 {
		t.Fatal("expired token works")
	}
	// The settings page lists tokens without showing them.
	page := getPage(SettingsHandler, "/settings", cookie).Body.String()
	if !strings.Contains(page, "bot read") || strings.Contains(page, read) {
		t.Fatal("settings token list wrong")
	}
	// A browser form with a session cookie gets nothing from the API.
	r := httptest.NewRequest("GET", "https://localhost:4000/api/v1/me", nil)
	r.AddCookie(cookie)
	w := httptest.NewRecorder()
	APIHandler(w, r)
	if w.Code != 401 {
		t.Fatal("API accepted a session cookie")
	}
}

func TestAPIRateLimit(t *testing.T) {
	allowed := 0
	for i := 0; i < 100; i++ {
		if apiAllow(987654) {
			allowed++
		}
	}
	if allowed > 31 || allowed < 29 {
		t.Fatalf("burst allowed %d", allowed)
	}
}
