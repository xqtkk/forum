package handlers

import (
	"errors"
	"forum/database"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// CreatePostHandler обрабатывает создание нового поста
func CreatePostHandler(w http.ResponseWriter, r *http.Request) {
	v, ok := signedInViewer(w, r)
	if !ok {
		return
	}
	// A suspended user sees why, instead of a form they cannot submit.
	if refuseBanned(w, v) {
		return
	}
	userID := v.ID
	if r.Method == http.MethodGet {
		db, release, err := requestDB(r)
		if err != nil {
			ErrorHandler(w, "Database connection error", http.StatusInternalServerError)
			return
		}
		defer release()
		categories, err := database.GetCategories(db)
		if err != nil {
			ErrorHandler(w, "Error fetching categories", http.StatusInternalServerError)
			return
		}
		data, err := pageData(db, v)
		if err != nil {
			ErrorHandler(w, "Unable to load the page", http.StatusInternalServerError)
			return
		}
		data["UserID"] = userID
		data["Category"] = categories
		renderPage(w, "create_post.html", data)
		return
	}

	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, maxPostBodySize)
		if err := r.ParseMultipartForm(2 << 20); err != nil {
			ErrorHandler(w, "Invalid form or image exceeds upload limit", 400)
			return
		}
		if r.MultipartForm != nil {
			defer r.MultipartForm.RemoveAll()
		}

		title := r.FormValue("title")
		content := r.FormValue("content")

		categoryIDs, err := parseCategoryIDs(r.Form)
		if err != nil {
			ErrorHandler(w, err.Error(), http.StatusBadRequest)
			return
		}

		if title == "" || content == "" {
			ErrorHandler(w, "Title and content are required", http.StatusUnprocessableEntity)
			return
		}

		// Открываем соединение с базой данных
		db, release, err := requestDB(r)
		if err != nil {
			ErrorHandler(w, "Database connection error", http.StatusInternalServerError)
			return
		}
		defer release()

		if err := database.ValidatePost(title, content); err != nil {
			ErrorHandler(w, err.Error(), 422)
			return
		}
		if err := database.CheckCategories(db, categoryIDs); err != nil {
			ErrorHandler(w, err.Error(), 422)
			return
		}
		if err := checkWriting(db, userID, "post", title, content, r.FormValue("poll")); err != nil {
			ErrorHandler(w, err.Error(), 422)
			return
		}
		pollOptions, err := database.ParsePollOptions(r.FormValue("poll"))
		if err != nil {
			ErrorHandler(w, err.Error(), 422)
			return
		}
		images, err := savePostImages(r, maxPostImages)
		if err != nil {
			ErrorHandler(w, err.Error(), 422)
			return
		}

		// Вставляем пост в базу данных
		createdAt := time.Now().UTC().Format("2006-01-02 15:04:05")
		status, err := database.NewPostStatus(db, userID)
		if err != nil {
			ErrorHandler(w, "Unable to check posting rules", http.StatusInternalServerError)
			return
		}
		publishAt, scheduled, err := parsePublishAt(r.FormValue("publish_at"), r.FormValue("tz_offset"), time.Now())
		if err != nil {
			removeImages(images)
			ErrorHandler(w, err.Error(), 422)
			return
		}
		// A post that needs a moderator waits for them, not for a time.
		if scheduled && status == database.StatusPublished {
			status = database.StatusScheduled
		} else {
			scheduled = false
		}
		postID, err := database.CreatePostWithStatus(db, title, content, userID, categoryIDs, createdAt, "", status)
		if err != nil {
			removeImages(images)
			ErrorHandler(w, "Error saving post to database", http.StatusInternalServerError)
			return
		}
		if _, err = database.UpdatePostImages(db, postID, nil, images); err != nil {
			removeImages(images)
			ErrorHandler(w, "Unable to save the images", http.StatusInternalServerError)
			return
		}
		if err = database.SetPollOptions(db, postID, pollOptions); err != nil {
			ErrorHandler(w, "Unable to save the poll", http.StatusInternalServerError)
			return
		}
		if scheduled {
			if err = database.SchedulePost(db, postID, publishAt); err != nil {
				ErrorHandler(w, "Unable to schedule the post", http.StatusInternalServerError)
				return
			}
			http.Redirect(w, r, "/post?id="+strconv.Itoa(postID), http.StatusFound)
			return
		}
		if status == database.StatusPublished {
			if err = database.NotifyNewPost(db, postID); err != nil {
				log.Printf("follow notifications: %v", err)
			}
		}

		// A queued post opens on its own page with the "awaiting approval" note.
		if status == database.StatusPending {
			http.Redirect(w, r, "/post?id="+strconv.Itoa(postID), http.StatusFound)
			return
		}
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	w.Header().Set("Allow", "GET, POST")
	ErrorHandler(w, "Method not allowed", http.StatusMethodNotAllowed)
}

// parsePublishAt reads the "publish later" field: the author's local time
// from a datetime-local input plus their offset from UTC in minutes (as
// JavaScript's getTimezoneOffset gives it). An empty field means now.
func parsePublishAt(local, offset string, now time.Time) (time.Time, bool, error) {
	local = strings.TrimSpace(local)
	if local == "" {
		return time.Time{}, false, nil
	}
	t, err := time.Parse("2006-01-02T15:04", local)
	if err != nil {
		return time.Time{}, false, errors.New("Choose a valid publishing time")
	}
	minutes, err := strconv.Atoi(strings.TrimSpace(offset))
	if err != nil || minutes < -14*60 || minutes > 14*60 {
		minutes = 0
	}
	at := t.Add(time.Duration(minutes) * time.Minute).UTC()
	switch {
	case at.Before(now.Add(time.Minute)):
		return time.Time{}, false, nil // in the past or right now: publish at once
	case at.After(now.AddDate(0, 0, 60)):
		return time.Time{}, false, errors.New("A post can be scheduled at most 60 days ahead")
	}
	return at, true, nil
}
