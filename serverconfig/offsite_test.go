package serverconfig

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSigV4KeyMatchesAWSExample(t *testing.T) {
	// From the AWS Signature Version 4 documentation.
	key := signingKey("wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY", "20120215", "us-east-1", "iam")
	if hex.EncodeToString(key) != "f4780e2d9f65fa895f9c67b32ce1baf0b0d8a43505a000a1a9e090d414db404d" {
		t.Fatalf("signing key %x", key)
	}
}

func TestOffsiteUploadOnceWithSignedRequest(t *testing.T) {
	var uploads int
	var got []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uploads++
		auth := r.Header.Get("Authorization")
		if r.Method != http.MethodPut || r.URL.Path != "/backups/forum/forum-20261229.db.gz" ||
			!strings.HasPrefix(auth, "AWS4-HMAC-SHA256 Credential=KEYID/") || !strings.Contains(auth, "/auto/s3/aws4_request") ||
			r.Header.Get("X-Amz-Content-Sha256") == "" {
			http.Error(w, "bad request "+r.URL.Path+" "+auth, 400)
			return
		}
		zr, err := gzip.NewReader(r.Body)
		if err != nil {
			http.Error(w, "not gzip", 400)
			return
		}
		got, _ = io.ReadAll(zr)
	}))
	defer server.Close()
	t.Setenv("BACKUP_S3_ENDPOINT", server.URL)
	t.Setenv("BACKUP_S3_BUCKET", "backups")
	t.Setenv("BACKUP_S3_ACCESS_KEY", "KEYID")
	t.Setenv("BACKUP_S3_SECRET_KEY", "secret")
	c, ok, err := offsiteFromEnv()
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	path := filepath.Join(t.TempDir(), "forum-20261229.db")
	os.WriteFile(path, []byte("SQLite format 3\x00 pretend database"), 0o600)
	for i := 0; i < 2; i++ {
		if err = uploadOffsite(context.Background(), server.Client(), c, path); err != nil {
			t.Fatal(err)
		}
	}
	if uploads != 1 || !bytes.HasPrefix(got, []byte("SQLite format 3")) {
		t.Fatalf("uploads %d, body %q", uploads, got)
	}
}

func TestOffsiteNeedsEverySetting(t *testing.T) {
	t.Setenv("BACKUP_S3_BUCKET", "backups")
	if _, _, err := offsiteFromEnv(); err == nil {
		t.Fatal("half a configuration was accepted")
	}
	t.Setenv("BACKUP_S3_ENDPOINT", "http://storage.example.com")
	t.Setenv("BACKUP_S3_ACCESS_KEY", "k")
	t.Setenv("BACKUP_S3_SECRET_KEY", "s")
	if _, _, err := offsiteFromEnv(); err == nil {
		t.Fatal("plain http to a remote host was accepted")
	}
}
