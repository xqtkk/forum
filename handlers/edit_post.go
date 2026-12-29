package handlers

import (
	"forum/database"
	"net/http"
	"strconv"
	"time"
)

func EditPostHandler(w http.ResponseWriter, r *http.Request) {
	v, ok := signedInViewer(w, r)
	if !ok {
		return
	}
	if refuseBanned(w, v) {
		return
	}
	postIDStr := r.URL.Query().Get("id")
	if postIDStr == "" {
		ErrorHandler(w, "Post ID is required", http.StatusBadRequest)
		return
	}

	postID, err := strconv.Atoi(postIDStr)
	if err != nil {
		ErrorHandler(w, "Invalid post ID", http.StatusBadRequest)
		return
	}
	UserID := v.ID
	// A hidden button or user_id form field is not authorization.
	authDB, releaseAuth, authErr := requestDB(r)
	if authErr != nil {
		ErrorHandler(w, "Database error", 500)
		return
	}
	defer releaseAuth()
	var ownerID int
	if err := authDB.QueryRow("SELECT author_id FROM posts WHERE id=?", postID).Scan(&ownerID); err != nil {
		ErrorHandler(w, "Post not found", 404)
		return
	}
	// Only the author may edit a post. Moderators and administrators can
	// delete or report posts, but not change what someone else wrote.
	if ownerID != UserID {
		ErrorHandler(w, "You can edit only your own posts", 403)
		return
	}

	// Если метод GET, отображаем форму для создания поста
	if r.Method == http.MethodGet {
		// Получаем список категорий из базы данных
		db, release, err := requestDB(r)
		if err != nil {
			ErrorHandler(w, "Database connection error", http.StatusInternalServerError)
			return
		}
		defer release()
		// Получаем пост из базы данных
		post, err := database.GetPostByID(db, postID)
		if err != nil {
			ErrorHandler(w, "Post not found", http.StatusNotFound)
			return
		}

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
		data["UserId"] = UserID
		data["Category"] = categories
		data["Check"] = ""
		if post.Images, err = database.PostImages(db, postID); err != nil {
			ErrorHandler(w, "Unable to read images", http.StatusInternalServerError)
			return
		}
		data["Post"] = post
		data["MaxImages"] = maxPostImages
		renderPage(w, "edit_post.html", data)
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
			ErrorHandler(w, "Title and content are required", 422)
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
		if err := database.CheckWords(db, title, content); err != nil {
			ErrorHandler(w, err.Error(), 422)
			return
		}
		existing, err := database.PostImages(db, postID)
		if err != nil {
			ErrorHandler(w, "Unable to read images", http.StatusInternalServerError)
			return
		}
		var removeIDs []int
		keep := len(existing)
		for _, value := range r.Form["remove_image"] {
			id, convErr := strconv.Atoi(value)
			if convErr != nil {
				continue
			}
			for _, img := range existing {
				if img.ID == id {
					removeIDs = append(removeIDs, id)
					keep--
				}
			}
		}
		added, err := savePostImages(r, maxPostImages-keep)
		if err != nil {
			ErrorHandler(w, err.Error(), 422)
			return
		}
		var savePath string
		if err = db.QueryRow("SELECT COALESCE(image_path,'') FROM posts WHERE id=?", postID).Scan(&savePath); err != nil {
			removeImages(added)
			ErrorHandler(w, "Unable to read image", 500)
			return
		}

		// Keep the previous version when the text changes.
		var oldTitle, oldContent string
		if err = db.QueryRow("SELECT title,content FROM posts WHERE id=?", postID).Scan(&oldTitle, &oldContent); err == nil && (oldTitle != title || oldContent != content) {
			if err = database.SaveRevision(db, postID); err != nil {
				ErrorHandler(w, "Unable to keep the previous version", http.StatusInternalServerError)
				return
			}
		}
		createdAt := time.Now().UTC().Format("2006-01-02 15:04:05")
		err = database.EditPost(db, title, content, categoryIDs, createdAt, postID, savePath)
		if err != nil {
			removeImages(added)
			ErrorHandler(w, "Error saving post to database", http.StatusInternalServerError)
			return
		}
		removed, err := database.UpdatePostImages(db, postID, removeIDs, added)
		if err != nil {
			removeImages(added)
			ErrorHandler(w, "Unable to save the images", http.StatusInternalServerError)
			return
		}
		removeImages(removed)

		http.Redirect(w, r, "/post?id="+strconv.Itoa(postID), http.StatusFound)
		return
	}
	w.Header().Set("Allow", "GET, POST")
	ErrorHandler(w, "Method not allowed", http.StatusMethodNotAllowed)
}
