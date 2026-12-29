package handlers

import (
	"forum/database"
	"net/http"
)

// UserPostHandler lists the signed-in user's own posts, queued ones included.
func UserPostHandler(w http.ResponseWriter, r *http.Request) {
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
	posts, err := database.GetPostsByUserID(db, v.ID)
	if err != nil {
		ErrorHandler(w, "Error retrieving your posts", http.StatusInternalServerError)
		return
	}
	data, err := pageData(db, v)
	if err != nil {
		ErrorHandler(w, "Unable to load the page", http.StatusInternalServerError)
		return
	}
	data["PageTitle"] = "Your posts"
	data["Posts"] = posts
	renderPage(w, "my_posts.html", data)
}
