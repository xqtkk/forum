package handlers

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// highlightText escapes text and marks every search word in it, ignoring
// case. Words shorter than two letters are left alone.
func highlightText(text, query string) template.HTML {
	var terms []string
	for _, word := range strings.Fields(query) {
		if len([]rune(word)) >= 2 {
			terms = append(terms, regexp.QuoteMeta(word))
		}
	}
	if len(terms) == 0 {
		return template.HTML(template.HTMLEscapeString(text))
	}
	pattern, err := regexp.Compile("(?i)" + strings.Join(terms, "|"))
	if err != nil {
		return template.HTML(template.HTMLEscapeString(text))
	}
	var out strings.Builder
	last := 0
	for _, m := range pattern.FindAllStringIndex(text, -1) {
		out.WriteString(template.HTMLEscapeString(text[last:m[0]]))
		out.WriteString("<mark>")
		out.WriteString(template.HTMLEscapeString(text[m[0]:m[1]]))
		out.WriteString("</mark>")
		last = m[1]
	}
	out.WriteString(template.HTMLEscapeString(text[last:]))
	return template.HTML(out.String())
}

// PreviewHandler renders post or comment text the way it will be shown, so
// the preview and the published version never differ.
func PreviewHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		ErrorHandler(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if _, ok := signedInViewer(w, r); !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Text is too long to preview", http.StatusRequestEntityTooLarge)
		return
	}
	db, release, err := requestDB(r)
	if err != nil {
		http.Error(w, "Database error", http.StatusInternalServerError)
		return
	}
	defer release()
	content := strings.TrimSpace(r.FormValue("content"))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if content == "" {
		fmt.Fprint(w, `<p class="muted">Nothing to preview yet.</p>`)
		return
	}
	rendered, err := mentionHTML(db, content)
	if err != nil {
		http.Error(w, "Unable to render the preview", http.StatusInternalServerError)
		return
	}
	fmt.Fprint(w, rendered)
}

// streamLifetime ends each notification stream after a while; the browser
// reconnects on its own, which also picks up a new sign-in or sign-out.
var streamLifetime = 10 * time.Minute

// NotificationStreamHandler pushes the unread notification count to the page
// as server-sent events whenever it changes.
func NotificationStreamHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		ErrorHandler(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	cookie, err := r.Cookie("session_id")
	if err != nil {
		http.Error(w, "Sign in required", http.StatusUnauthorized)
		return
	}
	user, ok := lookupSessionRequest(r, cookie.Value)
	if !ok {
		http.Error(w, "Sign in required", http.StatusUnauthorized)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming is not supported", http.StatusInternalServerError)
		return
	}
	controller := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	ctx, cancel := context.WithTimeout(r.Context(), streamLifetime)
	defer cancel()
	fmt.Fprint(w, "retry: 5000\n\n")
	last := -1
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		// The server's write timeout is for ordinary pages; this response
		// stays open, so its deadline moves forward with every message.
		_ = controller.SetWriteDeadline(time.Now().Add(30 * time.Second))
		if _, ok := lookupSessionRequest(r, cookie.Value); !ok {
			fmt.Fprint(w, "event: signedout\ndata: {}\n\n")
			flusher.Flush()
			return
		}
		count, messages, err := unreadCounts(r, user.ID)
		if err == nil && count*100000+messages != last {
			fmt.Fprintf(w, "data: {\"count\":%d,\"messages\":%d}\n\n", count, messages)
			last = count*100000 + messages
		} else {
			fmt.Fprint(w, ": keep-alive\n\n")
		}
		flusher.Flush()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// unreadCounts returns the unread notifications and direct messages.
func unreadCounts(r *http.Request, userID int) (int, int, error) {
	db, release, err := requestDB(r)
	if err != nil {
		return 0, 0, err
	}
	defer release()
	var count, messages int
	err = db.QueryRow("SELECT (SELECT COUNT(*) FROM notifications WHERE user_id=? AND is_read=0),(SELECT COUNT(*) FROM messages WHERE recipient_id=? AND read_at IS NULL)", userID, userID).Scan(&count, &messages)
	return count, messages, err
}

// HealthHandler answers whether the server is up and can read its database,
// for Docker's health check and uptime monitors.
func HealthHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	db, release, err := requestDB(r)
	if err == nil {
		defer release()
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		var one int
		err = db.QueryRowContext(ctx, "SELECT 1").Scan(&one)
	}
	if err != nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprint(w, "ok\n")
}
