package handlers

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Tests never reach the real service; TestPwnedPasswords stands one up.
func init() { pwnedRangeURL = "" }

func TestPwnedPasswords(t *testing.T) {
	var asked string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.Path
		if r.Header.Get("Add-Padding") != "true" {
			t.Error("padding not requested")
		}
		w.Write([]byte("0000000000000000000000000000000000A:0\r\n" + strings.ToUpper(suffixOf("Password1!")) + ":2413\r\n"))
	}))
	defer srv.Close()
	old := pwnedRangeURL
	pwnedRangeURL = srv.URL + "/range/"
	defer func() { pwnedRangeURL = old }()
	if n := pwnedCount(context.Background(), "Password1!"); n != 2413 {
		t.Fatalf("count = %d", n)
	}
	if len(asked) != len("/range/")+5 {
		t.Fatalf("sent more than the 5-character prefix: %q", asked)
	}
	if n := pwnedCount(context.Background(), "Unique-Long-Passphrase-42!"); n != 0 {
		t.Fatalf("unleaked password counted %d", n)
	}
	// A service that is down never blocks anyone.
	pwnedRangeURL = "http://127.0.0.1:1/range/"
	if n := pwnedCount(context.Background(), "Password1!"); n != 0 {
		t.Fatal("unreachable service refused a password")
	}
}

func suffixOf(password string) string {
	sum := sha1.Sum([]byte(password))
	return hex.EncodeToString(sum[:])[5:]
}
