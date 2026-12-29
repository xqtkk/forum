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
		for _, name := range []string{"posts_fts_insert", "posts_fts_delete", "posts_fts_update"} {
			if _, err = db.Exec("DROP TRIGGER IF EXISTS " + name); err != nil {
				return err
			}
		}
		return nil
	}
	var triggers int
	if err = db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='trigger' AND name LIKE 'posts_fts_%'").Scan(&triggers); err != nil {
		return err
	}
	if triggers < len(ftsTriggers) {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		for _, q := range ftsTriggers {
			if _, err = tx.Exec(q); err != nil {
				return err
			}
		}
		if _, err = tx.Exec("INSERT INTO posts_fts(posts_fts) VALUES('rebuild')"); err != nil {
			return err
		}
		if err = tx.Commit(); err != nil {
			return err
		}
	}
	ftsReady.Store(true)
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
