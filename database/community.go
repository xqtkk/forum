package database

import (
	"database/sql"
	"fmt"
	"strings"
)

// --- Pinned and locked discussions ---

// SetPinned pins a post to the top of the feed or unpins it.
func SetPinned(db *sql.DB, postID int, pinned bool) error {
	_, err := db.Exec("UPDATE posts SET pinned=? WHERE id=? AND status='published'", pinned, postID)
	return err
}

// SetLocked closes a post to new comments or opens it again.
func SetLocked(db *sql.DB, postID int, locked bool) error {
	_, err := db.Exec("UPDATE posts SET locked=? WHERE id=?", locked, postID)
	return err
}

// PostLocked reports whether a post takes no new comments.
func PostLocked(db *sql.DB, postID int) bool {
	var locked bool
	_ = db.QueryRow("SELECT locked FROM posts WHERE id=?", postID).Scan(&locked)
	return locked
}

// --- Polls ---

// PollOption is one answer of a poll with its votes.
type PollOption struct {
	ID      int
	Label   string
	Votes   int
	Percent int
	Mine    bool
}

// Poll is the poll attached to a post.
type Poll struct {
	Options []PollOption
	Total   int
	Voted   bool
}

// MaxPollOptions limits the answers of a poll.
const MaxPollOptions = 10

// ParsePollOptions reads one answer per line, dropping empty and repeated
// lines. A poll needs at least two answers; no lines means no poll.
func ParsePollOptions(text string) ([]string, error) {
	var options []string
	seen := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || seen[strings.ToLower(line)] {
			continue
		}
		if len([]rune(line)) > 100 {
			return nil, fmt.Errorf("a poll answer can have at most 100 characters")
		}
		seen[strings.ToLower(line)] = true
		options = append(options, line)
	}
	if len(options) == 1 {
		return nil, fmt.Errorf("a poll needs at least two answers")
	}
	if len(options) > MaxPollOptions {
		return nil, fmt.Errorf("a poll can have at most %d answers", MaxPollOptions)
	}
	return options, nil
}

// SetPollOptions stores the answers of a new post's poll.
func SetPollOptions(db *sql.DB, postID int, options []string) error {
	for i, label := range options {
		if _, err := db.Exec("INSERT INTO poll_options(post_id,label,position) VALUES(?,?,?)", postID, label, i); err != nil {
			return err
		}
	}
	return nil
}

// GetPoll returns a post's poll with the viewer's vote, or nil.
func GetPoll(db *sql.DB, postID, viewerID int) (*Poll, error) {
	rows, err := db.Query(`SELECT o.id,o.label,(SELECT COUNT(*) FROM poll_votes v WHERE v.option_id=o.id),
		EXISTS(SELECT 1 FROM poll_votes v WHERE v.option_id=o.id AND v.user_id=?)
		FROM poll_options o WHERE o.post_id=? ORDER BY o.position`, viewerID, postID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	poll := &Poll{}
	for rows.Next() {
		var o PollOption
		if err = rows.Scan(&o.ID, &o.Label, &o.Votes, &o.Mine); err != nil {
			return nil, err
		}
		poll.Total += o.Votes
		poll.Voted = poll.Voted || o.Mine
		poll.Options = append(poll.Options, o)
	}
	if err = rows.Err(); err != nil || len(poll.Options) == 0 {
		return nil, err
	}
	for i := range poll.Options {
		if poll.Total > 0 {
			poll.Options[i].Percent = (poll.Options[i].Votes*100 + poll.Total/2) / poll.Total
		}
	}
	return poll, nil
}

// Vote records or changes a member's answer to a post's poll.
func Vote(db *sql.DB, postID, userID, optionID int) error {
	var ok int
	if err := db.QueryRow("SELECT COUNT(*) FROM poll_options WHERE id=? AND post_id=?", optionID, postID).Scan(&ok); err != nil || ok == 0 {
		return fmt.Errorf("choose one of the answers")
	}
	_, err := db.Exec(`INSERT INTO poll_votes(post_id,user_id,option_id) VALUES(?,?,?)
		ON CONFLICT(post_id,user_id) DO UPDATE SET option_id=excluded.option_id, created_at=CURRENT_TIMESTAMP`, postID, userID, optionID)
	return err
}

// --- Edit history ---

// Revision is an earlier version of a post.
type Revision struct {
	ID        int
	Title     string
	Content   string
	CreatedAt string
}

// SaveRevision keeps a post's current title and text before an edit, so
// readers can see what changed.
func SaveRevision(db *sql.DB, postID int) error {
	_, err := db.Exec("INSERT INTO post_revisions(post_id,title,content) SELECT id,title,content FROM posts WHERE id=?", postID)
	return err
}

// Revisions lists a post's earlier versions, newest first.
func Revisions(db *sql.DB, postID int) ([]Revision, error) {
	rows, err := db.Query("SELECT id,title,content,created_at FROM post_revisions WHERE post_id=? ORDER BY id DESC", postID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []Revision
	for rows.Next() {
		var r Revision
		if err = rows.Scan(&r.ID, &r.Title, &r.Content, &r.CreatedAt); err != nil {
			return nil, err
		}
		list = append(list, r)
	}
	return list, rows.Err()
}

// --- Follows ---

// ToggleSubscription follows a post, category or user, or stops following,
// and reports whether the user follows it now.
func ToggleSubscription(db *sql.DB, userID int, kind string, targetID int) (bool, error) {
	switch kind {
	case "post", "category", "user":
	default:
		return false, fmt.Errorf("unknown follow")
	}
	if kind == "user" && targetID == userID {
		return false, fmt.Errorf("you cannot follow yourself")
	}
	res, err := db.Exec("DELETE FROM subscriptions WHERE user_id=? AND kind=? AND target_id=?", userID, kind, targetID)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return false, nil
	}
	table := map[string]string{"post": "posts", "category": "categories", "user": "users"}[kind]
	res, err = db.Exec("INSERT INTO subscriptions(user_id,kind,target_id) SELECT ?,?,id FROM "+table+" WHERE id=?", userID, kind, targetID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// Following reports whether a user follows a target.
func Following(db *sql.DB, userID int, kind string, targetID int) bool {
	var n int
	_ = db.QueryRow("SELECT COUNT(*) FROM subscriptions WHERE user_id=? AND kind=? AND target_id=?", userID, kind, targetID).Scan(&n)
	return n > 0
}

// FollowedCategories lists the category ids a user follows.
func FollowedCategories(db *sql.DB, userID int) map[int]bool {
	out := map[int]bool{}
	rows, err := db.Query("SELECT target_id FROM subscriptions WHERE user_id=? AND kind='category'", userID)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id int
		if rows.Scan(&id) == nil {
			out[id] = true
		}
	}
	return out
}

// NotifyNewPost tells followers of the author and of the post's categories
// that a post was published. Each follower hears once.
func NotifyNewPost(db execer, postID int) error {
	_, err := db.Exec(`INSERT INTO notifications(user_id,notification_type,post_id,comment_content)
		SELECT DISTINCT s.user_id,
			CASE WHEN s.kind='user' THEN 'New post by someone you follow' ELSE 'New post in a category you follow' END,
			p.id, p.title
		FROM posts p JOIN subscriptions s ON (s.kind='user' AND s.target_id=p.author_id)
			OR (s.kind='category' AND s.target_id IN (SELECT category_id FROM post_categories WHERE post_id=p.id))
		WHERE p.id=? AND p.status='published' AND s.user_id<>p.author_id
			AND s.user_id NOT IN (SELECT blocker_id FROM user_blocks WHERE blocked_id=p.author_id)
		GROUP BY s.user_id`, postID)
	return err
}

// NotifyFollowersOfComment tells people who follow a post about a new
// comment, except the writer and those already told as author or parent.
func NotifyFollowersOfComment(db execer, postID, commentID, writerID int, alreadyTold []int, content string) error {
	query := `INSERT INTO notifications(user_id,notification_type,post_id,comment_id,comment_content)
		SELECT user_id,'New comment on a post you follow',?,?,? FROM subscriptions
		WHERE kind='post' AND target_id=? AND user_id<>? AND user_id NOT IN (SELECT blocker_id FROM user_blocks WHERE blocked_id=?)`
	args := []interface{}{postID, commentID, content, postID, writerID, writerID}
	for _, id := range alreadyTold {
		query += " AND user_id<>?"
		args = append(args, id)
	}
	_, err := db.Exec(query, args...)
	return err
}

// Reputation is a user's likes minus dislikes over all their posts and
// comments.
func Reputation(db *sql.DB, userID int) int {
	var n int
	_ = db.QueryRow("SELECT "+ReputationSQL+" FROM users u WHERE u.id=?", userID).Scan(&n)
	return n
}
