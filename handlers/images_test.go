package handlers

import (
	"bytes"
	"forum/database"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func pngBytes(t *testing.T, w, h int, transparent bool) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := color.NRGBA{200, 30, 30, 255}
			if transparent {
				c.A = 0
			}
			img.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func imagesRequest(t *testing.T, path string, values map[string][]string, files [][]byte, cookie *http.Cookie) *http.Request {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for key, list := range values {
		for _, v := range list {
			writer.WriteField(key, v)
		}
	}
	for _, f := range files {
		part, _ := writer.CreateFormFile("image", "photo.png")
		part.Write(f)
	}
	writer.Close()
	r := httptest.NewRequest("POST", "https://localhost:4000"+path, &body)
	r.Header.Set("Content-Type", writer.FormDataContentType())
	r.Header.Set("Origin", "https://localhost:4000")
	r.AddCookie(cookie)
	return r
}

func TestSeveralImagesWithThumbnails(t *testing.T) {
	testDB(t)
	dir := t.TempDir()
	old, _ := os.Getwd()
	os.Chdir(dir)
	t.Cleanup(func() { os.Chdir(old) })
	addUser(t, "pics@example.test", "pics", "user")
	cookie := loginCookie(t, "pics@example.test")
	big, small := pngBytes(t, 1600, 900, false), pngBytes(t, 200, 150, true)
	fields := map[string][]string{"title": {"Photos"}, "content": {"Look"}, "category_ids": {"1"}}
	w := httptest.NewRecorder()
	CreatePostHandler(w, imagesRequest(t, "/create-post", fields, [][]byte{big, big, small, big, big}, cookie))
	if w.Code != 422 || !strings.Contains(w.Body.String(), "at most 4 images") {
		t.Fatalf("five images: %d", w.Code)
	}
	if entries, _ := os.ReadDir("uploads"); len(entries) != 0 {
		t.Fatalf("refused upload left %d files", len(entries))
	}
	w = httptest.NewRecorder()
	CreatePostHandler(w, imagesRequest(t, "/create-post", fields, [][]byte{big, small, big}, cookie))
	if w.Code != 302 {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	db, _ := database.OpenDB()
	defer db.Close()
	images, _ := database.PostImages(db, 1)
	if len(images) != 3 || images[0].ThumbPath == "" || images[1].ThumbPath != "" {
		t.Fatalf("images: %+v", images)
	}
	f, _ := os.Open(images[0].ThumbPath)
	thumb, _, err := image.Decode(f)
	f.Close()
	if err != nil || thumb.Bounds().Dx() != thumbnailSize || thumb.Bounds().Dy() != 270 {
		t.Fatalf("thumbnail %v %v", err, thumb)
	}
	if r, g, b, _ := thumb.At(10, 10).RGBA(); r>>8 < 180 || g>>8 > 60 || b>>8 > 60 {
		t.Fatalf("thumbnail colour %d %d %d", r>>8, g>>8, b>>8)
	}
	var cover string
	db.QueryRow("SELECT image_path FROM posts WHERE id=1").Scan(&cover)
	if cover != images[0].Path {
		t.Fatal("cover image not kept in step")
	}
	page := getPage(PostHandler, "/post?id=1", cookie).Body.String()
	if !strings.Contains(page, "post-gallery count-3") || !strings.Contains(page, images[0].ThumbPath) {
		t.Fatal("gallery missing")
	}
	feed := getPage(HomeHandler, "/", cookie).Body.String()
	if !strings.Contains(feed, images[0].ThumbPath) {
		t.Fatal("feed does not use the thumbnail")
	}
	// Edit: remove the first, add two (4 total is the limit), files go away.
	fields["remove_image"] = []string{itoa(images[0].ID)}
	w = httptest.NewRecorder()
	EditPostHandler(w, imagesRequest(t, "/edit-post?id=1", fields, [][]byte{small, small}, cookie))
	if w.Code != 302 {
		t.Fatalf("edit: %d %s", w.Code, w.Body.String())
	}
	if _, err = os.Stat(images[0].Path); !os.IsNotExist(err) {
		t.Fatal("removed image file still on disk")
	}
	after, _ := database.PostImages(db, 1)
	if len(after) != 4 || after[0].ID != images[1].ID {
		t.Fatalf("after edit: %+v", after)
	}
	delete(fields, "remove_image")
	w = httptest.NewRecorder()
	EditPostHandler(w, imagesRequest(t, "/edit-post?id=1", fields, [][]byte{small}, cookie))
	if w.Code != 422 {
		t.Fatalf("fifth image: %d", w.Code)
	}
}
