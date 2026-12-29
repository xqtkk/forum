package database

import (
	"crypto/rand"
	"database/sql"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/crypto/bcrypt"
)

//go:embed demo/demo.json
var demoJSON []byte

type demoComment struct {
	Author  string   `json:"a"`
	Text    string   `json:"t"`
	ReplyTo *int     `json:"r"`
	Likes   []string `json:"likes"`
}

type demoPost struct {
	Author   string        `json:"author"`
	Title    string        `json:"title"`
	Body     string        `json:"body"`
	Cats     []string      `json:"cats"`
	DaysAgo  float64       `json:"days"`
	Likes    []string      `json:"likes"`
	Dislikes []string      `json:"dislikes"`
	Comments []demoComment `json:"comments"`
}

type demoData struct {
	Categories []string `json:"categories"`
	Users      []struct {
		Name string `json:"name"`
		Bio  string `json:"bio"`
	} `json:"users"`
	Posts []demoPost `json:"posts"`
}

// LoadDemo fills a development database with invented users, posts,
// conversations and reactions so the forum can be seen with content.
// It runs once: a settings flag stops it from loading the same data twice.
// The demo accounts share one random password, written to credentialsPath.
// It returns false when the demo data was already loaded.
func LoadDemo(db *sql.DB, credentialsPath string, now time.Time) (bool, error) {
	var loaded int
	if err := db.QueryRow("SELECT COUNT(*) FROM settings WHERE key='demo_loaded'").Scan(&loaded); err != nil {
		return false, err
	}
	if loaded > 0 {
		return false, nil
	}
	var data demoData
	if err := json.Unmarshal(demoJSON, &data); err != nil {
		return false, err
	}
	entropy := make([]byte, 9)
	if _, err := rand.Read(entropy); err != nil {
		return false, err
	}
	password := "Demo!" + base64.RawURLEncoding.EncodeToString(entropy)
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return false, err
	}
	stamp := func(t time.Time) string { return t.UTC().Format("2006-01-02 15:04:05") }
	tx, err := db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	categories := map[string]int64{}
	for _, name := range data.Categories {
		if _, err = tx.Exec("INSERT OR IGNORE INTO categories(name) VALUES(?)", name); err != nil {
			return false, err
		}
		var id int64
		if err = tx.QueryRow("SELECT id FROM categories WHERE name=?", name).Scan(&id); err != nil {
			return false, err
		}
		categories[name] = id
	}
	users := map[string]int64{}
	joined := now.Add(-15 * 24 * time.Hour)
	note := fmt.Sprintf("Demo accounts (created %s). All share one password.\nPassword: %s\n\n", now.Format("2006-01-02 15:04"), password)
	for i, u := range data.Users {
		email := u.Name + "@demo.forum.local"
		res, err := tx.Exec("INSERT INTO users(email,username,password,role,created_at,bio,email_verified) VALUES(?,?,?,'user',?,?,1)",
			email, u.Name, string(hash), stamp(joined.Add(time.Duration(i)*7*time.Hour)), u.Bio)
		if err != nil {
			return false, fmt.Errorf("demo user %s: %w", u.Name, err)
		}
		users[u.Name], _ = res.LastInsertId()
		note += email + "\n"
	}
	user := func(name string) (int64, error) {
		if id, ok := users[name]; ok {
			return id, nil
		}
		return 0, fmt.Errorf("demo data names unknown user %q", name)
	}
	latest := now.Add(-time.Minute)
	for _, p := range data.Posts {
		author, err := user(p.Author)
		if err != nil {
			return false, err
		}
		created := now.Add(-time.Duration(p.DaysAgo * float64(24*time.Hour)))
		res, err := tx.Exec("INSERT INTO posts(title,content,category_id,author_id,created_at,liked,disliked,status) VALUES(?,?,?,?,?,?,?,'published')",
			p.Title, p.Body, categories[p.Cats[0]], author, stamp(created), len(p.Likes), len(p.Dislikes))
		if err != nil {
			return false, err
		}
		postID, _ := res.LastInsertId()
		for _, name := range p.Cats {
			id, ok := categories[name]
			if !ok {
				return false, fmt.Errorf("demo post %q has unknown category %q", p.Title, name)
			}
			if _, err = tx.Exec("INSERT INTO post_categories(post_id,category_id) VALUES(?,?)", postID, id); err != nil {
				return false, err
			}
		}
		for kind, names := range map[string][]string{"like": p.Likes, "dislike": p.Dislikes} {
			for _, name := range names {
				id, err := user(name)
				if err != nil {
					return false, err
				}
				if _, err = tx.Exec("INSERT INTO post_reactions(post_id,user_id,reaction_type) VALUES(?,?,?)", postID, id, kind); err != nil {
					return false, err
				}
			}
		}
		// Comments follow the post at a steady pace, never later than now.
		ids := make([]int64, len(p.Comments))
		roots := make([]int64, len(p.Comments))
		step := time.Duration(p.DaysAgo*float64(24*time.Hour)) / time.Duration(2*len(p.Comments)+2)
		if step > 3*time.Hour {
			step = 3 * time.Hour
		}
		for i, c := range p.Comments {
			id, err := user(c.Author)
			if err != nil {
				return false, err
			}
			at := created.Add(time.Duration(i+1)*step + time.Duration(i*7)*time.Minute)
			if at.After(latest) {
				at = latest
			}
			var parent, replyTo interface{}
			roots[i] = 0
			if c.ReplyTo != nil {
				r := *c.ReplyTo
				if r < 0 || r >= i {
					return false, fmt.Errorf("demo comment %d on %q replies to %d", i, p.Title, r)
				}
				root := roots[r]
				if root == 0 {
					root = ids[r]
				}
				roots[i], parent, replyTo = root, root, ids[r]
			}
			res, err := tx.Exec("INSERT INTO comments(post_id,user_id,content,created_at,liked,parent_id,reply_to_id) VALUES(?,?,?,?,?,?,?)",
				postID, id, c.Text, stamp(at), len(c.Likes), parent, replyTo)
			if err != nil {
				return false, err
			}
			ids[i], _ = res.LastInsertId()
			for _, name := range c.Likes {
				liker, err := user(name)
				if err != nil {
					return false, err
				}
				if _, err = tx.Exec("INSERT INTO comment_reactions(comment_id,user_id,reaction_type) VALUES(?,?,'like')", ids[i], liker); err != nil {
					return false, err
				}
			}
		}
	}
	if _, err = tx.Exec("INSERT INTO settings(key,value) VALUES('demo_loaded',?)", stamp(now)); err != nil {
		return false, err
	}
	if err = os.MkdirAll(filepath.Dir(credentialsPath), 0700); err != nil {
		return false, err
	}
	if err = os.WriteFile(credentialsPath, []byte(note+"\nSign in with any of these emails. Do not load demo data on a public server.\n"), 0600); err != nil {
		return false, err
	}
	return true, tx.Commit()
}
