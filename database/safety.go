package database

import (
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"sync"
	"time"
)

// --- Members blocking each other -------------------------------------------

// ErrBlocked stops a message between two members when either blocked the other.
var ErrBlocked = errors.New("you cannot message this member")

// ToggleBlock blocks a member, or unblocks them, and reports the new state.
// Blocking also ends following each other.
func ToggleBlock(db *sql.DB, blockerID, blockedID int) (bool, error) {
	if blockerID == blockedID {
		return false, errors.New("you cannot block yourself")
	}
	res, err := db.Exec("DELETE FROM user_blocks WHERE blocker_id=? AND blocked_id=?", blockerID, blockedID)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return false, nil
	}
	var exists int
	if err = db.QueryRow("SELECT COUNT(*) FROM users WHERE id=? AND deleted_at IS NULL", blockedID).Scan(&exists); err != nil || exists == 0 {
		return false, errors.New("user not found")
	}
	if _, err = db.Exec("INSERT INTO user_blocks(blocker_id,blocked_id) VALUES(?,?)", blockerID, blockedID); err != nil {
		return false, err
	}
	_, err = db.Exec("DELETE FROM subscriptions WHERE kind='user' AND ((user_id=? AND target_id=?) OR (user_id=? AND target_id=?))", blockerID, blockedID, blockedID, blockerID)
	return true, err
}

// HasBlocked reports whether blocker blocked blocked.
func HasBlocked(db *sql.DB, blockerID, blockedID int) bool {
	var n int
	_ = db.QueryRow("SELECT COUNT(*) FROM user_blocks WHERE blocker_id=? AND blocked_id=?", blockerID, blockedID).Scan(&n)
	return n > 0
}

// EitherBlocked reports whether one of the two blocked the other.
func EitherBlocked(db *sql.DB, a, b int) bool {
	var n int
	_ = db.QueryRow("SELECT COUNT(*) FROM user_blocks WHERE (blocker_id=? AND blocked_id=?) OR (blocker_id=? AND blocked_id=?)", a, b, b, a).Scan(&n)
	return n > 0
}

// blockersOf is the set of members who blocked this one.
func blockersOf(tx *sql.Tx, blockedID int) (map[int]bool, error) {
	rows, err := tx.Query("SELECT blocker_id FROM user_blocks WHERE blocked_id=?", blockedID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := map[int]bool{}
	for rows.Next() {
		var id int
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		ids[id] = true
	}
	return ids, rows.Err()
}

// BlockedIDs is the set of members the viewer blocked.
func BlockedIDs(db *sql.DB, viewerID int) (map[int]bool, error) {
	ids := map[int]bool{}
	if viewerID == 0 {
		return ids, nil
	}
	rows, err := db.Query("SELECT blocked_id FROM user_blocks WHERE blocker_id=?", viewerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		ids[id] = true
	}
	return ids, rows.Err()
}

// BlockedMember is one entry of the settings list.
type BlockedMember struct {
	ID       int
	Username string
	Since    string
}

// BlockedMembers lists whom the viewer blocked, newest first.
func BlockedMembers(db *sql.DB, viewerID int) ([]BlockedMember, error) {
	rows, err := db.Query("SELECT u.id,u.username,b.created_at FROM user_blocks b JOIN users u ON u.id=b.blocked_id WHERE b.blocker_id=? ORDER BY b.created_at DESC", viewerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []BlockedMember
	for rows.Next() {
		var m BlockedMember
		if err = rows.Scan(&m.ID, &m.Username, &m.Since); err != nil {
			return nil, err
		}
		list = append(list, m)
	}
	return list, rows.Err()
}

// --- Words the administrator does not allow ---------------------------------

var (
	wordsMu     sync.RWMutex
	wordsCache  *regexp.Regexp
	wordsLoaded bool
)

// ErrBannedWord rejects text containing a word from the administrator's list.
var ErrBannedWord = errors.New("this text contains a word that is not allowed on this forum")

// BannedWords lists the administrator's words, alphabetically.
func BannedWords(db *sql.DB) ([]string, error) {
	rows, err := db.Query("SELECT word FROM banned_words ORDER BY word COLLATE NOCASE")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []string
	for rows.Next() {
		var w string
		if err = rows.Scan(&w); err != nil {
			return nil, err
		}
		list = append(list, w)
	}
	return list, rows.Err()
}

// AddBannedWord adds a word (or a short phrase) to the list.
func AddBannedWord(db *sql.DB, word string) error {
	word = strings.TrimSpace(word)
	if word == "" || len([]rune(word)) > 50 {
		return errors.New("a word must be 1 to 50 characters")
	}
	if _, err := db.Exec("INSERT OR IGNORE INTO banned_words(word) VALUES(?)", word); err != nil {
		return err
	}
	resetWords()
	return nil
}

// RemoveBannedWord takes a word off the list.
func RemoveBannedWord(db *sql.DB, word string) error {
	if _, err := db.Exec("DELETE FROM banned_words WHERE word=?", word); err != nil {
		return err
	}
	resetWords()
	return nil
}

func resetWords() {
	wordsMu.Lock()
	wordsCache, wordsLoaded = nil, false
	wordsMu.Unlock()
}

// CheckWords returns ErrBannedWord when any text contains a listed word as a
// whole word, in any letter case ("кот" does not block "котик").
func CheckWords(db *sql.DB, texts ...string) error {
	wordsMu.RLock()
	re, loaded := wordsCache, wordsLoaded
	wordsMu.RUnlock()
	if !loaded {
		words, err := BannedWords(db)
		if err != nil {
			return err
		}
		if len(words) > 0 {
			parts := make([]string, len(words))
			for i, w := range words {
				parts[i] = regexp.QuoteMeta(w)
			}
			// Go's \b knows only ASCII letters, so word edges are spelled out.
			re = regexp.MustCompile(`(?i)(^|[^\p{L}\p{N}_])(` + strings.Join(parts, "|") + `)($|[^\p{L}\p{N}_])`)
		}
		wordsMu.Lock()
		wordsCache, wordsLoaded = re, true
		wordsMu.Unlock()
	}
	if re == nil {
		return nil
	}
	for _, t := range texts {
		if re.MatchString(t) {
			return ErrBannedWord
		}
	}
	return nil
}

// --- Limits for new accounts --------------------------------------------------

// Newcomer limits: an account younger than a day may write this many of
// each kind in an hour. Staff are never limited.
var newcomerLimits = map[string]struct {
	query string
	max   int
}{
	"post":    {"SELECT COUNT(*) FROM posts WHERE author_id=? AND created_at>=?", 3},
	"comment": {"SELECT COUNT(*) FROM comments WHERE user_id=? AND created_at>=?", 20},
	"message": {"SELECT COUNT(*) FROM messages WHERE sender_id=? AND created_at>=?", 10},
}

// ErrNewcomerLimit is returned when a new account writes too much too fast.
var ErrNewcomerLimit = errors.New("new accounts can write only a little in their first day; try again in an hour")

// CheckNewcomerLimit refuses a post, comment or message from an account
// younger than a day that already wrote its hourly share.
func CheckNewcomerLimit(db *sql.DB, userID int, kind string) error {
	limit, ok := newcomerLimits[kind]
	if !ok {
		return nil
	}
	var role, created string
	if err := db.QueryRow("SELECT role,CAST(created_at AS TEXT) FROM users WHERE id=?", userID).Scan(&role, &created); err != nil {
		return err
	}
	if role == "admin" || role == "moderator" {
		return nil
	}
	joined, err := time.Parse("2006-01-02 15:04:05", strings.TrimSpace(created))
	if err != nil {
		if joined, err = time.Parse(time.RFC3339, strings.TrimSpace(created)); err != nil {
			return nil
		}
	}
	now := time.Now().UTC()
	if now.Sub(joined) >= 24*time.Hour {
		return nil
	}
	var n int
	if err = db.QueryRow(limit.query, userID, now.Add(-time.Hour).Format("2006-01-02 15:04:05")).Scan(&n); err != nil {
		return err
	}
	if n >= limit.max {
		return ErrNewcomerLimit
	}
	return nil
}
