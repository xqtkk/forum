package database

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

func TestEnsureDevAdminCreatesOnceWithWorkingPassword(t *testing.T) {
	db := freshDB(t)
	if _, err := db.Exec("INSERT INTO users(email,username,password,role) VALUES('admin@forum.local','someone','!test','user')"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "dev-admin.txt")
	created, err := EnsureDevAdmin(db, path)
	if err != nil || !created {
		t.Fatalf("not created: %v", err)
	}
	note, _ := os.ReadFile(path)
	var password string
	for _, line := range strings.Split(string(note), "\n") {
		if strings.HasPrefix(line, "Password: ") {
			password = strings.TrimPrefix(line, "Password: ")
		}
	}
	var hash, name string
	if err = db.QueryRow("SELECT password,username FROM users WHERE role='admin'").Scan(&hash, &name); err != nil {
		t.Fatal(err)
	}
	if name != "forum_admin_1" || bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil {
		t.Fatalf("admin %q does not accept the written password", name)
	}
	if created, _ = EnsureDevAdmin(db, path); created {
		t.Fatal("second admin created")
	}
}
