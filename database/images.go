package database

import (
	"database/sql"
	"strings"
)

// MaxPostImages is how many images one post can hold.
const MaxPostImages = 4

// Thumb returns the thumbnail, or the image itself when it is small.
func (i PostImage) Thumb() string {
	if i.ThumbPath != "" {
		return i.ThumbPath
	}
	return i.Path
}

// PostImages lists a post's images in order.
func PostImages(db *sql.DB, postID int) ([]PostImage, error) {
	rows, err := db.Query("SELECT id,path,thumb_path FROM post_images WHERE post_id=? ORDER BY position,id", postID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []PostImage
	for rows.Next() {
		var i PostImage
		if err = rows.Scan(&i.ID, &i.Path, &i.ThumbPath); err != nil {
			return nil, err
		}
		list = append(list, i)
	}
	return list, rows.Err()
}

// UpdatePostImages removes the images with the given IDs, appends new ones
// and keeps posts.image_path (the first image, used for link previews and
// older pages) in step. It returns the removed images so their files can
// be deleted.
func UpdatePostImages(db *sql.DB, postID int, removeIDs []int, add []PostImage) ([]PostImage, error) {
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var removed []PostImage
	for _, id := range removeIDs {
		var img PostImage
		err := tx.QueryRow("SELECT id,path,thumb_path FROM post_images WHERE id=? AND post_id=?", id, postID).Scan(&img.ID, &img.Path, &img.ThumbPath)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return nil, err
		}
		if _, err = tx.Exec("DELETE FROM post_images WHERE id=?", id); err != nil {
			return nil, err
		}
		removed = append(removed, img)
	}
	var position int
	if err = tx.QueryRow("SELECT COALESCE(MAX(position)+1,0) FROM post_images WHERE post_id=?", postID).Scan(&position); err != nil {
		return nil, err
	}
	for _, img := range add {
		if _, err = tx.Exec("INSERT INTO post_images(post_id,path,thumb_path,position) VALUES(?,?,?,?)", postID, img.Path, img.ThumbPath, position); err != nil {
			return nil, err
		}
		position++
	}
	var count int
	if err = tx.QueryRow("SELECT COUNT(*) FROM post_images WHERE post_id=?", postID).Scan(&count); err != nil {
		return nil, err
	}
	if count > MaxPostImages {
		return nil, ErrTooManyImages
	}
	if _, err = tx.Exec("UPDATE posts SET image_path=COALESCE((SELECT path FROM post_images WHERE post_id=?1 ORDER BY position,id LIMIT 1),'') WHERE id=?1", postID); err != nil {
		return nil, err
	}
	return removed, tx.Commit()
}

// ErrTooManyImages is returned when a post would hold too many images.
var ErrTooManyImages = postError("a post can have at most 4 images")

type postError string

func (e postError) Error() string { return strings.ToUpper(string(e[:1])) + string(e[1:]) }
