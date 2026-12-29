package handlers

import (
	"forum/database"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestDirectMessages(t *testing.T) {
	testDB(t)
	ann := addUser(t, "ann@example.test", "ann", "user")
	bob := addUser(t, "bob@example.test", "bob", "user")
	annCookie, bobCookie := loginCookie(t, "ann@example.test"), loginCookie(t, "bob@example.test")
	path := func(id int) string { return "/messages?with=" + itoa(id) }
	if w := submit(MessagesHandler, path(bob), url.Values{"body": {"  "}}, annCookie); w.Code != 422 {
		t.Fatalf("empty message: %d", w.Code)
	}
	if w := submit(MessagesHandler, path(ann), url.Values{"body": {"me"}}, annCookie); w.Code != 400 {
		t.Fatalf("message to self: %d", w.Code)
	}
	if w := submit(MessagesHandler, path(bob), url.Values{"body": {strings.Repeat("я", 2001)}}, annCookie); w.Code != 422 {
		t.Fatalf("long message: %d", w.Code)
	}
	if w := submit(MessagesHandler, path(bob), url.Values{"body": {"Hi <b>Bob</b>"}}, annCookie); w.Code != 303 {
		t.Fatalf("send: %d %s", w.Code, w.Body.String())
	}
	db, _ := database.OpenDB()
	defer db.Close()
	if n, _ := database.UnreadMessages(db, bob); n != 1 {
		t.Fatalf("unread %d", n)
	}
	list := getPage(MessagesHandler, "/messages", bobCookie).Body.String()
	if !strings.Contains(list, "1 new") || !strings.Contains(list, "Hi &lt;b&gt;Bob&lt;/b&gt;") {
		t.Fatal("conversation list")
	}
	page := getPage(MessagesHandler, path(ann), bobCookie).Body.String()
	if !strings.Contains(page, "Hi &lt;b&gt;Bob&lt;/b&gt;") {
		t.Fatal("message escaped in thread")
	}
	if n, _ := database.UnreadMessages(db, bob); n != 0 {
		t.Fatal("opening the thread marks it read")
	}
	// A third member cannot read it: their own thread with ann is empty.
	addUser(t, "eve@example.test", "eve", "user")
	if strings.Contains(getPage(MessagesHandler, path(ann), loginCookie(t, "eve@example.test")).Body.String(), "Bob</b>") {
		t.Fatal("another member saw the conversation")
	}
	if w := getPage(MessagesHandler, "/messages?to=@BOB", annCookie); w.Header().Get("Location") != path(bob) {
		t.Fatalf("to by username: %s", w.Header().Get("Location"))
	}
	if w := getPage(MessagesHandler, "/messages", nil); w.Code != 303 && w.Code != 401 {
		t.Fatalf("signed out: %d", w.Code)
	}
	// A suspended member can read but not send; deleting an account removes its messages.
	db.Exec("UPDATE users SET banned_until='2999-01-01 00:00:00' WHERE id=?", bob)
	if w := submit(MessagesHandler, path(ann), url.Values{"body": {"x"}}, bobCookie); w.Code != 403 {
		t.Fatalf("banned sender: %d", w.Code)
	}
	if err := database.DeleteAccount(db, ann); err != nil {
		t.Fatal(err)
	}
	var left int
	db.QueryRow("SELECT COUNT(*) FROM messages").Scan(&left)
	if left != 0 {
		t.Fatalf("%d messages left after deletion", left)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

func TestTOTPReferenceAndWindow(t *testing.T) {
	// RFC 6238 appendix B, SHA-1: T=59 gives 94287082; six digits are 287082.
	if got := totpCode([]byte("12345678901234567890"), 59/30); got != "287082" {
		t.Fatalf("reference code %s", got)
	}
	secret := totpEncoding.EncodeToString([]byte("12345678901234567890"))
	now := time.Unix(59, 0)
	if step, ok := checkTOTP(secret, "287 082", 0, now); !ok || step != 1 {
		t.Fatal("code with a space")
	}
	if _, ok := checkTOTP(secret, "287082", 1, now); ok {
		t.Fatal("replayed step accepted")
	}
	if _, ok := checkTOTP(secret, totpCode([]byte("12345678901234567890"), 5), 0, now); ok {
		t.Fatal("code far in the future accepted")
	}
	if normalizeRecoveryCode(" K7QM X3VD ") != "k7qm-x3vd" || normalizeRecoveryCode("short") != "" {
		t.Fatal("recovery code normalisation")
	}
}

func TestTwoFactorSignIn(t *testing.T) {
	testDB(t)
	id := addUser(t, "two@example.test", "two_factor", "user")
	cookie := loginCookie(t, "two@example.test")
	if w := submit(TwoFactorHandler, "/account/2fa", url.Values{"action": {"start"}, "current_password": {"wrong"}}, cookie); !strings.Contains(w.Header().Get("Location"), "wrong-password") {
		t.Fatal("start without the password")
	}
	submit(TwoFactorHandler, "/account/2fa", url.Values{"action": {"start"}, "current_password": {"Goodpass1!"}}, cookie)
	setup := getPage(TwoFactorHandler, "/account/2fa", cookie).Body.String()
	if !strings.Contains(setup, "<svg") || !strings.Contains(setup, `href="otpauth://totp/Forum:two_factor?secret=`) {
		t.Fatal("setup page lacks the QR code or link")
	}
	db, _ := database.OpenDB()
	defer db.Close()
	state, _ := loadTwoFactor(db, id)
	key, _ := totpEncoding.DecodeString(state.Secret)
	now := time.Now().Unix() / totpPeriod
	w := submit(TwoFactorHandler, "/account/2fa", url.Values{"action": {"enable"}, "code": {totpCode(key, now)}}, cookie)
	codes := regexp.MustCompile(`<code>([a-z2-9]{4}-[a-z2-9]{4})</code>`).FindAllStringSubmatch(w.Body.String(), -1)
	if len(codes) != 10 {
		t.Fatalf("recovery codes shown: %d", len(codes))
	}
	// The password alone no longer signs in.
	w = submit(LoginHandler, "/login", url.Values{"email": {"two@example.test"}, "password": {"Goodpass1!"}}, nil)
	if w.Header().Get("Location") != "/login/2fa" {
		t.Fatalf("login went to %s", w.Header().Get("Location"))
	}
	var challenge *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == "session_id" {
			t.Fatal("a session was started before the code")
		}
		if c.Name == challengeCookie {
			challenge = c
		}
	}
	// The code used to switch it on cannot be used again.
	if w = submit(LoginTwoFactorHandler, "/login/2fa", url.Values{"code": {totpCode(key, now)}}, challenge); w.Code != 401 {
		t.Fatalf("replay: %d", w.Code)
	}
	if w = submit(LoginTwoFactorHandler, "/login/2fa", url.Values{"code": {strings.ToUpper(codes[0][1])}}, challenge); w.Code != 303 {
		t.Fatalf("recovery code: %d %s", w.Code, w.Body.String())
	}
	var session *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == "session_id" {
			session = c
		}
	}
	if session == nil {
		t.Fatal("no session after the code")
	}
	// A recovery code works once; five wrong codes end the attempt.
	w = submit(LoginHandler, "/login", url.Values{"email": {"two@example.test"}, "password": {"Goodpass1!"}}, nil)
	for _, c := range w.Result().Cookies() {
		if c.Name == challengeCookie {
			challenge = c
		}
	}
	if w = submit(LoginTwoFactorHandler, "/login/2fa", url.Values{"code": {codes[0][1]}}, challenge); w.Code != 401 {
		t.Fatalf("recovery code reused: %d", w.Code)
	}
	for i := 0; i < 4; i++ {
		w = submit(LoginTwoFactorHandler, "/login/2fa", url.Values{"code": {"000000"}}, challenge)
	}
	if !strings.Contains(w.Body.String(), "Too many wrong codes") {
		t.Fatal("attempts are not limited")
	}
	if w = submit(LoginTwoFactorHandler, "/login/2fa", url.Values{"code": {codes[1][1]}}, challenge); w.Code == 303 {
		t.Fatal("challenge still usable after too many tries")
	}
	// Turning it off needs the password and a code.
	if w = submit(TwoFactorHandler, "/account/2fa", url.Values{"action": {"disable"}, "current_password": {"Goodpass1!"}, "code": {"000000"}}, session); !strings.Contains(w.Header().Get("Location"), "wrong-code") {
		t.Fatal("disabled without a valid code")
	}
	submit(TwoFactorHandler, "/account/2fa", url.Values{"action": {"disable"}, "current_password": {"Goodpass1!"}, "code": {codes[2][1]}}, session)
	if state, _ = loadTwoFactor(db, id); state.Enabled || state.Secret != "" {
		t.Fatal("still on after disabling")
	}
	loginCookie(t, "two@example.test")
}
