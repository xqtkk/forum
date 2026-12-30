package handlers

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

// pwnedRangeURL is Have I Been Pwned's Pwned Passwords range API. Only the
// first five characters of the password's SHA-1 hash are sent; the answer
// lists every leaked hash with that prefix and the match is found here, so
// neither the password nor its full hash leaves the server (k-anonymity).
// PWNED_PASSWORDS=off turns the check off, and an empty URL (tests) too.
var pwnedRangeURL = "https://api.pwnedpasswords.com/range/"

var pwnedClient = &http.Client{Timeout: 3 * time.Second}

// pwnedCount says how many times the password appears in known breaches.
// If the service cannot be reached the answer is 0: a slow or missing
// network must not stop people from signing up.
func pwnedCount(ctx context.Context, password string) int {
	if pwnedRangeURL == "" || os.Getenv("PWNED_PASSWORDS") == "off" || password == "" {
		return 0
	}
	sum := sha1.Sum([]byte(password))
	hash := strings.ToUpper(hex.EncodeToString(sum[:]))
	prefix, suffix := hash[:5], hash[5:]
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pwnedRangeURL+prefix, nil)
	if err != nil {
		return 0
	}
	// Padding hides from an eavesdropper how many hashes the prefix has.
	req.Header.Set("Add-Padding", "true")
	req.Header.Set("User-Agent", "forum-password-check")
	resp, err := pwnedClient.Do(req)
	if err != nil {
		return 0
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0
	}
	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		rest, count, ok := strings.Cut(line, ":")
		if ok && strings.EqualFold(rest, suffix) {
			n, _ := strconv.Atoi(count)
			return n
		}
	}
	return 0
}

// breachedPasswordMessage is the refusal for a leaked password, or "".
func breachedPasswordMessage(r *http.Request, lang, password string) string {
	n := pwnedCount(r.Context(), password)
	if n == 0 {
		return ""
	}
	return translate(lang, "This password has appeared in data breaches %d times, so attackers try it first. Choose a different one.", n)
}
