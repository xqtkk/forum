package database

import (
	"database/sql"
	"time"
)

// Totals are the headline numbers of the administrator's dashboard.
type Totals struct {
	Users, NewUsersWeek, Posts, PendingPosts, Comments, OpenReports, Suspended, Moderators int
}

// DayCount is one day of activity.
type DayCount struct {
	Day   string // YYYY-MM-DD, UTC
	Count int
}

// ForumTotals counts accounts, content and open moderation work.
func ForumTotals(db *sql.DB) (Totals, error) {
	var t Totals
	err := db.QueryRow(`SELECT
		(SELECT COUNT(*) FROM users WHERE deleted_at IS NULL),
		(SELECT COUNT(*) FROM users WHERE deleted_at IS NULL AND created_at>=datetime('now','-7 days')),
		(SELECT COUNT(*) FROM posts WHERE status='published'),
		(SELECT COUNT(*) FROM posts WHERE status='pending'),
		(SELECT COUNT(*) FROM comments),
		(SELECT COUNT(DISTINCT post_id) FROM reports WHERE status='open'),
		(SELECT COUNT(*) FROM users WHERE banned_until>CURRENT_TIMESTAMP),
		(SELECT COUNT(*) FROM users WHERE role='moderator' AND deleted_at IS NULL)`).
		Scan(&t.Users, &t.NewUsersWeek, &t.Posts, &t.PendingPosts, &t.Comments, &t.OpenReports, &t.Suspended, &t.Moderators)
	return t, err
}

// DailyCounts returns how many rows a table gained on each of the last days,
// oldest first, with empty days included. table is one of users, posts or
// comments; anything else is refused.
func DailyCounts(db *sql.DB, table string, days int, now time.Time) ([]DayCount, error) {
	query := map[string]string{
		"users":    "SELECT date(created_at),COUNT(*) FROM users WHERE created_at>=? GROUP BY 1",
		"posts":    "SELECT date(created_at),COUNT(*) FROM posts WHERE status='published' AND created_at>=? GROUP BY 1",
		"comments": "SELECT date(created_at),COUNT(*) FROM comments WHERE created_at>=? GROUP BY 1",
	}[table]
	if query == "" {
		return nil, sql.ErrNoRows
	}
	start := now.UTC().AddDate(0, 0, -(days - 1))
	start = time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, time.UTC)
	rows, err := db.Query(query, start.Format("2006-01-02 15:04:05"))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := map[string]int{}
	for rows.Next() {
		var day sql.NullString
		var n int
		if err = rows.Scan(&day, &n); err != nil {
			return nil, err
		}
		counts[day.String] = n
	}
	out := make([]DayCount, days)
	for i := range out {
		d := start.AddDate(0, 0, i).Format("2006-01-02")
		out[i] = DayCount{Day: d, Count: counts[d]}
	}
	return out, rows.Err()
}
