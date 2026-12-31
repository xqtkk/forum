package database

import (
	"database/sql"
	"strings"
	"time"
)

// Feed sort orders.
const (
	SortNew       = "new"
	SortTop       = "top"
	SortDiscussed = "discussed"
	SortRelevant  = "relevant" // best full-text match first; only while searching
)

// HotComments is how many comments in the last 24 hours make a post hot.
const HotComments = 10

// FeedQuery selects published posts for the feed.
type FeedQuery struct {
	CategoryID *int
	Search     string // matched against title and content, case-insensitively
	Sort       string // SortNew (default), SortTop or SortDiscussed
	ViewerID   int    // posts by members the viewer blocked are left out
	NewSince   string // posts newer than this (UTC) are marked new; "" marks none
	Limit      int    // 0 means no limit
	Offset     int
}

// match is the FTS5 query for the search, or "" when LIKE is used instead.
func (q FeedQuery) match() string {
	if !SearchIndexReady() {
		return ""
	}
	return ftsQuery(q.Search)
}

// NormalizeSort maps unknown values to SortNew.
func NormalizeSort(sort string) string {
	switch sort {
	case SortTop, SortDiscussed, SortRelevant:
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
	if q.ViewerID > 0 {
		conditions = append(conditions, "p.author_id NOT IN (SELECT blocked_id FROM user_blocks WHERE blocker_id=?)")
		args = append(args, q.ViewerID)
	}
	if q.CategoryID != nil {
		conditions = append(conditions, "(EXISTS(SELECT 1 FROM post_categories pc WHERE pc.post_id=p.id AND pc.category_id=?) OR (NOT EXISTS(SELECT 1 FROM post_categories pc WHERE pc.post_id=p.id) AND p.category_id=?))")
		args = append(args, *q.CategoryID, *q.CategoryID)
	}
	if search := strings.TrimSpace(q.Search); search != "" {
		// Words through the full-text index (any letter case, ranked), and
		// any other piece of text, such as "s_a" or "100%", through LIKE.
		pattern := likePattern(search)
		if match := q.match(); match != "" {
			conditions = append(conditions, `(p.id IN (SELECT rowid FROM posts_fts WHERE posts_fts MATCH ?) OR p.title LIKE ? ESCAPE '\' OR p.content LIKE ? ESCAPE '\')`)
			args = append(args, match, pattern, pattern)
		} else {
			conditions = append(conditions, `(p.title LIKE ? ESCAPE '\' OR p.content LIKE ? ESCAPE '\')`)
			args = append(args, pattern, pattern)
		}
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
		EXISTS(SELECT 1 FROM poll_options o WHERE o.post_id=p.id),
		p.solved_comment_id IS NOT NULL, p.views,
		COALESCE((SELECT COUNT(*) FROM comments cm JOIN post_visits pv ON pv.post_id=cm.post_id AND pv.user_id=?
			WHERE cm.post_id=p.id AND cm.user_id<>? AND cm.created_at>pv.seen_at),0),
		(?<>'' AND p.author_id<>? AND p.created_at>?),
		(SELECT COUNT(*) FROM comments cm WHERE cm.post_id=p.id AND cm.created_at>=?)>=?
		FROM posts p LEFT JOIN users u ON p.author_id=u.id` + where
	args = append([]interface{}{q.ViewerID, q.ViewerID, q.NewSince, q.ViewerID, q.NewSince, time.Now().UTC().Add(-24 * time.Hour).Format(sqlTime), HotComments}, args...)
	// Pinned discussions stay on top in every order.
	match := q.match()
	switch NormalizeSort(q.Sort) {
	case SortRelevant:
		if match == "" {
			query += " ORDER BY p.pinned DESC, p.created_at DESC, p.id DESC"
			break
		}
		// bm25 is lower for better matches; a title hit counts five times.
		// Posts found only as a piece of text come after the word matches.
		query += " ORDER BY COALESCE((SELECT bm25(posts_fts, 5.0, 1.0) FROM posts_fts WHERE posts_fts MATCH ? AND rowid=p.id), 1e9), p.created_at DESC, p.id DESC"
		args = append(args, match)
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
		if err = rows.Scan(&p.ID, &p.Title, &p.Content, &p.Category, &p.Author, &p.LikeCount, &p.DislikeCount, &p.AuthorID, &p.ImagePath, &p.AuthorAvatar, &p.CommentCount, &p.Edited, &p.Status, &p.CreatedAt, &p.AuthorRole, &p.Pinned, &p.Locked, &p.ThumbPath, &p.HasPoll, &p.Solved, &p.Views, &p.NewComments, &p.IsNew, &p.Hot); err != nil {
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

// CategoryCounts returns how many published posts each category has, as the
// feed of that category would show them to the viewer.
func CategoryCounts(db *sql.DB, viewerID int) (map[int]int, error) {
	rows, err := db.Query(`SELECT category_id, COUNT(*) FROM (
		SELECT pc.category_id, p.id, p.status, p.author_id FROM post_categories pc JOIN posts p ON p.id=pc.post_id
		UNION SELECT p.category_id, p.id, p.status, p.author_id FROM posts p WHERE NOT EXISTS(SELECT 1 FROM post_categories pc WHERE pc.post_id=p.id)
	) WHERE status='published' AND category_id IS NOT NULL AND author_id NOT IN (SELECT blocked_id FROM user_blocks WHERE blocker_id=?) GROUP BY category_id`, viewerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := map[int]int{}
	for rows.Next() {
		var id, n int
		if err = rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		counts[id] = n
	}
	return counts, rows.Err()
}

func GetPosts(db *sql.DB, categoryID *int) ([]Post, error) {
	return GetFeed(db, FeedQuery{CategoryID: categoryID})
}

func GetPostsPage(db *sql.DB, categoryID *int, page int) ([]Post, error) {
	return GetFeed(db, FeedQuery{CategoryID: categoryID, Limit: 20, Offset: (page - 1) * 20})
}
