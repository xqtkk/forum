package database

import (
	"database/sql"
	"errors"
	"fmt"
	"html/template"
	"log"
	"strings"
)

type Comment struct {
	ID           int
	PostID       int
	UserID       int
	Author       string
	AuthorAvatar string
	AuthorRole   string
	// AuthorReputation is the author's likes minus dislikes overall.
	AuthorReputation int
	Content          string
	CreatedAt        string
	LikeCount        int
	DislikeCount     int
	Reaction         string
	ParentID         int
	ReplyToID        int
	Edited           bool
	Replies          []Comment
	// Quote of the reply this one answers (set only for a reply to a reply).
	QuoteID     int
	QuoteAuthor string
	QuoteText   string
	// ContentHTML is Content with @mentions linked; filled in by the handler.
	ContentHTML template.HTML
	// Hidden is set when the viewer blocked the author.
	Hidden bool
	// New marks a comment written since the viewer last opened the post.
	New bool
	// Sticker is the sticker key ("" for none); StickerURL and StickerLabel
	// are filled in by the handler ("" URL: the sticker was removed).
	Sticker      string
	StickerURL   string
	StickerLabel string
}

type Post struct {
	ID           int
	Title        string
	Content      string
	AuthorID     int
	Author       string
	AuthorAvatar string
	AuthorRole   string
	Category     string
	CategoryIDs  []int
	LikeCount    int
	DislikeCount int
	ImagePath    string
	// SolvedCommentID is the comment the author marked as the answer.
	SolvedCommentID int
	// Views counts how often the post was opened (once an hour per reader).
	Views int
	// PublishAt is when a scheduled post goes out (UTC); empty otherwise.
	PublishAt string
	// NewComments counts comments since the viewer last opened the post;
	// IsNew marks a post published since the viewer's previous feed visit.
	NewComments int
	IsNew       bool
	// Hot marks a post with many comments in the last 24 hours.
	Hot          bool
	Solved       bool
	Reaction     string
	Comments     []Comment // Добавляем список комментариев
	CreatedAt    string
	CommentCount int
	Edited       bool
	Status       string // "published" or "pending" (awaiting moderator approval)
	Bookmarked   bool
	Pinned       bool
	Locked       bool
	Subscribed   bool
	// Reputation is the author's likes minus dislikes over all their posts
	// and comments.
	AuthorReputation int
	ThumbPath        string // small copy of the first image, for the feed
	Images           []PostImage
	Poll             *Poll
	Revisions        int
	HasPoll          bool
	// ContentHTML is Content with formatting and @mentions; set by the handler.
	ContentHTML template.HTML
}

// PostImage is one picture attached to a post.
type PostImage struct {
	ID        int
	Path      string
	ThumbPath string
}

// ReputationSQL computes a user's reputation from the users row aliased u.
const ReputationSQL = `(COALESCE((SELECT SUM(liked-disliked) FROM posts WHERE author_id=u.id AND status='published'),0)+COALESCE((SELECT SUM(liked-disliked) FROM comments WHERE user_id=u.id),0))`

// Pending reports whether the post still waits for a moderator.
// Pending covers every post that is not public yet: waiting for a
// moderator or for its publishing time.
func (p Post) Pending() bool { return p.Status == StatusPending || p.Status == StatusScheduled }

// Scheduled reports a post that publishes itself later.
func (p Post) Scheduled() bool { return p.Status == StatusScheduled }

func (p Post) HasCategory(id int) bool {
	for _, categoryID := range p.CategoryIDs {
		if categoryID == id {
			return true
		}
	}
	return false
}

type Category struct {
	ID   int
	Name string
}

func GetPostByID(db *sql.DB, postID int, viewerID ...int) (Post, error) {
	var post Post
	userID := 0
	if len(viewerID) > 0 {
		userID = viewerID[0]
	}
	// Получаем пост
	query := `
		SELECT 
			p.id, 
			p.title, 
			p.content, 
			u.username AS author, 
			COALESCE((SELECT group_concat(c.name, ', ') FROM post_categories pc JOIN categories c ON c.id=pc.category_id WHERE pc.post_id=p.id), (SELECT c.name FROM categories c WHERE c.id=p.category_id), '') AS category,
			p.liked AS like_count, 
			p.disliked AS dislike_count, 
			COALESCE(p.image_path, '') AS image,
			p.author_id,
			COALESCE((SELECT reaction_type FROM post_reactions WHERE post_id=p.id AND user_id=?), '') AS reaction,
			COALESCE(u.avatar_path, ''),
			p.status,
			p.updated_at IS NOT NULL,
			CAST(p.created_at AS TEXT),
			COALESCE(u.role, ''),
			EXISTS(SELECT 1 FROM bookmarks b WHERE b.post_id=p.id AND b.user_id=?),
			p.pinned, p.locked,
			EXISTS(SELECT 1 FROM subscriptions s WHERE s.kind='post' AND s.target_id=p.id AND s.user_id=?),
			` + ReputationSQL + `,
			(SELECT COUNT(*) FROM post_revisions r WHERE r.post_id=p.id),
			COALESCE(p.solved_comment_id,0), p.views, COALESCE(p.publish_at,'')
		FROM posts p
		LEFT JOIN users u ON p.author_id = u.id 
		WHERE p.id = ?`

	// Выполняем запрос
	row := db.QueryRow(query, userID, userID, userID, postID)

	// Проверяем ошибку при сканировании
	err := row.Scan(&post.ID, &post.Title, &post.Content, &post.Author, &post.Category, &post.LikeCount, &post.DislikeCount, &post.ImagePath, &post.AuthorID, &post.Reaction, &post.AuthorAvatar, &post.Status, &post.Edited, &post.CreatedAt, &post.AuthorRole, &post.Bookmarked, &post.Pinned, &post.Locked, &post.Subscribed, &post.AuthorReputation, &post.Revisions, &post.SolvedCommentID, &post.Views, &post.PublishAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return post, fmt.Errorf("post with ID %d not found", postID)
		}
		log.Printf("Error scanning row: %v", err)
		return post, err
	}
	categoryRows, err := db.Query(`SELECT category_id FROM post_categories WHERE post_id=? UNION SELECT category_id FROM posts WHERE id=? AND category_id IS NOT NULL AND NOT EXISTS(SELECT 1 FROM post_categories WHERE post_id=?)`, postID, postID, postID)
	if err != nil {
		return post, err
	}
	defer categoryRows.Close()
	for categoryRows.Next() {
		var categoryID int
		if err = categoryRows.Scan(&categoryID); err != nil {
			return post, err
		}
		post.CategoryIDs = append(post.CategoryIDs, categoryID)
	}
	if err = categoryRows.Err(); err != nil {
		return post, err
	}

	// Получаем комментарии для поста
	commentsQuery := `
		SELECT 
			c.id, 
			c.post_id, 
			c.user_id, 
			c.content, 
			CAST(c.created_at AS TEXT), 
			c.liked AS like_count, 
			c.disliked AS dislike_count, 
		 COALESCE((SELECT reaction_type FROM comment_reactions WHERE comment_id=c.id AND user_id=?), ''),
		 u.username AS author,
		 COALESCE(u.avatar_path, ''),
		 COALESCE(c.parent_id, 0),
		 COALESCE(c.reply_to_id, 0),
		 c.updated_at IS NOT NULL,
		 COALESCE(u.role, ''),
		 ` + ReputationSQL + `,
		 c.sticker
		FROM comments c
		LEFT JOIN users u ON c.user_id = u.id
		WHERE c.post_id = ?
		ORDER BY c.created_at, c.id`

	rows, err := db.Query(commentsQuery, userID, postID)
	if err != nil {
		log.Printf("error querying comments: %v", err)
		return post, err
	}
	defer rows.Close()

	// Заполняем список комментариев
	var all []Comment
	for rows.Next() {
		var comment Comment
		err := rows.Scan(&comment.ID, &comment.PostID, &comment.UserID, &comment.Content, &comment.CreatedAt, &comment.LikeCount, &comment.DislikeCount, &comment.Reaction, &comment.Author, &comment.AuthorAvatar, &comment.ParentID, &comment.ReplyToID, &comment.Edited, &comment.AuthorRole, &comment.AuthorReputation, &comment.Sticker)
		if err != nil {
			log.Printf("skipping comment due to error: %v", err) // Логируем ошибку, но не прерываем выполнение
			continue
		}
		all = append(all, comment)
	}
	post.Comments = threadComments(all)

	if err := rows.Err(); err != nil {
		log.Printf("Error iterating comments: %v", err)
		return post, err
	}

	return post, nil
}

func GetPostsByUserID(db *sql.DB, userID int) ([]Post, error) {
	var posts []Post
	query := `
		SELECT p.id, p.title, p.content, COALESCE((SELECT group_concat(c.name, ', ') FROM post_categories pc JOIN categories c ON c.id=pc.category_id WHERE pc.post_id=p.id),(SELECT c.name FROM categories c WHERE c.id=p.category_id),'') AS category, p.liked AS like_count, p.status, CAST(p.created_at AS TEXT)
        FROM posts p
        WHERE p.author_id = ?
        ORDER BY p.created_at DESC, p.id DESC`

	rows, err := db.Query(query, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var post Post
		err := rows.Scan(&post.ID, &post.Title, &post.Content, &post.Category, &post.LikeCount, &post.Status, &post.CreatedAt)
		if err != nil {
			return nil, err
		}
		posts = append(posts, post)
	}

	if err = rows.Err(); err != nil {
		return nil, err
	}

	return posts, nil
}

func GetLikedPostsByUserID(db *sql.DB, userID int) ([]Post, error) {
	var posts []Post

	query := `
		SELECT 
			p.id, p.title, p.content, COALESCE((SELECT group_concat(c.name, ', ') FROM post_categories pc JOIN categories c ON c.id=pc.category_id WHERE pc.post_id=p.id),(SELECT c.name FROM categories c WHERE c.id=p.category_id),'') AS category, 
			u.username AS author, CAST(p.created_at AS TEXT)
		FROM posts p
		LEFT JOIN users u ON p.author_id = u.id
		INNER JOIN post_reactions pr ON p.id = pr.post_id
		WHERE pr.user_id = ? AND pr.reaction_type = 'like' AND p.status = 'published'
		ORDER BY pr.rowid DESC
	`

	rows, err := db.Query(query, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var post Post
		err := rows.Scan(&post.ID, &post.Title, &post.Content, &post.Category, &post.Author, &post.CreatedAt)
		if err != nil {
			return nil, err
		}
		posts = append(posts, post)
	}

	if err = rows.Err(); err != nil {
		return nil, err
	}
	return posts, nil
}

func GetCategories(db *sql.DB) ([]Category, error) {
	rows, err := db.Query(`SELECT id, name FROM categories`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var categories []Category
	for rows.Next() {
		var category Category
		err := rows.Scan(&category.ID, &category.Name)
		if err != nil {
			return nil, err
		}
		categories = append(categories, category)
	}

	return categories, nil
}

func GetPostIDByCommentID(db *sql.DB, commentID int) (postID int, err error) {
	query := `
		SELECT 
			p.post_id
		FROM comments p
		WHERE p.id = ?`

	// Выполняем запрос
	row := db.QueryRow(query, commentID)

	// Проверяем ошибку при сканировании
	err = row.Scan(&postID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return postID, errors.New("post not found")
		}
		log.Printf("Error scanning row: %v", err)
		return postID, err
	}

	return
}

func GetUserIDByCommentID(db *sql.DB, commentID int) (userID int, err error) {
	query := `
	SELECT 
		c.user_id
	FROM comments c
	WHERE c.id = ?`

	// Выполняем запрос
	row := db.QueryRow(query, commentID)

	// Проверяем ошибку при сканировании
	err = row.Scan(&userID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return userID, errors.New("post not found")
		}
		log.Printf("Error scanning row: %v", err)
		return userID, err
	}

	return
}

func firstLetter(name string) string {
	for _, r := range name {
		return strings.ToUpper(string(r))
	}
	return "?"
}

// AuthorInitial is shown when the author has no avatar.
func (p Post) AuthorInitial() string { return firstLetter(p.Author) }

// AuthorInitial is shown when the author has no avatar.
func (c Comment) AuthorInitial() string { return firstLetter(c.Author) }

// threadComments puts replies under their top-level comment, keeping order.
func threadComments(all []Comment) []Comment {
	byID := map[int]Comment{}
	for _, c := range all {
		byID[c.ID] = c
	}
	for i, c := range all {
		// Quote only when answering another reply; a direct reply sits under its comment anyway.
		if c.ReplyToID != 0 && c.ReplyToID != c.ParentID {
			if q, ok := byID[c.ReplyToID]; ok {
				all[i].QuoteID, all[i].QuoteAuthor, all[i].QuoteText = q.ID, q.Author, snippet(q.Content, 160)
			}
		}
	}
	index := map[int]int{}
	var roots []Comment
	for _, c := range all {
		if c.ParentID == 0 {
			index[c.ID] = len(roots)
			roots = append(roots, c)
		}
	}
	for _, c := range all {
		if c.ParentID == 0 {
			continue
		}
		if i, ok := index[c.ParentID]; ok {
			roots[i].Replies = append(roots[i].Replies, c)
		}
	}
	return roots
}

func snippet(text string, max int) string {
	text = strings.Join(strings.Fields(text), " ")
	r := []rune(text)
	if len(r) <= max {
		return text
	}
	return strings.TrimSpace(string(r[:max])) + "…"
}
