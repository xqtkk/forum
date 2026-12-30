package database

import (
	"database/sql"
	"fmt"
	"strings"
)

func EditPost(db *sql.DB, title, content string, categoryIDs []int, updatedAt string, id int, imagePath string) error {
	if err := ValidatePost(title, content); err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var legacyCategoryID interface{}
	if len(categoryIDs) > 0 {
		legacyCategoryID = categoryIDs[0]
	}
	var oldContent, status string
	var author int
	if err = tx.QueryRow("SELECT content,status,author_id FROM posts WHERE id=?", id).Scan(&oldContent, &status, &author); err != nil {
		return err
	}
	if _, err = tx.Exec("UPDATE posts SET title=?,content=?,category_id=?,updated_at=?,image_path=? WHERE id=?", title, content, legacyCategoryID, updatedAt, imagePath, id); err != nil {
		return err
	}
	if status == StatusPublished {
		if err = notifyPostMentions(tx, content, id, author, mentionSet(oldContent)); err != nil {
			return err
		}
	}
	if _, err = tx.Exec("DELETE FROM post_categories WHERE post_id=?", id); err != nil {
		return err
	}
	for _, categoryID := range categoryIDs {
		if _, err = tx.Exec("INSERT INTO post_categories(post_id,category_id) VALUES(?,?)", id, categoryID); err != nil {
			return err
		}
	}
	return tx.Commit()
}
func ValidatePost(title, content string) error {
	if len([]rune(strings.TrimSpace(title))) < 1 || len([]rune(title)) > 200 || len([]rune(strings.TrimSpace(content))) < 1 || len([]rune(content)) > 20000 {
		return fmt.Errorf("title must be 1–200 characters and content 1–20,000 characters")
	}
	return nil
}
func ToggleLike(db *sql.DB, postID, userID int) error {
	return toggleReaction(db, "post", postID, userID, "like")
}
func ToggleDislike(db *sql.DB, postID, userID int) error {
	return toggleReaction(db, "post", postID, userID, "dislike")
}
func AddComment(db *sql.DB, postID, userID int, content string) error {
	_, err := addComment(db, postID, userID, 0, content, "")
	return err
}

// AddCommentWithSticker adds a comment or reply (parentID > 0) that may carry
// a sticker; with a sticker the text may be empty. The caller checks that
// the sticker exists. It returns the new comment's ID.
func AddCommentWithSticker(db *sql.DB, postID, userID, parentID int, content, sticker string) (int, error) {
	if parentID < 0 {
		return 0, fmt.Errorf("invalid parent comment")
	}
	return addComment(db, postID, userID, parentID, content, sticker)
}

// AddReply adds a reply to a comment. Replies are kept one level deep: a reply
// to a reply is attached to the same top-level comment.
func AddReply(db *sql.DB, postID, userID, parentID int, content string) error {
	if parentID < 1 {
		return fmt.Errorf("invalid parent comment")
	}
	_, err := addComment(db, postID, userID, parentID, content, "")
	return err
}

func addComment(db *sql.DB, postID, userID, parentID int, content, sticker string) (int, error) {
	content = strings.TrimSpace(content)
	if n := len([]rune(content)); (n < 1 && sticker == "") || n > 5000 {
		return 0, fmt.Errorf("comment must contain 1–5,000 characters")
	}
	tx, err := db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var owner int
	if err = tx.QueryRow("SELECT author_id FROM posts WHERE id=?", postID).Scan(&owner); err != nil {
		return 0, err
	}
	var parent interface{}
	parentAuthor := 0
	if parentID > 0 {
		var parentPost int
		var root sql.NullInt64
		if err = tx.QueryRow("SELECT post_id,parent_id,user_id FROM comments WHERE id=?", parentID).Scan(&parentPost, &root, &parentAuthor); err != nil {
			return 0, fmt.Errorf("parent comment not found")
		}
		if parentPost != postID {
			return 0, fmt.Errorf("parent comment belongs to another post")
		}
		if root.Valid {
			parent = root.Int64
		} else {
			parent = parentID
		}
	}
	var replyTo interface{}
	if parentID > 0 {
		replyTo = parentID
	}
	result, err := tx.Exec("INSERT INTO comments(post_id,user_id,content,parent_id,reply_to_id,sticker) VALUES(?,?,?,?,?,?)", postID, userID, content, parent, replyTo, sticker)
	if err != nil {
		return 0, err
	}
	commentID, err := result.LastInsertId()
	if err != nil {
		return 0, err
	}
	// Notifications and activity show text; a sticker alone shows as [sticker].
	summary := content
	if summary == "" {
		summary = StickerText
	}
	activity := "You commented"
	if parentID > 0 {
		activity = "You replied to a comment"
	}
	if _, err = tx.Exec("INSERT INTO activities(user_id,activity_type,post_id,comment_id,comment_content) VALUES(?,?,?,?,?)", userID, activity, postID, commentID, summary); err != nil {
		return 0, err
	}
	// Nobody is told about comments of a member they blocked.
	blockedBy, err := blockersOf(tx, userID)
	if err != nil {
		return 0, err
	}
	if parentAuthor != 0 && parentAuthor != userID && !blockedBy[parentAuthor] {
		if _, err = tx.Exec("INSERT INTO notifications(user_id,notification_type,post_id,comment_id,comment_content) VALUES(?,'You received a reply',?,?,?)", parentAuthor, postID, commentID, summary); err != nil {
			return 0, err
		}
	}
	if owner != userID && owner != parentAuthor && !blockedBy[owner] {
		if _, err = tx.Exec("INSERT INTO notifications(user_id,notification_type,post_id,comment_id,comment_content) VALUES(?,'You received a comment',?,?,?)", owner, postID, commentID, summary); err != nil {
			return 0, err
		}
	}
	if err = notifyMentions(tx, content, postID, commentID, userID, parentAuthor); err != nil {
		return 0, err
	}
	if err = NotifyFollowersOfComment(tx, postID, int(commentID), userID, []int{owner, parentAuthor}, summary); err != nil {
		return 0, err
	}
	return int(commentID), tx.Commit()
}

// notifyMentions sends "You were mentioned" to every @user in content, except
// the author and anyone in skip (already notified about this comment).
func notifyMentions(tx *sql.Tx, content string, postID int, commentID int64, author int, skip ...int) error {
	return notifyMentionsExcept(tx, content, postID, commentID, author, nil, skip...)
}

// mentionSet returns the lower-cased names mentioned in text.
func mentionSet(text string) map[string]bool {
	set := map[string]bool{}
	for _, m := range FindMentions(text) {
		set[strings.ToLower(m.Name)] = true
	}
	return set
}

// mentionedUsers resolves the @users in content, leaving out names in known.
func mentionedUsers(tx *sql.Tx, content string, known map[string]bool) (map[string]int, error) {
	var names []string
	for _, m := range FindMentions(content) {
		if !known[strings.ToLower(m.Name)] {
			names = append(names, m.Name)
		}
	}
	return ResolveUsernames(tx, names)
}

func notifyMentionsExcept(tx *sql.Tx, content string, postID int, commentID int64, author int, known map[string]bool, skip ...int) error {
	ids, err := mentionedUsers(tx, content, known)
	if err != nil {
		return err
	}
	done, err := blockersOf(tx, author)
	if err != nil {
		return err
	}
	done[author] = true
	for _, id := range skip {
		done[id] = true
	}
	for _, id := range ids {
		if done[id] {
			continue
		}
		done[id] = true
		if _, err = tx.Exec("INSERT INTO notifications(user_id,notification_type,post_id,comment_id,comment_content) VALUES(?,'You were mentioned',?,?,?)", id, postID, commentID, content); err != nil {
			return err
		}
	}
	return nil
}

// notifyPostMentions notifies users mentioned in a post's text.
func notifyPostMentions(tx *sql.Tx, content string, postID int, author int, known map[string]bool) error {
	ids, err := mentionedUsers(tx, content, known)
	if err != nil {
		return err
	}
	blockedBy, err := blockersOf(tx, author)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if id == author || blockedBy[id] {
			continue
		}
		if err = notify(tx, id, "You were mentioned in a post", postID, snippet(content, 200)); err != nil {
			return err
		}
	}
	return nil
}
