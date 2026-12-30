package handlers

import (
	"context"
	"encoding/json"
	"forum/database"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

type fakeTelegram struct {
	sync.Mutex
	sent    []map[string]interface{}
	blocked map[float64]bool
}

func (f *fakeTelegram) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.URL.Path, "/botTEST-TOKEN/") {
		w.WriteHeader(404)
		w.Write([]byte(`{"ok":false,"error_code":404,"description":"Not Found"}`))
		return
	}
	var params map[string]interface{}
	json.NewDecoder(r.Body).Decode(&params)
	f.Lock()
	defer f.Unlock()
	if strings.HasSuffix(r.URL.Path, "/sendMessage") {
		if f.blocked[params["chat_id"].(float64)] {
			w.Write([]byte(`{"ok":false,"error_code":403,"description":"Forbidden: bot was blocked by the user"}`))
			return
		}
		f.sent = append(f.sent, params)
	}
	w.Write([]byte(`{"ok":true,"result":true}`))
}

func (f *fakeTelegram) texts(chat float64) []string {
	f.Lock()
	defer f.Unlock()
	var out []string
	for _, m := range f.sent {
		if m["chat_id"].(float64) == chat {
			out = append(out, m["text"].(string))
		}
	}
	return out
}

func TestTelegramIsOptional(t *testing.T) {
	testDB(t)
	addUser(t, "tg0@example.test", "tg_zero", "user")
	cookie := loginCookie(t, "tg0@example.test")
	t.Setenv("TELEGRAM_BOT_TOKEN", "")
	if page := getPage(SettingsHandler, "/settings", cookie).Body.String(); strings.Contains(page, `id="telegram"`) {
		t.Fatal("Telegram section shown without a bot")
	}
	if w := submit(TelegramHandler, "/account/telegram", url.Values{"action": {"link"}}, cookie); w.Code != 404 {
		t.Fatalf("linking without a bot: %d", w.Code)
	}
	// RunTelegram returns at once.
	RunTelegram(context.Background(), nil)
}

func TestTelegramLinkAndDelivery(t *testing.T) {
	testDB(t)
	fake := &fakeTelegram{blocked: map[float64]bool{}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	old := telegramBase
	telegramBase = srv.URL + "/bot"
	defer func() { telegramBase = old }()
	t.Setenv("TELEGRAM_BOT_TOKEN", "TEST-TOKEN")
	t.Setenv("TELEGRAM_BOT_USERNAME", "@forum_test_bot")

	owner := addUser(t, "tg@example.test", "tg_owner", "user")
	friend := addUser(t, "friend@example.test", "tg_friend", "user")
	cookie := loginCookie(t, "tg@example.test")
	if page := getPage(SettingsHandler, "/settings", cookie).Body.String(); !strings.Contains(page, "Connect Telegram") {
		t.Fatal("no Connect button")
	}
	w := submit(TelegramHandler, "/account/telegram", url.Values{"action": {"link"}}, cookie)
	loc := w.Header().Get("Location")
	if w.Code != 303 || !strings.HasPrefix(loc, "https://t.me/forum_test_bot?start=") {
		t.Fatalf("link: %d %s", w.Code, loc)
	}
	code := strings.TrimPrefix(loc, "https://t.me/forum_test_bot?start=")

	db, _ := database.OpenDB()
	defer db.Close()
	// An old notification must not be sent after linking.
	database.CreatePost(db, "Hello Telegram", "Text", owner, []int{1}, "2026-01-01 00:00:00", "")
	var postID int
	db.QueryRow("SELECT id FROM posts").Scan(&postID)
	database.AddComment(db, postID, friend, "before linking")

	ctx := context.Background()
	handleTelegramText(ctx, db, 777, "/start wrong-code")
	if got := fake.texts(777); len(got) != 1 || !strings.Contains(got[0], "expired") {
		t.Fatalf("wrong code answer: %v", got)
	}
	handleTelegramText(ctx, db, 777, "/start "+code)
	var chat int64
	db.QueryRow("SELECT telegram_chat_id FROM users WHERE id=?", owner).Scan(&chat)
	if chat != 777 {
		t.Fatalf("chat not linked: %d", chat)
	}
	// The code works once.
	handleTelegramText(ctx, db, 888, "/start "+code)
	db.QueryRow("SELECT telegram_chat_id FROM users WHERE id=?", owner).Scan(&chat)
	if chat != 777 {
		t.Fatal("a used code linked another chat")
	}

	database.AddComment(db, postID, friend, "after linking")
	database.SendMessage(db, friend, owner, "psst, a private message")
	deliverTelegram(ctx, db)
	got := fake.texts(777)
	joined := strings.Join(got, "\n---\n")
	if strings.Contains(joined, "before linking") {
		t.Fatal("old notification sent")
	}
	for _, want := range []string{"You received a comment", "«Hello Telegram»", "after linking", "/post?id=", "Message from tg_friend", "psst"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in %s", want, joined)
		}
	}
	// Nothing is sent twice.
	n := len(got)
	deliverTelegram(ctx, db)
	if len(fake.texts(777)) != n {
		t.Fatal("notifications sent twice")
	}
	// Private messages can be left out.
	submit(TelegramHandler, "/account/telegram", url.Values{"action": {"options"}}, cookie)
	database.SendMessage(db, friend, owner, "second secret")
	deliverTelegram(ctx, db)
	if strings.Contains(strings.Join(fake.texts(777), "\n"), "second secret") {
		t.Fatal("message forwarded after turning it off")
	}
	// Blocking the bot unlinks the chat.
	fake.blocked[777] = true
	database.AddComment(db, postID, friend, "while blocked")
	deliverTelegram(ctx, db)
	db.QueryRow("SELECT telegram_chat_id FROM users WHERE id=?", owner).Scan(&chat)
	if chat != 0 {
		t.Fatal("blocked bot still linked")
	}
	// /stop from a linked chat.
	fake.blocked[777] = false
	db.Exec("UPDATE users SET telegram_chat_id=777 WHERE id=?", owner)
	handleTelegramText(ctx, db, 777, "/stop")
	db.QueryRow("SELECT telegram_chat_id FROM users WHERE id=?", owner).Scan(&chat)
	if chat != 0 {
		t.Fatal("/stop did not unlink")
	}
	// Errors never contain the token.
	telegramBase = "http://127.0.0.1:1/bot"
	if err := telegramSend(ctx, 1, "x"); err == nil || strings.Contains(err.Error(), "TEST-TOKEN") {
		t.Fatalf("error leaks the token: %v", err)
	}
}
