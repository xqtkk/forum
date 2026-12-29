package database

import (
	"database/sql"
	"strings"
)

// Feed sort orders.
const (
	SortNew       = "new"
	SortTop       = "top"
	SortDiscussed = "discussed"
)

// FeedQuery selects published posts for the feed.
type FeedQuery struct {
	CategoryID *int
	Search     string // matched against title and content, case-insensitively
	Sort       string // SortNew (default), SortTop or SortDiscussed
	Limit      int    // 0 means no limit
	Offset     int
}

// NormalizeSort maps unknown values to SortNew.
func NormalizeSort(sort string) string {
	switch sort {
	case SortTop, SortDiscussed:
		return sort
	}
	return SortNew
}

// likePattern escapes % and _ so the search text is matched literally.
func likePattern(text string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(text) + "%"
}

func (q FeedQuery) where() (string, []interface{}) {
	conditions := []string{"p.status='published'"}
	var args []interface{}
	if q.CategoryID != nil {
		conditions = append(conditions, "(EXISTS(SELECT 1 FROM post_categories pc WHERE pc.post_id=p.id AND pc.category_id=?) OR (NOT EXISTS(SELECT 1 FROM post_categories pc WHERE pc.post_id=p.id) AND p.category_id=?))")
		args = append(args, *q.CategoryID, *q.CategoryID)
	}
	if search := strings.TrimSpace(q.Search); search != "" {
		conditions = append(conditions, `(p.title LIKE ? ESCAPE '\' OR p.content LIKE ? ESCAPE '\')`)
		pattern := likePattern(search)
		args = append(args, pattern, pattern)
	}
	return " WHERE " + strings.Join(conditions, " AND "), args
}

// GetFeed returns one page of the feed.
func GetFeed(db *sql.DB, q FeedQuery) ([]Post, error) {
	where, args := q.where()
	query := `SELECT p.id,p.title,p.content,
		COALESCE((SELECT group_concat(c.name, ', ') FROM post_categories pc JOIN categories c ON c.id=pc.category_id WHERE pc.post_id=p.id),(SELECT c.name FROM categories c WHERE c.id=p.category_id),''),
		COALESCE(u.username,'Unknown'),p.liked,p.disliked,p.author_id,COALESCE(p.image_path,''),COALESCE(u.avatar_path,''),
		(SELECT COUNT(*) FROM comments cm WHERE cm.post_id=p.id),
		p.updated_at IS NOT NULL, p.status, CAST(p.created_at AS TEXT), COALESCE(u.role,''),
		p.pinned, p.locked, COALESCE((SELECT CASE WHEN thumb_path<>'' THEN thumb_path ELSE path END FROM post_images i WHERE i.post_id=p.id ORDER BY position LIMIT 1),''),
		EXISTS(SELECT 1 FROM poll_options o WHERE o.post_id=p.id)
		FROM posts p LEFT JOIN users u ON p.author_id=u.id` + where
	// Pinned discussions stay on top in every order.
	switch NormalizeSort(q.Sort) {
	case SortTop:
		query += " ORDER BY p.pinned DESC, (p.liked-p.disliked) DESC, p.liked DESC, p.created_at DESC, p.id DESC"
	case SortDiscussed:
		query += " ORDER BY p.pinned DESC, (SELECT COUNT(*) FROM comments cm WHERE cm.post_id=p.id) DESC, p.created_at DESC, p.id DESC"
	default:
		query += " ORDER BY p.pinned DESC, p.created_at DESC, p.id DESC"
	}
	if q.Limit > 0 {
		query += " LIMIT ? OFFSET ?"
		args = append(args, q.Limit, q.Offset)
	}
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var posts []Post
	for rows.Next() {
		var p Post
		if err = rows.Scan(&p.ID, &p.Title, &p.Content, &p.Category, &p.Author, &p.LikeCount, &p.DislikeCount, &p.AuthorID, &p.ImagePath, &p.AuthorAvatar, &p.CommentCount, &p.Edited, &p.Status, &p.CreatedAt, &p.AuthorRole, &p.Pinned, &p.Locked, &p.ThumbPath, &p.HasPoll); err != nil {
			return nil, err
		}
		posts = append(posts, p)
	}
	return posts, rows.Err()
}

// CountFeed counts the posts GetFeed would return without a limit.
func CountFeed(db *sql.DB, q FeedQuery) (int, error) {
	where, args := q.where()
	var n int
	err := db.QueryRow("SELECT COUNT(*) FROM posts p"+where, args...).Scan(&n)
	return n, err
}

func GetPosts(db *sql.DB, categoryID *int) ([]Post, error) {
	return GetFeed(db, FeedQuery{CategoryID: categoryID})
}

func GetPostsPage(db *sql.DB, categoryID *int, page int) ([]Post, error) {
	return GetFeed(db, FeedQuery{CategoryID: categoryID, Limit: 20, Offset: (page - 1) * 20})
}
