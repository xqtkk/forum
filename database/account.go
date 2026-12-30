package database

import (
	"database/sql"
	"errors"
	"fmt"
)

// ErrLastAdmin stops the only administrator from removing their account.
var ErrLastAdmin = errors.New("you are the only administrator: make someone else an administrator first")

// DeleteAccount removes a user's personal data and sign-in methods. Their
// posts and comments stay, so conversations keep making sense, and appear
// under a "deleted-<id>" name that registration can never produce.
func DeleteAccount(db *sql.DB, userID int) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var role string
	if err = tx.QueryRow("SELECT role FROM users WHERE id=? AND deleted_at IS NULL", userID).Scan(&role); err != nil {
		return fmt.Errorf("account not found")
	}
	if role == "admin" {
		var admins int
		if err = tx.QueryRow("SELECT COUNT(*) FROM users WHERE role='admin' AND deleted_at IS NULL").Scan(&admins); err != nil {
			return err
		}
		if admins <= 1 {
			return ErrLastAdmin
		}
	}
	for _, q := range []string{
		// "!" can never be a bcrypt hash, so no password signs in.
		`UPDATE users SET username='deleted-'||id, email='deleted-'||id||'@deleted.invalid', password='!deleted',
			role='user', bio='', avatar_path='', email_verified=0, banned_until=NULL, deleted_at=CURRENT_TIMESTAMP WHERE id=?`,
		"DELETE FROM sessions WHERE user_id=?",
		"DELETE FROM oauth_accounts WHERE user_id=?",
		"DELETE FROM oauth_flows WHERE link_user_id=?",
		"DELETE FROM account_tokens WHERE user_id=?",
		"DELETE FROM email_changes WHERE user_id=?",
		"DELETE FROM bookmarks WHERE user_id=?",
		"DELETE FROM notifications WHERE user_id=?",
		"DELETE FROM activities WHERE user_id=?",
		"DELETE FROM promotion_requests WHERE user_id=?",
		"DELETE FROM subscriptions WHERE user_id=? OR (kind='user' AND target_id=?1)",
		"DELETE FROM messages WHERE sender_id=? OR recipient_id=?1",
		"DELETE FROM recovery_codes WHERE user_id=?",
		"DELETE FROM login_challenges WHERE user_id=?",
		"DELETE FROM poll_votes WHERE user_id=?",
		"DELETE FROM user_blocks WHERE blocker_id=? OR blocked_id=?1",
		"DELETE FROM post_visits WHERE user_id=?",
		"DELETE FROM notification_mutes WHERE user_id=?",
		"DELETE FROM known_devices WHERE user_id=?",
		"DELETE FROM telegram_links WHERE user_id=?",
		"DELETE FROM api_tokens WHERE user_id=?",
		"DELETE FROM passkeys WHERE user_id=?",
		"DELETE FROM webauthn_challenges WHERE user_id=?",
		"UPDATE users SET telegram_chat_id=0 WHERE id=?",
		"UPDATE users SET digest_weekly=0, digest_sent_at=NULL, last_feed_visit=NULL, lang='' WHERE id=?",
		// Their scheduled posts never go out.
		"DELETE FROM posts WHERE author_id=? AND status='scheduled'",
		"UPDATE users SET totp_secret='', totp_enabled=0, totp_last_step=0 WHERE id=?",
	} {
		if _, err = tx.Exec(q, userID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// AvatarPath returns the stored avatar of a user, for cleaning up files.
func AvatarPath(db *sql.DB, userID int) string {
	var path string
	_ = db.QueryRow("SELECT avatar_path FROM users WHERE id=?", userID).Scan(&path)
	return path
}
