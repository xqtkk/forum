package handlers

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"forum/database"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

// Telegram notifications are optional twice over: the server owner turns
// them on by creating a bot with @BotFather and setting TELEGRAM_BOT_TOKEN
// and TELEGRAM_BOT_USERNAME; then each member decides in their settings
// whether to link a chat. Without the token none of this shows anywhere.
//
// Linking: the settings page opens t.me/<bot>?start=<one-time code>; the
// member presses Start and the bot learns their chat. The forum reads the
// bot's updates by long polling, so it needs no public webhook address.

var telegramBase = "https://api.telegram.org/bot"

var telegramClient = &http.Client{Timeout: 40 * time.Second}

const telegramLinkLifetime = 15 * time.Minute

func telegramToken() string    { return os.Getenv("TELEGRAM_BOT_TOKEN") }
func telegramUsername() string { return strings.TrimPrefix(os.Getenv("TELEGRAM_BOT_USERNAME"), "@") }

// telegramConfigured reports whether the server owner set up a bot.
func telegramConfigured() bool { return telegramToken() != "" && telegramUsername() != "" }

// telegramCall calls a Bot API method. The token is part of the URL, so it
// is removed from any error before the error can be logged.
func telegramCall(ctx context.Context, method string, params, result interface{}) error {
	token := telegramToken()
	body, err := json.Marshal(params)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, telegramBase+token+"/"+method, bytes.NewReader(body))
	if err != nil {
		return errors.New("telegram: bad request")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := telegramClient.Do(req)
	if err != nil {
		return errors.New(strings.ReplaceAll(err.Error(), token, "<token>"))
	}
	defer resp.Body.Close()
	var answer struct {
		OK          bool            `json:"ok"`
		Result      json.RawMessage `json:"result"`
		ErrorCode   int             `json:"error_code"`
		Description string          `json:"description"`
	}
	if err = json.NewDecoder(resp.Body).Decode(&answer); err != nil {
		return fmt.Errorf("telegram %s: unreadable answer (HTTP %d)", method, resp.StatusCode)
	}
	if !answer.OK {
		return &telegramError{Code: answer.ErrorCode, Description: answer.Description}
	}
	if result != nil {
		return json.Unmarshal(answer.Result, result)
	}
	return nil
}

type telegramError struct {
	Code        int
	Description string
}

func (e *telegramError) Error() string {
	return fmt.Sprintf("telegram error %d: %s", e.Code, e.Description)
}

// blockedBot reports an error meaning the member blocked the bot or the
// chat no longer exists; their link is then removed.
func blockedBot(err error) bool {
	var te *telegramError
	return errors.As(err, &te) && (te.Code == 403 || (te.Code == 400 && strings.Contains(te.Description, "chat not found")))
}

func telegramSend(ctx context.Context, chatID int64, text string) error {
	return telegramCall(ctx, "sendMessage", map[string]interface{}{"chat_id": chatID, "text": text, "disable_web_page_preview": true}, nil)
}

// RunTelegram links chats and delivers notifications until ctx ends. It
// does nothing when no bot is configured.
func RunTelegram(ctx context.Context, db *sql.DB) {
	if !telegramConfigured() {
		return
	}
	log.Printf("telegram: notifications through @%s", telegramUsername())
	go telegramUpdates(ctx, db)
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		deliverTelegram(ctx, db)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// telegramUpdates reads what members send to the bot: /start <code> links
// a chat, /stop unlinks it.
func telegramUpdates(ctx context.Context, db *sql.DB) {
	offset := int64(0)
	for ctx.Err() == nil {
		var updates []struct {
			UpdateID int64 `json:"update_id"`
			Message  *struct {
				Text string `json:"text"`
				Chat struct {
					ID   int64  `json:"id"`
					Type string `json:"type"`
				} `json:"chat"`
			} `json:"message"`
		}
		err := telegramCall(ctx, "getUpdates", map[string]interface{}{"offset": offset, "timeout": 25, "allowed_updates": []string{"message"}}, &updates)
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("telegram updates: %v", err)
				sleepCtx(ctx, 20*time.Second)
			}
			continue
		}
		for _, u := range updates {
			offset = u.UpdateID + 1
			if u.Message == nil || u.Message.Chat.Type != "private" {
				continue
			}
			handleTelegramText(ctx, db, u.Message.Chat.ID, strings.TrimSpace(u.Message.Text))
		}
	}
}

func sleepCtx(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// handleTelegramText answers one message sent to the bot.
func handleTelegramText(ctx context.Context, db *sql.DB, chatID int64, text string) {
	command, arg, _ := strings.Cut(text, " ")
	switch strings.ToLower(strings.Split(command, "@")[0]) {
	case "/start":
		if arg == "" {
			_ = telegramSend(ctx, chatID, "Open the forum's settings and press “Connect Telegram” to link this chat.\nОткройте настройки форума и нажмите «Подключить Telegram», чтобы связать этот чат.")
			return
		}
		var userID int
		var lang string
		err := db.QueryRow(`DELETE FROM telegram_links WHERE token_hash=? AND expires_at>CURRENT_TIMESTAMP RETURNING user_id`, tokenHash(strings.TrimSpace(arg))).Scan(&userID)
		if err == nil {
			// One chat belongs to one account; start from the newest notification.
			_, err = db.Exec(`UPDATE users SET telegram_chat_id=0 WHERE telegram_chat_id=? AND id<>?`, chatID, userID)
		}
		if err == nil {
			_, err = db.Exec(`UPDATE users SET telegram_chat_id=?,
				telegram_sent_id=(SELECT COALESCE(MAX(id),0) FROM notifications WHERE user_id=users.id),
				telegram_msg_sent_id=(SELECT COALESCE(MAX(id),0) FROM messages WHERE recipient_id=users.id)
				WHERE id=?`, chatID, userID)
		}
		if err != nil {
			_ = telegramSend(ctx, chatID, "This link has expired. Press “Connect Telegram” in the forum's settings again.\nСсылка устарела. Нажмите «Подключить Telegram» в настройках форума ещё раз.")
			return
		}
		var name string
		_ = db.QueryRow("SELECT username,lang FROM users WHERE id=?", userID).Scan(&name, &lang)
		_ = telegramSend(ctx, chatID, translate(lang, "Connected to the forum as %s. Notifications will arrive here. Send /stop to turn them off.", name))
	case "/stop":
		var lang string
		err := db.QueryRow("UPDATE users SET telegram_chat_id=0 WHERE telegram_chat_id=? RETURNING lang", chatID).Scan(&lang)
		if err == nil {
			_ = telegramSend(ctx, chatID, translate(lang, "Disconnected. The forum will not write here any more."))
		}
	}
}

// deliverTelegram sends notifications and private messages that arrived
// since the last delivery.
func deliverTelegram(ctx context.Context, db *sql.DB) {
	type item struct {
		userID int
		chatID int64
		id     int
		lang   string
		text   string
		dm     bool
	}
	var items []item
	rows, err := db.QueryContext(ctx, `SELECT u.id,u.telegram_chat_id,u.lang,n.id,n.notification_type,COALESCE(p.title,''),COALESCE(n.post_id,0),COALESCE(n.comment_id,0),COALESCE(NULLIF(c.content,''),n.comment_content,'')
		FROM notifications n JOIN users u ON u.id=n.user_id LEFT JOIN posts p ON p.id=n.post_id LEFT JOIN comments c ON c.id=n.comment_id
		WHERE u.telegram_chat_id<>0 AND n.id>u.telegram_sent_id ORDER BY n.id LIMIT 100`)
	if err != nil {
		log.Printf("telegram: %v", err)
		return
	}
	for rows.Next() {
		var it item
		var kind, title, content string
		var postID, commentID int
		if err = rows.Scan(&it.userID, &it.chatID, &it.lang, &it.id, &kind, &title, &postID, &commentID, &content); err != nil {
			rows.Close()
			return
		}
		it.text = telegramNotificationText(it.lang, kind, title, content, postID, commentID)
		items = append(items, it)
	}
	rows.Close()
	rows, err = db.QueryContext(ctx, `SELECT u.id,u.telegram_chat_id,u.lang,m.id,s.username,m.sender_id,m.body
		FROM messages m JOIN users u ON u.id=m.recipient_id JOIN users s ON s.id=m.sender_id
		WHERE u.telegram_chat_id<>0 AND u.telegram_messages=1 AND m.id>u.telegram_msg_sent_id AND m.read_at IS NULL ORDER BY m.id LIMIT 100`)
	if err != nil {
		log.Printf("telegram: %v", err)
		return
	}
	for rows.Next() {
		var it item
		var sender string
		var senderID int
		var body string
		if err = rows.Scan(&it.userID, &it.chatID, &it.lang, &it.id, &sender, &senderID, &body); err != nil {
			rows.Close()
			return
		}
		it.dm = true
		it.text = "✉️ " + translate(it.lang, "Message from %s", sender) + "\n" + snippetText(body, 300) + "\n" + baseURL() + "/messages?with=" + strconv.Itoa(senderID)
		items = append(items, it)
	}
	rows.Close()
	unlinked := map[int]bool{}
	for _, it := range items {
		if unlinked[it.userID] || ctx.Err() != nil {
			continue
		}
		err := telegramSend(ctx, it.chatID, it.text)
		if blockedBot(err) {
			unlinked[it.userID] = true
			_, _ = db.Exec("UPDATE users SET telegram_chat_id=0 WHERE id=?", it.userID)
			continue
		}
		if err != nil {
			log.Printf("telegram delivery: %v", err)
			return // try again on the next round
		}
		column := "telegram_sent_id"
		if it.dm {
			column = "telegram_msg_sent_id"
		}
		_, _ = db.Exec("UPDATE users SET "+column+"=? WHERE id=? AND "+column+"<?", it.id, it.userID, it.id)
		// Telegram allows about 30 messages a second; stay far below.
		sleepCtx(ctx, 60*time.Millisecond)
	}
}

// telegramNotificationText is one notification as a short plain message.
func telegramNotificationText(lang, kind, title, content string, postID, commentID int) string {
	var b strings.Builder
	b.WriteString("🔔 " + translate(lang, kind))
	if title != "" {
		b.WriteString("\n«" + title + "»")
	}
	if content == database.StickerText {
		content = translate(lang, content)
	}
	if content != "" {
		b.WriteString("\n" + snippetText(content, 300))
	}
	if postID > 0 {
		link := baseURL() + "/post?id=" + strconv.Itoa(postID)
		if commentID > 0 {
			link += "&comment=" + strconv.Itoa(commentID) + "#comment-" + strconv.Itoa(commentID)
		}
		b.WriteString("\n" + link)
	}
	return b.String()
}

// snippetText shortens text to max characters on a word boundary.
func snippetText(text string, max int) string {
	r := []rune(strings.TrimSpace(text))
	if len(r) <= max {
		return string(r)
	}
	cut := string(r[:max])
	if i := strings.LastIndexAny(cut, " \n"); i > max/2 {
		cut = cut[:i]
	}
	return cut + "…"
}

// TelegramHandler links (opens the bot with a one-time code) or unlinks the
// member's chat, and saves whether private messages are forwarded.
func TelegramHandler(w http.ResponseWriter, r *http.Request) {
	v, h, ok := settingsForm(w, r)
	if !ok {
		return
	}
	defer h.release()
	if !telegramConfigured() {
		ErrorHandler(w, "Telegram notifications are not set up on this server", http.StatusNotFound)
		return
	}
	switch r.FormValue("action") {
	case "link":
		code := randomToken()
		expires := time.Now().UTC().Add(telegramLinkLifetime).Format("2006-01-02 15:04:05")
		_, _ = h.Exec("DELETE FROM telegram_links WHERE user_id=? OR expires_at<=CURRENT_TIMESTAMP", v.ID)
		if _, err := h.Exec("INSERT INTO telegram_links(token_hash,user_id,expires_at) VALUES(?,?,?)", tokenHash(code), v.ID, expires); err != nil {
			ErrorHandler(w, "Unable to start linking", http.StatusInternalServerError)
			return
		}
		_, _ = h.Exec("UPDATE users SET lang=? WHERE id=?", langOf(w), v.ID)
		http.Redirect(w, r, "https://t.me/"+telegramUsername()+"?start="+code, http.StatusSeeOther)
		return
	case "unlink":
		var chatID int64
		_ = h.QueryRow("SELECT telegram_chat_id FROM users WHERE id=?", v.ID).Scan(&chatID)
		if _, err := h.Exec("UPDATE users SET telegram_chat_id=0 WHERE id=?", v.ID); err != nil {
			ErrorHandler(w, "Unable to save settings", http.StatusInternalServerError)
			return
		}
		if chatID != 0 {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = telegramSend(ctx, chatID, translate(langOf(w), "Disconnected. The forum will not write here any more."))
			cancel()
		}
	case "options":
		if _, err := h.Exec("UPDATE users SET telegram_messages=? WHERE id=?", r.FormValue("telegram_messages") == "on", v.ID); err != nil {
			ErrorHandler(w, "Unable to save settings", http.StatusInternalServerError)
			return
		}
	default:
		ErrorHandler(w, "Unknown action", http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/settings?notice=telegram#telegram", http.StatusSeeOther)
}
