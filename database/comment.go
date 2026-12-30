package database

import (
	"database/sql"
	"fmt"
	"strings"
)

func ToggleDislikeComment(db *sql.DB, id, userID int) error {
	return toggleReaction(db, "comment", id, userID, "dislike")
}
func ToggleLikeComment(db *sql.DB, id, userID int) error {
	return toggleReaction(db, "comment", id, userID, "like")
}
func DeleteComment(db *sql.DB, id int) error {
	_, err := db.Exec("DELETE FROM comments WHERE id=?", id)
	return err
}
func UpdateComment(db *sql.DB, id, userID int, content string) error {
	content = strings.TrimSpace(content)
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var oldContent, sticker string
	var postID int
	if err = tx.QueryRow("SELECT content,post_id,sticker FROM comments WHERE id=? AND user_id=?", id, userID).Scan(&oldContent, &postID, &sticker); err != nil {
		return fmt.Errorf("comment not found or permission denied")
	}
	// A sticker comment may have its caption removed; others need text.
	if n := len([]rune(content)); (n < 1 && sticker == "") || n > 5000 {
		return fmt.Errorf("comment must contain 1–5,000 characters")
	}
	if _, err = tx.Exec("UPDATE comments SET content=?,updated_at=CURRENT_TIMESTAMP WHERE id=? AND user_id=?", content, id, userID); err != nil {
		return err
	}
	// Only people newly mentioned by the edit are notified.
	if err = notifyMentionsExcept(tx, content, postID, int64(id), userID, mentionSet(oldContent)); err != nil {
		return err
	}
	return tx.Commit()
}
