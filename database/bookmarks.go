package database

import "database/sql"

// ToggleBookmark saves a published post for later, or removes it, and
// returns whether it is bookmarked now.
func ToggleBookmark(db *sql.DB, userID, postID int) (bool, error) {
	res, err := db.Exec("DELETE FROM bookmarks WHERE user_id=? AND post_id=?", userID, postID)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return false, nil
	}
	res, err = db.Exec("INSERT INTO bookmarks(user_id,post_id) SELECT ?,id FROM posts WHERE id=? AND status='published'", userID, postID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// BookmarkedPosts lists a user's saved posts, most recently saved first.
func BookmarkedPosts(db *sql.DB, userID int) ([]Post, error) {
	rows, err := db.Query(`SELECT p.id,p.title,p.content,
		COALESCE((SELECT group_concat(c.name, ', ') FROM post_categories pc JOIN categories c ON c.id=pc.category_id WHERE pc.post_id=p.id),''),
		COALESCE(u.username,'Unknown'),CAST(p.created_at AS TEXT)
		FROM bookmarks b JOIN posts p ON p.id=b.post_id LEFT JOIN users u ON u.id=p.author_id
		WHERE b.user_id=? AND p.status='published' ORDER BY b.created_at DESC, b.rowid DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var posts []Post
	for rows.Next() {
		var p Post
		if err = rows.Scan(&p.ID, &p.Title, &p.Content, &p.Category, &p.Author, &p.CreatedAt); err != nil {
			return nil, err
		}
		p.Bookmarked = true
		posts = append(posts, p)
	}
	return posts, rows.Err()
}
