package handlers

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"forum/database"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
)

// PostHandler обрабатывает отображение конкретного поста
func PostHandler(w http.ResponseWriter, r *http.Request) {
	v := currentViewer(r)
	loggedIn, UserID, Moders := v.LoggedIn, v.ID, v.IsStaff()

	// Получаем ID поста из параметров URL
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

	// Открываем соединение с базой данных
	db, release, err := requestDB(r)
	if err != nil {
		ErrorHandler(w, "Database connection error", http.StatusInternalServerError)
		return
	}
	defer release()

	// Получаем пост из базы данных
	post, err := database.GetPostByID(db, postID, UserID)
	if err != nil {
		ErrorHandler(w, "Post not found", http.StatusNotFound)
		return
	}

	// Проверяем, является ли текущий пользователь автором поста
	creator := post.AuthorID == UserID

	// A post waiting for approval is visible only to its author and to staff,
	// and nobody can react to it or comment on it yet.
	if post.Pending() {
		if !creator && !Moders {
			ErrorHandler(w, "Post not found", http.StatusNotFound)
			return
		}
		if r.Method == http.MethodPost && r.URL.Query().Get("action") != "delete" {
			ErrorHandler(w, "This post is waiting for moderator approval", http.StatusForbidden)
			return
		}
	}

	// Получаем комментарии для поста
	comments := post.Comments
	if err := linkMentions(db, comments); err != nil {
		ErrorHandler(w, "Unable to load comments", http.StatusInternalServerError)
		return
	}
	blocked, err := database.BlockedIDs(db, UserID)
	if err != nil {
		ErrorHandler(w, "Unable to load comments", http.StatusInternalServerError)
		return
	}
	hideBlocked(comments, blocked)
	stickers, err := database.StickerIndex(db)
	if err != nil {
		ErrorHandler(w, "Unable to load comments", http.StatusInternalServerError)
		return
	}
	fillStickers(comments, stickers)
	post.ContentHTML, err = mentionHTML(db, post.Content)
	if err != nil {
		ErrorHandler(w, "Unable to load post", http.StatusInternalServerError)
		return
	}

	if r.Method == http.MethodPost && !loggedIn {
		ErrorHandler(w, "Sign in to perform this action", 401)
		return
	}
	if r.Method == http.MethodPost && r.URL.Query().Get("action") != "delete" && refuseBanned(w, v) {
		return
	}
	if r.Method == http.MethodPost && r.URL.Query().Get("action") == "delete" && !creator && !Moders {
		ErrorHandler(w, "You cannot delete this post", 403)
		return
	}
	// Обрабатываем POST-запрос для добавления комментария
	if r.Method == http.MethodPost && loggedIn {

		if err := handlePostActions(w, r, db, postID, UserID, Moders); err != nil {
			return
		}

		if isReactionRequest(r) {
			state, err := database.ReactionState(db, "post", postID, UserID)
			if err != nil {
				ErrorHandler(w, "Unable to read reaction", 500)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(state)
			return
		}
		// Deleted posts redirect to the feed, other actions return to the post.
		target := "/post?id=" + strconv.Itoa(postID)
		if r.URL.Query().Get("action") == "delete" {
			target = "/"
		}
		if parent, _ := strconv.Atoi(r.URL.Query().Get("parent")); parent > 0 && r.URL.Query().Get("action") == "comment" {
			target += "#comment-" + strconv.Itoa(parent)
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}
	// Views and "new since your last visit".
	if !post.Pending() {
		countView := false
		if loggedIn {
			prev, counts, err := database.RecordVisit(db, UserID, postID)
			if err != nil {
				ErrorHandler(w, "Unable to load post", http.StatusInternalServerError)
				return
			}
			markNew(comments, prev, UserID)
			countView = counts
		} else {
			countView = firstViewThisHour(ClientIP(r), postID)
		}
		if countView {
			_ = database.AddView(db, postID)
			post.Views++
		}
	}
	data, err := pageData(db, v)
	if err != nil {
		ErrorHandler(w, "Unable to load the page", http.StatusInternalServerError)
		return
	}
	commentSort := sortComments(comments, r.URL.Query().Get("csort"))
	shown := commentsToShow(comments, r)
	data["Creator"] = creator
	if post.Images, err = database.PostImages(db, postID); err != nil {
		ErrorHandler(w, "Unable to load the images", http.StatusInternalServerError)
		return
	}
	if post.Poll, err = database.GetPoll(db, postID, UserID); err != nil {
		ErrorHandler(w, "Unable to load the poll", http.StatusInternalServerError)
		return
	}
	data["Post"] = post
	data["Comments"] = comments[:shown]
	data["CommentTotal"] = countComments(comments)
	if more := len(comments) - shown; more > 0 {
		data["MoreComments"] = more
		data["MoreCommentsURL"] = fmt.Sprintf("/post?id=%d&csort=%s&comments=%d#more-comments", postID, commentSort, shown+commentPage)
	}
	data["SessionUserID"] = UserID
	data["ReportReasons"] = database.ReportReasons
	data["CommentSort"] = commentSort
	data["BaseURL"] = baseURL()
	if v.LoggedIn {
		if data["StickerPacks"], err = database.StickerPacks(db); err != nil {
			ErrorHandler(w, "Unable to load stickers", http.StatusInternalServerError)
			return
		}
	}
	excerpt := []rune(strings.Join(strings.Fields(plainText(post.Content)), " "))
	if len(excerpt) > 200 {
		excerpt = append(excerpt[:197], '…')
	}
	data["Excerpt"] = string(excerpt)
	renderPage(w, "post.html", data)
}

// Обрабатываем лайки, дизлайки и удаление
func handlePostActions(w http.ResponseWriter, r *http.Request, db *sql.DB, postID int, userID int, moders bool) error {
	action := r.URL.Query().Get("action")
	switch action {
	case "like":
		if err := database.ToggleLike(db, postID, userID); err != nil {
			ErrorHandler(w, "Error processing like", http.StatusInternalServerError)
			return err
		}
	case "dislike":
		if err := database.ToggleDislike(db, postID, userID); err != nil {
			ErrorHandler(w, "Error processing dislike", http.StatusInternalServerError)
			return err
		}
	case "delete":
		var author int
		_ = db.QueryRow("SELECT author_id FROM posts WHERE id=?", postID).Scan(&author)
		title := database.PostTitle(db, postID)
		if err := database.DeletePost(db, postID); err != nil {
			ErrorHandler(w, "Error deleting post", http.StatusInternalServerError)
			return err
		}
		if author != userID {
			database.Audit(db, userID, database.AuditPostDeleted, "post", postID, title)
		}

	case "pin", "unpin", "lock", "unlock":
		if !moders {
			ErrorHandler(w, "Only moderators and the administrator can do this", http.StatusForbidden)
			return errors.New("forbidden")
		}
		var err error
		if action == "pin" || action == "unpin" {
			err = database.SetPinned(db, postID, action == "pin")
		} else {
			err = database.SetLocked(db, postID, action == "lock")
		}
		if err != nil {
			ErrorHandler(w, "Unable to update the post", http.StatusInternalServerError)
			return err
		}
		database.Audit(db, userID, map[string]string{"pin": database.AuditPostPinned, "unpin": database.AuditPostUnpinned, "lock": database.AuditPostLocked, "unlock": database.AuditPostUnlocked}[action], "post", postID, database.PostTitle(db, postID))
	case "answer", "unanswer":
		var author int
		if err := db.QueryRow("SELECT author_id FROM posts WHERE id=?", postID).Scan(&author); err != nil || (author != userID && !moders) {
			ErrorHandler(w, "Only the author of the question can choose the answer", http.StatusForbidden)
			return errors.New("forbidden")
		}
		commentID := 0
		if action == "answer" {
			commentID, _ = strconv.Atoi(r.FormValue("comment"))
		}
		if err := database.SetAnswer(db, postID, commentID); err != nil {
			ErrorHandler(w, err.Error(), http.StatusUnprocessableEntity)
			return err
		}
	case "follow":
		if _, err := database.ToggleSubscription(db, userID, "post", postID); err != nil {
			ErrorHandler(w, err.Error(), http.StatusUnprocessableEntity)
			return err
		}
	case "vote":
		if database.PostLocked(db, postID) {
			ErrorHandler(w, "This discussion is closed", http.StatusForbidden)
			return errors.New("locked")
		}
		option, _ := strconv.Atoi(r.FormValue("option"))
		if err := database.Vote(db, postID, userID, option); err != nil {
			ErrorHandler(w, err.Error(), http.StatusUnprocessableEntity)
			return err
		}
	case "comment":
		if !moders && database.PostLocked(db, postID) {
			ErrorHandler(w, "This discussion is closed to new comments", http.StatusForbidden)
			return errors.New("locked")
		}
		commentText := r.FormValue("content")
		sticker := r.FormValue("sticker")
		if !database.ValidSticker(db, sticker) {
			ErrorHandler(w, "That sticker is no longer available", http.StatusUnprocessableEntity)
			return errors.New("unknown sticker")
		}
		if strings.TrimSpace(commentText) == "" && sticker == "" {
			ErrorHandler(w, "Comment text is required", http.StatusBadRequest)
			return errors.New("invalid action or content")
		}
		if err := checkWriting(db, userID, "comment", commentText); err != nil {
			ErrorHandler(w, err.Error(), http.StatusUnprocessableEntity)
			return err
		}
		parent, _ := strconv.Atoi(r.URL.Query().Get("parent"))
		if parent < 0 {
			parent = 0
		}
		_, err := database.AddCommentWithSticker(db, postID, userID, parent, commentText, sticker)
		if err != nil {
			ErrorHandler(w, "Unable to add comment: "+err.Error(), http.StatusUnprocessableEntity)
			return err
		}
	case "bookmark":
		if _, err := database.ToggleBookmark(db, userID, postID); err != nil {
			ErrorHandler(w, "Unable to update bookmark", http.StatusInternalServerError)
			return err
		}
	case "report":
		// Reports go from moderators to administrators, so only moderators report.
		if role, err := GetUserRole(db, userID); err != nil || role != "moderator" {
			ErrorHandler(w, "Only moderators can report posts", http.StatusForbidden)
			return errors.New("forbidden")
		}
		if err := database.ReportPost(db, postID, userID, r.FormValue("reason")); err != nil {
			ErrorHandler(w, err.Error(), http.StatusUnprocessableEntity)
			log.Println("Error updating report:", err)
			return err
		}
	default:
		ErrorHandler(w, "Invalid action", http.StatusBadRequest)
		return errors.New("invalid action or content")
	}

	return nil
}

func CommentHandler(w http.ResponseWriter, r *http.Request) {
	v := currentViewer(r)
	loggedIn, UserID := v.LoggedIn, v.ID

	// Получаем ID поста из параметров URL
	commentIDstr := r.URL.Query().Get("id")
	if commentIDstr == "" {
		ErrorHandler(w, "Post ID is required", http.StatusBadRequest)
		return
	}

	commentID, err := strconv.Atoi(commentIDstr)
	if err != nil {
		ErrorHandler(w, "Invalid post ID", http.StatusBadRequest)
		return
	}

	// Открываем соединение с базой данных
	db, release, err := requestDB(r)
	if err != nil {
		ErrorHandler(w, "Database connection error", http.StatusInternalServerError)
		return
	}
	defer release()
	postID, err := database.GetPostIDByCommentID(db, commentID)
	if err != nil {
		ErrorHandler(w, "Comment not found", 404)
		return
	}
	if r.Method != http.MethodPost {
		ErrorHandler(w, "Method not allowed", 405)
		return
	}
	if !loggedIn {
		ErrorHandler(w, "Sign in to perform this action", 401)
		return
	}
	action := r.URL.Query().Get("action")
	if action != "delete" && refuseBanned(w, v) {
		return
	}
	if action == "delete" || action == "update" {
		var owner int
		if err := db.QueryRow("SELECT user_id FROM comments WHERE id=?", commentID).Scan(&owner); err != nil {
			ErrorHandler(w, "Comment not found", 404)
			return
		}
		role := v.Role
		// Authors edit and delete their own comments. Of the staff roles only
		// administrators delete other people's comments; moderators handle posts.
		if owner != UserID && (action == "update" || role != "admin") {
			ErrorHandler(w, "You cannot change this comment", 403)
			return
		}
	}
	if r.Method == http.MethodPost && loggedIn {

		if err := handleCommentActions(w, r, db, commentID, UserID); err != nil {
			return
		}

		// Перенаправляем на страницу поста с добавленным комментарием
		if isReactionRequest(r) {
			state, err := database.ReactionState(db, "comment", commentID, UserID)
			if err != nil {
				ErrorHandler(w, "Unable to read reaction", 500)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(state)
			return
		}
		http.Redirect(w, r, "/post?id="+strconv.Itoa(postID)+"#comment-"+strconv.Itoa(commentID), http.StatusSeeOther)
		return
	}
}

func isReactionRequest(r *http.Request) bool {
	action := r.URL.Query().Get("action")
	return (action == "like" || action == "dislike") && r.Header.Get("Accept") == "application/json"
}

// commentPage is how many comment threads a post page shows at a time.
const commentPage = 20

// commentsToShow decides how many top-level threads to render: one page by
// default, more after "Show more", and always enough to include the comment
// a notification links to (?comment=ID).
func commentsToShow(threads []database.Comment, r *http.Request) int {
	shown := commentPage
	if n, err := strconv.Atoi(r.URL.Query().Get("comments")); err == nil && n > shown {
		shown = n
	}
	if target, err := strconv.Atoi(r.URL.Query().Get("comment")); err == nil && target > 0 {
		for i, c := range threads {
			found := c.ID == target
			for _, reply := range c.Replies {
				found = found || reply.ID == target
			}
			if found && i+1 > shown {
				shown = i + 1
			}
		}
	}
	if shown > len(threads) {
		shown = len(threads)
	}
	return shown
}

// sortComments orders the threads (replies stay in time order under their
// comment) and returns the order used: old, new or top.
func sortComments(threads []database.Comment, order string) string {
	switch order {
	case "new":
		sort.SliceStable(threads, func(i, j int) bool { return threads[i].ID > threads[j].ID })
	case "top":
		sort.SliceStable(threads, func(i, j int) bool {
			return threads[i].LikeCount-threads[i].DislikeCount > threads[j].LikeCount-threads[j].DislikeCount
		})
	default:
		order = "old"
	}
	return order
}

// markNew flags comments written by others since the viewer's last visit.
func markNew(threads []database.Comment, since string, viewerID int) {
	if since == "" {
		return
	}
	for i := range threads {
		threads[i].New = threads[i].UserID != viewerID && threads[i].CreatedAt > since
		markNew(threads[i].Replies, since, viewerID)
	}
}

// hideBlocked folds away comments by members the viewer blocked; the
// replies under them stay readable.
func hideBlocked(threads []database.Comment, blocked map[int]bool) {
	for i := range threads {
		threads[i].Hidden = blocked[threads[i].UserID]
		hideBlocked(threads[i].Replies, blocked)
	}
}

func countComments(threads []database.Comment) int {
	n := len(threads)
	for _, c := range threads {
		n += len(c.Replies)
	}
	return n
}

// fillStickers sets each comment's sticker picture and label.
func fillStickers(comments []database.Comment, index map[string]database.Sticker) {
	for i := range comments {
		c := &comments[i]
		if c.Sticker != "" {
			if s, ok := index[c.Sticker]; ok {
				c.StickerURL, c.StickerLabel = s.URL, s.Label
			}
		}
		fillStickers(c.Replies, index)
	}
}
