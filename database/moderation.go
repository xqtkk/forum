package database

import (
	"database/sql"
	"fmt"
)

// Post statuses.
const (
	StatusPublished = "published"
	StatusScheduled = "scheduled" // publishes itself at publish_at
	StatusPending   = "pending"
)

// Pre-moderation modes, stored in settings under "premoderation".
const (
	PremodOff = "off" // every post is published at once
	PremodNew = "new" // posts by newcomers wait for a moderator
	PremodAll = "all" // posts by regular users wait for a moderator
)

// NewcomerPostLimit is how many published posts a user needs before their
// posts skip the queue in PremodNew mode.
const NewcomerPostLimit = 3

// ReportReasons are the moderator's filter categories from the subject.
var ReportReasons = []string{"irrelevant", "obscene", "illegal", "insulting"}

func validReason(reason string) bool {
	for _, r := range ReportReasons {
		if r == reason {
			return true
		}
	}
	return false
}

type execer interface {
	Exec(query string, args ...interface{}) (sql.Result, error)
}

func notify(db execer, userID int, kind string, postID interface{}, details string) error {
	_, err := db.Exec("INSERT INTO notifications(user_id,notification_type,post_id,comment_content) VALUES(?,?,?,?)", userID, kind, postID, details)
	return err
}

// GetSetting returns a forum setting, or fallback when it is not set.
func GetSetting(db *sql.DB, key, fallback string) (string, error) {
	var value string
	err := db.QueryRow("SELECT value FROM settings WHERE key=?", key).Scan(&value)
	if err == sql.ErrNoRows {
		return fallback, nil
	}
	return value, err
}

func SetSetting(db *sql.DB, key, value string) error {
	_, err := db.Exec("INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", key, value)
	return err
}

// PremoderationMode returns the current mode (PremodOff by default).
func PremoderationMode(db *sql.DB) (string, error) {
	mode, err := GetSetting(db, "premoderation", PremodOff)
	if err != nil {
		return PremodOff, err
	}
	switch mode {
	case PremodNew, PremodAll:
		return mode, nil
	}
	return PremodOff, nil
}

func SetPremoderationMode(db *sql.DB, mode string) error {
	switch mode {
	case PremodOff, PremodNew, PremodAll:
		return SetSetting(db, "premoderation", mode)
	}
	return fmt.Errorf("unknown pre-moderation mode")
}

// NewPostStatus decides whether a new post by userID is published at once.
// Moderators and administrators are never queued.
func NewPostStatus(db *sql.DB, userID int) (string, error) {
	mode, err := PremoderationMode(db)
	if err != nil || mode == PremodOff {
		return StatusPublished, err
	}
	var role string
	var published int
	if err = db.QueryRow("SELECT role,(SELECT COUNT(*) FROM posts WHERE author_id=users.id AND status='published') FROM users WHERE id=?", userID).Scan(&role, &published); err != nil {
		return StatusPublished, err
	}
	if role == "moderator" || role == "admin" {
		return StatusPublished, nil
	}
	if mode == PremodNew && published >= NewcomerPostLimit {
		return StatusPublished, nil
	}
	return StatusPending, nil
}

// PendingPost is one entry of the moderation queue.
type PendingPost struct {
	ID             int
	Title, Content string
	Author         string
	AuthorID       int
	CreatedAt      string
	Category       string
	ImagePath      string
}

func PendingPosts(db *sql.DB) ([]PendingPost, error) {
	rows, err := db.Query(`SELECT p.id,p.title,p.content,COALESCE(u.username,'Unknown'),p.author_id,CAST(p.created_at AS TEXT),
		COALESCE((SELECT group_concat(c.name, ', ') FROM post_categories pc JOIN categories c ON c.id=pc.category_id WHERE pc.post_id=p.id),''),COALESCE(p.image_path,'')
		FROM posts p LEFT JOIN users u ON u.id=p.author_id WHERE p.status='pending' ORDER BY p.created_at, p.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []PendingPost
	for rows.Next() {
		var p PendingPost
		if err = rows.Scan(&p.ID, &p.Title, &p.Content, &p.Author, &p.AuthorID, &p.CreatedAt, &p.Category, &p.ImagePath); err != nil {
			return nil, err
		}
		list = append(list, p)
	}
	return list, rows.Err()
}

func CountPendingPosts(db *sql.DB) (int, error) {
	var n int
	err := db.QueryRow("SELECT COUNT(*) FROM posts WHERE status='pending'").Scan(&n)
	return n, err
}

// ApprovePost publishes a queued post, tells its author and notifies anyone
// mentioned in it.
func ApprovePost(db *sql.DB, postID int) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var author int
	var title, content string
	if err = tx.QueryRow("SELECT author_id,title,content FROM posts WHERE id=? AND status='pending'", postID).Scan(&author, &title, &content); err != nil {
		return fmt.Errorf("post is not waiting for approval")
	}
	if _, err = tx.Exec("UPDATE posts SET status='published', created_at=CURRENT_TIMESTAMP WHERE id=?", postID); err != nil {
		return err
	}
	if err = notify(tx, author, "Your post was approved", postID, title); err != nil {
		return err
	}
	if err = notifyPostMentions(tx, content, postID, author, nil); err != nil {
		return err
	}
	if err = NotifyNewPost(tx, postID); err != nil {
		return err
	}
	return tx.Commit()
}

// RejectPost deletes a queued post and tells its author why.
func RejectPost(db *sql.DB, postID int) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var author int
	var title string
	if err = tx.QueryRow("SELECT author_id,title FROM posts WHERE id=? AND status='pending'", postID).Scan(&author, &title); err != nil {
		return fmt.Errorf("post is not waiting for approval")
	}
	if _, err = tx.Exec("DELETE FROM posts WHERE id=?", postID); err != nil {
		return err
	}
	if err = notify(tx, author, "Your post was not approved by a moderator", nil, title); err != nil {
		return err
	}
	return tx.Commit()
}

// ReportPost files (or re-opens) a moderator's report with a reason.
func ReportPost(db *sql.DB, postID, userID int, reason string) error {
	if !validReason(reason) {
		return fmt.Errorf("choose a report reason")
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var existing int
	if err = tx.QueryRow("SELECT COUNT(*) FROM reports WHERE post_id=? AND reported_by=? AND comment_id IS NULL", postID, userID).Scan(&existing); err != nil {
		return err
	}
	if existing == 0 {
		_, err = tx.Exec("INSERT INTO reports(post_id,reported_by,status,reason) VALUES(?,?,'open',?)", postID, userID, reason)
	} else {
		_, err = tx.Exec("UPDATE reports SET status='open', reason=? WHERE post_id=? AND reported_by=? AND comment_id IS NULL", reason, postID, userID)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

// notifyReporters answers every open report on a post and closes them.
func notifyReporters(tx *sql.Tx, postID int, title, answer string) error {
	rows, err := tx.Query("SELECT DISTINCT reported_by FROM reports WHERE post_id=? AND status='open' AND comment_id IS NULL", postID)
	if err != nil {
		return err
	}
	var reporters []int
	for rows.Next() {
		var id int
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		reporters = append(reporters, id)
	}
	rows.Close()
	for _, id := range reporters {
		if err = notify(tx, id, answer, nil, title); err != nil {
			return err
		}
	}
	_, err = tx.Exec("UPDATE reports SET status='resolved' WHERE post_id=? AND status='open' AND comment_id IS NULL", postID)
	return err
}

// DeletePost removes a post. Moderators who reported it are told the
// report was resolved by deleting it.
func DeletePost(db *sql.DB, postID int) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var title string
	if err = tx.QueryRow("SELECT title FROM posts WHERE id=?", postID).Scan(&title); err != nil {
		return err
	}
	if err = notifyReporters(tx, postID, title, "Your report was resolved: the post was deleted"); err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM posts WHERE id=?", postID); err != nil {
		return err
	}
	return tx.Commit()
}

// DismissReports keeps the post and tells the reporting moderators.
func DismissReports(db *sql.DB, postID int) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var title string
	if err = tx.QueryRow("SELECT title FROM posts WHERE id=?", postID).Scan(&title); err != nil {
		return err
	}
	if err = notifyReporters(tx, postID, title, "Your report was reviewed: the post stays"); err != nil {
		return err
	}
	return tx.Commit()
}

// ReportComment sends a moderator's report about a comment to the
// administrator. Reporting the same comment again updates the reason.
func ReportComment(db *sql.DB, commentID, userID int, reason string) error {
	if !validReason(reason) {
		return fmt.Errorf("choose a report reason")
	}
	var postID int
	if err := db.QueryRow("SELECT post_id FROM comments WHERE id=?", commentID).Scan(&postID); err != nil {
		return fmt.Errorf("comment not found")
	}
	res, err := db.Exec("UPDATE reports SET status='open', reason=? WHERE comment_id=? AND reported_by=?", reason, commentID, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return nil
	}
	_, err = db.Exec("INSERT INTO reports(post_id,comment_id,reported_by,status,reason) VALUES(?,?,?,'open',?)", postID, commentID, userID, reason)
	return err
}

// CommentReport is an open report about a comment.
type CommentReport struct {
	ID, CommentID, PostID      int
	PostTitle, Author, Content string
	Reporter, Reason           string
}

// OpenCommentReports lists open comment reports, oldest first.
func OpenCommentReports(db *sql.DB) ([]CommentReport, error) {
	rows, err := db.Query(`SELECT r.id,r.comment_id,r.post_id,COALESCE(p.title,''),COALESCE(a.username,''),c.content,COALESCE(m.username,''),r.reason
		FROM reports r JOIN comments c ON c.id=r.comment_id LEFT JOIN posts p ON p.id=r.post_id
		LEFT JOIN users a ON a.id=c.user_id LEFT JOIN users m ON m.id=r.reported_by
		WHERE r.status='open' AND r.comment_id IS NOT NULL ORDER BY r.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []CommentReport
	for rows.Next() {
		var c CommentReport
		if err = rows.Scan(&c.ID, &c.CommentID, &c.PostID, &c.PostTitle, &c.Author, &c.Content, &c.Reporter, &c.Reason); err != nil {
			return nil, err
		}
		list = append(list, c)
	}
	return list, rows.Err()
}

// ResolveCommentReports answers every open report on a comment, deleting
// the comment when delete is true.
func ResolveCommentReports(db *sql.DB, commentID int, delete bool) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var postID int
	if err = tx.QueryRow("SELECT post_id FROM comments WHERE id=?", commentID).Scan(&postID); err != nil {
		return err
	}
	rows, err := tx.Query("SELECT DISTINCT reported_by FROM reports WHERE comment_id=? AND status='open'", commentID)
	if err != nil {
		return err
	}
	var reporters []int
	for rows.Next() {
		var id int
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		reporters = append(reporters, id)
	}
	rows.Close()
	answer := "Your report was reviewed: the comment stays"
	if delete {
		answer = "Your report was resolved: the comment was deleted"
	}
	for _, id := range reporters {
		if err = notify(tx, id, answer, postID, ""); err != nil {
			return err
		}
	}
	if delete {
		// Reports on the comment go with it (ON DELETE CASCADE).
		if _, err = tx.Exec("DELETE FROM comments WHERE id=? OR parent_id=?", commentID, commentID); err != nil {
			return err
		}
	} else if _, err = tx.Exec("UPDATE reports SET status='resolved' WHERE comment_id=? AND status='open'", commentID); err != nil {
		return err
	}
	return tx.Commit()
}
