package serverconfig

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGDriveImages(t *testing.T) {
	fake := &fakeDrive{files: map[string]map[string]string{}, uploads: map[string]map[string]string{}, refresh: "RT"}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	oldToken, oldAPI, oldUpload := googleTokenURL, driveAPI, driveUploadAPI
	googleTokenURL, driveAPI, driveUploadAPI = srv.URL+"/token", srv.URL+"/drive/v3", srv.URL+"/upload/drive/v3"
	defer func() { googleTokenURL, driveAPI, driveUploadAPI = oldToken, oldAPI, oldUpload }()

	key, _ := ParseBackupKey(NewBackupKey())
	c := gdriveConfig{ClientID: "id", ClientSecret: "s", RefreshToken: "RT", Key: key, KeepDays: 30}
	images, backups := t.TempDir(), t.TempDir()
	start := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	save := func(name, data string, at time.Time) {
		t.Helper()
		path := filepath.Join(images, name)
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
		os.Chtimes(path, at, at)
	}
	backup := func(day time.Time) string {
		return filepath.Join(backups, "forum-"+day.Format("20060102")+".db")
	}
	sync := func(at time.Time) {
		t.Helper()
		if err := gdriveImages(context.Background(), http.DefaultClient, c, images, backup(at), at); err != nil {
			t.Fatal(err)
		}
	}
	marked := func(at time.Time) bool {
		_, err := os.Stat(backup(at) + gdriveImagesMarker)
		return err == nil
	}
	// remote counts the files in Drive with this name.
	remote := func(name string) (n int) {
		for _, f := range fake.files {
			if f["name"] == name {
				n++
			}
		}
		return n
	}

	old := start.Add(-time.Hour)
	save("abc_-1.jpg", "picture one", old)
	save("two.png", "picture two", old)
	save("fresh.gif", "still being written", start.Add(-time.Minute))
	save("notes.txt", "not an image", old)
	sync(start)
	if remote("abc_-1.jpg.enc") != 1 || remote("two.png.enc") != 1 || remote("notes.txt.enc") != 0 {
		t.Fatalf("wrong files in Drive: %v", fake.files)
	}
	if remote("fresh.gif.enc") != 0 || marked(start) {
		t.Fatal("an image that may be unfinished was sent, or the day was marked done without it")
	}
	for _, f := range fake.files {
		if strings.Contains(f["data"], "picture") {
			t.Fatal("uploaded in plain text")
		}
		if strings.HasSuffix(f["name"], ".enc") && fake.files[f["parent"]]["name"] != driveImagesFolder {
			t.Fatal("image outside its folder")
		}
	}
	// An hour later the new image goes too, and nothing is sent twice.
	sync(start.Add(time.Hour))
	if remote("fresh.gif.enc") != 1 || remote("two.png.enc") != 1 || !marked(start) {
		t.Fatalf("second round: %v", fake.files)
	}
	if left, _ := filepath.Glob(filepath.Join(backups, "*.tmp")); len(left) != 0 {
		t.Fatalf("temporary files left: %v", left)
	}

	// A deleted image is kept for a while, then removed.
	os.Remove(filepath.Join(images, "two.png"))
	next := start.AddDate(0, 0, 1)
	sync(next)
	gone := "two.png.enc.deleted-20261231"
	if remote(gone) != 1 || remote("two.png.enc") != 0 {
		t.Fatalf("deleted image not marked: %v", fake.files)
	}
	d, err := newDriveSession(context.Background(), http.DefaultClient, c)
	if err != nil {
		t.Fatal(err)
	}
	restore := func(withDeleted bool) (string, int) {
		t.Helper()
		dir := filepath.Join(t.TempDir(), "uploads")
		n, err := d.restoreImages(c, dir, withDeleted)
		if err != nil {
			t.Fatal(err)
		}
		return dir, n
	}
	if dir, n := restore(false); n != 2 {
		t.Fatalf("%d images restored", n)
	} else if got, _ := os.ReadFile(filepath.Join(dir, "abc_-1.jpg")); string(got) != "picture one" {
		t.Fatalf("restored image differs: %q", got)
	} else if n, err = d.restoreImages(c, dir, false); err != nil || n != 0 {
		t.Fatalf("existing images restored again: %d %v", n, err)
	}
	if dir, n := restore(true); n != 3 {
		t.Fatalf("%d images restored with deleted ones", n)
	} else if got, _ := os.ReadFile(filepath.Join(dir, "two.png")); string(got) != "picture two" {
		t.Fatalf("restored deleted image differs: %q", got)
	}

	// A lost disk must not empty the copy in Drive.
	kept := images
	images = t.TempDir()
	sync(start.AddDate(0, 0, 100))
	images = filepath.Join(images, "missing")
	sync(start.AddDate(0, 0, 101))
	if remote("abc_-1.jpg.enc") != 1 || remote(gone) != 1 {
		t.Fatal("an empty uploads folder changed the copy in Drive")
	}
	images = kept

	// An image that comes back is not uploaded again.
	save("two.png", "picture two", old)
	sync(start.AddDate(0, 0, 2))
	if remote("two.png.enc") != 1 || remote(gone) != 0 {
		t.Fatalf("returned image: %v", fake.files)
	}
	os.Remove(filepath.Join(images, "two.png"))
	sync(start.AddDate(0, 0, 3))
	gone = "two.png.enc.deleted-20270102"
	sync(start.AddDate(0, 0, 33))
	if remote(gone) != 1 {
		t.Fatal("deleted image removed too early")
	}
	sync(start.AddDate(0, 0, 34))
	if remote(gone) != 0 || remote("abc_-1.jpg.enc") != 1 {
		t.Fatalf("after the retention time: %v", fake.files)
	}

	// Names that did not come from the forum are never written to disk.
	for _, name := range []string{"../evil.png.enc", "a/b.png.enc", ".hidden.png.enc", "x.html.enc", "two.png.enc.deleted-soon"} {
		if _, _, ok := driveImage(name); ok {
			t.Fatalf("%q accepted", name)
		}
	}
}
