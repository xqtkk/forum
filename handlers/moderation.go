package handlers

import (
	"forum/database"
	"net/http"
	"strconv"
)

// ModerationHandler shows the queue of posts waiting for approval.
// Moderators and administrators approve or reject posts; only the
// administrator changes the pre-moderation mode.
func ModerationHandler(w http.ResponseWriter, r *http.Request) {
	v, ok := signedInViewer(w, r)
	if !ok {
		return
	}
	if !v.IsStaff() {
		ErrorHandler(w, "Only moderators and administrators can open the moderation queue", http.StatusForbidden)
		return
	}
	db, release, err := requestDB(r)
	if err != nil {
		ErrorHandler(w, "Database error", http.StatusInternalServerError)
		return
	}
	defer release()

	switch r.Method {
	case http.MethodPost:
		action := r.URL.Query().Get("action")
		if action == "mode" {
			if !v.IsAdmin() {
				ErrorHandler(w, "Only the administrator can change pre-moderation", http.StatusForbidden)
				return
			}
			if err = r.ParseForm(); err != nil {
				ErrorHandler(w, "Invalid form", http.StatusBadRequest)
				return
			}
			if err = database.SetPremoderationMode(db, r.FormValue("mode")); err != nil {
				ErrorHandler(w, err.Error(), http.StatusUnprocessableEntity)
				return
			}
			database.Audit(db, v.ID, database.AuditSettingChanged, "setting", 0, "Pre-moderation: "+r.FormValue("mode"))
			http.Redirect(w, r, "/moderation", http.StatusSeeOther)
			return
		}
		postID, err := strconv.Atoi(r.URL.Query().Get("id"))
		if err != nil || postID < 1 {
			ErrorHandler(w, "Invalid post ID", http.StatusBadRequest)
			return
		}
		title := database.PostTitle(db, postID)
		switch action {
		case "approve":
			err = database.ApprovePost(db, postID)
		case "reject":
			err = database.RejectPost(db, postID)
		default:
			ErrorHandler(w, "Invalid action", http.StatusBadRequest)
			return
		}
		if err != nil {
			ErrorHandler(w, err.Error(), http.StatusConflict)
			return
		}
		if action == "approve" {
			database.Audit(db, v.ID, database.AuditPostApproved, "post", postID, title)
		} else {
			database.Audit(db, v.ID, database.AuditPostRejected, "post", postID, title)
		}
		target := "/moderation"
		if r.URL.Query().Get("from") == "post" && action == "approve" {
			target = "/post?id=" + strconv.Itoa(postID)
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
	case http.MethodGet:
		queue, err := database.PendingPosts(db)
		if err != nil {
			ErrorHandler(w, "Unable to load the queue", http.StatusInternalServerError)
			return
		}
		mode, err := database.PremoderationMode(db)
		if err != nil {
			ErrorHandler(w, "Unable to read settings", http.StatusInternalServerError)
			return
		}
		data, err := pageData(db, v)
		if err != nil {
			ErrorHandler(w, "Unable to load the page", http.StatusInternalServerError)
			return
		}
		data["Queue"], data["Mode"], data["NewcomerPosts"] = queue, mode, database.NewcomerPostLimit
		renderPage(w, "moderation.html", data)
	default:
		ErrorHandler(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}
