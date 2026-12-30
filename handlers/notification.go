package handlers

import (
	"database/sql"
	"encoding/json"
	"errors"
	"forum/database"
	"log"
	"net/http"
	"strconv"
)

func NotificationCountHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		ErrorHandler(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	cookie, _ := GetSessionID(w, r)
	viewer, ok := lookupSessionRequest(r, cookie.Value)
	if !ok {
		http.Error(w, "Sign in required", http.StatusUnauthorized)
		return
	}
	db, release, err := requestDB(r)
	if err != nil {
		ErrorHandler(w, "Database connection error", http.StatusInternalServerError)
		return
	}
	defer release()
	var count, messages int
	if err = db.QueryRow("SELECT (SELECT COUNT(*) FROM notifications WHERE user_id=? AND is_read=0),(SELECT COUNT(*) FROM messages WHERE recipient_id=? AND read_at IS NULL)", viewer.ID, viewer.ID).Scan(&count, &messages); err != nil {
		ErrorHandler(w, "Unable to count notifications", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]int{"count": count, "messages": messages})
}

func NotificationsHandler(w http.ResponseWriter, r *http.Request) {
	v, ok := signedInViewer(w, r)
	if !ok {
		return
	}
	db, release, err := requestDB(r)
	if err != nil {
		ErrorHandler(w, "Database connection error", http.StatusInternalServerError)
		return
	}
	defer release()

	if r.Method == http.MethodPost {
		id, err := strconv.Atoi(r.URL.Query().Get("id"))
		if err != nil {
			ErrorHandler(w, "Invalid notification ID", http.StatusBadRequest)
			return
		}
		var owner int
		if err := db.QueryRow("SELECT user_id FROM notifications WHERE id=?", id).Scan(&owner); err != nil || owner != v.ID {
			ErrorHandler(w, "Notification not found", http.StatusNotFound)
			return
		}
		if err := handleNotificationActions(w, r, db, id); err != nil {
			return
		}
		http.Redirect(w, r, "/notifications", http.StatusSeeOther)
		return
	}

	rows, err := db.Query(`
	SELECT n.id, n.notification_type, CAST(n.created_at AS TEXT), p.id AS post_id, COALESCE(NULLIF(c.content,''),n.comment_content) AS comment_content, n.is_read, c.id
	FROM notifications n
	LEFT JOIN posts p ON n.post_id = p.id
	LEFT JOIN comments c ON n.comment_id = c.id
	WHERE n.user_id = ?
	ORDER BY n.created_at DESC, n.id DESC`, v.ID)
	if err != nil {
		ErrorHandler(w, "Database query failed", http.StatusInternalServerError)
		return
	}
	defer rows.Close()
	var activities []Notification
	unread, read := 0, 0
	for rows.Next() {
		var n Notification
		if err := rows.Scan(&n.ID, &n.Type, &n.CreatedAt, &n.PostID, &n.CommentContent, &n.IsRead, &n.CommentID); err != nil {
			log.Println(err)
			ErrorHandler(w, "Unable to read notifications", http.StatusInternalServerError)
			return
		}
		stickerText(langOf(w), n.CommentContent)
		if n.IsRead {
			read++
		} else {
			unread++
		}
		activities = append(activities, n)
	}
	if err := rows.Err(); err != nil {
		ErrorHandler(w, "Unable to read notifications", http.StatusInternalServerError)
		return
	}
	rows.Close()
	tab := "new"
	if r.URL.Query().Get("tab") == "archive" {
		tab = "archive"
	}
	data, err := pageData(db, v)
	if err != nil {
		ErrorHandler(w, "Unable to load the page", http.StatusInternalServerError)
		return
	}
	data["Activities"] = activities
	data["Tab"] = tab
	data["UnreadCount"] = unread
	data["ReadCount"] = read
	renderPage(w, "notifications.html", data)
}

type Notification struct {
	ID             int
	Type           string
	PostID         *int
	CommentContent *string
	CreatedAt      string
	IsRead         bool
	CommentID      *int
}

func handleNotificationActions(w http.ResponseWriter, r *http.Request, db *sql.DB, ID int) error {
	action := r.URL.Query().Get("action")
	switch action {
	case "read":
		if _, err := db.Exec("UPDATE notifications SET is_read=1 WHERE id=?", ID); err != nil {
			ErrorHandler(w, "Unable to update notification", 500)
			return err
		}
	default:
		ErrorHandler(w, "Invalid action", http.StatusBadRequest)
		return errors.New("invalid action")
	}

	return nil
}

// ReadNotificationsHandler keeps the old archive address working.
func ReadNotificationsHandler(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/notifications?tab=archive", http.StatusMovedPermanently)
}

// stickerText shows "[sticker]" in the reader's language.
func stickerText(lang string, text *string) {
	if text != nil && *text == database.StickerText {
		*text = translate(lang, database.StickerText)
	}
}
