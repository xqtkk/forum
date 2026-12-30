package handlers

import (
	"bytes"
	"forum/database"
	"image"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
)

func multipartPost(t *testing.T, h http.HandlerFunc, fields map[string]string, files map[string][]byte, cookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for k, v := range fields {
		mw.WriteField(k, v)
	}
	for name, data := range files {
		fw, _ := mw.CreateFormFile("sticker", name)
		fw.Write(data)
	}
	mw.Close()
	r := httptest.NewRequest("POST", "https://localhost:4000/stickers", &body)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	r.Header.Set("Origin", "https://localhost:4000")
	r.AddCookie(cookie)
	w := httptest.NewRecorder()
	h(w, r)
	return w
}

func TestStickerComments(t *testing.T) {
	testDB(t)
	t.Chdir(t.TempDir())
	admin := addUser(t, "boss@example.test", "boss_user", "admin")
	addUser(t, "fan@example.test", "fan_user", "user")
	db, _ := database.OpenDB()
	defer db.Close()
	if err := database.CreatePost(db, "Stickers please", "Text", admin, []int{1}, "2026-01-01 00:00:00", ""); err != nil {
		t.Fatal(err)
	}
	var postID int
	db.QueryRow("SELECT id FROM posts").Scan(&postID)
	fan := loginCookie(t, "fan@example.test")
	path := "/post?action=comment&id=" + itoa(postID)

	// A sticker alone is a comment.
	if w := submit(PostHandler, path, url.Values{"content": {""}, "sticker": {"b:thumbs-up"}}, fan); w.Code != 303 {
		t.Fatalf("sticker comment: %d %s", w.Code, w.Body.String())
	}
	// With a caption too.
	submit(PostHandler, path, url.Values{"content": {"Nice!"}, "sticker": {"b:fire"}}, fan)
	// Unknown stickers and empty comments are refused.
	if w := submit(PostHandler, path, url.Values{"content": {"x"}, "sticker": {"b:nope"}}, fan); w.Code != 422 {
		t.Fatalf("unknown sticker: %d", w.Code)
	}
	if w := submit(PostHandler, path, url.Values{"content": {"  "}}, fan); w.Code != 400 {
		t.Fatalf("empty comment: %d", w.Code)
	}
	var n int
	db.QueryRow("SELECT COUNT(*) FROM comments").Scan(&n)
	if n != 2 {
		t.Fatalf("%d comments", n)
	}
	var note string
	db.QueryRow("SELECT comment_content FROM notifications WHERE user_id=? ORDER BY id LIMIT 1", admin).Scan(&note)
	if note != database.StickerText {
		t.Fatalf("notification text %q", note)
	}
	page := getPage(PostHandler, "/post?id="+itoa(postID), fan).Body.String()
	for _, want := range []string{`class="comment-sticker" src="/static/stickers/thumbs-up.svg"`, `/static/stickers/fire.svg`, "Nice!", `id="sticker-picker"`, `data-sticker="b:hello"`} {
		if !strings.Contains(page, want) {
			t.Fatalf("post page lacks %s", want)
		}
	}
	// A sticker comment's caption can be cleared when editing; a text one cannot.
	var stickerOnly, captioned int
	db.QueryRow("SELECT id FROM comments WHERE sticker='b:thumbs-up'").Scan(&stickerOnly)
	db.QueryRow("SELECT id FROM comments WHERE sticker='b:fire'").Scan(&captioned)
	if w := submit(CommentHandler, "/comment?id="+itoa(captioned)+"&action=update", url.Values{"content": {""}}, fan); w.Code != 303 {
		t.Fatalf("clearing a sticker caption: %d", w.Code)
	}

	// The administrator uploads a pack; members use it; deleting it leaves a note.
	boss := loginCookie(t, "boss@example.test")
	if w := multipartPost(t, StickersHandler, map[string]string{"action": "create-pack", "name": "Cats"}, nil, boss); w.Code != 303 {
		t.Fatalf("create pack: %d %s", w.Code, w.Body.String())
	}
	var packID int
	db.QueryRow("SELECT id FROM sticker_packs").Scan(&packID)
	var pic bytes.Buffer
	png.Encode(&pic, image.NewNRGBA(image.Rect(0, 0, 64, 64)))
	if w := multipartPost(t, StickersHandler, map[string]string{"action": "add", "pack": itoa(packID)}, map[string][]byte{"happy_cat.png": pic.Bytes()}, boss); w.Code != 303 {
		t.Fatalf("add sticker: %d %s", w.Code, w.Body.String())
	}
	var stickerID int
	var stickerPath, label string
	db.QueryRow("SELECT id,path,label FROM stickers").Scan(&stickerID, &stickerPath, &label)
	if label != "happy cat" {
		t.Fatalf("label %q", label)
	}
	if w := submit(PostHandler, path, url.Values{"sticker": {"u:" + itoa(stickerID)}}, fan); w.Code != 303 {
		t.Fatalf("uploaded sticker comment: %d", w.Code)
	}
	// Too large a picture is refused.
	var big bytes.Buffer
	png.Encode(&big, image.NewGray(image.Rect(0, 0, 2000, 10)))
	if w := multipartPost(t, StickersHandler, map[string]string{"action": "add", "pack": itoa(packID)}, map[string][]byte{"huge.png": big.Bytes()}, boss); w.Code != 422 {
		t.Fatalf("oversized sticker: %d", w.Code)
	}
	// Members cannot manage stickers.
	if w := multipartPost(t, StickersHandler, map[string]string{"action": "create-pack", "name": "Mine"}, nil, fan); w.Code == 303 {
		t.Fatal("member created a pack")
	}
	if w := multipartPost(t, StickersHandler, map[string]string{"action": "delete-pack", "pack": itoa(packID)}, nil, boss); w.Code != 303 {
		t.Fatalf("delete pack: %d", w.Code)
	}
	if _, err := os.Stat(stickerPath); !os.IsNotExist(err) {
		t.Fatal("sticker file kept after its pack was deleted")
	}
	page = getPage(PostHandler, "/post?id="+itoa(postID), fan).Body.String()
	if !strings.Contains(page, "Sticker removed") {
		t.Fatal("comment with a deleted sticker shows nothing")
	}
	if w := submit(PostHandler, path, url.Values{"sticker": {"u:" + itoa(stickerID)}}, fan); w.Code != 422 {
		t.Fatalf("deleted sticker accepted: %d", w.Code)
	}
}
