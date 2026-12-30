package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var baseSchema = []struct{ name, sql string }{
	{"oauth_accounts", `CREATE TABLE IF NOT EXISTS oauth_accounts (provider TEXT NOT NULL, subject TEXT NOT NULL, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, PRIMARY KEY(provider,subject));`},
	{"users", `CREATE TABLE IF NOT EXISTS users (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			email TEXT UNIQUE NOT NULL,
			username TEXT UNIQUE NOT NULL,
			password TEXT NOT NULL,
			role TEXT NOT NULL CHECK(role IN ('guest', 'user', 'moderator', 'admin')),
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		);`},
	{"categories", `CREATE TABLE IF NOT EXISTS categories (
			id INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL UNIQUE
		);`},
	{"posts", `CREATE TABLE IF NOT EXISTS posts (
			id INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT,
			title TEXT NOT NULL,
			content TEXT NOT NULL,
			category_id INTEGER,
			author_id INTEGER NOT NULL,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			updated_at TIMESTAMP,
			liked INTEGER DEFAULT 0, 
			disliked INTEGER DEFAULT 0, 
			image_path TEXT, 
			FOREIGN KEY (category_id) REFERENCES categories(id) ON DELETE SET NULL,
			FOREIGN KEY (author_id) REFERENCES users(id) ON DELETE CASCADE
		);`},
	{"sessions", `CREATE TABLE IF NOT EXISTS sessions (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			session_id TEXT UNIQUE NOT NULL,
			user_id INTEGER NOT NULL,
			expires_at TIMESTAMP NOT NULL,
			FOREIGN KEY(user_id) REFERENCES users(id) ON DELETE CASCADE
		);`},
	{"promotion_requests", `CREATE TABLE IF NOT EXISTS promotion_requests (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER NOT NULL,
			reason TEXT NOT NULL,
			request_date DATETIME DEFAULT CURRENT_TIMESTAMP,
			status TEXT NOT NULL CHECK(status IN ('pending', 'approved', 'denied')),
			FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
		);`},
	{"post_reactions", `CREATE TABLE IF NOT EXISTS post_reactions (
			post_id INTEGER NOT NULL,
			user_id INTEGER NOT NULL,
			reaction_type TEXT CHECK(reaction_type IN ('like', 'dislike')) NOT NULL, 
			PRIMARY KEY (post_id, user_id),
			FOREIGN KEY (post_id) REFERENCES posts(id) ON DELETE CASCADE,
			FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
		);`},
	{"comment_reactions", `CREATE TABLE IF NOT EXISTS comment_reactions (
			comment_id INTEGER NOT NULL,
			user_id INTEGER NOT NULL,
			reaction_type TEXT CHECK(reaction_type IN ('like', 'dislike')) NOT NULL, 
			PRIMARY KEY (comment_id, user_id),
			FOREIGN KEY (comment_id) REFERENCES comments(id) ON DELETE CASCADE,
			FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
		);`},
	{"comments", `CREATE TABLE IF NOT EXISTS comments (
			id INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT,
			post_id INTEGER NOT NULL,            
			user_id INTEGER NOT NULL,            
			content TEXT NOT NULL,               
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,  
			updated_at TIMESTAMP,
			liked INTEGER DEFAULT 0, 
			disliked INTEGER DEFAULT 0, 
			FOREIGN KEY (post_id) REFERENCES posts(id) ON DELETE CASCADE,      
			FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE       
		);`},
	{"reports", `CREATE TABLE IF NOT EXISTS reports (
			id INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT,
			post_id INTEGER,
			reported_by INTEGER NOT NULL,
			status TEXT DEFAULT 'none' CHECK(status IN ('none','open', 'resolved')),
			FOREIGN KEY (post_id) REFERENCES posts(id) ON DELETE CASCADE,
			FOREIGN KEY (reported_by) REFERENCES users(id) ON DELETE CASCADE
		);`},
	{"activities", `CREATE TABLE IF NOT EXISTS activities (
			id INTEGER PRIMARY KEY,
			user_id INTEGER,
			activity_type VARCHAR(20) NOT NULL, 
			post_id INTEGER,                        
			comment_id INTEGER,                     
			comment_content TEXT DEFAULT NULL, 
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE,
			FOREIGN KEY (post_id) REFERENCES posts(id) ON DELETE SET NULL,
			FOREIGN KEY (comment_id) REFERENCES comments(id) ON DELETE SET NULL
		);`},
	{"notifications", `CREATE TABLE IF NOT EXISTS notifications (
			id INTEGER PRIMARY KEY,
			user_id INTEGER,
			notification_type TEXT NOT NULL, 						
			post_id INTEGER,    
			comment_id INTEGER,                      				
			comment_content TEXT DEFAULT NULL,                      
			is_read BOOLEAN DEFAULT FALSE,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE,
			FOREIGN KEY (post_id) REFERENCES posts(id) ON DELETE SET NULL
		, FOREIGN KEY(comment_id) REFERENCES comments(id) ON DELETE SET NULL
);`},
}

// Version 1 repairs legacy references and installs explicit delete behavior.
// It runs on one dedicated connection with FK checks restored before release.
func migrate(db *sql.DB) error {
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > 13 {
		return fmt.Errorf("database schema %d is newer than this application", version)
	}
	if version == 13 {
		return CheckIntegrity(db)
	}
	conn, err := db.Conn(context.Background())
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err = conn.ExecContext(context.Background(), "PRAGMA foreign_keys=OFF"); err != nil {
		return err
	}
	defer conn.ExecContext(context.Background(), "PRAGMA foreign_keys=ON")
	var existing int
	if err = conn.QueryRowContext(context.Background(), "SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='users'").Scan(&existing); err != nil {
		return err
	}
	if existing > 0 {
		backup := DatabasePath() + ".pre-v2-" + time.Now().UTC().Format("20060102T150405.000000000") + ".bak"
		if _, err = conn.ExecContext(context.Background(), "VACUUM INTO ?", backup); err != nil {
			return fmt.Errorf("migration backup failed: %w", err)
		}
	}
	tx, err := conn.BeginTx(context.Background(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if version < 1 {
		for _, table := range baseSchema {
			if _, err = tx.Exec(table.sql); err != nil {
				return err
			}
		}
		if _, err = tx.Exec(`CREATE TABLE IF NOT EXISTS migration_orphans(id INTEGER PRIMARY KEY,table_name TEXT NOT NULL,payload TEXT NOT NULL,archived_at TEXT DEFAULT CURRENT_TIMESTAMP)`); err != nil {
			return err
		}
		repairs := []struct{ table, predicate string }{
			{"posts", "author_id NOT IN(SELECT id FROM users)"}, {"comments", "post_id NOT IN(SELECT id FROM posts) OR user_id NOT IN(SELECT id FROM users)"},
			{"sessions", "user_id NOT IN(SELECT id FROM users)"}, {"promotion_requests", "user_id NOT IN(SELECT id FROM users)"},
			{"oauth_accounts", "user_id NOT IN(SELECT id FROM users)"},
			{"post_reactions", "post_id NOT IN(SELECT id FROM posts) OR user_id NOT IN(SELECT id FROM users)"},
			{"comment_reactions", "comment_id NOT IN(SELECT id FROM comments) OR user_id NOT IN(SELECT id FROM users)"},
			{"reports", "post_id NOT IN(SELECT id FROM posts) OR reported_by NOT IN(SELECT id FROM users)"},
			{"activities", "user_id IS NULL OR user_id NOT IN(SELECT id FROM users)"}, {"notifications", "user_id IS NULL OR user_id NOT IN(SELECT id FROM users)"},
		}
		for _, repair := range repairs {
			if err = archiveInvalid(tx, repair.table, repair.predicate); err != nil {
				return err
			}
		}
		for _, q := range []string{
			"UPDATE posts SET category_id=NULL WHERE category_id NOT IN(SELECT id FROM categories)",
			"UPDATE activities SET post_id=NULL WHERE post_id NOT IN(SELECT id FROM posts)", "UPDATE activities SET comment_id=NULL WHERE comment_id NOT IN(SELECT id FROM comments)",
			"UPDATE notifications SET post_id=NULL WHERE post_id NOT IN(SELECT id FROM posts)", "UPDATE notifications SET comment_id=NULL WHERE comment_id NOT IN(SELECT id FROM comments)",
		} {
			if _, err = tx.Exec(q); err != nil {
				return err
			}
		}
		for _, table := range baseSchema {
			rows, e := tx.Query("PRAGMA table_info(" + table.name + ")")
			if e != nil {
				return e
			}
			var columns []string
			for rows.Next() {
				var cid, notnull, pk int
				var name, kind string
				var def interface{}
				if e = rows.Scan(&cid, &name, &kind, &notnull, &def, &pk); e != nil {
					rows.Close()
					return e
				}
				columns = append(columns, `"`+name+`"`)
			}
			if e = rows.Err(); e != nil {
				rows.Close()
				return e
			}
			rows.Close()
			create := strings.Replace(table.sql, "IF NOT EXISTS "+table.name, "IF NOT EXISTS "+table.name+"_new", 1)
			if _, err = tx.Exec(create); err != nil {
				return err
			}
			fields := strings.Join(columns, ",")
			if _, err = tx.Exec("INSERT INTO " + table.name + "_new(" + fields + ") SELECT " + fields + " FROM " + table.name); err != nil {
				return err
			}
			if _, err = tx.Exec("DROP TABLE " + table.name); err != nil {
				return err
			}
			if _, err = tx.Exec("ALTER TABLE " + table.name + "_new RENAME TO " + table.name); err != nil {
				return err
			}
		}
	}
	if version < 2 {
		for _, q := range []string{
			"ALTER TABLE users ADD COLUMN bio TEXT NOT NULL DEFAULT ''",
			"ALTER TABLE users ADD COLUMN email_verified INTEGER NOT NULL DEFAULT 0",
			`CREATE TABLE account_tokens(token_hash TEXT PRIMARY KEY,user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,purpose TEXT NOT NULL CHECK(purpose IN('verify','reset')),expires_at TEXT NOT NULL)`,
			`CREATE TABLE oauth_flows(state_hash TEXT PRIMARY KEY,provider TEXT NOT NULL,verifier TEXT NOT NULL,expires_at TEXT NOT NULL,link_user_id INTEGER REFERENCES users(id) ON DELETE CASCADE,session_hash TEXT NOT NULL DEFAULT '')`,
			`CREATE TABLE login_attempts(account_hash TEXT PRIMARY KEY,failures INTEGER NOT NULL DEFAULT 0,blocked_until TEXT,updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP)`,
			"CREATE UNIQUE INDEX users_email_ci ON users(LOWER(email))",
			"CREATE INDEX sessions_expiry ON sessions(expires_at)", "CREATE INDEX sessions_user ON sessions(user_id)",
			"CREATE INDEX posts_feed ON posts(category_id,created_at DESC,id DESC)", "CREATE INDEX posts_author ON posts(author_id,created_at DESC,id DESC)",
			"CREATE INDEX comments_post ON comments(post_id,created_at,id)", "CREATE INDEX comments_author ON comments(user_id,created_at DESC,id DESC)",
			"CREATE INDEX notifications_user ON notifications(user_id,is_read,id DESC)", "CREATE INDEX activities_user ON activities(user_id,id DESC)",
			"CREATE INDEX account_tokens_expiry ON account_tokens(expires_at)", "CREATE INDEX oauth_flows_expiry ON oauth_flows(expires_at)",
			"UPDATE posts SET liked=(SELECT COUNT(*) FROM post_reactions r WHERE r.post_id=posts.id AND r.reaction_type='like'),disliked=(SELECT COUNT(*) FROM post_reactions r WHERE r.post_id=posts.id AND r.reaction_type='dislike')",
			"UPDATE comments SET liked=(SELECT COUNT(*) FROM comment_reactions r WHERE r.comment_id=comments.id AND r.reaction_type='like'),disliked=(SELECT COUNT(*) FROM comment_reactions r WHERE r.comment_id=comments.id AND r.reaction_type='dislike')",
		} {
			if _, err = tx.Exec(q); err != nil {
				return fmt.Errorf("migration: %w", err)
			}
		}
	}
	if version < 3 {
		if _, err = tx.Exec("UPDATE users SET email_verified=0 WHERE role='user' AND NOT EXISTS(SELECT 1 FROM oauth_accounts WHERE user_id=users.id)"); err != nil {
			return err
		}
	}
	if version < 4 {
		for _, q := range []string{
			`CREATE TABLE post_categories(post_id INTEGER NOT NULL REFERENCES posts(id) ON DELETE CASCADE,category_id INTEGER NOT NULL REFERENCES categories(id) ON DELETE CASCADE,PRIMARY KEY(post_id,category_id))`,
			`INSERT OR IGNORE INTO post_categories(post_id,category_id) SELECT id,category_id FROM posts WHERE category_id IS NOT NULL AND category_id IN(SELECT id FROM categories)`,
			`CREATE INDEX post_categories_category ON post_categories(category_id,post_id)`,
		} {
			if _, err = tx.Exec(q); err != nil {
				return fmt.Errorf("migration: %w", err)
			}
		}
	}
	if version < 5 {
		if _, err = tx.Exec("ALTER TABLE users ADD COLUMN avatar_path TEXT NOT NULL DEFAULT ''"); err != nil {
			return fmt.Errorf("migration: %w", err)
		}
	}
	if version < 6 {
		for _, q := range []string{
			"ALTER TABLE comments ADD COLUMN parent_id INTEGER REFERENCES comments(id) ON DELETE CASCADE",
			"CREATE INDEX comments_parent ON comments(parent_id)",
		} {
			if _, err = tx.Exec(q); err != nil {
				return fmt.Errorf("migration: %w", err)
			}
		}
	}
	if version < 7 {
		if _, err = tx.Exec("ALTER TABLE comments ADD COLUMN reply_to_id INTEGER REFERENCES comments(id) ON DELETE SET NULL"); err != nil {
			return fmt.Errorf("migration: %w", err)
		}
	}
	if version < 8 {
		for _, q := range []string{
			"ALTER TABLE posts ADD COLUMN status TEXT NOT NULL DEFAULT 'published'",
			"CREATE INDEX posts_status ON posts(status,created_at)",
			"ALTER TABLE reports ADD COLUMN reason TEXT NOT NULL DEFAULT ''",
			"CREATE TABLE IF NOT EXISTS settings(key TEXT PRIMARY KEY, value TEXT NOT NULL)",
		} {
			if _, err = tx.Exec(q); err != nil {
				return fmt.Errorf("migration: %w", err)
			}
		}
	}
	if version < 9 {
		// Posts used to be stamped with the server's local time while every
		// other table uses UTC; shift them to UTC with the current offset.
		_, offset := time.Now().Zone()
		shift := fmt.Sprintf("%+d seconds", -offset)
		for _, q := range []string{
			"ALTER TABLE users ADD COLUMN banned_until TEXT",
			"CREATE TABLE IF NOT EXISTS bookmarks(user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, post_id INTEGER NOT NULL REFERENCES posts(id) ON DELETE CASCADE, created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP, PRIMARY KEY(user_id,post_id))",
			"CREATE INDEX bookmarks_user ON bookmarks(user_id,created_at)",
		} {
			if _, err = tx.Exec(q); err != nil {
				return fmt.Errorf("migration: %w", err)
			}
		}
		if offset != 0 {
			if _, err = tx.Exec("UPDATE posts SET created_at=datetime(created_at, ?) WHERE created_at IS NOT NULL", shift); err != nil {
				return fmt.Errorf("migration: %w", err)
			}
			if _, err = tx.Exec("UPDATE posts SET updated_at=datetime(updated_at, ?) WHERE updated_at IS NOT NULL", shift); err != nil {
				return fmt.Errorf("migration: %w", err)
			}
		}
	}
	if version < 10 {
		for _, q := range []string{
			// Moderation journal. The actor stays readable after their
			// account is removed: the name is copied into the row.
			"CREATE TABLE IF NOT EXISTS audit_log(id INTEGER PRIMARY KEY, actor_id INTEGER REFERENCES users(id) ON DELETE SET NULL, actor_name TEXT NOT NULL DEFAULT '', action TEXT NOT NULL, target_type TEXT NOT NULL DEFAULT '', target_id INTEGER, detail TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP)",
			"CREATE INDEX audit_log_created ON audit_log(created_at)",
			// Pending email changes: the new address is confirmed by a link
			// sent to it before it replaces the old one.
			"CREATE TABLE IF NOT EXISTS email_changes(token_hash TEXT PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, new_email TEXT NOT NULL, expires_at TEXT NOT NULL)",
			"ALTER TABLE users ADD COLUMN deleted_at TEXT",
		} {
			if _, err = tx.Exec(q); err != nil {
				return fmt.Errorf("migration: %w", err)
			}
		}
	}
	if version < 11 {
		for _, q := range []string{
			// Pinned posts stay on top of the feed; locked posts take no new comments.
			"ALTER TABLE posts ADD COLUMN pinned INTEGER NOT NULL DEFAULT 0",
			"ALTER TABLE posts ADD COLUMN locked INTEGER NOT NULL DEFAULT 0",
			// Moderators can report a comment as well as a post.
			"ALTER TABLE reports ADD COLUMN comment_id INTEGER REFERENCES comments(id) ON DELETE CASCADE",
			// Polls: one vote per member per post.
			"CREATE TABLE poll_options(id INTEGER PRIMARY KEY, post_id INTEGER NOT NULL REFERENCES posts(id) ON DELETE CASCADE, label TEXT NOT NULL, position INTEGER NOT NULL)",
			"CREATE INDEX poll_options_post ON poll_options(post_id,position)",
			"CREATE TABLE poll_votes(post_id INTEGER NOT NULL REFERENCES posts(id) ON DELETE CASCADE, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, option_id INTEGER NOT NULL REFERENCES poll_options(id) ON DELETE CASCADE, created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP, PRIMARY KEY(post_id,user_id))",
			// Earlier versions of edited posts.
			"CREATE TABLE post_revisions(id INTEGER PRIMARY KEY, post_id INTEGER NOT NULL REFERENCES posts(id) ON DELETE CASCADE, title TEXT NOT NULL, content TEXT NOT NULL, created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP)",
			"CREATE INDEX post_revisions_post ON post_revisions(post_id,id)",
			// Several images per post, each with a small copy for the feed.
			"CREATE TABLE post_images(id INTEGER PRIMARY KEY, post_id INTEGER NOT NULL REFERENCES posts(id) ON DELETE CASCADE, path TEXT NOT NULL, thumb_path TEXT NOT NULL DEFAULT '', position INTEGER NOT NULL DEFAULT 0)",
			"CREATE INDEX post_images_post ON post_images(post_id,position)",
			"INSERT INTO post_images(post_id,path,position) SELECT id,image_path,0 FROM posts WHERE image_path IS NOT NULL AND image_path<>''",
			// Follows: kind is post, category or user.
			"CREATE TABLE subscriptions(user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, kind TEXT NOT NULL CHECK(kind IN('post','category','user')), target_id INTEGER NOT NULL, created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP, PRIMARY KEY(user_id,kind,target_id))",
			"CREATE INDEX subscriptions_target ON subscriptions(kind,target_id)",
			// Direct messages between two members.
			"CREATE TABLE messages(id INTEGER PRIMARY KEY, sender_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, recipient_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, body TEXT NOT NULL, created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP, read_at TEXT)",
			"CREATE INDEX messages_recipient ON messages(recipient_id,read_at)",
			"CREATE INDEX messages_pair ON messages(sender_id,recipient_id,id)",
			// Two-step sign-in with an authenticator app.
			"ALTER TABLE users ADD COLUMN totp_secret TEXT NOT NULL DEFAULT ''",
			"ALTER TABLE users ADD COLUMN totp_enabled INTEGER NOT NULL DEFAULT 0",
			"ALTER TABLE users ADD COLUMN totp_last_step INTEGER NOT NULL DEFAULT 0",
			"CREATE TABLE recovery_codes(user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, code_hash TEXT NOT NULL, PRIMARY KEY(user_id,code_hash))",
			"CREATE TABLE login_challenges(token_hash TEXT PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, attempts INTEGER NOT NULL DEFAULT 0, expires_at TEXT NOT NULL)",
		} {
			if _, err = tx.Exec(q); err != nil {
				return fmt.Errorf("migration: %w", err)
			}
		}
	}
	if version < 12 {
		for _, q := range []string{
			// Members can block each other: no messages, hidden posts and comments.
			"CREATE TABLE user_blocks(blocker_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, blocked_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP, PRIMARY KEY(blocker_id,blocked_id))",
			"CREATE INDEX user_blocks_blocked ON user_blocks(blocked_id)",
			// Words the administrator does not allow in posts, comments and messages.
			"CREATE TABLE banned_words(word TEXT PRIMARY KEY COLLATE NOCASE, created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP)",
			// Questions: the author marks the comment that solved it.
			"ALTER TABLE posts ADD COLUMN solved_comment_id INTEGER REFERENCES comments(id) ON DELETE SET NULL",
			// Views, and when each member last opened a post ("new since your last visit").
			"ALTER TABLE posts ADD COLUMN views INTEGER NOT NULL DEFAULT 0",
			"CREATE TABLE post_visits(user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, post_id INTEGER NOT NULL REFERENCES posts(id) ON DELETE CASCADE, seen_at TEXT NOT NULL, PRIMARY KEY(user_id,post_id))",
			"ALTER TABLE users ADD COLUMN last_feed_visit TEXT",
			// Notification kinds a member turned off; kind is a LIKE pattern
			// for notification_type. The trigger drops muted ones at once.
			"CREATE TABLE notification_mutes(user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, kind TEXT NOT NULL, PRIMARY KEY(user_id,kind))",
			`CREATE TRIGGER notification_mutes_apply AFTER INSERT ON notifications
				WHEN EXISTS(SELECT 1 FROM notification_mutes m WHERE m.user_id=new.user_id AND new.notification_type LIKE m.kind)
				BEGIN DELETE FROM notifications WHERE id=new.id; END`,
			// Weekly email digest.
			"ALTER TABLE users ADD COLUMN digest_weekly INTEGER NOT NULL DEFAULT 0",
			"ALTER TABLE users ADD COLUMN digest_sent_at TEXT",
			// Interface language, for emails sent while the member is away.
			"ALTER TABLE users ADD COLUMN lang TEXT NOT NULL DEFAULT ''",
			// Posts that publish themselves later.
			"ALTER TABLE posts ADD COLUMN publish_at TEXT",
		} {
			if _, err = tx.Exec(q); err != nil {
				return fmt.Errorf("migration: %w", err)
			}
		}
	}
	if version < 13 {
		for _, q := range []string{
			// Several sign-ins at once, each with its device and last activity.
			"ALTER TABLE sessions ADD COLUMN created_at TEXT",
			"ALTER TABLE sessions ADD COLUMN last_seen TEXT",
			"ALTER TABLE sessions ADD COLUMN ip TEXT NOT NULL DEFAULT ''",
			"ALTER TABLE sessions ADD COLUMN user_agent TEXT NOT NULL DEFAULT ''",
			// Browsers that have signed in to an account before (a hash of a
			// long-lived cookie), so a sign-in from a new one can be reported.
			"CREATE TABLE known_devices(user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, device_hash TEXT NOT NULL, first_seen TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP, last_seen TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP, PRIMARY KEY(user_id,device_hash))",
			"ALTER TABLE users ADD COLUMN login_alerts INTEGER NOT NULL DEFAULT 1",
			// Each lockout of an account doubles the next one.
			"ALTER TABLE login_attempts ADD COLUMN lockouts INTEGER NOT NULL DEFAULT 0",
			// Stickers: packs an administrator uploads; built-in ones are files.
			"CREATE TABLE sticker_packs(id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL, created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP)",
			"CREATE TABLE stickers(id INTEGER PRIMARY KEY AUTOINCREMENT, pack_id INTEGER NOT NULL REFERENCES sticker_packs(id) ON DELETE CASCADE, path TEXT NOT NULL, label TEXT NOT NULL DEFAULT '', position INTEGER NOT NULL DEFAULT 0)",
			"CREATE INDEX stickers_pack ON stickers(pack_id,position)",
			// A comment may carry one sticker: "b:<name>" built in, "u:<id>" uploaded.
			"ALTER TABLE comments ADD COLUMN sticker TEXT NOT NULL DEFAULT ''",
			// Telegram (optional): the chat a member linked and the last
			// notification sent there.
			"ALTER TABLE users ADD COLUMN telegram_chat_id INTEGER NOT NULL DEFAULT 0",
			"ALTER TABLE users ADD COLUMN telegram_sent_id INTEGER NOT NULL DEFAULT 0",
			"ALTER TABLE users ADD COLUMN telegram_msg_sent_id INTEGER NOT NULL DEFAULT 0",
			"ALTER TABLE users ADD COLUMN telegram_messages INTEGER NOT NULL DEFAULT 1",
			"CREATE TABLE telegram_links(token_hash TEXT PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, expires_at TEXT NOT NULL)",
			// Personal API tokens.
			"CREATE TABLE api_tokens(id INTEGER PRIMARY KEY AUTOINCREMENT, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, name TEXT NOT NULL, token_hash TEXT NOT NULL UNIQUE, can_write INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP, last_used TEXT, expires_at TEXT)",
			"CREATE INDEX api_tokens_user ON api_tokens(user_id)",
			// Passkeys (WebAuthn).
			"CREATE TABLE passkeys(id INTEGER PRIMARY KEY AUTOINCREMENT, user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE, credential_id TEXT NOT NULL UNIQUE, public_key BLOB NOT NULL, sign_count INTEGER NOT NULL DEFAULT 0, name TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP, last_used TEXT)",
			"CREATE INDEX passkeys_user ON passkeys(user_id)",
			"CREATE TABLE webauthn_challenges(token_hash TEXT PRIMARY KEY, user_id INTEGER NOT NULL DEFAULT 0, challenge TEXT NOT NULL, purpose TEXT NOT NULL, expires_at TEXT NOT NULL)",
		} {
			if _, err = tx.Exec(q); err != nil {
				return fmt.Errorf("migration: %w", err)
			}
		}
	}
	rows, err := tx.Query("PRAGMA foreign_key_check")
	if err != nil {
		return err
	}
	invalid := rows.Next()
	rows.Close()
	if invalid {
		return fmt.Errorf("foreign key validation failed; migration rolled back")
	}
	if _, err = tx.Exec("PRAGMA user_version=13"); err != nil {
		return err
	}
	return tx.Commit()
}
func archiveInvalid(tx *sql.Tx, table, predicate string) error {
	rows, err := tx.Query("SELECT * FROM " + table + " WHERE " + predicate)
	if err != nil {
		return err
	}
	columns, err := rows.Columns()
	if err != nil {
		rows.Close()
		return err
	}
	var archive []string
	for rows.Next() {
		values := make([]interface{}, len(columns))
		ptr := make([]interface{}, len(columns))
		for i := range values {
			ptr[i] = &values[i]
		}
		if err = rows.Scan(ptr...); err != nil {
			rows.Close()
			return err
		}
		entry := map[string]interface{}{}
		for i, c := range columns {
			entry[c] = values[i]
		}
		b, e := json.Marshal(entry)
		if e != nil {
			rows.Close()
			return e
		}
		archive = append(archive, string(b))
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, payload := range archive {
		if _, err = tx.Exec("INSERT INTO migration_orphans(table_name,payload) VALUES(?,?)", table, payload); err != nil {
			return err
		}
	}
	_, err = tx.Exec("DELETE FROM " + table + " WHERE " + predicate)
	return err
}
func CheckIntegrity(db *sql.DB) error {
	rows, err := db.Query("PRAGMA foreign_key_check")
	if err != nil {
		return err
	}
	defer rows.Close()
	if rows.Next() {
		return fmt.Errorf("database has broken foreign keys")
	}
	return rows.Err()
}
func Backup(db *sql.DB, destination string) error {
	if _, err := os.Stat(destination); err == nil {
		return fmt.Errorf("backup destination already exists")
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0700); err != nil {
		return err
	}
	_, err := db.Exec("VACUUM INTO ?", destination)
	return err
}
