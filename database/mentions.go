package database

import (
	"database/sql"
	"regexp"
	"strings"
)

// A mention is @username where the username follows the registration rules
// and the @ is not glued to a preceding word (so emails are not mentions).
var mentionPattern = regexp.MustCompile(`(^|[^A-Za-z0-9_@])@([A-Za-z0-9_]{3,20})\b`)

// MentionSpan is one @username found in a text: [Start,End) covers "@name".
type MentionSpan struct {
	Start, End int
	Name       string
}

// FindMentions returns the @username mentions in text, in order.
func FindMentions(text string) []MentionSpan {
	var spans []MentionSpan
	for _, m := range mentionPattern.FindAllStringSubmatchIndex(text, -1) {
		// m[4]:m[5] is the username, the @ sits right before it.
		spans = append(spans, MentionSpan{Start: m[4] - 1, End: m[5], Name: text[m[4]:m[5]]})
	}
	return spans
}

type queryer interface {
	Query(query string, args ...interface{}) (*sql.Rows, error)
}

// ResolveUsernames maps the given names (case-insensitively, keys lower-cased)
// to user IDs. Unknown names are left out.
func ResolveUsernames(db queryer, names []string) (map[string]int, error) {
	ids := map[string]int{}
	seen := map[string]bool{}
	var args []interface{}
	for _, n := range names {
		key := strings.ToLower(n)
		if !seen[key] {
			seen[key] = true
			args = append(args, key)
		}
	}
	if len(args) == 0 {
		return ids, nil
	}
	rows, err := db.Query("SELECT id,lower(username) FROM users WHERE lower(username) IN (?"+strings.Repeat(",?", len(args)-1)+") ORDER BY id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int
		var name string
		if err = rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		if _, dup := ids[name]; !dup {
			ids[name] = id
		}
	}
	return ids, rows.Err()
}
