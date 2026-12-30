package main

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"forum/database"
)

// A stop in the middle of a digest waits for the mail server's answer and
// remembers it, so the digest is not mailed again after the restart. Members
// whose turn had not come yet get theirs then.
func TestStopDuringDigestRemembersIt(t *testing.T) {
	smtp, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer smtp.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mails atomic.Int32
	go func() {
		for {
			c, err := smtp.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				fmt.Fprint(c, "220 test\r\n")
				for in := bufio.NewScanner(c); in.Scan(); {
					switch line := in.Text(); {
					case line == "DATA":
						fmt.Fprint(c, "354 go\r\n")
						for in.Scan() && in.Text() != "." {
						}
						mails.Add(1)
						cancel() // the forum is told to stop before the answer
						time.Sleep(500 * time.Millisecond)
						fmt.Fprint(c, "250 ok\r\n")
					case strings.HasPrefix(line, "QUIT"):
						fmt.Fprint(c, "221 bye\r\n")
						return
					default:
						fmt.Fprint(c, "250 ok\r\n")
					}
				}
			}()
		}
	}()
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := free.Addr().String()
	free.Close()
	host, port, _ := net.SplitHostPort(smtp.Addr().String())
	dir := t.TempDir()
	for key, value := range map[string]string{
		"FORUM_DB_PATH": filepath.Join(dir, "forum.db"), "FORUM_BACKUP_DIR": filepath.Join(dir, "backups"),
		"FORUM_ADDR": addr, "FORUM_HTTP": "1", "PUBLIC_BASE_URL": "http://" + addr, "FORUM_ENV": "", "TRUSTED_PROXY_CIDRS": "",
		"SMTP_HOST": host, "SMTP_PORT": port, "SMTP_USER": "", "SMTP_FROM": "Forum <forum@example.test>", "SMTP_ALLOW_INSECURE_LOCAL": "1",
	} {
		t.Setenv(key, value)
	}
	db, err := database.InitDB()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`INSERT INTO users(id,email,username,password,role,digest_weekly,email_verified) VALUES(1,'a@example.test','first','!','user',1,1),(2,'b@example.test','second','!','user',1,1),(3,'c@example.test','writer','!','user',0,1);
		INSERT INTO subscriptions(user_id,kind,target_id) VALUES(1,'user',3),(2,'user',3);
		INSERT INTO posts(title,content,author_id,status,created_at) VALUES('News','text',3,'published',datetime('now'))`); err != nil {
		t.Fatal(err)
	}
	finished := make(chan error, 1)
	go func() { finished <- run(ctx) }()
	select {
	case err = <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("server did not stop")
	}
	var marked int
	db.QueryRow("SELECT COUNT(*) FROM users WHERE digest_sent_at IS NOT NULL").Scan(&marked)
	if mails.Load() != 1 || marked != 1 {
		t.Fatalf("%d mails sent, %d remembered; want 1 and 1", mails.Load(), marked)
	}
}
