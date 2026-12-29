package database

import (
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// EnsureDevAdmin is used only in development mode: when the database has no
// administrator yet, it creates one with a random password and writes the
// credentials to credentialsPath (a private local file, never served).
// It returns true when an account was created.
func EnsureDevAdmin(db *sql.DB, credentialsPath string) (bool, error) {
	var admins int
	if err := db.QueryRow("SELECT COUNT(*) FROM users WHERE role='admin'").Scan(&admins); err != nil {
		return false, err
	}
	if admins > 0 {
		return false, nil
	}
	name, email := "forum_admin", "admin@forum.local"
	for suffix := 1; ; suffix++ {
		var taken int
		if err := db.QueryRow("SELECT COUNT(*) FROM users WHERE lower(username)=lower(?) OR lower(email)=lower(?)", name, email).Scan(&taken); err != nil {
			return false, err
		}
		if taken == 0 {
			break
		}
		name, email = fmt.Sprintf("forum_admin_%d", suffix), fmt.Sprintf("admin%d@forum.local", suffix)
	}
	entropy := make([]byte, 12)
	if _, err := rand.Read(entropy); err != nil {
		return false, err
	}
	password := "Adm1n!" + base64.RawURLEncoding.EncodeToString(entropy)
	if err := os.MkdirAll(filepath.Dir(credentialsPath), 0700); err != nil {
		return false, err
	}
	note := fmt.Sprintf("Local development administrator (created %s)\nUsername: %s\nEmail: %s\nPassword: %s\n\nSign in with the email and password. Do not use this account on a public server.\n",
		time.Now().Format("2006-01-02 15:04"), name, email, password)
	// Write the file first, so a created account never has unknown credentials.
	if err := os.WriteFile(credentialsPath, []byte(note), 0600); err != nil {
		return false, err
	}
	if err := CreateUser(db, email, name, password, "admin"); err != nil {
		return false, err
	}
	return true, nil
}
