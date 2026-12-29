package handlers

import (
	"fmt"
	"forum/database"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

func sessionFrom(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	for _, c := range w.Result().Cookies() {
		if c.Name == "session_id" {
			return c.Value
		}
	}
	return ""
}

func TestChangePassword(t *testing.T) {
	testDB(t)
	addUser(t, "pw@example.test", "pw_user", "user")
	cookie := loginCookie(t, "pw@example.test")
	if page := getPage(SettingsHandler, "/settings", cookie).Body.String(); !strings.Contains(page, "pw@example.test") || !strings.Contains(page, "Type <strong>pw_user</strong>") {
		t.Fatal("settings page lacks the account")
	}
	if w := getPage(SettingsHandler, "/settings", nil); w.Code == 200 {
		t.Fatal("settings open without sign-in")
	}
	if page := getPage(ProfileHandler, "/profile", cookie).Body.String(); strings.Contains(page, "Change password") || !strings.Contains(page, `href="/settings"`) {
		t.Fatal("profile still holds the settings")
	}
	cases := []struct {
		values url.Values
		code   string
	}{
		{url.Values{"current_password": {"wrong"}, "new_password": {"Newpass1!"}, "confirm_password": {"Newpass1!"}}, "wrong-password"},
		{url.Values{"current_password": {"Goodpass1!"}, "new_password": {"Newpass1!"}, "confirm_password": {"Other1!x"}}, "mismatch"},
		{url.Values{"current_password": {"Goodpass1!"}, "new_password": {"weak"}, "confirm_password": {"weak"}}, "weak-password"},
	}
	for _, c := range cases {
		w := submit(ChangePasswordHandler, "/account/password", c.values, cookie)
		if w.Code != 303 || !strings.Contains(w.Header().Get("Location"), "settings="+c.code) {
			t.Fatalf("%s: %d %s", c.code, w.Code, w.Header().Get("Location"))
		}
	}
	w := submit(ChangePasswordHandler, "/account/password", url.Values{"current_password": {"Goodpass1!"}, "new_password": {"Newpass1!"}, "confirm_password": {"Newpass1!"}}, cookie)
	if w.Code != 303 || !strings.Contains(w.Header().Get("Location"), "notice=password") {
		t.Fatalf("change: %d %s", w.Code, w.Header().Get("Location"))
	}
	if fresh := sessionFrom(t, w); fresh == "" || fresh == cookie.Value {
		t.Fatal("session was not renewed")
	}
	if _, ok := lookupSession(cookie.Value); ok {
		t.Fatal("old session still works")
	}
	if w := submit(LoginHandler, "/login", url.Values{"email": {"pw@example.test"}, "password": {"Newpass1!"}}, nil); w.Code != 303 {
		t.Fatalf("new password does not sign in: %d", w.Code)
	}
	if w := submit(LoginHandler, "/login", url.Values{"email": {"pw@example.test"}, "password": {"Goodpass1!"}}, nil); w.Code == 303 {
		t.Fatal("old password still signs in")
	}
}

func TestChangeEmail(t *testing.T) {
	testDB(t)
	addUser(t, "old@example.test", "mover", "user")
	addUser(t, "taken@example.test", "other", "user")
	cookie := loginCookie(t, "old@example.test")
	var mails []string
	old := sendAccountMail
	sendAccountMail = func(to, subject, body string) error { mails = append(mails, to+"|"+body); return nil }
	t.Cleanup(func() { sendAccountMail = old })
	for value, code := range map[string]string{"nope": "bad-email", "taken@example.test": "email-taken", "OLD@example.test": "same-email"} {
		w := submit(ChangeEmailHandler, "/account/change-email", url.Values{"new_email": {value}, "current_password": {"Goodpass1!"}}, cookie)
		if !strings.Contains(w.Header().Get("Location"), "settings="+code) {
			t.Fatalf("%s: %s", value, w.Header().Get("Location"))
		}
	}
	w := submit(ChangeEmailHandler, "/account/change-email", url.Values{"new_email": {"new@example.test"}, "current_password": {"wrong"}}, cookie)
	if !strings.Contains(w.Header().Get("Location"), "wrong-password") {
		t.Fatal("email changed without the password")
	}
	w = submit(ChangeEmailHandler, "/account/change-email", url.Values{"new_email": {"New@Example.test"}, "current_password": {"Goodpass1!"}}, cookie)
	if w.Code != 303 || len(mails) != 2 || !strings.HasPrefix(mails[0], "new@example.test|") || !strings.HasPrefix(mails[1], "old@example.test|") {
		t.Fatalf("mails: %d %q", w.Code, mails)
	}
	token := regexp.MustCompile(`token=([A-Za-z0-9_-]+)`).FindStringSubmatch(mails[0])[1]
	db, _ := database.OpenDB()
	defer db.Close()
	var email string
	db.QueryRow("SELECT email FROM users WHERE username='mover'").Scan(&email)
	if email != "old@example.test" {
		t.Fatal("email changed before confirmation")
	}
	if w = submit(ConfirmEmailHandler, "/confirm-email", url.Values{"token": {token}}, nil); w.Code != 200 {
		t.Fatalf("confirm: %d", w.Code)
	}
	db.QueryRow("SELECT email FROM users WHERE username='mover'").Scan(&email)
	if email != "new@example.test" {
		t.Fatalf("email is %q", email)
	}
	if w = submit(ConfirmEmailHandler, "/confirm-email", url.Values{"token": {token}}, nil); w.Code != 400 {
		t.Fatal("confirmation link worked twice")
	}
}

func TestDeleteAccount(t *testing.T) {
	testDB(t)
	admin := addUser(t, "solo@example.test", "solo_admin", "admin")
	leaver := addUser(t, "leaver@example.test", "leaver", "user")
	db, _ := database.OpenDB()
	defer db.Close()
	database.CreatePost(db, "Stays here", "Text", leaver, []int{1}, "2026-01-01 00:00:00", "")
	adminCookie := loginCookie(t, "solo@example.test")
	if w := submit(DeleteAccountHandler, "/account/delete", url.Values{"confirm_username": {"solo_admin"}}, adminCookie); !strings.Contains(w.Header().Get("Location"), "last-admin") {
		t.Fatalf("only admin deleted their account: %s", w.Header().Get("Location"))
	}
	cookie := loginCookie(t, "leaver@example.test")
	if w := submit(DeleteAccountHandler, "/account/delete", url.Values{"confirm_username": {"Leaver"}}, cookie); !strings.Contains(w.Header().Get("Location"), "confirm-delete") {
		t.Fatal("deleted without exact confirmation")
	}
	w := submit(DeleteAccountHandler, "/account/delete", url.Values{"confirm_username": {"leaver"}}, cookie)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Your account was deleted") {
		t.Fatalf("delete: %d", w.Code)
	}
	if _, ok := lookupSession(cookie.Value); ok {
		t.Fatal("session survived deletion")
	}
	var name, email string
	db.QueryRow("SELECT username,email FROM users WHERE id=?", leaver).Scan(&name, &email)
	if name != fmt.Sprintf("deleted-%d", leaver) || strings.Contains(email, "leaver") {
		t.Fatalf("personal data kept: %q %q", name, email)
	}
	var posts int
	db.QueryRow("SELECT COUNT(*) FROM posts WHERE author_id=?", leaver).Scan(&posts)
	if posts != 1 {
		t.Fatal("posts were removed")
	}
	if w := submit(LoginHandler, "/login", url.Values{"email": {"leaver@example.test"}, "password": {"Goodpass1!"}}, nil); w.Code == 303 {
		t.Fatal("deleted account signs in")
	}
	if w := getPage(ProfileHandler, fmt.Sprintf("/profile?id=%d", leaver), adminCookie); !strings.Contains(w.Body.String(), "This account was deleted") {
		t.Fatal("profile does not say the account was deleted")
	}
	// The address is free again for a new account.
	if w := submit(RegisterHandler, "/register", url.Values{"username": {"leaver2"}, "email": {"leaver@example.test"}, "password": {"Goodpass1!"}}, nil); w.Code != 303 {
		t.Fatalf("email not released: %d", w.Code)
	}
	_ = admin
}

func TestAuditLogRecordsStaffActions(t *testing.T) {
	testDB(t)
	addUser(t, "chief@example.test", "chief", "admin")
	addUser(t, "mod@example.test", "modder", "moderator")
	target := addUser(t, "target@example.test", "target", "user")
	db, _ := database.OpenDB()
	defer db.Close()
	database.CreatePost(db, "Bad post", "Text", target, []int{1}, "2026-01-01 00:00:00", "")
	database.CreatePost(db, "Own post", "Text", target, []int{1}, "2026-01-01 00:00:01", "")
	admin := loginCookie(t, "chief@example.test")
	mod := loginCookie(t, "mod@example.test")
	own := loginCookie(t, "target@example.test")
	submit(UserListHandler, fmt.Sprintf("/users?action=ban&id=%d", target), url.Values{"duration": {"7d"}}, admin)
	submit(UserListHandler, fmt.Sprintf("/users?action=unban&id=%d", target), url.Values{}, admin)
	submit(CategoryHandler, "/categories?action=create", url.Values{"name": {"Music"}}, admin)
	if w := submit(PostHandler, "/post?id=1&action=delete", url.Values{}, mod); w.Code != 303 {
		t.Fatalf("moderator delete: %d", w.Code)
	}
	if w := submit(PostHandler, "/post?id=2&action=delete", url.Values{}, own); w.Code != 303 {
		t.Fatalf("own delete: %d", w.Code)
	}
	entries, total, err := database.AuditEntries(db, "", 20, 0)
	if err != nil || total != 4 {
		t.Fatalf("entries: %d %v %+v", total, err, entries)
	}
	if entries[0].Action != database.AuditPostDeleted || entries[0].ActorName != "modder" || entries[0].Detail != "Bad post" {
		t.Fatalf("newest entry: %+v", entries[0])
	}
	if entries[3].Action != database.AuditUserSuspended || !strings.Contains(entries[3].Detail, "7 days") {
		t.Fatalf("oldest entry: %+v", entries[3])
	}
	page := getPage(AuditHandler, "/audit?action=user_suspended", admin).Body.String()
	if !strings.Contains(page, "User suspended") || strings.Contains(page, "Bad post") {
		t.Fatal("journal filter does not work")
	}
	if w := getPage(AuditHandler, "/audit", mod); w.Code != 403 {
		t.Fatalf("moderator opened the journal: %d", w.Code)
	}
}

func TestStatsPage(t *testing.T) {
	testDB(t)
	addUser(t, "boss@example.test", "boss", "admin")
	writer := addUser(t, "writer@example.test", "writer", "user")
	db, _ := database.OpenDB()
	defer db.Close()
	database.CreatePost(db, "Today", "Text", writer, []int{1}, time.Now().UTC().Format("2006-01-02 15:04:05"), "")
	database.AddComment(db, 1, writer, "hi")
	days, err := database.DailyCounts(db, "posts", 14, time.Now())
	if err != nil || len(days) != 14 || days[13].Count != 1 {
		t.Fatalf("daily posts: %v %+v", err, days)
	}
	w := getPage(StatsHandler, "/stats", loginCookie(t, "boss@example.test"))
	body := w.Body.String()
	if w.Code != 200 || !strings.Contains(body, "<svg class=\"bar-chart\"") || !strings.Contains(body, "New comments") {
		t.Fatalf("stats page: %d", w.Code)
	}
	if w := getPage(StatsHandler, "/stats", loginCookie(t, "writer@example.test")); w.Code != 403 {
		t.Fatalf("user opened stats: %d", w.Code)
	}
}

func TestHighlightPreviewHealthAndStream(t *testing.T) {
	if got := string(highlightText(`Go <b>tips</b> for go`, "go")); got != `<mark>Go</mark> &lt;b&gt;tips&lt;/b&gt; for <mark>go</mark>` {
		t.Fatalf("highlight: %s", got)
	}
	if got := string(highlightText("a+b (c) d", "+b (c) d")); !strings.Contains(got, "<mark>+b</mark>") || !strings.Contains(got, "<mark>(c)</mark>") || strings.Contains(got, "<mark>d</mark>") {
		t.Fatalf("special characters: %s", got)
	}
	testDB(t)
	id := addUser(t, "prev@example.test", "previewer", "user")
	if w := submit(PreviewHandler, "/preview", url.Values{"content": {"x"}}, nil); w.Code == 200 {
		t.Fatal("preview without sign-in")
	}
	cookie := loginCookie(t, "prev@example.test")
	w := submit(PreviewHandler, "/preview", url.Values{"content": {"**bold** <script>x</script> @previewer"}}, cookie)
	body := w.Body.String()
	if !strings.Contains(body, "<strong>bold</strong>") || strings.Contains(body, "<script>") || !strings.Contains(body, fmt.Sprintf("/profile?id=%d", id)) {
		t.Fatalf("preview: %s", body)
	}
	if w := getPage(HealthHandler, "/healthz", nil); w.Code != 200 || w.Body.String() != "ok\n" {
		t.Fatalf("healthz: %d %q", w.Code, w.Body.String())
	}
	db, _ := database.OpenDB()
	db.Exec("INSERT INTO notifications(user_id,notification_type) VALUES(?,'test'),(?,'test')", id, id)
	db.Close()
	old := streamLifetime
	streamLifetime = 50 * time.Millisecond
	t.Cleanup(func() { streamLifetime = old })
	w = getPage(NotificationStreamHandler, "/notifications/stream", cookie)
	if w.Header().Get("Content-Type") != "text/event-stream" || !strings.Contains(w.Body.String(), `data: {"count":2,"messages":0}`) {
		t.Fatalf("stream: %q %q", w.Header().Get("Content-Type"), w.Body.String())
	}
}

func TestBatchOneExtras(t *testing.T) {
	testDB(t)
	writer := addUser(t, "rss@example.test", "rss_writer", "user")
	mod := addUser(t, "mod2@example.test", "mod_two", "moderator")
	addUser(t, "adm2@example.test", "adm_two", "admin")
	db, _ := database.OpenDB()
	defer db.Close()
	database.CreatePost(db, "Feed <post>", "**Body** text", writer, []int{2}, "2026-01-01 00:00:00", "")
	database.AddComment(db, 1, writer, "first")
	database.AddComment(db, 1, mod, "second")
	db.Exec("UPDATE comments SET liked=5 WHERE id=1")
	// RSS
	w := getPage(RSSHandler, "/rss.xml?category_id=2", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "<title>Feed &lt;post&gt;</title>") || !strings.Contains(w.Body.String(), "Body text") {
		t.Fatalf("rss: %d %s", w.Code, w.Body.String())
	}
	if w := getPage(RSSHandler, "/rss.xml?category_id=1", nil); strings.Contains(w.Body.String(), "Feed &lt;post&gt;") {
		t.Fatal("rss category filter")
	}
	// Comment order and link previews
	page := getPage(PostHandler, "/post?id=1&csort=new", nil).Body.String()
	if strings.Index(page, "second") > strings.Index(page, "first") || !strings.Contains(page, `property="og:title" content="Feed &lt;post&gt;"`) {
		t.Fatal("newest-first order or og:title missing")
	}
	page = getPage(PostHandler, "/post?id=1&csort=top", nil).Body.String()
	if strings.Index(page, "first") > strings.Index(page, "second") {
		t.Fatal("top order")
	}
	// Comment reports
	modCookie := loginCookie(t, "mod2@example.test")
	writerCookie := loginCookie(t, "rss@example.test")
	if w := submit(CommentHandler, "/comment?id=1&action=report", url.Values{"reason": {"obscene"}}, writerCookie); w.Code != 403 {
		t.Fatalf("user reported a comment: %d", w.Code)
	}
	if w := submit(CommentHandler, "/comment?id=1&action=report", url.Values{"reason": {"obscene"}}, modCookie); w.Code != 303 {
		t.Fatalf("moderator report: %d %s", w.Code, w.Body.String())
	}
	reports, _ := database.OpenCommentReports(db)
	if len(reports) != 1 || reports[0].Author != "rss_writer" {
		t.Fatalf("reports: %+v", reports)
	}
	admin := loginCookie(t, "adm2@example.test")
	if page := getPage(ReportsHandler, "/reports", admin).Body.String(); !strings.Contains(page, "Delete comment") {
		t.Fatal("reports page lacks comment reports")
	}
	if w := submit(ReportsHandler, fmt.Sprintf("/reports?action=delete-comment&id=%d", reports[0].ID), url.Values{}, admin); w.Code != 302 {
		t.Fatalf("delete comment: %d", w.Code)
	}
	var left, told int
	db.QueryRow("SELECT COUNT(*) FROM comments WHERE id=1").Scan(&left)
	db.QueryRow("SELECT COUNT(*) FROM notifications WHERE user_id=? AND notification_type LIKE 'Your report was resolved%'", mod).Scan(&told)
	if left != 0 || told != 1 {
		t.Fatalf("comment left %d, moderator told %d", left, told)
	}
	// 404 page offers search
	if w := getPage(HomeHandler, "/no-such-page", nil); w.Code != 404 || !strings.Contains(w.Body.String(), "Search discussions") {
		t.Fatalf("404: %d", w.Code)
	}
}

func TestPinsPollsHistoryFollowsReputation(t *testing.T) {
	testDB(t)
	author := addUser(t, "auth@example.test", "author_x", "user")
	reader := addUser(t, "reader@example.test", "reader_x", "user")
	addUser(t, "mod3@example.test", "mod_three", "moderator")
	db, _ := database.OpenDB()
	defer db.Close()
	authorCookie := loginCookie(t, "auth@example.test")
	readerCookie := loginCookie(t, "reader@example.test")
	modCookie := loginCookie(t, "mod3@example.test")
	// Follow the author and a category before they post.
	submit(FollowHandler, fmt.Sprintf("/follow?kind=user&id=%d", author), url.Values{"next": {"/"}}, readerCookie)
	if w := submit(FollowHandler, fmt.Sprintf("/follow?kind=user&id=%d", author), url.Values{"next": {"https://evil.example/"}}, authorCookie); w.Header().Get("Location") == "https://evil.example/" {
		t.Fatal("open redirect")
	}
	// A post with a poll; a one-answer poll is refused.
	send := func(h func(http.ResponseWriter, *http.Request), path string, values map[string]string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h(w, multipartRequest(t, path, values, nil, authorCookie))
		return w
	}
	if w := send(CreatePostHandler, "/create-post", map[string]string{"title": "Bad poll", "content": "x", "category_ids": "1", "poll": "Only"}); w.Code != 422 {
		t.Fatalf("one-answer poll: %d", w.Code)
	}
	if w := send(CreatePostHandler, "/create-post", map[string]string{"title": "Tea or coffee", "content": "Vote!", "category_ids": "1", "poll": "Tea\nCoffee\ntea\n\n"}); w.Code != 302 {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	var told int
	db.QueryRow("SELECT COUNT(*) FROM notifications WHERE user_id=? AND notification_type='New post by someone you follow'", reader).Scan(&told)
	if told != 1 {
		t.Fatalf("follower told %d times", told)
	}
	poll, _ := database.GetPoll(db, 1, reader)
	if poll == nil || len(poll.Options) != 2 {
		t.Fatalf("poll: %+v", poll)
	}
	submit(PostHandler, fmt.Sprintf("/post?id=1&action=vote"), url.Values{"option": {fmt.Sprint(poll.Options[1].ID)}}, readerCookie)
	submit(PostHandler, fmt.Sprintf("/post?id=1&action=vote"), url.Values{"option": {fmt.Sprint(poll.Options[0].ID)}}, readerCookie)
	poll, _ = database.GetPoll(db, 1, reader)
	if poll.Total != 1 || !poll.Options[0].Mine || poll.Options[0].Percent != 100 {
		t.Fatalf("vote change: %+v", poll)
	}
	if page := getPage(PostHandler, "/post?id=1", readerCookie).Body.String(); !strings.Contains(page, "class=\"poll\"") || !strings.Contains(page, "Coffee") {
		t.Fatal("poll not shown on the post page")
	}
	// Following the post brings comment notices.
	submit(PostHandler, "/post?id=1&action=follow", url.Values{}, readerCookie)
	submit(PostHandler, "/post?id=1&action=comment", url.Values{"content": {"hi from mod"}}, modCookie)
	db.QueryRow("SELECT COUNT(*) FROM notifications WHERE user_id=? AND notification_type='New comment on a post you follow'", reader).Scan(&told)
	if told != 1 {
		t.Fatalf("post follower told %d times", told)
	}
	// Pin and lock are for staff.
	if w := submit(PostHandler, "/post?id=1&action=pin", url.Values{}, readerCookie); w.Code != 403 {
		t.Fatalf("reader pinned: %d", w.Code)
	}
	submit(PostHandler, "/post?id=1&action=pin", url.Values{}, modCookie)
	submit(PostHandler, "/post?id=1&action=lock", url.Values{}, modCookie)
	database.CreatePost(db, "Newer", "text", author, []int{1}, "2099-01-01 00:00:00", "")
	feed, _ := database.GetFeed(db, database.FeedQuery{})
	if feed[0].ID != 1 || !feed[0].Pinned || !feed[0].HasPoll {
		t.Fatalf("pinned post not first: %+v", feed[0])
	}
	if w := submit(PostHandler, "/post?id=1&action=comment", url.Values{"content": {"late"}}, readerCookie); w.Code != 403 {
		t.Fatalf("comment on a closed post: %d", w.Code)
	}
	if page := getPage(PostHandler, "/post?id=1", readerCookie).Body.String(); !strings.Contains(page, "closed this discussion") {
		t.Fatal("closed note missing")
	}
	// Edit history.
	send(EditPostHandler, "/edit-post?id=1", map[string]string{"title": "Tea or coffee?", "content": "Vote now!", "category_ids": "1"})
	revs, _ := database.Revisions(db, 1)
	if len(revs) != 1 || revs[0].Title != "Tea or coffee" || revs[0].Content != "Vote!" {
		t.Fatalf("revisions: %+v", revs)
	}
	if page := getPage(PostHistoryHandler, "/post-history?id=1", nil).Body.String(); !strings.Contains(page, "Vote!") {
		t.Fatal("history page")
	}
	// Reputation counts likes minus dislikes on posts and comments.
	db.Exec("UPDATE posts SET liked=3, disliked=1 WHERE id=1")
	if r := database.Reputation(db, author); r != 2 {
		t.Fatalf("reputation %d", r)
	}
}
