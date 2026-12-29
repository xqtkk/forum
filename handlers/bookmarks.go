package handlers

import (
	"forum/database"
	"net/http"
)

// BookmarksHandler lists the posts the signed-in user saved for later.
func BookmarksHandler(w http.ResponseWriter, r *http.Request) {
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
		ErrorHandler(w, "Database connection error", http.StatusInternalServerError)
		return
	}
	defer release()
	posts, err := database.BookmarkedPosts(db, v.ID)
	if err != nil {
		ErrorHandler(w, "Unable to load bookmarks", http.StatusInternalServerError)
		return
	}
	data, err := pageData(db, v)
	if err != nil {
		ErrorHandler(w, "Unable to load the page", http.StatusInternalServerError)
		return
	}
	data["PageTitle"] = "Bookmarks"
	data["EmptyText"] = "Nothing saved yet. Use the bookmark button on a post to keep it here."
	data["Posts"] = posts
	renderPage(w, "my_posts.html", data)
}
