package handlers

import (
	"log"
	"net/http"
)

type Activity struct {
	ID             int
	AuthorID       int
	Type           string
	PostID         *int
	CommentContent *string
	CreatedAt      string
}

// GetUserActivity shows what the signed-in user did: posts, comments, reactions.
func GetUserActivity(w http.ResponseWriter, r *http.Request) {
	v, ok := signedInViewer(w, r)
	if !ok {
		return
	}
	db, release, err := requestDB(r)
	if err != nil {
		ErrorHandler(w, "Database connection error", http.StatusInternalServerError)
		return
	}
	defer release()
	rows, err := db.Query(`
	SELECT a.activity_type, CAST(a.created_at AS TEXT), p.id AS post_id, COALESCE(NULLIF(c.content,''),a.comment_content) AS comment_content
	FROM activities a
	LEFT JOIN posts p ON a.post_id = p.id
	LEFT JOIN comments c ON a.comment_id = c.id
	WHERE a.user_id = ?
	ORDER BY a.created_at DESC, a.id DESC`, v.ID)
	if err != nil {
		ErrorHandler(w, "Database query failed", http.StatusInternalServerError)
		return
	}
	defer rows.Close()
	var activities []Activity
	for rows.Next() {
		var activity Activity
		if err := rows.Scan(&activity.Type, &activity.CreatedAt, &activity.PostID, &activity.CommentContent); err != nil {
			log.Println(err)
			ErrorHandler(w, "Unable to read activity", http.StatusInternalServerError)
			return
		}
		stickerText(langOf(w), activity.CommentContent)
		activities = append(activities, activity)
	}
	if err := rows.Err(); err != nil {
		ErrorHandler(w, "Unable to read activity", http.StatusInternalServerError)
		return
	}
	rows.Close()
	data, err := pageData(db, v)
	if err != nil {
		ErrorHandler(w, "Unable to load the page", http.StatusInternalServerError)
		return
	}
	data["Activities"] = activities
	renderPage(w, "activity_page.html", data)
}
