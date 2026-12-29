package handlers

import (
	"errors"
	"forum/database"
	"net/http"
	"strconv"
	"strings"
)

// threadLength is how many recent messages a conversation page shows.
const threadLength = 200

// MessagesHandler lists conversations (/messages), shows one
// (/messages?with=ID) and sends a message there (POST).
func MessagesHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		ErrorHandler(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	v, ok := signedInViewer(w, r)
	if !ok {
		return
	}
	db, release, err := requestDB(r)
	if err != nil {
		ErrorHandler(w, "Database error", http.StatusInternalServerError)
		return
	}
	defer release()
	// "to" accepts a username, from the box on the conversations page.
	if to := strings.TrimSpace(r.URL.Query().Get("to")); to != "" {
		name := strings.ToLower(strings.TrimPrefix(to, "@"))
		ids, err := database.ResolveUsernames(db, []string{name})
		id, found := ids[name]
		if err != nil || !found {
			http.Redirect(w, r, "/messages?error=unknown", http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, "/messages?with="+strconv.Itoa(id), http.StatusSeeOther)
		return
	}
	data, err := pageData(db, v)
	if err != nil {
		ErrorHandler(w, "Unable to load the page", http.StatusInternalServerError)
		return
	}
	data["MaxMessage"] = database.MaxMessageLength
	withText := r.URL.Query().Get("with")
	if withText == "" {
		if r.Method != http.MethodGet {
			ErrorHandler(w, "Choose a conversation", http.StatusBadRequest)
			return
		}
		list, err := database.Conversations(db, v.ID)
		if err != nil {
			ErrorHandler(w, "Unable to load your messages", http.StatusInternalServerError)
			return
		}
		data["Conversations"] = list
		if r.URL.Query().Get("error") == "unknown" {
			data["Error"] = "No member has that username."
		}
		renderPage(w, "messages.html", data)
		return
	}
	otherID, err := strconv.Atoi(withText)
	if err != nil || otherID < 1 {
		ErrorHandler(w, "Invalid conversation", http.StatusBadRequest)
		return
	}
	other, err := database.GetProfile(db, otherID)
	if err != nil {
		ErrorHandler(w, "Member not found", http.StatusNotFound)
		return
	}
	if otherID == v.ID {
		ErrorHandler(w, database.ErrMessageSelf.Error(), http.StatusBadRequest)
		return
	}
	status := http.StatusOK
	if r.Method == http.MethodPost {
		if refuseBanned(w, v) {
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 16384)
		if err = r.ParseForm(); err != nil {
			ErrorHandler(w, "Invalid form", http.StatusBadRequest)
			return
		}
		if other.Deleted {
			err = database.ErrMessageRecipient
		} else {
			_, err = database.SendMessage(db, v.ID, otherID, r.FormValue("body"))
		}
		if err == nil {
			http.Redirect(w, r, "/messages?with="+withText+"#latest", http.StatusSeeOther)
			return
		}
		if !errors.Is(err, database.ErrMessageEmpty) && !errors.Is(err, database.ErrMessageTooLong) && !errors.Is(err, database.ErrMessageRecipient) {
			ErrorHandler(w, "Unable to send the message", http.StatusInternalServerError)
			return
		}
		status = http.StatusUnprocessableEntity
		data["Error"], data["Draft"] = err.Error(), r.FormValue("body")
	}
	thread, err := database.Thread(db, v.ID, otherID, threadLength)
	if err != nil {
		ErrorHandler(w, "Unable to load the conversation", http.StatusInternalServerError)
		return
	}
	data["Other"], data["Thread"] = other, thread
	tmpl, err := parsePage("message_thread.html")
	if err != nil {
		ErrorHandler(w, "Template error", http.StatusInternalServerError)
		return
	}
	body, err := renderTemplateBytes(localized(w, tmpl), data)
	if err != nil {
		ErrorHandler(w, "Unable to render the page", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}
