package handlers

import (
	"database/sql"
	"forum/database"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// loginFrom signs in with a given User-Agent and device cookie (nil for a
// new browser) and returns the session and device cookies.
func loginFrom(t *testing.T, email, agent string, device *http.Cookie, more ...*http.Cookie) (session, dev *http.Cookie) {
	t.Helper()
	r := httptest.NewRequest("POST", "https://localhost:4000/login", strings.NewReader(url.Values{"email": {email}, "password": {"Goodpass1!"}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Origin", "https://localhost:4000")
	r.Header.Set("User-Agent", agent)
	if device != nil {
		r.AddCookie(device)
	}
	for _, c := range more {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	LoginHandler(w, r)
	if w.Code != 303 {
		t.Fatalf("login %d", w.Code)
	}
	for _, c := range w.Result().Cookies() {
		switch c.Name {
		case "session_id":
			session = c
		case deviceCookie:
			dev = c
		}
	}
	return session, dev
}

const (
	chromeWindows = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36"
	safariIPhone  = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Mobile/15E148 Safari/604.1"
)

func TestDescribeAgent(t *testing.T) {
	for ua, want := range map[string]string{
		chromeWindows: "Chrome on Windows",
		safariIPhone:  "Safari on iOS",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36 Edg/131.0":    "Edge on Windows",
		"Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0":                                                   "Firefox on Linux",
		"Mozilla/5.0 (Linux; Android 14) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 YaBrowser/24.10 Mobile Safari/537.36": "Yandex Browser on Android",
		"": "Unknown device",
	} {
		if got := deviceLabel("en", ua); got != want {
			t.Errorf("%q: got %q, want %q", ua, got, want)
		}
	}
	if got := deviceLabel(langRU, chromeWindows); got != "Chrome на Windows" {
		t.Errorf("russian label %q", got)
	}
}

func TestSeveralSessionsAndEndingThem(t *testing.T) {
	testDB(t)
	addUser(t, "multi@example.test", "multi_user", "user")
	var alerts []string
	old := sendLoginAlert
	sendLoginAlert = func(db *sql.DB, userID int, label, ip string) { alerts = append(alerts, label) }
	defer func() { sendLoginAlert = old }()

	laptop, laptopDevice := loginFrom(t, "multi@example.test", chromeWindows, nil)
	phone, _ := loginFrom(t, "multi@example.test", safariIPhone, nil)
	if _, ok := lookupSession(laptop.Value); !ok {
		t.Fatal("signing in on the phone ended the laptop session")
	}
	if len(alerts) != 1 || alerts[0] != "Safari on iOS" {
		t.Fatalf("alerts = %v (want one, for the phone)", alerts)
	}
	// The laptop again: a known browser, no alert, and its old session is replaced.
	laptop2, _ := loginFrom(t, "multi@example.test", chromeWindows, laptopDevice, laptop)
	if len(alerts) != 1 {
		t.Fatalf("known device alerted: %v", alerts)
	}
	if _, ok := lookupSession(laptop.Value); ok {
		t.Fatal("old session on the same browser kept")
	}
	_ = laptop2

	db, _ := database.OpenDB()
	defer db.Close()
	list, err := listSessions(db, "en", 1, phone.Value)
	if err != nil || len(list) != 2 || !list[0].Current || list[0].Device != "Safari on iOS" || list[1].Device != "Chrome on Windows" {
		t.Fatalf("sessions list %+v %v", list, err)
	}
	// The phone ends the laptop's sign-in.
	w := submit(SessionsHandler, "/account/sessions", url.Values{"action": {"end"}, "id": {itoa(list[1].ID)}}, phone)
	if w.Code != 303 {
		t.Fatalf("end: %d", w.Code)
	}
	if _, ok := lookupSession(laptop2.Value); ok {
		t.Fatal("ended session still works")
	}
	// The current session cannot be ended this way (that is "Log out").
	submit(SessionsHandler, "/account/sessions", url.Values{"action": {"end"}, "id": {itoa(list[0].ID)}}, phone)
	if _, ok := lookupSession(phone.Value); !ok {
		t.Fatal("current session ended by id")
	}
	// Someone else's session id does nothing.
	addUser(t, "other@example.test", "other_user", "user")
	otherSession, _ := loginFrom(t, "other@example.test", chromeWindows, nil)
	var otherID int
	db.QueryRow("SELECT id FROM sessions WHERE session_id=?", otherSession.Value).Scan(&otherID)
	submit(SessionsHandler, "/account/sessions", url.Values{"action": {"end"}, "id": {itoa(otherID)}}, phone)
	if _, ok := lookupSession(otherSession.Value); !ok {
		t.Fatal("ended another member's session")
	}
	// "Everywhere else".
	a, _ := loginFrom(t, "multi@example.test", chromeWindows, nil)
	b, _ := loginFrom(t, "multi@example.test", chromeWindows, nil)
	submit(SessionsHandler, "/account/sessions", url.Values{"action": {"others"}}, phone)
	for _, c := range []*http.Cookie{a, b} {
		if _, ok := lookupSession(c.Value); ok {
			t.Fatal("other session survived sign-out everywhere")
		}
	}
	if _, ok := lookupSession(phone.Value); !ok {
		t.Fatal("sign-out everywhere ended the current session")
	}
	// Turning alerts off.
	submit(SessionsHandler, "/account/sessions", url.Values{"action": {"alerts"}}, phone)
	var on bool
	db.QueryRow("SELECT login_alerts FROM users WHERE email='multi@example.test'").Scan(&on)
	if on {
		t.Fatal("alerts still on")
	}
}

func TestSessionLimitDropsOldest(t *testing.T) {
	testDB(t)
	addUser(t, "many@example.test", "many_user", "user")
	first, _ := loginFrom(t, "many@example.test", chromeWindows, nil)
	db, _ := database.OpenDB()
	defer db.Close()
	db.Exec("UPDATE sessions SET last_seen='2001-01-01 00:00:00'")
	for i := 0; i < maxSessions; i++ {
		loginFrom(t, "many@example.test", chromeWindows, nil)
	}
	var n int
	db.QueryRow("SELECT COUNT(*) FROM sessions").Scan(&n)
	if n != maxSessions {
		t.Fatalf("%d sessions kept", n)
	}
	if _, ok := lookupSession(first.Value); ok {
		t.Fatal("least recently used session kept")
	}
}

func TestPasswordChangeEndsOtherSessions(t *testing.T) {
	testDB(t)
	addUser(t, "pw@example.test", "pw_user", "user")
	here, _ := loginFrom(t, "pw@example.test", chromeWindows, nil)
	there, _ := loginFrom(t, "pw@example.test", safariIPhone, nil)
	w := submit(ChangePasswordHandler, "/account/password", url.Values{"current_password": {"Goodpass1!"}, "new_password": {"Newpass22!"}, "confirm_password": {"Newpass22!"}}, here)
	if w.Code != 303 || !strings.Contains(w.Header().Get("Location"), "notice=password") {
		t.Fatalf("change: %d %s", w.Code, w.Header().Get("Location"))
	}
	if _, ok := lookupSession(there.Value); ok {
		t.Fatal("other device still signed in after password change")
	}
	var fresh *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == "session_id" {
			fresh = c
		}
	}
	if fresh == nil {
		t.Fatal("no new session")
	}
	if _, ok := lookupSession(fresh.Value); !ok {
		t.Fatal("new session on this device does not work")
	}
}

func TestLockoutsGrow(t *testing.T) {
	for n, want := range map[int]time.Duration{0: 15 * time.Minute, 1: 30 * time.Minute, 2: time.Hour, 5: 8 * time.Hour, 7: 24 * time.Hour, 30: 24 * time.Hour} {
		if got := lockoutLength(n); got != want {
			t.Errorf("lockout %d: %v, want %v", n, got, want)
		}
	}
	testDB(t)
	addUser(t, "lock@example.test", "lock_user", "user")
	var mailed []time.Duration
	old := sendLockoutAlert
	sendLockoutAlert = func(db *sql.DB, email string, lock time.Duration) { mailed = append(mailed, lock) }
	defer func() { sendLockoutAlert = old }()
	db, _ := database.OpenDB()
	defer db.Close()
	for round, want := range []time.Duration{15 * time.Minute, 30 * time.Minute} {
		for i := 0; i < loginFailureLimit; i++ {
			w := submit(LoginHandler, "/login", url.Values{"email": {"lock@example.test"}, "password": {"Wrong!pass1"}}, nil)
			if (i == loginFailureLimit-1) != (w.Code == 429) {
				t.Fatalf("round %d attempt %d: answer %d", round, i, w.Code)
			}
		}
		left, _ := loginBlocked(db, "lock@example.test")
		if left <= want-time.Minute || left > want {
			t.Fatalf("round %d: locked for %v, want %v", round, left, want)
		}
		db.Exec("UPDATE login_attempts SET blocked_until='2000-01-01 00:00:00'")
	}
	if len(mailed) != 2 {
		t.Fatalf("owner told %d times", len(mailed))
	}
	w := submit(LoginHandler, "/login", url.Values{"email": {"lock@example.test"}, "password": {"Goodpass1!"}}, nil)
	if w.Code != 303 {
		t.Fatalf("correct password after the lock ended: %d", w.Code)
	}
	var rows int
	db.QueryRow("SELECT COUNT(*) FROM login_attempts").Scan(&rows)
	if rows != 0 {
		t.Fatal("successful sign-in kept the failure record")
	}
}
