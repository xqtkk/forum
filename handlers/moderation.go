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
	cookie, _ := GetSessionID(w, r)
	viewer, ok := lookupSessionRequest(r, cookie.Value)
	if !ok {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	db, release, err := requestDB(r)
	if err != nil {
		ErrorHandler(w, "Database error", http.StatusInternalServerError)
		return
	}
	defer release()
	role, err := GetUserRole(db, viewer.ID)
	if err != nil {
		ErrorHandler(w, "Unable to check permissions", http.StatusInternalServerError)
		return
	}
	if role != "moderator" && role != "admin" {
		ErrorHandler(w, "Only moderators and administrators can open the moderation queue", http.StatusForbidden)
		return
	}

	switch r.Method {
	case http.MethodPost:
		action := r.URL.Query().Get("action")
		if action == "mode" {
			if role != "admin" {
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
			http.Redirect(w, r, "/moderation", http.StatusSeeOther)
			return
		}
		postID, err := strconv.Atoi(r.URL.Query().Get("id"))
		if err != nil || postID < 1 {
			ErrorHandler(w, "Invalid post ID", http.StatusBadRequest)
			return
		}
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
		tmpl, err := parsePage("moderation.html")
		if err != nil {
			ErrorHandler(w, "Template error", http.StatusInternalServerError)
			return
		}
		data := map[string]interface{}{
			"Username":      viewer.Initial,
			"Avatar":        viewer.AvatarPath,
			"Moder":         true,
			"Admin":         role == "admin",
			"Queue":         queue,
			"Mode":          mode,
			"NewcomerPosts": database.NewcomerPostLimit,
		}
		if err = executeTemplate(w, tmpl, data); err != nil {
			ErrorHandler(w, "Unable to render the queue", http.StatusInternalServerError)
		}
	default:
		ErrorHandler(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}
