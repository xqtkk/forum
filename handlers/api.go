package handlers

import (
	"database/sql"
	"encoding/json"
	"errors"
	"forum/database"
	"forum/ratelimit"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The public API (/api/v1/…) answers JSON to scripts and apps. Every call
// carries a personal token made in Settings:
//
//	Authorization: Bearer frm_…
//
// A token can read, or read and write (posts and comments). The API never
// looks at the session cookie, so a web page in a browser cannot use it on
// someone's behalf (no CSRF), and browsers on other sites get no CORS
// permission to call it.

const (
	apiTokenPrefix  = "frm_"
	maxAPITokens    = 10
	apiPageSize     = 20
	apiRatePerToken = 120 // requests per minute, in bursts of at most 30
)

type apiCaller struct {
	viewer
	TokenID  int
	CanWrite bool
}

var apiLimits = struct {
	sync.Mutex
	m map[int]*ratelimit.Bucket
}{m: map[int]*ratelimit.Bucket{}}

func apiAllow(tokenID int) bool {
	apiLimits.Lock()
	defer apiLimits.Unlock()
	b, ok := apiLimits.m[tokenID]
	if !ok {
		if len(apiLimits.m) > 10000 {
			apiLimits.m = map[int]*ratelimit.Bucket{}
		}
		b = ratelimit.NewBucket(time.Minute/apiRatePerToken, 30)
		apiLimits.m[tokenID] = b
	}
	return b.Allow()
}

func apiJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func apiError(w http.ResponseWriter, status int, message string) {
	apiJSON(w, status, map[string]string{"error": message})
}

// apiAuth finds the caller from the bearer token.
func apiAuth(db *sql.DB, r *http.Request) (apiCaller, int, string) {
	raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	raw = strings.TrimSpace(raw)
	if !ok || !strings.HasPrefix(raw, apiTokenPrefix) {
		return apiCaller{}, http.StatusUnauthorized, "send a personal token: Authorization: Bearer frm_…"
	}
	var c apiCaller
	var username, lastUsed string
	err := db.QueryRow(`SELECT t.id,t.can_write,COALESCE(t.last_used,''),u.id,u.username,u.role,u.avatar_path,
		CASE WHEN u.banned_until>CURRENT_TIMESTAMP THEN u.banned_until ELSE '' END
		FROM api_tokens t JOIN users u ON u.id=t.user_id
		WHERE t.token_hash=? AND (t.expires_at IS NULL OR t.expires_at>CURRENT_TIMESTAMP) AND u.deleted_at IS NULL`, tokenHash(raw)).
		Scan(&c.TokenID, &c.CanWrite, &lastUsed, &c.ID, &username, &c.Role, &c.AvatarPath, &c.BannedUntil)
	if err != nil {
		return apiCaller{}, http.StatusUnauthorized, "this token is unknown, expired or revoked"
	}
	c.Name, c.LoggedIn = username, true
	if t, ok := parseUTC(lastUsed); !ok || time.Since(t) > time.Minute {
		_, _ = db.Exec("UPDATE api_tokens SET last_used=? WHERE id=?", time.Now().UTC().Format("2006-01-02 15:04:05"), c.TokenID)
	}
	return c, 0, ""
}

// APIHandler serves /api/v1/.
func APIHandler(w http.ResponseWriter, r *http.Request) {
	db, release, err := requestDB(r)
	if err != nil {
		apiError(w, http.StatusInternalServerError, "database unavailable")
		return
	}
	defer release()
	caller, status, message := apiAuth(db, r)
	if status != 0 {
		w.Header().Set("WWW-Authenticate", `Bearer realm="forum"`)
		apiError(w, status, message)
		return
	}
	if !apiAllow(caller.TokenID) {
		w.Header().Set("Retry-After", "5")
		apiError(w, http.StatusTooManyRequests, "too many requests; at most 120 a minute")
		return
	}
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1"), "/")
	parts := strings.Split(path, "/")
	write := r.Method == http.MethodPost
	if r.Method != http.MethodGet && r.Method != http.MethodHead && !write {
		w.Header().Set("Allow", "GET, POST")
		apiError(w, http.StatusMethodNotAllowed, "only GET and POST are used")
		return
	}
	if write {
		if !caller.CanWrite {
			apiError(w, http.StatusForbidden, "this token can only read")
			return
		}
		if caller.IsBanned() {
			apiError(w, http.StatusForbidden, "your account is suspended until "+caller.BannedUntil+" UTC")
			return
		}
	}
	switch {
	case path == "" && !write:
		apiJSON(w, 200, map[string]interface{}{"endpoints": []string{
			"GET /api/v1/me", "GET /api/v1/categories", "GET /api/v1/posts?page=&category=&sort=new|top|discussed&q=",
			"GET /api/v1/posts/{id}", "POST /api/v1/posts", "POST /api/v1/posts/{id}/comments",
			"GET /api/v1/notifications?unread=1", "GET /api/v1/users/{id}"}})
	case path == "me" && !write:
		apiMe(w, db, caller)
	case path == "categories" && !write:
		apiCategories(w, db)
	case path == "posts" && !write:
		apiPosts(w, r, db, caller)
	case path == "posts" && write:
		apiCreatePost(w, r, db, caller)
	case len(parts) == 2 && parts[0] == "posts" && !write:
		apiPost(w, db, caller, parts[1])
	case len(parts) == 3 && parts[0] == "posts" && parts[2] == "comments" && write:
		apiCreateComment(w, r, db, caller, parts[1])
	case path == "notifications" && !write:
		apiNotifications(w, r, db, caller)
	case len(parts) == 2 && parts[0] == "users" && !write:
		apiUser(w, db, parts[1])
	default:
		apiError(w, http.StatusNotFound, "no such endpoint; GET /api/v1/ lists them")
	}
}

type apiPostItem struct {
	ID         int       `json:"id"`
	Title      string    `json:"title"`
	Excerpt    string    `json:"excerpt,omitempty"`
	Content    string    `json:"content,omitempty"`
	Author     apiAuthor `json:"author"`
	Categories []string  `json:"categories"`
	CreatedAt  string    `json:"created_at"`
	Likes      int       `json:"likes"`
	Dislikes   int       `json:"dislikes"`
	Comments   int       `json:"comments"`
	Views      int       `json:"views"`
	Pinned     bool      `json:"pinned"`
	Locked     bool      `json:"locked"`
	Solved     bool      `json:"solved"`
	Status     string    `json:"status"`
	URL        string    `json:"url"`
}

type apiAuthor struct {
	ID       int    `json:"id"`
	Username string `json:"username"`
}

type apiComment struct {
	ID        int       `json:"id"`
	ParentID  int       `json:"parent_id,omitempty"`
	Author    apiAuthor `json:"author"`
	Content   string    `json:"content"`
	Sticker   string    `json:"sticker,omitempty"`
	CreatedAt string    `json:"created_at"`
	Likes     int       `json:"likes"`
	Dislikes  int       `json:"dislikes"`
	Edited    bool      `json:"edited"`
}

func splitCategories(s string) []string {
	out := []string{}
	for _, c := range strings.Split(s, ", ") {
		if c != "" {
			out = append(out, c)
		}
	}
	return out
}

func apiTime(s string) string {
	if t, ok := parseUTC(s); ok {
		return t.Format(time.RFC3339)
	}
	return s
}

func postItem(p database.Post) apiPostItem {
	return apiPostItem{ID: p.ID, Title: p.Title, Author: apiAuthor{p.AuthorID, p.Author}, Categories: splitCategories(p.Category),
		CreatedAt: apiTime(p.CreatedAt), Likes: p.LikeCount, Dislikes: p.DislikeCount, Comments: p.CommentCount, Views: p.Views,
		Pinned: p.Pinned, Locked: p.Locked, Solved: p.Solved || p.SolvedCommentID != 0, Status: p.Status, URL: baseURL() + "/post?id=" + strconv.Itoa(p.ID)}
}

func apiMe(w http.ResponseWriter, db *sql.DB, c apiCaller) {
	var created string
	_ = db.QueryRow("SELECT CAST(created_at AS TEXT) FROM users WHERE id=?", c.ID).Scan(&created)
	apiJSON(w, 200, map[string]interface{}{"id": c.ID, "username": c.Name, "role": c.Role, "joined": apiTime(created), "suspended_until": c.BannedUntil, "token_can_write": c.CanWrite})
}

func apiCategories(w http.ResponseWriter, db *sql.DB) {
	cats, err := database.GetCategories(db)
	if err != nil {
		apiError(w, 500, "unable to read categories")
		return
	}
	out := []map[string]interface{}{}
	for _, c := range cats {
		out = append(out, map[string]interface{}{"id": c.ID, "name": c.Name})
	}
	apiJSON(w, 200, out)
}

func apiPosts(w http.ResponseWriter, r *http.Request, db *sql.DB, c apiCaller) {
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	page = max(page, 1)
	q := database.FeedQuery{Search: r.URL.Query().Get("q"), Sort: r.URL.Query().Get("sort"), ViewerID: c.ID, Limit: apiPageSize, Offset: (page - 1) * apiPageSize}
	if cat, err := strconv.Atoi(r.URL.Query().Get("category")); err == nil && cat > 0 {
		q.CategoryID = &cat
	}
	posts, err := database.GetFeed(db, q)
	if err != nil {
		apiError(w, 500, "unable to read posts")
		return
	}
	total, _ := database.CountFeed(db, q)
	items := []apiPostItem{}
	for _, p := range posts {
		it := postItem(p)
		it.Excerpt = snippetText(plainText(p.Content), 200)
		items = append(items, it)
	}
	apiJSON(w, 200, map[string]interface{}{"page": page, "per_page": apiPageSize, "total": total, "posts": items})
}

func apiPost(w http.ResponseWriter, db *sql.DB, c apiCaller, idText string) {
	id, err := strconv.Atoi(idText)
	if err != nil {
		apiError(w, 404, "no such post")
		return
	}
	p, err := database.GetPostByID(db, id, c.ID)
	if err != nil || (p.Pending() && p.AuthorID != c.ID && !c.IsStaff()) {
		apiError(w, 404, "no such post")
		return
	}
	blocked, _ := database.BlockedIDs(db, c.ID)
	it := postItem(p)
	it.Content = p.Content
	comments := []apiComment{}
	var walk func([]database.Comment)
	walk = func(list []database.Comment) {
		for _, cm := range list {
			if !blocked[cm.UserID] {
				comments = append(comments, apiComment{ID: cm.ID, ParentID: cm.ParentID, Author: apiAuthor{cm.UserID, cm.Author}, Content: cm.Content, Sticker: cm.Sticker,
					CreatedAt: apiTime(cm.CreatedAt), Likes: cm.LikeCount, Dislikes: cm.DislikeCount, Edited: cm.Edited})
			}
			walk(cm.Replies)
		}
	}
	walk(p.Comments)
	it.Comments = len(comments)
	apiJSON(w, 200, map[string]interface{}{"post": it, "comments": comments})
}

// readAPIBody decodes a small JSON body.
func readAPIBody(w http.ResponseWriter, r *http.Request, v interface{}) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		apiError(w, http.StatusBadRequest, "send a JSON object: "+err.Error())
		return false
	}
	return true
}

func apiCreatePost(w http.ResponseWriter, r *http.Request, db *sql.DB, c apiCaller) {
	var in struct {
		Title      string `json:"title"`
		Content    string `json:"content"`
		Categories []int  `json:"categories"`
	}
	if !readAPIBody(w, r, &in) {
		return
	}
	if len(in.Categories) == 0 {
		apiError(w, 422, "choose at least one category (GET /api/v1/categories)")
		return
	}
	for _, check := range []func() error{
		func() error { return database.ValidatePost(in.Title, in.Content) },
		func() error { return database.CheckCategories(db, in.Categories) },
		func() error { return checkWriting(db, c.ID, "post", in.Title, in.Content) },
	} {
		if err := check(); err != nil {
			apiError(w, 422, err.Error())
			return
		}
	}
	status, err := database.NewPostStatus(db, c.ID)
	if err != nil {
		apiError(w, 500, "unable to check posting rules")
		return
	}
	id, err := database.CreatePostWithStatus(db, in.Title, in.Content, c.ID, in.Categories, time.Now().UTC().Format("2006-01-02 15:04:05"), "", status)
	if err != nil {
		apiError(w, 500, "unable to save the post")
		return
	}
	if status == database.StatusPublished {
		_ = database.NotifyNewPost(db, id)
	}
	apiJSON(w, http.StatusCreated, map[string]interface{}{"id": id, "status": status, "url": baseURL() + "/post?id=" + strconv.Itoa(id)})
}

func apiCreateComment(w http.ResponseWriter, r *http.Request, db *sql.DB, c apiCaller, idText string) {
	postID, err := strconv.Atoi(idText)
	if err != nil {
		apiError(w, 404, "no such post")
		return
	}
	var in struct {
		Content  string `json:"content"`
		ParentID int    `json:"parent_id"`
		Sticker  string `json:"sticker"`
	}
	if !readAPIBody(w, r, &in) {
		return
	}
	p, err := database.GetPostByID(db, postID, c.ID)
	if err != nil || p.Pending() {
		apiError(w, 404, "no such post")
		return
	}
	if p.Locked && !c.IsStaff() {
		apiError(w, 403, "this discussion is closed to new comments")
		return
	}
	if !database.ValidSticker(db, in.Sticker) {
		apiError(w, 422, "unknown sticker")
		return
	}
	if strings.TrimSpace(in.Content) == "" && in.Sticker == "" {
		apiError(w, 422, "content is required")
		return
	}
	if err = checkWriting(db, c.ID, "comment", in.Content); err != nil {
		apiError(w, 422, err.Error())
		return
	}
	if err = database.AddCommentWithSticker(db, postID, c.ID, max(in.ParentID, 0), in.Content, in.Sticker); err != nil {
		apiError(w, 422, err.Error())
		return
	}
	var id int
	_ = db.QueryRow("SELECT MAX(id) FROM comments WHERE post_id=? AND user_id=?", postID, c.ID).Scan(&id)
	apiJSON(w, http.StatusCreated, map[string]interface{}{"id": id, "url": baseURL() + "/post?id=" + strconv.Itoa(postID) + "&comment=" + strconv.Itoa(id) + "#comment-" + strconv.Itoa(id)})
}

func apiNotifications(w http.ResponseWriter, r *http.Request, db *sql.DB, c apiCaller) {
	query := `SELECT n.id,n.notification_type,COALESCE(n.post_id,0),COALESCE(n.comment_id,0),COALESCE(NULLIF(cm.content,''),n.comment_content,''),n.is_read,CAST(n.created_at AS TEXT)
		FROM notifications n LEFT JOIN comments cm ON cm.id=n.comment_id WHERE n.user_id=?`
	if r.URL.Query().Get("unread") == "1" {
		query += " AND n.is_read=0"
	}
	rows, err := db.Query(query+" ORDER BY n.id DESC LIMIT 100", c.ID)
	if err != nil {
		apiError(w, 500, "unable to read notifications")
		return
	}
	defer rows.Close()
	out := []map[string]interface{}{}
	for rows.Next() {
		var id, postID, commentID int
		var kind, text, created string
		var read bool
		if err = rows.Scan(&id, &kind, &postID, &commentID, &text, &read, &created); err != nil {
			apiError(w, 500, "unable to read notifications")
			return
		}
		out = append(out, map[string]interface{}{"id": id, "type": kind, "post_id": postID, "comment_id": commentID, "text": text, "read": read, "created_at": apiTime(created)})
	}
	apiJSON(w, 200, out)
}

func apiUser(w http.ResponseWriter, db *sql.DB, idText string) {
	id, err := strconv.Atoi(idText)
	if err != nil {
		apiError(w, 404, "no such user")
		return
	}
	p, err := database.GetProfile(db, id)
	if err != nil || p.Deleted {
		apiError(w, 404, "no such user")
		return
	}
	apiJSON(w, 200, map[string]interface{}{"id": p.ID, "username": p.Username, "role": p.Role, "bio": p.Bio, "joined": apiTime(p.Joined), "posts": p.PostCount, "comments": p.CommentCount})
}

// apiTokenInfo is one token as Settings lists it (never the token itself).
type apiTokenInfo struct {
	ID        int
	Name      string
	CanWrite  bool
	Created   string
	LastUsed  string
	ExpiresAt string
}

func listAPITokens(db *sql.DB, userID int) ([]apiTokenInfo, error) {
	rows, err := db.Query("SELECT id,name,can_write,created_at,COALESCE(last_used,''),COALESCE(expires_at,'') FROM api_tokens WHERE user_id=? ORDER BY id DESC", userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []apiTokenInfo
	for rows.Next() {
		var t apiTokenInfo
		if err = rows.Scan(&t.ID, &t.Name, &t.CanWrite, &t.Created, &t.LastUsed, &t.ExpiresAt); err != nil {
			return nil, err
		}
		list = append(list, t)
	}
	return list, rows.Err()
}

var errTooManyTokens = errors.New("You can have at most 10 tokens. Revoke one first.")

// APITokensHandler makes and revokes personal API tokens. A new token is
// shown once, on the page this answers with; only its hash is stored.
func APITokensHandler(w http.ResponseWriter, r *http.Request) {
	v, h, ok := settingsForm(w, r)
	if !ok {
		return
	}
	defer h.release()
	switch r.FormValue("action") {
	case "create":
		name := strings.TrimSpace(r.FormValue("name"))
		if n := len([]rune(name)); n < 1 || n > 40 {
			ErrorHandler(w, "Give the token a name of 1–40 characters", http.StatusUnprocessableEntity)
			return
		}
		var count int
		_ = h.QueryRow("SELECT COUNT(*) FROM api_tokens WHERE user_id=?", v.ID).Scan(&count)
		if count >= maxAPITokens {
			ErrorHandler(w, errTooManyTokens.Error(), http.StatusUnprocessableEntity)
			return
		}
		var expires interface{}
		if days, err := strconv.Atoi(r.FormValue("days")); err == nil && days > 0 && days <= 366 {
			expires = time.Now().UTC().AddDate(0, 0, days).Format("2006-01-02 15:04:05")
		}
		raw := apiTokenPrefix + randomToken()
		canWrite := r.FormValue("scope") == "write"
		if _, err := h.Exec("INSERT INTO api_tokens(user_id,name,token_hash,can_write,expires_at) VALUES(?,?,?,?,?)", v.ID, name, tokenHash(raw), canWrite, expires); err != nil {
			ErrorHandler(w, "Unable to create the token", http.StatusInternalServerError)
			return
		}
		data, err := pageData(h.DB, v)
		if err != nil {
			ErrorHandler(w, "Unable to load the page", http.StatusInternalServerError)
			return
		}
		data["Token"], data["TokenName"], data["CanWrite"], data["BaseURL"] = raw, name, canWrite, template.URL(baseURL())
		w.Header().Set("Cache-Control", "no-store")
		renderPage(w, "api_token.html", data)
		return
	case "revoke":
		id, _ := strconv.Atoi(r.FormValue("id"))
		if _, err := h.Exec("DELETE FROM api_tokens WHERE id=? AND user_id=?", id, v.ID); err != nil {
			ErrorHandler(w, "Unable to revoke the token", http.StatusInternalServerError)
			return
		}
	default:
		ErrorHandler(w, "Unknown action", http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/settings?notice=tokens#api", http.StatusSeeOther)
}
