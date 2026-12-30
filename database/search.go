package database

import (
	"database/sql"
	"strings"
	"sync/atomic"
	"unicode"
)

// Full-text search uses SQLite's FTS5 module when the binary was built with
// "-tags sqlite_fts5" (the Dockerfile, Makefile and CI do). Without it the
// feed falls back to LIKE, so a plain "go build" still works.
var ftsReady atomic.Bool

// SearchIndexReady reports whether full-text search is in use.
func SearchIndexReady() bool { return ftsReady.Load() }

var commentTriggers = []string{
	`CREATE TRIGGER IF NOT EXISTS comments_fts_insert AFTER INSERT ON comments BEGIN
		INSERT INTO comments_fts(rowid,content) VALUES (new.id,new.content); END`,
	`CREATE TRIGGER IF NOT EXISTS comments_fts_delete AFTER DELETE ON comments BEGIN
		INSERT INTO comments_fts(comments_fts,rowid,content) VALUES ('delete',old.id,old.content); END`,
	`CREATE TRIGGER IF NOT EXISTS comments_fts_update AFTER UPDATE OF content ON comments BEGIN
		INSERT INTO comments_fts(comments_fts,rowid,content) VALUES ('delete',old.id,old.content);
		INSERT INTO comments_fts(rowid,content) VALUES (new.id,new.content); END`,
}

var ftsTriggers = []string{
	`CREATE TRIGGER IF NOT EXISTS posts_fts_insert AFTER INSERT ON posts BEGIN
		INSERT INTO posts_fts(rowid,title,content) VALUES (new.id,new.title,new.content); END`,
	`CREATE TRIGGER IF NOT EXISTS posts_fts_delete AFTER DELETE ON posts BEGIN
		INSERT INTO posts_fts(posts_fts,rowid,title,content) VALUES ('delete',old.id,old.title,old.content); END`,
	`CREATE TRIGGER IF NOT EXISTS posts_fts_update AFTER UPDATE OF title,content ON posts BEGIN
		INSERT INTO posts_fts(posts_fts,rowid,title,content) VALUES ('delete',old.id,old.title,old.content);
		INSERT INTO posts_fts(rowid,title,content) VALUES (new.id,new.title,new.content); END`,
}

// EnsureSearchIndex creates or repairs the full-text index. A binary
// without FTS5 removes the triggers, because they would make every new
// post fail; the next FTS5 binary sees that and rebuilds the index.
func EnsureSearchIndex(db *sql.DB) error {
	_, err := db.Exec(`CREATE VIRTUAL TABLE IF NOT EXISTS posts_fts USING fts5(title, content,
		content='posts', content_rowid='id', tokenize='unicode61 remove_diacritics 2')`)
	if err != nil {
		ftsReady.Store(false)
		if !strings.Contains(err.Error(), "no such module") {
			return err
		}
		for _, name := range []string{"posts_fts_insert", "posts_fts_delete", "posts_fts_update", "comments_fts_insert", "comments_fts_delete", "comments_fts_update"} {
			if _, err = db.Exec("DROP TRIGGER IF EXISTS " + name); err != nil {
				return err
			}
		}
		return nil
	}
	if err = buildIndex(db, "posts_fts", ftsTriggers); err != nil {
		return err
	}
	if _, err = db.Exec(`CREATE VIRTUAL TABLE IF NOT EXISTS comments_fts USING fts5(content,
		content='comments', content_rowid='id', tokenize='unicode61 remove_diacritics 2')`); err != nil {
		return err
	}
	if err = buildIndex(db, "comments_fts", commentTriggers); err != nil {
		return err
	}
	ftsReady.Store(true)
	return nil
}

// buildIndex adds an index's triggers and fills it when any trigger is
// missing (a new index, or one an FTS5-less binary switched off).
func buildIndex(db *sql.DB, table string, triggers []string) error {
	var have int
	if err := db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='trigger' AND name LIKE ?", table+"_%").Scan(&have); err != nil {
		return err
	}
	if have < len(triggers) {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		for _, q := range triggers {
			if _, err = tx.Exec(q); err != nil {
				return err
			}
		}
		if _, err = tx.Exec("INSERT INTO " + table + "(" + table + ") VALUES('rebuild')"); err != nil {
			return err
		}
		return tx.Commit()
	}
	return nil
}

// ftsQuery turns what someone typed into an FTS5 query: every word must
// appear, as a word or the start of one ("кот" finds "котики"). Quotes keep
// FTS5 operators in the text from doing anything.
func ftsQuery(search string) string {
	words := strings.FieldsFunc(search, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) })
	if len(words) > 12 {
		words = words[:12]
	}
	for i, w := range words {
		words[i] = `"` + w + `"*`
	}
	return strings.Join(words, " ")
}

// CommentHit is a comment found by the search, with its discussion.
type CommentHit struct {
	ID, PostID, AuthorID int
	PostTitle, Author    string
	Content, CreatedAt   string
}

// SearchComments finds comments on published posts, best match first when
// the full-text index is available, otherwise newest first. Comments by
// members the viewer blocked are left out.
func SearchComments(db *sql.DB, search string, viewerID, limit int) ([]CommentHit, error) {
	search = strings.TrimSpace(search)
	if search == "" {
		return nil, nil
	}
	query := `SELECT c.id,c.post_id,c.user_id,p.title,COALESCE(u.username,''),c.content,CAST(c.created_at AS TEXT)
		FROM comments c JOIN posts p ON p.id=c.post_id LEFT JOIN users u ON u.id=c.user_id
		WHERE p.status='published' AND c.user_id NOT IN (SELECT blocked_id FROM user_blocks WHERE blocker_id=?)`
	args := []interface{}{viewerID}
	pattern := likePattern(search)
	if match := ftsQuery(search); SearchIndexReady() && match != "" {
		query += ` AND (c.id IN (SELECT rowid FROM comments_fts WHERE comments_fts MATCH ?) OR c.content LIKE ? ESCAPE '\')
			ORDER BY COALESCE((SELECT bm25(comments_fts) FROM comments_fts WHERE comments_fts MATCH ? AND rowid=c.id),1e9), c.id DESC LIMIT ?`
		args = append(args, match, pattern, match, limit)
	} else {
		query += ` AND c.content LIKE ? ESCAPE '\' ORDER BY c.id DESC LIMIT ?`
		args = append(args, pattern, limit)
	}
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []CommentHit
	for rows.Next() {
		var h CommentHit
		if err = rows.Scan(&h.ID, &h.PostID, &h.AuthorID, &h.PostTitle, &h.Author, &h.Content, &h.CreatedAt); err != nil {
			return nil, err
		}
		list = append(list, h)
	}
	return list, rows.Err()
}

// PersonHit is a member found by the search.
type PersonHit struct {
	ID                    int
	Username, Bio, Role   string
	AvatarPath            string
	PostCount, Reputation int
}

// SearchPeople finds members by name or by words in their bio; names that
// start with the text come first.
func SearchPeople(db *sql.DB, search string, limit int) ([]PersonHit, error) {
	search = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(search), "@"))
	if search == "" {
		return nil, nil
	}
	pattern := likePattern(search)
	rows, err := db.Query(`SELECT u.id,u.username,u.bio,u.role,u.avatar_path,
			(SELECT COUNT(*) FROM posts WHERE author_id=u.id AND status='published'),`+ReputationSQL+`
		FROM users u WHERE u.deleted_at IS NULL AND (u.username LIKE ? ESCAPE '\' OR u.bio LIKE ? ESCAPE '\')
		ORDER BY (lower(u.username) LIKE lower(?) || '%') DESC, u.username COLLATE NOCASE LIMIT ?`, pattern, pattern, search, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []PersonHit
	for rows.Next() {
		var h PersonHit
		if err = rows.Scan(&h.ID, &h.Username, &h.Bio, &h.Role, &h.AvatarPath, &h.PostCount, &h.Reputation); err != nil {
			return nil, err
		}
		list = append(list, h)
	}
	return list, rows.Err()
}
