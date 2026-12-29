package database

import (
	"database/sql"
	"fmt"
	"time"
)

// PermanentBan is stored for "until further notice" suspensions.
const PermanentBan = "9999-12-31 23:59:59"

// BanDurations are the choices the administrator gets, keyed by form value.
var BanDurations = map[string]time.Duration{
	"1d":  24 * time.Hour,
	"7d":  7 * 24 * time.Hour,
	"30d": 30 * 24 * time.Hour,
}

// BanUser suspends a regular user: they can still read but not write.
// duration is a key of BanDurations or "forever". Staff must be demoted first.
func BanUser(db *sql.DB, userID int, duration string, now time.Time) error {
	until := PermanentBan
	if duration != "forever" {
		d, ok := BanDurations[duration]
		if !ok {
			return fmt.Errorf("unknown ban duration")
		}
		until = now.UTC().Add(d).Format("2006-01-02 15:04:05")
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var role string
	if err = tx.QueryRow("SELECT role FROM users WHERE id=?", userID).Scan(&role); err != nil {
		return fmt.Errorf("user not found")
	}
	if role != "user" {
		return fmt.Errorf("only regular users can be suspended; demote a moderator first")
	}
	if _, err = tx.Exec("UPDATE users SET banned_until=? WHERE id=?", until, userID); err != nil {
		return err
	}
	text := "You can read the forum but not post, comment or react until " + until + " UTC."
	if until == PermanentBan {
		text = "You can read the forum but not post, comment or react until further notice."
	}
	if err = notify(tx, userID, "Your account was suspended", nil, text); err != nil {
		return err
	}
	return tx.Commit()
}

// UnbanUser lifts a suspension.
func UnbanUser(db *sql.DB, userID int) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec("UPDATE users SET banned_until=NULL WHERE id=? AND banned_until IS NOT NULL", userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("user is not suspended")
	}
	if err = notify(tx, userID, "Your suspension was lifted", nil, "You can post, comment and react again."); err != nil {
		return err
	}
	return tx.Commit()
}

// SetModerator promotes a regular user or demotes a moderator and tells them.
func SetModerator(db *sql.DB, userID int, moderator bool) error {
	from, to, message := "user", "moderator", "You are now a moderator"
	if !moderator {
		from, to, message = "moderator", "user", "You are no longer a moderator"
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec("UPDATE users SET role=? WHERE id=? AND role=? AND (banned_until IS NULL OR banned_until<=CURRENT_TIMESTAMP)", to, userID, from)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("role was not changed")
	}
	if err = notify(tx, userID, message, nil, "An administrator changed your role."); err != nil {
		return err
	}
	return tx.Commit()
}

// BanDurationLabel describes a suspension length for people.
func BanDurationLabel(duration string) string {
	switch duration {
	case "1d":
		return "1 day"
	case "7d":
		return "7 days"
	case "30d":
		return "30 days"
	case "forever":
		return "until further notice"
	}
	return duration
}
