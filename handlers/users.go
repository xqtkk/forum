package handlers

import (
	"forum/database"
	"net/http"
	"strconv"
	"time"
)

type User struct {
	ID          int
	Username    string
	Email       string
	Role        string
	BannedUntil string
}

// UserListHandler lets the administrator promote, demote, suspend and
// restore users.
func UserListHandler(w http.ResponseWriter, r *http.Request) {
	v, h, ok := adminOnly(w, r)
	if !ok {
		return
	}
	defer h.release()

	if r.Method == http.MethodPost {
		userID, err := strconv.Atoi(r.URL.Query().Get("id"))
		if err != nil || userID < 1 {
			ErrorHandler(w, "Invalid user ID", http.StatusBadRequest)
			return
		}
		if userID == v.ID {
			ErrorHandler(w, "You cannot change your own account here", http.StatusBadRequest)
			return
		}
		name := database.Username(h.DB, userID)
		action := r.URL.Query().Get("action")
		switch action {
		case "promote":
			err = database.SetModerator(h.DB, userID, true)
		case "demote":
			err = database.SetModerator(h.DB, userID, false)
		case "ban":
			err = database.BanUser(h.DB, userID, r.FormValue("duration"), time.Now())
		case "unban":
			err = database.UnbanUser(h.DB, userID)
		default:
			ErrorHandler(w, "Invalid action", http.StatusBadRequest)
			return
		}
		if err != nil {
			ErrorHandler(w, err.Error(), http.StatusConflict)
			return
		}
		switch action {
		case "promote":
			database.Audit(h.DB, v.ID, database.AuditUserPromoted, "user", userID, name)
		case "demote":
			database.Audit(h.DB, v.ID, database.AuditUserDemoted, "user", userID, name)
		case "ban":
			database.Audit(h.DB, v.ID, database.AuditUserSuspended, "user", userID, name+" · "+database.BanDurationLabel(r.FormValue("duration")))
		case "unban":
			database.Audit(h.DB, v.ID, database.AuditUserUnsuspended, "user", userID, name)
		}
		http.Redirect(w, r, "/users", http.StatusSeeOther)
		return
	}

	rows, err := h.Query(`SELECT id, username, email, role,
		CASE WHEN banned_until>CURRENT_TIMESTAMP THEN banned_until ELSE '' END
		FROM users ORDER BY CASE role WHEN 'admin' THEN 0 WHEN 'moderator' THEN 1 ELSE 2 END, id`)
	if err != nil {
		ErrorHandler(w, "Error fetching users", http.StatusInternalServerError)
		return
	}
	defer rows.Close()
	var users []User
	for rows.Next() {
		var u User
		if err := rows.Scan(&u.ID, &u.Username, &u.Email, &u.Role, &u.BannedUntil); err != nil {
			ErrorHandler(w, "Error scanning users", http.StatusInternalServerError)
			return
		}
		users = append(users, u)
	}
	if err = rows.Err(); err != nil {
		ErrorHandler(w, "Error reading users", http.StatusInternalServerError)
		return
	}
	data, err := pageData(h.DB, v)
	if err != nil {
		ErrorHandler(w, "Unable to load the page", http.StatusInternalServerError)
		return
	}
	data["Users"] = users
	renderPage(w, "users.html", data)
}
