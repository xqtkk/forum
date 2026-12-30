package database

import (
	"database/sql"
	"fmt"
	"log"

	"golang.org/x/crypto/bcrypt"
)

// hashPassword is a function that would hash the password before saving it
func hashPassword(password string) (string, error) {
	// For example, using bcrypt:
	hashedPassword, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", fmt.Errorf("error hashing password: %w", err)
	}
	return string(hashedPassword), nil
}

// CreateCategory создает новую категорию
func CreateCategory(db *sql.DB, name string) error {
	_, err := db.Exec(`INSERT INTO categories (name) VALUES (?)`, name)
	return err
}

// CreatePost creates a post and assigns its categories in the same transaction.
func CreatePost(db *sql.DB, title, content string, authorID int, categoryIDs []int, createdAt, imagePath string) error {
	_, err := CreatePostWithStatus(db, title, content, authorID, categoryIDs, createdAt, imagePath, StatusPublished)
	return err
}

// CreatePostWithStatus creates a post that is either published or waits for
// a moderator, and returns its ID. Mentions are notified once it is published.
func CreatePostWithStatus(db *sql.DB, title, content string, authorID int, categoryIDs []int, createdAt, imagePath, status string) (int, error) {
	if err := ValidatePost(title, content); err != nil {
		return 0, err
	}
	if status != StatusPublished && status != StatusPending && status != StatusScheduled {
		return 0, fmt.Errorf("invalid post status")
	}
	tx, err := db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var legacyCategoryID interface{}
	if len(categoryIDs) > 0 {
		legacyCategoryID = categoryIDs[0]
	}
	result, err := tx.Exec("INSERT INTO posts(title,content,author_id,category_id,created_at,image_path,status) VALUES(?,?,?,?,?,?,?)", title, content, authorID, legacyCategoryID, createdAt, imagePath, status)
	if err != nil {
		return 0, err
	}
	postID, err := result.LastInsertId()
	if err != nil {
		return 0, err
	}
	for _, categoryID := range categoryIDs {
		if _, err = tx.Exec("INSERT INTO post_categories(post_id,category_id) VALUES(?,?)", postID, categoryID); err != nil {
			return 0, err
		}
	}
	if _, err = tx.Exec("INSERT INTO activities(user_id,activity_type,post_id) VALUES(?,'create_post',?)", authorID, postID); err != nil {
		return 0, err
	}
	if status == StatusPublished {
		if err = notifyPostMentions(tx, content, int(postID), authorID, nil); err != nil {
			return 0, err
		}
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	return int(postID), nil
}

// CheckCategories makes sure a post has at least one category and that every
// chosen category exists.
func CheckCategories(db *sql.DB, ids []int) error {
	if len(ids) == 0 {
		return fmt.Errorf("choose at least one category")
	}
	for _, id := range ids {
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM categories WHERE id=?", id).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return fmt.Errorf("unknown category")
		}
	}
	return nil
}
func CreateUser(db *sql.DB, email, username, password, role string) error {
	// Validate the role before inserting
	validRoles := map[string]bool{
		"guest":     true,
		"user":      true,
		"moderator": true,
		"admin":     true,
	}

	if !validRoles[role] {
		return fmt.Errorf("invalid role: %s", role)
	}

	// Hash the password (consider using bcrypt or Argon2)
	hashedPassword, err := hashPassword(password)
	if err != nil {
		return fmt.Errorf("error hashing password: %w", err)
	}

	query := `INSERT INTO users (email, username, password, role) VALUES (?, ?, ?, ?);`

	// Prepare the query
	stmt, err := db.Prepare(query)
	if err != nil {
		return fmt.Errorf("error preparing statement: %w", err)
	}
	defer stmt.Close()

	// Execute the query
	_, err = stmt.Exec(email, username, hashedPassword, role)
	if err != nil {
		return fmt.Errorf("error creating user: %w", err)
	}

	return nil
}

func ReadNotification(db *sql.DB, ID int) {
	fmt.Println(ID)
	_, err := db.Exec("UPDATE notifications SET is_read = 1 WHERE id = ?", ID)
	if err != nil {
		log.Println(err)
	}
}
