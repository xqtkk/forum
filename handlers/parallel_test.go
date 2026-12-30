package handlers

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"forum/database"
)

// atOnce runs n calls that all start together.
func atOnce(n int, call func(i int)) {
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			call(i)
		}()
	}
	close(start)
	wg.Wait()
}

func TestParallelWrongPasswordsHitTheLimit(t *testing.T) {
	testDB(t)
	addUser(t, "victim@example.test", "victim_user", "user")
	db, _ := database.OpenDB()
	defer db.Close()
	var mu sync.Mutex
	alerts := 0
	old := sendLockoutAlert
	sendLockoutAlert = func(*sql.DB, string, time.Duration) { mu.Lock(); alerts++; mu.Unlock() }
	defer func() { sendLockoutAlert = old }()
	app := (&App{DB: db}).Handler(http.HandlerFunc(LoginHandler))
	codes := map[int]int{}
	atOnce(30, func(int) {
		w := submit(app.ServeHTTP, "/login", url.Values{"email": {"victim@example.test"}, "password": {"Wrong!pass1"}}, nil)
		mu.Lock()
		codes[w.Code]++
		mu.Unlock()
	})
	// Four plain refusals; the fifth wrong password locks the account.
	if codes[401] != loginFailureLimit-1 || codes[429] != 30-loginFailureLimit+1 || alerts != 1 {
		t.Fatalf("answers %v, alerts %d", codes, alerts)
	}
	if w := submit(app.ServeHTTP, "/login", url.Values{"email": {"victim@example.test"}, "password": {"Goodpass1!"}}, nil); w.Code != 429 {
		t.Fatalf("locked account answered %d", w.Code)
	}
}

func TestCorrectPasswordOnTheLastTry(t *testing.T) {
	testDB(t)
	addUser(t, "clumsy@example.test", "clumsy_user", "user")
	for i := 0; i < loginFailureLimit-1; i++ {
		submit(LoginHandler, "/login", url.Values{"email": {"clumsy@example.test"}, "password": {"Wrong!pass1"}}, nil)
	}
	loginCookie(t, "clumsy@example.test")
	loginCookie(t, "clumsy@example.test") // no lock was left behind
}

func TestParallelWrongCodesHitTheLimit(t *testing.T) {
	testDB(t)
	id := addUser(t, "codes@example.test", "codes_user", "user")
	db, _ := database.OpenDB()
	defer db.Close()
	if _, err := db.Exec("INSERT INTO login_challenges(token_hash,user_id,expires_at) VALUES(?,?,datetime('now','+5 minutes'))", tokenHash("challenge"), id); err != nil {
		t.Fatal(err)
	}
	app := (&App{DB: db}).Handler(http.HandlerFunc(LoginTwoFactorHandler))
	var mu sync.Mutex
	seen := map[string]int{}
	left := regexp.MustCompile(`\d tries left`)
	atOnce(30, func(int) {
		w := submit(app.ServeHTTP, "/login/2fa", url.Values{"code": {"000000"}}, &http.Cookie{Name: challengeCookie, Value: "challenge"})
		mu.Lock()
		seen[left.FindString(w.Body.String())]++
		mu.Unlock()
	})
	// The fifth wrong code ends the sign-in, so each count shows once.
	for n := 1; n < challengeAttempts; n++ {
		if seen[fmt.Sprintf("%d tries left", n)] != 1 {
			t.Fatalf("answers %v", seen)
		}
	}
	if seen[""] != 30-challengeAttempts+1 {
		t.Fatalf("answers %v", seen)
	}
}

func TestAPIReturnsItsOwnComment(t *testing.T) {
	testDB(t)
	me := addUser(t, "bot@example.test", "bot_user", "user")
	db, _ := database.OpenDB()
	defer db.Close()
	db.Exec("UPDATE users SET created_at='2020-01-01 00:00:00'")
	if err := database.CreatePost(db, "Post", "text", me, []int{1}, "2026-01-01 00:00:00", ""); err != nil {
		t.Fatal(err)
	}
	var postID int
	db.QueryRow("SELECT id FROM posts").Scan(&postID)
	token := makeToken(t, loginCookie(t, "bot@example.test"), "write")
	api := (&App{DB: db}).Handler(ProtectRequests(http.HandlerFunc(APIHandler)))
	idPattern := regexp.MustCompile(`"id": ?(\d+)`)
	atOnce(20, func(i int) {
		r := httptest.NewRequest("POST", "https://localhost:4000/api/v1/posts/"+strconv.Itoa(postID)+"/comments", strings.NewReader(fmt.Sprintf(`{"content":"comment %d"}`, i)))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		api.ServeHTTP(w, r)
		m := idPattern.FindStringSubmatch(w.Body.String())
		if w.Code != 201 || m == nil {
			t.Errorf("comment %d: %d %s", i, w.Code, w.Body.String())
			return
		}
		var content string
		db.QueryRow("SELECT content FROM comments WHERE id=?", m[1]).Scan(&content)
		if content != fmt.Sprintf("comment %d", i) {
			t.Errorf("comment %d got the id of %q", i, content)
		}
	})
}

// Without its script a form falls back to the browser's own submit, and a GET
// would put the password in the address bar and history.
func TestPasswordFormsNeverUseGet(t *testing.T) {
	files, _ := filepath.Glob("../templates/*.html")
	form := regexp.MustCompile(`(?is)<form([^>]*)>(.*?)</form>`)
	checked := 0
	for _, file := range files {
		page, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range form.FindAllStringSubmatch(string(page), -1) {
			if !strings.Contains(m[2], `type="password"`) {
				continue
			}
			checked++
			if !strings.Contains(strings.ToLower(m[1]), `method="post"`) {
				t.Errorf("%s: <form%s> asks for a password without method=post", filepath.Base(file), m[1])
			}
		}
	}
	if checked < 5 {
		t.Fatalf("only %d password forms found", checked)
	}
}

func TestBlockedProfileIsFolded(t *testing.T) {
	testDB(t)
	viewer := addUser(t, "viewer@example.test", "viewer_user", "user")
	rude := addUser(t, "rude@example.test", "rude_user", "user")
	cookie := loginCookie(t, "viewer@example.test")
	db, _ := database.OpenDB()
	defer db.Close()
	if err := database.CreatePost(db, "Rude title", "text", rude, []int{1}, "2026-01-01 00:00:00", ""); err != nil {
		t.Fatal(err)
	}
	var postID int
	db.QueryRow("SELECT id FROM posts").Scan(&postID)
	database.AddComment(db, postID, rude, "Rude comment")
	for _, blocked := range []bool{false, true} {
		if blocked {
			if _, err := database.ToggleBlock(db, viewer, rude); err != nil {
				t.Fatal(err)
			}
		}
		for tab, text := range map[string]string{"posts": "Rude title", "comments": "Rude comment"} {
			body := getPage(ProfileHandler, "/profile?id="+strconv.Itoa(rude)+"&tab="+tab, cookie).Body.String()
			fold, at, end := strings.Index(body, `<details class="hidden-comment">`), strings.LastIndex(body, text), strings.LastIndex(body, "</details>")
			if at < 0 || (fold >= 0) != blocked || (blocked && !(fold < at && at < end)) {
				t.Errorf("blocked %v, %s: fold at %d, text at %d, end at %d", blocked, tab, fold, at, end)
			}
		}
		if blocked && !strings.Contains(getPage(ProfileHandler, "/profile?id="+strconv.Itoa(rude), cookie).Body.String(), "/block?id=") {
			t.Error("no way to unblock")
		}
	}
}
