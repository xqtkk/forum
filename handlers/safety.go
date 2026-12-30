package handlers

import (
	"database/sql"
	"forum/database"
	"net/http"
	"strconv"
	"strings"
)

// checkWriting applies the forum's spam rules to something a member is
// about to publish: the administrator's word list and the hourly limits
// for accounts younger than a day.
func checkWriting(db *sql.DB, userID int, kind string, texts ...string) error {
	if err := database.CheckWords(db, texts...); err != nil {
		return err
	}
	return database.CheckNewcomerLimit(db, userID, kind)
}

// BlockHandler blocks or unblocks a member (POST /block?id=), then returns
// to the page the button was on.
func BlockHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		ErrorHandler(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	v, ok := signedInViewer(w, r)
	if !ok {
		return
	}
	id, err := strconv.Atoi(r.URL.Query().Get("id"))
	if err != nil || id < 1 {
		ErrorHandler(w, "Invalid user ID", http.StatusBadRequest)
		return
	}
	db, release, err := requestDB(r)
	if err != nil {
		ErrorHandler(w, "Database error", http.StatusInternalServerError)
		return
	}
	defer release()
	if _, err = database.ToggleBlock(db, v.ID, id); err != nil {
		ErrorHandler(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	http.Redirect(w, r, localNext(r.FormValue("next")), http.StatusSeeOther)
}

// BannedWordsHandler lets the administrator keep the list of words that
// posts, comments and messages may not contain.
func BannedWordsHandler(w http.ResponseWriter, r *http.Request) {
	v, h, ok := adminOnly(w, r)
	if !ok {
		return
	}
	defer h.release()
	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, 8192)
		if err := r.ParseForm(); err != nil {
			ErrorHandler(w, "Invalid form", http.StatusBadRequest)
			return
		}
		var err error
		switch r.FormValue("action") {
		case "add":
			for _, word := range strings.Split(r.FormValue("word"), ",") {
				if strings.TrimSpace(word) == "" {
					continue
				}
				if err = database.AddBannedWord(h.DB, word); err != nil {
					break
				}
			}
		case "remove":
			err = database.RemoveBannedWord(h.DB, r.FormValue("word"))
		default:
			ErrorHandler(w, "Unknown action", http.StatusBadRequest)
			return
		}
		if err != nil {
			ErrorHandler(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		database.Audit(h.DB, v.ID, database.AuditSettingChanged, "setting", 0, "Banned words: "+r.FormValue("action")+" "+r.FormValue("word"))
		http.Redirect(w, r, "/banned-words", http.StatusSeeOther)
		return
	}
	if r.Method != http.MethodGet {
		ErrorHandler(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	words, err := database.BannedWords(h.DB)
	if err != nil {
		ErrorHandler(w, "Unable to load the page", http.StatusInternalServerError)
		return
	}
	data, err := pageData(h.DB, v)
	if err != nil {
		ErrorHandler(w, "Unable to load the page", http.StatusInternalServerError)
		return
	}
	data["Words"] = words
	renderPage(w, "banned_words.html", data)
}
