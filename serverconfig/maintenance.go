package serverconfig

import (
	"context"
	"database/sql"
	"fmt"
	"forum/database"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func backupDir() string {
	if dir := os.Getenv("FORUM_BACKUP_DIR"); dir != "" {
		return dir
	}
	return ".local/backups"
}

func todayBackup() string {
	return filepath.Join(backupDir(), "forum-"+time.Now().UTC().Format("20060102")+".db")
}

// OffsiteBackup uploads today's backup to object storage when that is
// configured (see offsite.go). It does nothing otherwise.
func OffsiteBackup(ctx context.Context) error {
	c, ok, err := offsiteFromEnv()
	if err != nil || !ok {
		return err
	}
	if _, err = os.Stat(todayBackup()); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	return uploadOffsite(ctx, &http.Client{Timeout: 5 * time.Minute}, c, todayBackup())
}

func DailyBackup(db *sql.DB) error {
	// A half-configured off-site copy stops the start, not the backup hour.
	if _, _, err := offsiteFromEnv(); err != nil {
		return err
	}
	if _, _, err := gdriveFromEnv(); err != nil {
		return err
	}
	dir := backupDir()
	today := todayBackup()
	if _, err := os.Stat(today); os.IsNotExist(err) {
		if err = database.Backup(db, today); err != nil {
			return fmt.Errorf("database backup: %w", err)
		}
	} else if err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -7)
	for _, entry := range entries {
		if marker := filepath.Ext(entry.Name()); strings.HasSuffix(entry.Name(), ".db"+marker) && (marker == ".uploaded" || marker == gdriveMarkerName || marker == gdriveImagesMarker) {
			if _, err := os.Stat(filepath.Join(dir, strings.TrimSuffix(entry.Name(), marker))); os.IsNotExist(err) {
				_ = os.Remove(filepath.Join(dir, entry.Name()))
			}
			continue
		}
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), "forum-") || !strings.HasSuffix(entry.Name(), ".db") {
			continue
		}
		date, err := time.Parse("20060102", strings.TrimSuffix(strings.TrimPrefix(entry.Name(), "forum-"), ".db"))
		if err == nil && date.Before(cutoff) {
			if err = os.Remove(filepath.Join(dir, entry.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}
func Maintain(ctx context.Context, db *sql.DB) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			for _, query := range []string{"DELETE FROM sessions WHERE expires_at<=CURRENT_TIMESTAMP", "DELETE FROM account_tokens WHERE expires_at<=CURRENT_TIMESTAMP", "DELETE FROM oauth_flows WHERE expires_at<=CURRENT_TIMESTAMP", "DELETE FROM login_attempts WHERE updated_at<datetime('now','-2 days') AND (blocked_until IS NULL OR blocked_until<CURRENT_TIMESTAMP)", "DELETE FROM telegram_links WHERE expires_at<=CURRENT_TIMESTAMP", "DELETE FROM webauthn_challenges WHERE expires_at<=CURRENT_TIMESTAMP"} {
				if _, err := db.ExecContext(ctx, query); err != nil {
					log.Printf("maintenance failed: %v", err)
				}
			}
			if err := DailyBackup(db); err != nil {
				log.Printf("scheduled backup failed: %v", err)
			} else {
				if err = OffsiteBackup(ctx); err != nil {
					log.Printf("off-site backup failed, retrying in an hour: %v", err)
				}
				if err = GDriveBackup(ctx); err != nil {
					log.Printf("Google Drive backup failed, retrying in an hour: %v", err)
				}
			}
		}
	}
}
