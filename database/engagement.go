package database

import (
	"database/sql"
	"errors"
	"time"
)

const sqlTime = "2006-01-02 15:04:05"

// RecordVisit notes that a member opened a post. It returns when they saw
// it before ("" for a first visit), so newer comments can be marked, and
// whether this visit counts as a view (at most one an hour per member).
func RecordVisit(db *sql.DB, userID, postID int) (string, bool, error) {
	var prev string
	err := db.QueryRow("SELECT seen_at FROM post_visits WHERE user_id=? AND post_id=?", userID, postID).Scan(&prev)
	if err != nil && err != sql.ErrNoRows {
		return "", false, err
	}
	now := time.Now().UTC()
	if _, err = db.Exec("INSERT INTO post_visits(user_id,post_id,seen_at) VALUES(?,?,?) ON CONFLICT(user_id,post_id) DO UPDATE SET seen_at=excluded.seen_at", userID, postID, now.Format(sqlTime)); err != nil {
		return "", false, err
	}
	counts := true
	if t, perr := time.Parse(sqlTime, prev); perr == nil && now.Sub(t) < time.Hour {
		counts = false
	}
	return prev, counts, nil
}

// AddView counts one view of a post.
func AddView(db *sql.DB, postID int) error {
	_, err := db.Exec("UPDATE posts SET views=views+1 WHERE id=? AND status='published'", postID)
	return err
}

// FeedVisit returns the member's previous feed visit and records this one.
func FeedVisit(db *sql.DB, userID int) (string, error) {
	var prev sql.NullString
	if err := db.QueryRow("SELECT last_feed_visit FROM users WHERE id=?", userID).Scan(&prev); err != nil {
		return "", err
	}
	_, err := db.Exec("UPDATE users SET last_feed_visit=? WHERE id=?", time.Now().UTC().Format(sqlTime), userID)
	return prev.String, err
}

// ErrNotAnswer is returned for a comment that is not on the post.
var ErrNotAnswer = errors.New("this comment is not part of the discussion")

// SetAnswer marks a comment as the answer to a post, or clears the answer
// when commentID is 0. The comment's author is told.
func SetAnswer(db *sql.DB, postID, commentID int) error {
	if commentID == 0 {
		_, err := db.Exec("UPDATE posts SET solved_comment_id=NULL WHERE id=?", postID)
		return err
	}
	var author int
	if err := db.QueryRow("SELECT user_id FROM comments WHERE id=? AND post_id=?", commentID, postID).Scan(&author); err != nil {
		return ErrNotAnswer
	}
	var previous sql.NullInt64
	_ = db.QueryRow("SELECT solved_comment_id FROM posts WHERE id=?", postID).Scan(&previous)
	if _, err := db.Exec("UPDATE posts SET solved_comment_id=? WHERE id=?", commentID, postID); err != nil {
		return err
	}
	if previous.Valid && int(previous.Int64) == commentID {
		return nil
	}
	_, err := db.Exec(`INSERT INTO notifications(user_id,notification_type,post_id,comment_id)
		SELECT ?,'Your comment was marked as the answer',?,? WHERE ?<>(SELECT author_id FROM posts WHERE id=?)`, author, postID, commentID, author, postID)
	return err
}

// MuteGroups are the notification kinds a member can turn off, each a
// LIKE pattern for notification_type. Moderation news is always sent.
var MuteGroups = []struct{ Key, Label, Pattern string }{
	{"comments", "Comments on my posts", "You received a comment"},
	{"replies", "Replies to my comments", "You received a reply"},
	{"mentions", "Mentions of my name", "You were mentioned%"},
	{"likes", "Likes", "You received a like"},
	{"dislikes", "Dislikes", "You received a dislike"},
	{"follow-posts", "New posts from people I follow", "New post by someone you follow"},
	{"follow-categories", "New posts in categories I follow", "New post in a category you follow"},
	{"follow-comments", "New comments in discussions I follow", "New comment on a post you follow"},
	{"answers", "My comment marked as the answer", "Your comment was marked as the answer"},
}

// MutedGroups returns the keys of the groups the member turned off.
func MutedGroups(db *sql.DB, userID int) (map[string]bool, error) {
	muted := map[string]bool{}
	rows, err := db.Query("SELECT kind FROM notification_mutes WHERE user_id=?", userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	patterns := map[string]bool{}
	for rows.Next() {
		var k string
		if err = rows.Scan(&k); err != nil {
			return nil, err
		}
		patterns[k] = true
	}
	for _, g := range MuteGroups {
		if patterns[g.Pattern] {
			muted[g.Key] = true
		}
	}
	return muted, rows.Err()
}

// SetMutedGroups replaces the member's choice: the given keys are off.
func SetMutedGroups(db *sql.DB, userID int, keys map[string]bool) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("DELETE FROM notification_mutes WHERE user_id=?", userID); err != nil {
		return err
	}
	for _, g := range MuteGroups {
		if keys[g.Key] {
			if _, err = tx.Exec("INSERT INTO notification_mutes(user_id,kind) VALUES(?,?)", userID, g.Pattern); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// TrendingPost is one entry of "Popular this week".
type TrendingPost struct {
	ID       int
	Title    string
	Comments int
	Views    int
}

// Trending lists the week's liveliest published posts: views count a
// little, likes more and comments the most.
func Trending(db *sql.DB, viewerID, limit int) ([]TrendingPost, error) {
	since := time.Now().UTC().AddDate(0, 0, -7).Format(sqlTime)
	rows, err := db.Query(`SELECT p.id,p.title,(SELECT COUNT(*) FROM comments c WHERE c.post_id=p.id) AS n,p.views FROM posts p
		WHERE p.status='published' AND p.created_at>=? AND p.author_id NOT IN (SELECT blocked_id FROM user_blocks WHERE blocker_id=?)
		ORDER BY p.views*0.1 + (p.liked-p.disliked)*2 + n*3 DESC, p.created_at DESC LIMIT ?`, since, viewerID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []TrendingPost
	for rows.Next() {
		var t TrendingPost
		if err = rows.Scan(&t.ID, &t.Title, &t.Comments, &t.Views); err != nil {
			return nil, err
		}
		list = append(list, t)
	}
	return list, rows.Err()
}

// SchedulePost makes a just-created post wait until publishAt (UTC). Its
// date becomes the publishing time, so it appears at the top when it goes out.
func SchedulePost(db *sql.DB, postID int, publishAt time.Time) error {
	at := publishAt.UTC().Format(sqlTime)
	_, err := db.Exec("UPDATE posts SET status='scheduled', publish_at=?, created_at=? WHERE id=?", at, at, postID)
	return err
}

// PublishDue publishes scheduled posts whose time has come, tells the people
// mentioned in them and the followers, and returns how many went out.
func PublishDue(db *sql.DB, now time.Time) (int, error) {
	rows, err := db.Query("SELECT id FROM posts WHERE status='scheduled' AND publish_at<=?", now.UTC().Format(sqlTime))
	if err != nil {
		return 0, err
	}
	var ids []int
	for rows.Next() {
		var id int
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	published := 0
	for _, id := range ids {
		tx, err := db.Begin()
		if err != nil {
			return published, err
		}
		var author int
		var content string
		if err = tx.QueryRow("SELECT author_id,content FROM posts WHERE id=? AND status='scheduled'", id).Scan(&author, &content); err != nil {
			tx.Rollback()
			continue
		}
		if _, err = tx.Exec("UPDATE posts SET status='published', publish_at=NULL WHERE id=?", id); err == nil {
			if err = notifyPostMentions(tx, content, id, author, nil); err == nil {
				err = NotifyNewPost(tx, id)
			}
		}
		if err != nil {
			tx.Rollback()
			return published, err
		}
		if err = tx.Commit(); err != nil {
			return published, err
		}
		published++
	}
	return published, nil
}
