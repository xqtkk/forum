package database

import (
	"database/sql"
	"errors"
	"strings"
	"unicode/utf8"
)

// MaxMessageLength limits one direct message, in characters.
const MaxMessageLength = 2000

var (
	ErrMessageEmpty     = errors.New("write a message first")
	ErrMessageTooLong   = errors.New("a message can be at most 2000 characters")
	ErrMessageSelf      = errors.New("you cannot message yourself")
	ErrMessageRecipient = errors.New("this member cannot receive messages")
)

// Message is one direct message.
type Message struct {
	ID        int
	SenderID  int
	Body      string
	CreatedAt string
	Mine      bool
	Read      bool
}

// Conversation is the latest exchange with one member.
type Conversation struct {
	UserID     int
	Username   string
	AvatarPath string
	LastBody   string
	LastAt     string
	LastMine   bool
	Unread     int
}

// SendMessage stores a message from one member to another and returns its ID.
func SendMessage(db *sql.DB, senderID, recipientID int, body string) (int64, error) {
	body = strings.TrimSpace(strings.ReplaceAll(body, "\r\n", "\n"))
	if body == "" {
		return 0, ErrMessageEmpty
	}
	if utf8.RuneCountInString(body) > MaxMessageLength {
		return 0, ErrMessageTooLong
	}
	if senderID == recipientID {
		return 0, ErrMessageSelf
	}
	var exists int
	if err := db.QueryRow("SELECT COUNT(*) FROM users WHERE id=? AND deleted_at IS NULL", recipientID).Scan(&exists); err != nil {
		return 0, err
	}
	if exists == 0 {
		return 0, ErrMessageRecipient
	}
	res, err := db.Exec("INSERT INTO messages(sender_id,recipient_id,body) VALUES(?,?,?)", senderID, recipientID, body)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// Conversations lists everyone the user has exchanged messages with, the
// most recent exchange first.
func Conversations(db *sql.DB, userID int) ([]Conversation, error) {
	rows, err := db.Query(`WITH mine AS (
			SELECT CASE WHEN sender_id=? THEN recipient_id ELSE sender_id END AS other, MAX(id) AS last_id
			FROM messages WHERE sender_id=? OR recipient_id=? GROUP BY other)
		SELECT u.id, u.username, u.avatar_path, m.body, m.created_at, m.sender_id=?,
			(SELECT COUNT(*) FROM messages x WHERE x.sender_id=u.id AND x.recipient_id=? AND x.read_at IS NULL)
		FROM mine JOIN messages m ON m.id=mine.last_id JOIN users u ON u.id=mine.other
		ORDER BY m.id DESC`, userID, userID, userID, userID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []Conversation
	for rows.Next() {
		var c Conversation
		if err = rows.Scan(&c.UserID, &c.Username, &c.AvatarPath, &c.LastBody, &c.LastAt, &c.LastMine, &c.Unread); err != nil {
			return nil, err
		}
		if r := []rune(c.LastBody); len(r) > 90 {
			c.LastBody = string(r[:90]) + "…"
		}
		list = append(list, c)
	}
	return list, rows.Err()
}

// Thread returns the last messages between two members, oldest first, and
// marks the ones sent to the viewer as read.
func Thread(db *sql.DB, viewerID, otherID, limit int) ([]Message, error) {
	rows, err := db.Query(`SELECT id, sender_id, body, created_at, read_at IS NOT NULL FROM (
			SELECT * FROM messages WHERE (sender_id=? AND recipient_id=?) OR (sender_id=? AND recipient_id=?)
			ORDER BY id DESC LIMIT ?) ORDER BY id`, viewerID, otherID, otherID, viewerID, limit)
	if err != nil {
		return nil, err
	}
	var list []Message
	for rows.Next() {
		var m Message
		if err = rows.Scan(&m.ID, &m.SenderID, &m.Body, &m.CreatedAt, &m.Read); err != nil {
			rows.Close()
			return nil, err
		}
		m.Mine = m.SenderID == viewerID
		list = append(list, m)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	_, err = db.Exec("UPDATE messages SET read_at=CURRENT_TIMESTAMP WHERE sender_id=? AND recipient_id=? AND read_at IS NULL", otherID, viewerID)
	return list, err
}

// ThreadAfter returns the messages between two members newer than afterID,
// oldest first, and marks the ones sent to the viewer as read.
func ThreadAfter(db *sql.DB, viewerID, otherID, afterID int) ([]Message, error) {
	rows, err := db.Query(`SELECT id, sender_id, body, created_at, read_at IS NOT NULL FROM messages
		WHERE id>? AND ((sender_id=? AND recipient_id=?) OR (sender_id=? AND recipient_id=?)) ORDER BY id LIMIT 100`, afterID, viewerID, otherID, otherID, viewerID)
	if err != nil {
		return nil, err
	}
	var list []Message
	for rows.Next() {
		var m Message
		if err = rows.Scan(&m.ID, &m.SenderID, &m.Body, &m.CreatedAt, &m.Read); err != nil {
			rows.Close()
			return nil, err
		}
		m.Mine = m.SenderID == viewerID
		list = append(list, m)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	_, err = db.Exec("UPDATE messages SET read_at=CURRENT_TIMESTAMP WHERE sender_id=? AND recipient_id=? AND read_at IS NULL", otherID, viewerID)
	return list, err
}

// UnreadMessages counts the messages waiting for the user.
func UnreadMessages(db *sql.DB, userID int) (int, error) {
	var n int
	err := db.QueryRow("SELECT COUNT(*) FROM messages WHERE recipient_id=? AND read_at IS NULL", userID).Scan(&n)
	return n, err
}
