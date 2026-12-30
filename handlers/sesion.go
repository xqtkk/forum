package handlers

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"forum/serverconfig"
	"net/http"
	"strings"
	"time"
)

func sessionLifetime() time.Duration {
	lifetime, err := serverconfig.SessionLifetime()
	if err != nil {
		return 24 * time.Hour
	}
	return lifetime
}

func sessionLifetimeSeconds() int {
	return int(sessionLifetime().Seconds())
}

func randomSessionID() string {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		panic(err)
	}
	id[6] = id[6]&0x0f | 0x40
	id[8] = id[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[0:4], id[4:6], id[6:8], id[8:10], id[10:16])
}

func randomToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}
func sessionCookie(r *http.Request, value string, age int) *http.Cookie {
	return &http.Cookie{Name: "session_id", Value: value, Path: "/", HttpOnly: true, Secure: secureRequest(r), SameSite: http.SameSiteLaxMode, MaxAge: age, Expires: time.Now().Add(time.Duration(age) * time.Second)}
}
func GetSessionID(w http.ResponseWriter, r *http.Request) (*http.Cookie, error) {
	cookie, err := r.Cookie("session_id")
	if err != nil || cookie.Value == "" {
		cookie = sessionCookie(r, randomToken(), sessionLifetimeSeconds())
		http.SetCookie(w, cookie)
	}
	return cookie, nil
}

type sessionUser struct {
	ID          int
	Initial     string
	AvatarPath  string
	Name        string
	Role        string
	BannedUntil string // UTC "2006-01-02 15:04:05"; empty when not banned
}

func lookupSession(token string) (sessionUser, bool) { return lookupSessionRequest(nil, token) }
func lookupSessionRequest(r *http.Request, token string) (sessionUser, bool) {
	db, release, err := requestDB(r)
	if err != nil {
		return sessionUser{}, false
	}
	defer release()
	var user sessionUser
	var username, lastSeen string
	err = db.QueryRow(`SELECT u.id,u.username,u.avatar_path,u.role,CASE WHEN u.banned_until>CURRENT_TIMESTAMP THEN u.banned_until ELSE '' END,COALESCE(s.last_seen,'') FROM sessions s JOIN users u ON u.id=s.user_id WHERE s.session_id=? AND s.expires_at>CURRENT_TIMESTAMP`, token).Scan(&user.ID, &username, &user.AvatarPath, &user.Role, &user.BannedUntil, &lastSeen)
	if err != nil {
		return sessionUser{}, false
	}
	// Keep "last active" for the sessions list, writing at most every few minutes.
	if r != nil {
		if t, ok := parseUTC(lastSeen); !ok || time.Since(t) > lastSeenStep {
			_, _ = db.Exec("UPDATE sessions SET last_seen=?, ip=? WHERE session_id=?", time.Now().UTC().Format("2006-01-02 15:04:05"), ClientIP(r), token)
		}
	}
	user.Name = username
	for _, initial := range username {
		user.Initial = strings.ToUpper(string(initial))
		break
	}
	return user, true
}

// startSession signs the browser in. An account may be signed in on several
// devices at once; past maxSessions the least recently used sign-in ends.
// A sign-in from a browser the account never used before is reported to the
// owner by email.
func startSession(w http.ResponseWriter, r *http.Request, userID int) error {
	_, err := newSession(w, r, userID)
	return err
}

// newSession is startSession returning the new session's token.
func newSession(w http.ResponseWriter, r *http.Request, userID int) (string, error) {
	db, release, err := requestDB(r)
	if err != nil {
		return "", err
	}
	defer release()
	tx, err := db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("DELETE FROM sessions WHERE expires_at<=CURRENT_TIMESTAMP"); err != nil {
		return "", err
	}
	// Replacing this browser's own earlier sign-in, if any.
	if old, err := r.Cookie("session_id"); err == nil && old.Value != "" {
		if _, err = tx.Exec("DELETE FROM sessions WHERE session_id=?", old.Value); err != nil {
			return "", err
		}
	}
	if _, err = tx.Exec(`DELETE FROM sessions WHERE user_id=?1 AND id NOT IN
		(SELECT id FROM sessions WHERE user_id=?1 ORDER BY COALESCE(last_seen,created_at,'') DESC, id DESC LIMIT ?2)`, userID, maxSessions-1); err != nil {
		return "", err
	}
	token := randomSessionID()
	now := time.Now().UTC()
	expires := now.Add(sessionLifetime()).Format("2006-01-02 15:04:05")
	ua := r.UserAgent()
	if len(ua) > 400 {
		ua = ua[:400]
	}
	stamp := now.Format("2006-01-02 15:04:05")
	if _, err = tx.Exec("INSERT INTO sessions(session_id,user_id,expires_at,created_at,last_seen,ip,user_agent) VALUES(?,?,?,?,?,?,?)", token, userID, expires, stamp, stamp, ClientIP(r), ua); err != nil {
		return "", err
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	http.SetCookie(w, sessionCookie(r, token, sessionLifetimeSeconds()))
	if rememberDevice(w, r, db, userID) {
		sendLoginAlert(db, userID, deviceLabel(langOf(w), ua), ClientIP(r))
	}
	return token, nil
}
