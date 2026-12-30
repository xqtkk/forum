package handlers

import (
	"context"
	"database/sql"
	"fmt"
	"forum/database"
	"log"
	"strings"
	"time"
)

// RunBackground publishes scheduled posts every minute and sends the weekly
// digests once an hour. It stops when ctx is cancelled.
func RunBackground(ctx context.Context, db *sql.DB) {
	minute := time.NewTicker(time.Minute)
	defer minute.Stop()
	lastDigest := time.Time{}
	for {
		if n, err := database.PublishDue(db, time.Now()); err != nil {
			log.Printf("scheduled posts: %v", err)
		} else if n > 0 {
			log.Printf("scheduled posts: published %d", n)
		}
		if time.Since(lastDigest) >= time.Hour {
			lastDigest = time.Now()
			if n, err := SendDueDigests(ctx, db, time.Now()); err != nil {
				log.Printf("weekly digest: %v", err)
			} else if n > 0 {
				log.Printf("weekly digest: sent %d", n)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-minute.C:
		}
	}
}

type digestRecipient struct {
	ID          int
	Email, Name string
	Lang        string
}

// SendDueDigests emails each member who asked for it, once a week, what
// happened in the people, categories and discussions they follow. A week
// with nothing for them sends nothing but still counts.
func SendDueDigests(ctx context.Context, db *sql.DB, now time.Time) (int, error) {
	if !mailConfigured() {
		return 0, nil
	}
	weekAgo := now.UTC().AddDate(0, 0, -7).Format("2006-01-02 15:04:05")
	rows, err := db.Query(`SELECT id,email,username,lang FROM users WHERE digest_weekly=1 AND email_verified=1 AND deleted_at IS NULL
		AND (digest_sent_at IS NULL OR digest_sent_at<=?)`, weekAgo)
	if err != nil {
		return 0, err
	}
	var due []digestRecipient
	for rows.Next() {
		var d digestRecipient
		if err = rows.Scan(&d.ID, &d.Email, &d.Name, &d.Lang); err != nil {
			rows.Close()
			return 0, err
		}
		due = append(due, d)
	}
	rows.Close()
	sent := 0
	for _, d := range due {
		if ctx.Err() != nil {
			return sent, nil // stopping: the rest go out after the restart
		}
		subject, body, err := digestFor(db, d, weekAgo)
		if err != nil {
			return sent, err
		}
		if body != "" {
			if err = sendAccountMail(d.Email, subject, body); err != nil {
				log.Printf("weekly digest to user %d: %v", d.ID, err)
				continue // tried again next hour
			}
			sent++
		}
		if _, err = db.Exec("UPDATE users SET digest_sent_at=? WHERE id=?", now.UTC().Format("2006-01-02 15:04:05"), d.ID); err != nil {
			return sent, err
		}
	}
	return sent, nil
}

// digestFor writes one member's digest, or "" when there is nothing new.
func digestFor(db *sql.DB, d digestRecipient, since string) (string, string, error) {
	lang := d.Lang
	if lang != langRU {
		lang = langEN
	}
	tr := func(s string, args ...interface{}) string { return translate(lang, s, args...) }
	type line struct {
		ID           int
		Title, Extra string
	}
	collect := func(query string, args ...interface{}) ([]line, error) {
		rows, err := db.Query(query, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var list []line
		for rows.Next() {
			var l line
			if err = rows.Scan(&l.ID, &l.Title, &l.Extra); err != nil {
				return nil, err
			}
			list = append(list, l)
		}
		return list, rows.Err()
	}
	followed, err := collect(`SELECT p.id,p.title,COALESCE(u.username,'') FROM posts p LEFT JOIN users u ON u.id=p.author_id
		WHERE p.status='published' AND p.created_at>? AND p.author_id<>? AND p.author_id NOT IN (SELECT blocked_id FROM user_blocks WHERE blocker_id=?)
		AND (p.author_id IN (SELECT target_id FROM subscriptions WHERE user_id=? AND kind='user')
			OR EXISTS(SELECT 1 FROM post_categories pc JOIN subscriptions s ON s.kind='category' AND s.target_id=pc.category_id AND s.user_id=? WHERE pc.post_id=p.id))
		ORDER BY p.created_at DESC LIMIT 10`, since, d.ID, d.ID, d.ID, d.ID)
	if err != nil {
		return "", "", err
	}
	discussions, err := collect(`SELECT p.id,p.title,CAST(COUNT(c.id) AS TEXT) FROM posts p JOIN subscriptions s ON s.kind='post' AND s.target_id=p.id AND s.user_id=?
		JOIN comments c ON c.post_id=p.id AND c.created_at>? AND c.user_id<>?
		WHERE p.status='published' GROUP BY p.id ORDER BY COUNT(c.id) DESC LIMIT 10`, d.ID, since, d.ID)
	if err != nil {
		return "", "", err
	}
	if len(followed) == 0 && len(discussions) == 0 {
		return "", "", nil
	}
	popular, err := database.Trending(db, d.ID, 5)
	if err != nil {
		return "", "", err
	}
	base := baseURL()
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n\n", tr("Hello, %s! Here is your week on the forum.", d.Name))
	if len(followed) > 0 {
		fmt.Fprintf(&b, "%s\n", tr("New posts in what you follow:"))
		for _, l := range followed {
			fmt.Fprintf(&b, "• %s — %s\n  %s/post?id=%d\n", l.Title, l.Extra, base, l.ID)
		}
		b.WriteString("\n")
	}
	if len(discussions) > 0 {
		fmt.Fprintf(&b, "%s\n", tr("New comments in discussions you follow:"))
		for _, l := range discussions {
			fmt.Fprintf(&b, "• %s (+%s)\n  %s/post?id=%d\n", l.Title, l.Extra, base, l.ID)
		}
		b.WriteString("\n")
	}
	if len(popular) > 0 {
		fmt.Fprintf(&b, "%s\n", tr("Popular this week:"))
		for _, p := range popular {
			fmt.Fprintf(&b, "• %s\n  %s/post?id=%d\n", p.Title, base, p.ID)
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "%s %s/settings#notifications\n", tr("To stop these emails, turn the weekly digest off in your settings:"), base)
	return tr("Your week on the forum"), b.String(), nil
}
