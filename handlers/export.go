package handlers

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"time"
)

// ExportHandler gives a member everything the forum keeps about them as
// one JSON file: profile, posts, comments, messages, reactions, bookmarks,
// follows, votes and notifications.
func ExportHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		ErrorHandler(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	v, ok := signedInViewer(w, r)
	if !ok {
		return
	}
	db, release, err := requestDB(r)
	if err != nil {
		ErrorHandler(w, "Database error", http.StatusInternalServerError)
		return
	}
	defer release()
	out := map[string]interface{}{"exported_at": time.Now().UTC().Format(time.RFC3339), "format": "forum-export-1"}
	parts := []struct {
		name, query string
		args        []interface{}
	}{
		{"profile", "SELECT id,username,email,bio,role,avatar_path,CAST(created_at AS TEXT) AS created_at,email_verified,totp_enabled,digest_weekly,lang FROM users WHERE id=?", nil},
		{"posts", "SELECT id,title,content,status,CAST(created_at AS TEXT) AS created_at,updated_at,liked,disliked,views,image_path,publish_at FROM posts WHERE author_id=? ORDER BY id", nil},
		{"post_images", "SELECT i.post_id,i.path FROM post_images i JOIN posts p ON p.id=i.post_id WHERE p.author_id=? ORDER BY i.post_id,i.position", nil},
		{"comments", "SELECT id,post_id,parent_id,content,sticker,CAST(created_at AS TEXT) AS created_at,liked,disliked FROM comments WHERE user_id=? ORDER BY id", nil},
		{"messages", "SELECT m.id,s.username AS sender,r.username AS recipient,m.body,m.created_at,m.read_at FROM messages m JOIN users s ON s.id=m.sender_id JOIN users r ON r.id=m.recipient_id WHERE m.sender_id=?1 OR m.recipient_id=?1 ORDER BY m.id", nil},
		{"post_reactions", "SELECT post_id,reaction_type FROM post_reactions WHERE user_id=?", nil},
		{"comment_reactions", "SELECT comment_id,reaction_type FROM comment_reactions WHERE user_id=?", nil},
		{"bookmarks", "SELECT post_id,CAST(created_at AS TEXT) AS created_at FROM bookmarks WHERE user_id=?", nil},
		{"follows", "SELECT kind,target_id,created_at FROM subscriptions WHERE user_id=?", nil},
		{"poll_votes", "SELECT post_id,option_id,created_at FROM poll_votes WHERE user_id=?", nil},
		{"blocked", "SELECT u.username,b.created_at FROM user_blocks b JOIN users u ON u.id=b.blocked_id WHERE b.blocker_id=?", nil},
		{"notifications", "SELECT notification_type,post_id,comment_content,is_read,CAST(created_at AS TEXT) AS created_at FROM notifications WHERE user_id=? ORDER BY id", nil},
	}
	for _, p := range parts {
		rows, err := tableRows(db, p.query, v.ID)
		if err != nil {
			ErrorHandler(w, "Unable to prepare the export", http.StatusInternalServerError)
			return
		}
		if p.name == "profile" && len(rows) == 1 {
			out[p.name] = rows[0]
		} else {
			out[p.name] = rows
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="forum-`+v.Name+`-`+time.Now().UTC().Format("20060102")+`.json"`)
	w.Header().Set("Cache-Control", "no-store")
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(out)
}

// tableRows reads any query into a list of column-name maps.
func tableRows(db *sql.DB, query string, args ...interface{}) ([]map[string]interface{}, error) {
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	list := []map[string]interface{}{}
	for rows.Next() {
		values := make([]interface{}, len(cols))
		ptrs := make([]interface{}, len(cols))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if err = rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		row := map[string]interface{}{}
		for i, c := range cols {
			if b, ok := values[i].([]byte); ok {
				row[c] = string(b)
			} else {
				row[c] = values[i]
			}
		}
		list = append(list, row)
	}
	return list, rows.Err()
}
