package handlers

import (
	"forum/database"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// FollowHandler follows or stops following a category or a member, then
// returns to the page the button was on.
func FollowHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		ErrorHandler(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	v, ok := signedInViewer(w, r)
	if !ok {
		return
	}
	kind := r.URL.Query().Get("kind")
	id, err := strconv.Atoi(r.URL.Query().Get("id"))
	if err != nil || id < 1 || (kind != "category" && kind != "user") {
		ErrorHandler(w, "Invalid follow", http.StatusBadRequest)
		return
	}
	db, release, err := requestDB(r)
	if err != nil {
		ErrorHandler(w, "Database error", http.StatusInternalServerError)
		return
	}
	defer release()
	if _, err = database.ToggleSubscription(db, v.ID, kind, id); err != nil {
		ErrorHandler(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	http.Redirect(w, r, localNext(r.FormValue("next")), http.StatusSeeOther)
}

// localNext keeps a return address on this site.
func localNext(next string) string {
	u, err := url.Parse(next)
	if err != nil || next == "" || u.IsAbs() || u.Host != "" || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.HasPrefix(next, "/\\") {
		return "/"
	}
	return next
}

// PostHistoryHandler lists the earlier versions of an edited post.
func PostHistoryHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		ErrorHandler(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	v := currentViewer(r)
	postID, err := strconv.Atoi(r.URL.Query().Get("id"))
	if err != nil || postID < 1 {
		ErrorHandler(w, "Invalid post ID", http.StatusBadRequest)
		return
	}
	db, release, err := requestDB(r)
	if err != nil {
		ErrorHandler(w, "Database error", http.StatusInternalServerError)
		return
	}
	defer release()
	post, err := database.GetPostByID(db, postID, v.ID)
	if err != nil || (post.Pending() && post.AuthorID != v.ID && !v.IsStaff()) {
		ErrorHandler(w, "Post not found", http.StatusNotFound)
		return
	}
	revisions, err := database.Revisions(db, postID)
	if err != nil {
		ErrorHandler(w, "Unable to load the history", http.StatusInternalServerError)
		return
	}
	data, err := pageData(db, v)
	if err != nil {
		ErrorHandler(w, "Unable to load the page", http.StatusInternalServerError)
		return
	}
	data["Post"], data["Revisions"] = post, revisions
	renderPage(w, "post_history.html", data)
}
