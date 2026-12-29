package handlers

import (
	"forum/database"
	"net/http"
)

// LikePostHandler lists the published posts the signed-in user liked.
func LikePostHandler(w http.ResponseWriter, r *http.Request) {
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
	posts, err := database.GetLikedPostsByUserID(db, v.ID)
	if err != nil {
		ErrorHandler(w, "Error retrieving liked posts", http.StatusInternalServerError)
		return
	}
	data, err := pageData(db, v)
	if err != nil {
		ErrorHandler(w, "Unable to load the page", http.StatusInternalServerError)
		return
	}
	data["PageTitle"] = "Posts you liked"
	data["Posts"] = posts
	renderPage(w, "my_posts.html", data)
}
