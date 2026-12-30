package serverconfig

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBackupEncryption(t *testing.T) {
	key, err := ParseBackupKey(NewBackupKey())
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for _, size := range []int{0, 5, backupChunkSize, backupChunkSize + 1, 3*backupChunkSize - 7} {
		plain := make([]byte, size)
		rand.Read(plain)
		src, enc, dec := filepath.Join(dir, "a.db"), filepath.Join(dir, "a.enc"), filepath.Join(dir, "b.db")
		os.WriteFile(src, plain, 0o600)
		os.Remove(dec)
		if err := EncryptBackup(src, enc, key); err != nil {
			t.Fatal(err)
		}
		sealed, _ := os.ReadFile(enc)
		if size > 16 && bytes.Contains(sealed, plain[:16]) {
			t.Fatal("plaintext visible in the encrypted file")
		}
		if err := DecryptBackup(enc, dec, key); err != nil {
			t.Fatalf("size %d: %v", size, err)
		}
		if got, _ := os.ReadFile(dec); !bytes.Equal(got, plain) {
			t.Fatalf("size %d: round trip differs", size)
		}
		os.Remove(dec)
		other, _ := ParseBackupKey(NewBackupKey())
		if DecryptBackup(enc, dec, other) == nil {
			t.Fatal("wrong key accepted")
		}
		if _, err := os.Stat(dec); err == nil {
			t.Fatal("partial output left after a failed decryption")
		}
		if size > backupChunkSize {
			// Dropping the last piece must be noticed.
			os.WriteFile(enc, sealed[:len(backupMagic)+backupPrefixLen+backupChunkSize+16], 0o600)
			if DecryptBackup(enc, dec, key) == nil {
				t.Fatal("cut-off backup accepted")
			}
			os.Remove(dec)
		}
	}
	if _, err := ParseBackupKey("short"); err == nil {
		t.Fatal("bad key accepted")
	}
}

type fakeDrive struct {
	sync.Mutex
	files   map[string]map[string]string // id → name, parent, mime, size
	nextID  int
	uploads map[string]map[string]string // upload session → metadata
	refresh string
}

func (f *fakeDrive) id() string { f.nextID++; return "id" + string(rune('A'+f.nextID)) }

func (f *fakeDrive) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.Lock()
	defer f.Unlock()
	writeJSON := func(v interface{}) { json.NewEncoder(w).Encode(v) }
	switch {
	case r.URL.Path == "/token":
		r.ParseForm()
		if r.Form.Get("refresh_token") != f.refresh {
			w.WriteHeader(400)
			w.Write([]byte(`{"error":"invalid_grant"}`))
			return
		}
		writeJSON(map[string]string{"access_token": "AT"})
		return
	}
	if r.Header.Get("Authorization") != "Bearer AT" && !strings.HasPrefix(r.URL.Path, "/session/") {
		w.WriteHeader(401)
		return
	}
	switch {
	case r.Method == "GET" && r.URL.Path == "/drive/v3/files":
		q := r.URL.Query().Get("q")
		var out []map[string]string
		for id, file := range f.files {
			match := true
			if strings.Contains(q, "name='") {
				name := strings.SplitN(strings.SplitN(q, "name='", 2)[1], "'", 2)[0]
				match = match && file["name"] == name
			}
			if strings.Contains(q, "' in parents") {
				parent := strings.SplitN(strings.SplitN(q, "' in parents", 2)[0], "'", -1)
				match = match && file["parent"] == parent[len(parent)-1]
			}
			if match {
				out = append(out, map[string]string{"id": id, "name": file["name"]})
			}
		}
		writeJSON(map[string]interface{}{"files": out})
	case r.Method == "POST" && r.URL.Path == "/drive/v3/files":
		var meta map[string]interface{}
		json.NewDecoder(r.Body).Decode(&meta)
		id := f.id()
		f.files[id] = map[string]string{"name": meta["name"].(string), "mime": meta["mimeType"].(string)}
		if parents, ok := meta["parents"].([]interface{}); ok {
			f.files[id]["parent"] = parents[0].(string)
		}
		writeJSON(map[string]string{"id": id})
	case r.Method == "POST" && r.URL.Path == "/upload/drive/v3/files":
		var meta map[string]interface{}
		json.NewDecoder(r.Body).Decode(&meta)
		session := f.id()
		f.uploads[session] = map[string]string{"name": meta["name"].(string), "parent": meta["parents"].([]interface{})[0].(string)}
		w.Header().Set("Location", "http://"+r.Host+"/session/"+session)
		w.WriteHeader(200)
	case r.Method == "PUT" && strings.HasPrefix(r.URL.Path, "/session/"):
		meta := f.uploads[strings.TrimPrefix(r.URL.Path, "/session/")]
		body, _ := io.ReadAll(r.Body)
		id := f.id()
		meta["size"] = string(rune(len(body)))
		meta["data"] = string(body)
		f.files[id] = meta
		writeJSON(map[string]string{"id": id})
	case r.Method == "GET" && r.URL.Query().Get("alt") == "media":
		w.Write([]byte(f.files[strings.TrimPrefix(r.URL.Path, "/drive/v3/files/")]["data"]))
	case r.Method == "PATCH" && strings.HasPrefix(r.URL.Path, "/drive/v3/files/"):
		var meta map[string]string
		json.NewDecoder(r.Body).Decode(&meta)
		f.files[strings.TrimPrefix(r.URL.Path, "/drive/v3/files/")]["name"] = meta["name"]
		writeJSON(map[string]string{})
	case r.Method == "DELETE" && strings.HasPrefix(r.URL.Path, "/drive/v3/files/"):
		delete(f.files, strings.TrimPrefix(r.URL.Path, "/drive/v3/files/"))
		w.WriteHeader(204)
	default:
		w.WriteHeader(404)
	}
}

func TestGDriveUpload(t *testing.T) {
	fake := &fakeDrive{files: map[string]map[string]string{}, uploads: map[string]map[string]string{}, refresh: "RT"}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	oldToken, oldAPI, oldUpload := googleTokenURL, driveAPI, driveUploadAPI
	googleTokenURL, driveAPI, driveUploadAPI = srv.URL+"/token", srv.URL+"/drive/v3", srv.URL+"/upload/drive/v3"
	defer func() { googleTokenURL, driveAPI, driveUploadAPI = oldToken, oldAPI, oldUpload }()

	key, _ := ParseBackupKey(NewBackupKey())
	c := gdriveConfig{ClientID: "id", ClientSecret: "s", RefreshToken: "RT", Key: key, KeepDays: 30}
	dir := t.TempDir()
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	// An old copy already in Drive, inside the app's folder.
	fake.files["folder1"] = map[string]string{"name": driveFolderName, "mime": driveFolderMIME}
	fake.files["old"] = map[string]string{"name": "forum-20261101.db.enc", "parent": "folder1"}
	fake.files["recent"] = map[string]string{"name": "forum-20261220.db.enc", "parent": "folder1"}
	fake.files["note"] = map[string]string{"name": "notes.txt", "parent": "folder1"}

	path := filepath.Join(dir, "forum-20261230.db")
	secret := []byte("SQLite format 3 ... secret@example.com ...")
	os.WriteFile(path, secret, 0o600)
	if err := gdriveUpload(context.Background(), http.DefaultClient, c, path, now); err != nil {
		t.Fatal(err)
	}
	var uploaded map[string]string
	for _, f := range fake.files {
		if f["name"] == "forum-20261230.db.enc" {
			uploaded = f
		}
	}
	if uploaded == nil || uploaded["parent"] != "folder1" {
		t.Fatalf("not uploaded into the folder: %v", fake.files)
	}
	if strings.Contains(uploaded["data"], "secret@example.com") {
		t.Fatal("uploaded in plain text")
	}
	enc := filepath.Join(dir, "down.enc")
	os.WriteFile(enc, []byte(uploaded["data"]), 0o600)
	if err := DecryptBackup(enc, filepath.Join(dir, "restored.db"), key); err != nil {
		t.Fatal(err)
	}
	if _, ok := fake.files["old"]; ok {
		t.Fatal("copy older than 30 days kept")
	}
	if _, ok := fake.files["recent"]; !ok {
		t.Fatal("recent copy deleted")
	}
	if _, ok := fake.files["note"]; !ok {
		t.Fatal("a file that is not a backup was deleted")
	}
	if _, err := os.Stat(path + gdriveMarkerName); err != nil {
		t.Fatal("no marker after upload")
	}
	if _, err := os.Stat(path + ".enc.tmp"); err == nil {
		t.Fatal("temporary encrypted file left behind")
	}
	// Marker: nothing is sent twice.
	count := len(fake.files)
	gdriveUpload(context.Background(), http.DefaultClient, c, path, now)
	if len(fake.files) != count {
		t.Fatal("uploaded twice")
	}
	// A revoked sign-in gives an understandable error and no marker.
	path2 := filepath.Join(dir, "forum-20261231.db")
	os.WriteFile(path2, secret, 0o600)
	c.RefreshToken = "revoked"
	err := gdriveUpload(context.Background(), http.DefaultClient, c, path2, now)
	if err == nil || !strings.Contains(err.Error(), "gdrive-setup") {
		t.Fatalf("revoked token: %v", err)
	}
	// Without a folder, one is made.
	delete(fake.files, "folder1")
	c.RefreshToken = "RT"
	if err := gdriveUpload(context.Background(), http.DefaultClient, c, path2, now); err != nil {
		t.Fatal(err)
	}
	folders := 0
	for _, f := range fake.files {
		if f["mime"] == driveFolderMIME {
			folders++
		}
	}
	if folders != 1 {
		t.Fatalf("%d folders", folders)
	}
}

func TestGDriveConfigAndEnvFile(t *testing.T) {
	for _, k := range []string{"GDRIVE_CLIENT_ID", "GDRIVE_CLIENT_SECRET", "GDRIVE_REFRESH_TOKEN", "BACKUP_ENCRYPTION_KEY"} {
		t.Setenv(k, "")
	}
	if _, ok, err := gdriveFromEnv(); ok || err != nil {
		t.Fatal("unset config should be off")
	}
	t.Setenv("GDRIVE_CLIENT_ID", "x")
	if _, _, err := gdriveFromEnv(); err == nil {
		t.Fatal("partial config accepted")
	}
	t.Setenv("GDRIVE_CLIENT_SECRET", "y")
	t.Setenv("GDRIVE_REFRESH_TOKEN", "z")
	if _, _, err := gdriveFromEnv(); err == nil || !strings.Contains(err.Error(), "BACKUP_ENCRYPTION_KEY") {
		t.Fatalf("missing key: %v", err)
	}
	t.Setenv("BACKUP_ENCRYPTION_KEY", NewBackupKey())
	if _, ok, err := gdriveFromEnv(); !ok || err != nil {
		t.Fatal(err)
	}

	env := filepath.Join(t.TempDir(), "forum.env")
	os.WriteFile(env, []byte("\ufeff# comment\nFORUM_TEST_A=1\nFORUM_TEST_B=\"two words\"\n\nFORUM_TEST_C=from-file\n"), 0o600)
	t.Setenv("FORUM_TEST_C", "from-env")
	os.Unsetenv("FORUM_TEST_A")
	os.Unsetenv("FORUM_TEST_B")
	defer os.Unsetenv("FORUM_TEST_A")
	defer os.Unsetenv("FORUM_TEST_B")
	if err := LoadEnvFile(env); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("FORUM_TEST_A") != "1" || os.Getenv("FORUM_TEST_B") != "two words" || os.Getenv("FORUM_TEST_C") != "from-env" {
		t.Fatal("env file not applied correctly")
	}
	AppendEnvFile(env, "FORUM_TEST_A", "9")
	AppendEnvFile(env, "NEW_KEY", "v")
	raw, _ := os.ReadFile(env)
	if !strings.Contains(string(raw), "FORUM_TEST_A=9\n") || !strings.Contains(string(raw), "NEW_KEY=v\n") || strings.Count(string(raw), "FORUM_TEST_A") != 1 || !strings.Contains(string(raw), "# comment") {
		t.Fatalf("append: %q", raw)
	}
	if LoadEnvFile(filepath.Join(t.TempDir(), "missing.env")) != nil {
		t.Fatal("missing file is an error")
	}
}
