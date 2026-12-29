package database

import (
	"database/sql"
	"log"
)

// Audit actions shown in the moderation journal.
const (
	AuditPostPinned      = "post_pinned"
	AuditPostUnpinned    = "post_unpinned"
	AuditPostLocked      = "post_locked"
	AuditPostUnlocked    = "post_unlocked"
	AuditPostApproved    = "post_approved"
	AuditPostRejected    = "post_rejected"
	AuditPostDeleted     = "post_deleted"
	AuditCommentDeleted  = "comment_deleted"
	AuditReportResolved  = "report_resolved"
	AuditReportAnswered  = "report_answered"
	AuditUserSuspended   = "user_suspended"
	AuditUserUnsuspended = "user_unsuspended"
	AuditUserPromoted    = "user_promoted"
	AuditUserDemoted     = "user_demoted"
	AuditRequestApproved = "request_approved"
	AuditRequestDenied   = "request_denied"
	AuditCategoryCreated = "category_created"
	AuditCategoryDeleted = "category_deleted"
	AuditCategoryRenamed = "category_renamed"
	AuditSettingChanged  = "setting_changed"
	AuditAccountDeleted  = "account_deleted"
)

// AuditEntry is one line of the moderation journal.
type AuditEntry struct {
	ID         int
	ActorID    int
	ActorName  string
	Action     string
	TargetType string
	TargetID   int
	Detail     string
	CreatedAt  string
}

// Audit records a moderation action. It never fails the action itself: a
// journal that cannot be written is logged, and the action stands.
func Audit(db *sql.DB, actorID int, action, targetType string, targetID int, detail string) {
	var target interface{}
	if targetID > 0 {
		target = targetID
	}
	if _, err := db.Exec(`INSERT INTO audit_log(actor_id,actor_name,action,target_type,target_id,detail)
		VALUES(?,COALESCE((SELECT username FROM users WHERE id=?),''),?,?,?,?)`, actorID, actorID, action, targetType, target, detail); err != nil {
		log.Printf("audit %s: %v", action, err)
	}
}

// AuditEntries returns a page of the journal, newest first, optionally only
// one action.
func AuditEntries(db *sql.DB, action string, limit, offset int) ([]AuditEntry, int, error) {
	where, args := "", []interface{}{}
	if action != "" {
		where, args = " WHERE action=?", append(args, action)
	}
	var total int
	if err := db.QueryRow("SELECT COUNT(*) FROM audit_log"+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := db.Query(`SELECT id,COALESCE(actor_id,0),actor_name,action,target_type,COALESCE(target_id,0),detail,created_at
		FROM audit_log`+where+` ORDER BY id DESC LIMIT ? OFFSET ?`, append(args, limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var entries []AuditEntry
	for rows.Next() {
		var e AuditEntry
		if err = rows.Scan(&e.ID, &e.ActorID, &e.ActorName, &e.Action, &e.TargetType, &e.TargetID, &e.Detail, &e.CreatedAt); err != nil {
			return nil, 0, err
		}
		entries = append(entries, e)
	}
	return entries, total, rows.Err()
}

// PostTitle returns a post's title for journal entries, or "" when it is gone.
func PostTitle(db *sql.DB, postID int) string {
	var title string
	_ = db.QueryRow("SELECT title FROM posts WHERE id=?", postID).Scan(&title)
	return title
}

// Username returns a user's name for journal entries, or "" when unknown.
func Username(db *sql.DB, userID int) string {
	var name string
	_ = db.QueryRow("SELECT username FROM users WHERE id=?", userID).Scan(&name)
	return name
}
