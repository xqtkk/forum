package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"flag"
	"fmt"
	"forum/database"
	"forum/serverconfig"
	"golang.org/x/crypto/bcrypt"
	"log"
	"os"
	"strings"
)

func main() {
	create := flag.Bool("create-moderator", false, "Create a moderator with a unique generated password")
	createAdmin := flag.Bool("create-admin", false, "Create an administrator with a unique generated password")
	backup := flag.String("backup", "", "Write a consistent SQLite backup to a new destination")
	check := flag.Bool("check", false, "Validate database integrity")
	quarantine := flag.Bool("quarantine-legacy", false, "Disable legacy shared OAuth passwords; recover by verified email")
	backupKey := flag.Bool("backup-key", false, "Print a new BACKUP_ENCRYPTION_KEY")
	gdriveSetup := flag.Bool("gdrive-setup", false, "Sign in to Google Drive for off-site backups and save the settings in forum.env")
	gdriveNow := flag.Bool("gdrive-backup-now", false, "Make today's backup and upload it to Google Drive now")
	decrypt := flag.String("decrypt-backup", "", "Decrypt a backup downloaded from Google Drive (needs BACKUP_ENCRYPTION_KEY)")
	decryptOut := flag.String("out", "", "Where -decrypt-backup writes the database (default: the name without .enc)")
	restoreImages := flag.Bool("gdrive-restore-uploads", false, "Bring the images in Google Drive back into uploads/ (existing ones are kept)")
	withDeleted := flag.Bool("with-deleted", false, "With -gdrive-restore-uploads: also images deleted from the forum lately")
	flag.Parse()
	if err := serverconfig.LoadEnvFile("forum.env"); err != nil {
		log.Fatalf("forum.env: %v", err)
	}
	switch {
	case *backupKey:
		fmt.Println(serverconfig.NewBackupKey())
		return
	case *gdriveSetup:
		setupGDrive()
		return
	case *restoreImages:
		n, err := serverconfig.GDriveRestoreImages(context.Background(), *withDeleted)
		if err != nil {
			log.Fatalf("%d images restored, then: %v", n, err)
		}
		fmt.Printf("%d images restored into uploads/.\n", n)
		return
	case *decrypt != "":
		key, err := serverconfig.ParseBackupKey(os.Getenv("BACKUP_ENCRYPTION_KEY"))
		if err != nil {
			log.Fatal(err)
		}
		out := *decryptOut
		if out == "" {
			out = strings.TrimSuffix(*decrypt, ".enc")
			if out == *decrypt {
				out += ".db"
			}
		}
		if err = serverconfig.DecryptBackup(*decrypt, out, key); err != nil {
			log.Fatal(err)
		}
		fmt.Println("Decrypted:", out)
		return
	}
	if !*create && !*createAdmin && !*check && !*quarantine && *backup == "" && !*gdriveNow {
		flag.Usage()
		return
	}
	db, err := database.InitDB()
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	if *gdriveNow {
		if err = serverconfig.DailyBackup(db); err != nil {
			log.Fatal(err)
		}
		if err = serverconfig.GDriveBackup(context.Background()); err != nil {
			log.Fatal(err)
		}
		fmt.Println("Today's backup and the uploaded images are in Google Drive, folder “Forum backups”. An image added in the last 10 minutes follows within the hour.")
	}
	if *backup != "" {
		if err = database.Backup(db, *backup); err != nil {
			log.Fatal(err)
		}
		fmt.Println("Backup created:", *backup)
	}
	if *check {
		if err = database.CheckIntegrity(db); err != nil {
			log.Fatal(err)
		}
		var result string
		if err = db.QueryRow("PRAGMA integrity_check").Scan(&result); err != nil || result != "ok" {
			log.Fatalf("integrity check failed: %s %v", result, err)
		}
		fmt.Println("Database integrity: ok")
	}
	if *quarantine {
		rows, err := db.Query("SELECT id,password FROM users WHERE password LIKE '$2%'")
		if err != nil {
			log.Fatal(err)
		}
		var ids []int
		for rows.Next() {
			var id int
			var password string
			if err = rows.Scan(&id, &password); err != nil {
				log.Fatal(err)
			}
			if bcrypt.CompareHashAndPassword([]byte(password), []byte("defaultpassword")) == nil {
				ids = append(ids, id)
			}
		}
		if err = rows.Err(); err != nil {
			log.Fatal(err)
		}
		rows.Close()
		tx, err := db.Begin()
		if err != nil {
			log.Fatal(err)
		}
		defer tx.Rollback()
		for _, id := range ids {
			if _, err = tx.Exec("UPDATE users SET password='!legacy-recovery',email_verified=0 WHERE id=?", id); err != nil {
				log.Fatal(err)
			}
			if _, err = tx.Exec("DELETE FROM sessions WHERE user_id=?", id); err != nil {
				log.Fatal(err)
			}
		}
		if err = tx.Commit(); err != nil {
			log.Fatal(err)
		}
		fmt.Printf("Legacy shared passwords disabled: %d\n", len(ids))
	}
	if *create || *createAdmin {
		role := "moderator"
		name, email := "forum_moderator", "moderator@forum.local"
		if *createAdmin {
			role = "admin"
			name, email = "forum_admin", "admin@forum.local"
		}
		for suffix := 1; ; suffix++ {
			var count int
			if err = db.QueryRow("SELECT COUNT(*) FROM users WHERE username=? OR LOWER(email)=LOWER(?)", name, email).Scan(&count); err != nil {
				log.Fatal(err)
			}
			if count == 0 {
				break
			}
			if *createAdmin {
				name = fmt.Sprintf("forum_admin_%d", suffix)
				email = fmt.Sprintf("admin%d@forum.local", suffix)
			} else {
				name = fmt.Sprintf("forum_moderator_%d", suffix)
				email = fmt.Sprintf("moderator%d@forum.local", suffix)
			}
		}
		entropy := make([]byte, 18)
		if _, err = rand.Read(entropy); err != nil {
			log.Fatal(err)
		}
		password := "M!9a" + base64.RawURLEncoding.EncodeToString(entropy)
		if err = database.CreateUser(db, email, name, password, role); err != nil {
			log.Fatal(err)
		}
		// The server owner creates these accounts, so there is no address to
		// confirm: without this, production would refuse their first sign-in.
		if _, err = db.Exec("UPDATE users SET email_verified=1 WHERE LOWER(email)=LOWER(?)", email); err != nil {
			log.Fatal(err)
		}
		fmt.Fprintf(os.Stdout, "%s created\nUsername: %s\nEmail: %s\nPassword: %s\n", role, name, email, password)
	}
}

// setupGDrive signs in to Google Drive and writes the settings to forum.env.
func setupGDrive() {
	const envFile = "forum.env"
	in := bufio.NewReader(os.Stdin)
	ask := func(name, prompt string) string {
		if v := os.Getenv(name); v != "" {
			return v
		}
		fmt.Print(prompt)
		line, _ := in.ReadString('\n')
		return strings.TrimSpace(line)
	}
	fmt.Println("Google Drive backups. You need an OAuth client of type “TVs and Limited Input devices” (see OPERATIONS_RU.md).")
	id := ask("GDRIVE_CLIENT_ID", "Client ID: ")
	secret := ask("GDRIVE_CLIENT_SECRET", "Client secret: ")
	if id == "" || secret == "" {
		log.Fatal("the client ID and secret are required")
	}
	token, err := serverconfig.DeviceSignIn(context.Background(), id, secret, func(url, code string) {
		fmt.Printf("\n1. Open %s\n2. Enter the code: %s\n3. Choose your Google account and allow access.\nWaiting...\n", url, code)
	})
	if err != nil {
		log.Fatal(err)
	}
	for _, kv := range [][2]string{{"GDRIVE_CLIENT_ID", id}, {"GDRIVE_CLIENT_SECRET", secret}, {"GDRIVE_REFRESH_TOKEN", token}} {
		if err = serverconfig.AppendEnvFile(envFile, kv[0], kv[1]); err != nil {
			log.Fatal(err)
		}
		os.Setenv(kv[0], kv[1])
	}
	if os.Getenv("BACKUP_ENCRYPTION_KEY") == "" {
		key := serverconfig.NewBackupKey()
		if err = serverconfig.AppendEnvFile(envFile, "BACKUP_ENCRYPTION_KEY", key); err != nil {
			log.Fatal(err)
		}
		os.Setenv("BACKUP_ENCRYPTION_KEY", key)
		fmt.Println("\nA new encryption key was saved in forum.env:")
		fmt.Println("  BACKUP_ENCRYPTION_KEY=" + key)
		fmt.Println("Save it in a password manager too: without it the copies in Drive cannot be opened.")
	}
	if _, err = serverconfig.TestGDrive(context.Background()); err != nil {
		log.Fatal(err)
	}
	fmt.Println("\nDone. Settings are in forum.env. Restart the forum; every day's backup will go to Google Drive, folder “Forum backups”.")
}
