package handlers

import (
	"database/sql"
	"forum/database"
	"net/http"
)

// viewer is the person behind a request: a signed-in user or a guest.
type viewer struct {
	sessionUser
	LoggedIn bool
}

func (v viewer) IsAdmin() bool     { return v.Role == "admin" }
func (v viewer) IsModerator() bool { return v.Role == "moderator" }

// IsStaff reports whether the viewer is a moderator or an administrator.
func (v viewer) IsStaff() bool { return v.IsModerator() || v.IsAdmin() }

// IsBanned reports whether an administrator has suspended the viewer.
func (v viewer) IsBanned() bool { return v.BannedUntil != "" }

// currentViewer reads the session cookie and returns who is asking.
func currentViewer(r *http.Request) viewer {
	cookie, err := r.Cookie("session_id")
	if err != nil || cookie.Value == "" {
		return viewer{}
	}
	user, ok := lookupSessionRequest(r, cookie.Value)
	return viewer{sessionUser: user, LoggedIn: ok}
}

// signedInViewer is currentViewer for pages that need an account: guests are
// sent to the login page and ok is false.
func signedInViewer(w http.ResponseWriter, r *http.Request) (viewer, bool) {
	v := currentViewer(r)
	if !v.LoggedIn {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return v, false
	}
	return v, true
}

// pageData returns the values the shared page layout needs (header links,
// avatar, role flags). Handlers add their own values to the map.
func pageData(db *sql.DB, v viewer) (map[string]interface{}, error) {
	data := map[string]interface{}{
		"LoggedIn":    v.LoggedIn,
		"ID":          v.ID,
		"Username":    v.Initial,
		"Avatar":      v.AvatarPath,
		"UserRole":    v.Role,
		"Moder":       v.IsStaff(),
		"Admin":       v.IsAdmin(),
		"Banned":      v.IsBanned(),
		"BannedUntil": v.BannedUntil,
		"Stat":        true,
	}
	if v.LoggedIn && !v.IsStaff() {
		status, err := database.GetPromotionStatus(db, v.ID)
		if err != nil {
			return nil, err
		}
		data["Stat"] = status != "pending"
	}
	return data, nil
}

// renderPage parses a page template and writes it with data.
func renderPage(w http.ResponseWriter, page string, data map[string]interface{}) {
	tmpl, err := parsePage(page)
	if err != nil {
		ErrorHandler(w, "Template error", http.StatusInternalServerError)
		return
	}
	if err = executeTemplate(w, tmpl, data); err != nil {
		ErrorHandler(w, "Unable to render the page", http.StatusInternalServerError)
	}
}

// refuseBanned answers 403 when a suspended user tries to write something.
func refuseBanned(w http.ResponseWriter, v viewer) bool {
	if !v.IsBanned() {
		return false
	}
	lang := langOf(w)
	ErrorHandler(w, translate(lang, "Your account is suspended until %s. You can read the forum but not post, comment or react.", formatUTCIn(lang, v.BannedUntil)), http.StatusForbidden)
	return true
}

// dbHandle is a request's database connection with its release function.
type dbHandle struct {
	*sql.DB
	release func()
}
