package handlers

import (
	"database/sql"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	// maxSessions is how many sign-ins one account keeps; the oldest go first.
	maxSessions = 20
	// deviceCookie marks a browser that has signed in before. Its value is
	// random and only its hash is stored, next to each account it was used for.
	deviceCookie   = "device_id"
	deviceLifetime = 400 * 24 * time.Hour
	// lastSeenStep is how stale a session's "last active" may get before a
	// request writes a new one, so reading pages does not write on every hit.
	lastSeenStep = 5 * time.Minute
)

// describeAgent turns a User-Agent header into a browser and an operating
// system people recognise ("Chrome", "Windows"). Unknown parts are "".
func describeAgent(ua string) (browser, system string) {
	has := func(s string) bool { return strings.Contains(ua, s) }
	switch {
	case has("YaBrowser/"):
		browser = "Yandex Browser"
	case has("Edg/") || has("EdgA/") || has("EdgiOS/"):
		browser = "Edge"
	case has("OPR/") || has("Opera"):
		browser = "Opera"
	case has("SamsungBrowser/"):
		browser = "Samsung Internet"
	case has("Firefox/") || has("FxiOS/"):
		browser = "Firefox"
	case has("Chrome/") || has("CriOS/"):
		browser = "Chrome"
	case has("Safari/"):
		browser = "Safari"
	case has("curl/"):
		browser = "curl"
	}
	switch {
	case has("Windows"):
		system = "Windows"
	case has("iPhone") || has("iPad") || has("iPod"):
		system = "iOS"
	case has("Android"):
		system = "Android"
	case has("Mac OS X") || has("Macintosh"):
		system = "macOS"
	case has("CrOS"):
		system = "ChromeOS"
	case has("Linux"):
		system = "Linux"
	}
	return browser, system
}

// deviceLabel is "Chrome on Windows", or as much of it as is known.
func deviceLabel(lang, ua string) string {
	browser, system := describeAgent(ua)
	switch {
	case browser != "" && system != "":
		return translate(lang, "%s on %s", browser, system)
	case browser != "":
		return browser
	case system != "":
		return system
	}
	return translate(lang, "Unknown device")
}

// rememberDevice records that this browser signed in to the account and
// reports whether it is new for an account that had signed in elsewhere
// before (the first browser an account ever uses is not "new").
func rememberDevice(w http.ResponseWriter, r *http.Request, db *sql.DB, userID int) bool {
	token := ""
	if c, err := r.Cookie(deviceCookie); err == nil && len(c.Value) >= 32 && len(c.Value) <= 64 {
		token = c.Value
	} else {
		token = randomToken()
	}
	http.SetCookie(w, &http.Cookie{Name: deviceCookie, Value: token, Path: "/", HttpOnly: true, Secure: secureRequest(r), SameSite: http.SameSiteLaxMode, MaxAge: int(deviceLifetime.Seconds())})
	hash := tokenHash(token)
	var known, any int
	if err := db.QueryRow("SELECT COUNT(*) FILTER (WHERE device_hash=?), COUNT(*) FROM known_devices WHERE user_id=?", hash, userID).Scan(&known, &any); err != nil {
		return false
	}
	if _, err := db.Exec(`INSERT INTO known_devices(user_id,device_hash) VALUES(?,?)
		ON CONFLICT(user_id,device_hash) DO UPDATE SET last_seen=CURRENT_TIMESTAMP`, userID, hash); err != nil {
		return false
	}
	return known == 0 && any > 0
}

// sendLoginAlert emails the owner about a sign-in from a browser the account
// has not used before. It runs in the background so signing in never waits
// for the mail server.
var sendLoginAlert = func(db *sql.DB, userID int, label, ip string) {
	if !mailConfigured() {
		return
	}
	var email, name, lang string
	var on bool
	if err := db.QueryRow("SELECT email,username,lang,login_alerts FROM users WHERE id=? AND deleted_at IS NULL", userID).Scan(&email, &name, &lang, &on); err != nil || !on {
		return
	}
	when := time.Now().UTC().Format("2006-01-02 15:04") + " UTC"
	subject := translate(lang, "New sign-in to your Forum account")
	body := translate(lang, "Hello %s,\n\nYour account was just signed in to from a browser it has not used before:\n\n  Device: %s\n  IP address: %s\n  Time: %s\n\nIf this was you, there is nothing to do.\nIf it was not, end that sign-in and change your password now:\n%s\n", name, label, ip, when, baseURL()+"/settings#sessions")
	go func() {
		if err := sendAccountMail(email, subject, body); err != nil {
			log.Printf("sign-in alert for user %d not sent: %v", userID, err)
		}
	}()
}

// sessionInfo is one sign-in as the settings page lists it.
type sessionInfo struct {
	ID       int
	Device   string
	IP       string
	Started  string
	LastSeen string
	Current  bool
}

// listSessions returns the account's live sign-ins, the current one first.
func listSessions(db *sql.DB, lang string, userID int, current string) ([]sessionInfo, error) {
	rows, err := db.Query(`SELECT id,session_id,user_agent,ip,COALESCE(created_at,''),COALESCE(last_seen,created_at,'')
		FROM sessions WHERE user_id=? AND expires_at>CURRENT_TIMESTAMP ORDER BY session_id=? DESC, COALESCE(last_seen,created_at) DESC`, userID, current)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []sessionInfo
	for rows.Next() {
		var s sessionInfo
		var token, ua string
		if err = rows.Scan(&s.ID, &token, &ua, &s.IP, &s.Started, &s.LastSeen); err != nil {
			return nil, err
		}
		s.Device, s.Current = deviceLabel(lang, ua), token == current
		list = append(list, s)
	}
	return list, rows.Err()
}

// SessionsHandler ends one sign-in ("action=end", "id") or every sign-in
// but this one ("action=others"), and turns sign-in emails on or off
// ("action=alerts").
func SessionsHandler(w http.ResponseWriter, r *http.Request) {
	v, h, ok := settingsForm(w, r)
	if !ok {
		return
	}
	defer h.release()
	current := ""
	if c, err := r.Cookie("session_id"); err == nil {
		current = c.Value
	}
	var err error
	notice := "sessions"
	switch r.FormValue("action") {
	case "end":
		id, convErr := strconv.Atoi(r.FormValue("id"))
		if convErr != nil {
			ErrorHandler(w, "Invalid session", http.StatusBadRequest)
			return
		}
		_, err = h.Exec("DELETE FROM sessions WHERE id=? AND user_id=? AND session_id<>?", id, v.ID, current)
	case "others":
		err = endOtherSessions(h.DB, v.ID, current)
	case "alerts":
		_, err = h.Exec("UPDATE users SET login_alerts=? WHERE id=?", r.FormValue("login_alerts") == "on", v.ID)
		notice = "alerts"
	default:
		ErrorHandler(w, "Unknown action", http.StatusBadRequest)
		return
	}
	if err != nil {
		ErrorHandler(w, "Unable to update sessions", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/settings?notice="+notice+"#sessions", http.StatusSeeOther)
}

// endOtherSessions signs the account out everywhere except the given session.
func endOtherSessions(db *sql.DB, userID int, keep string) error {
	_, err := db.Exec("DELETE FROM sessions WHERE user_id=? AND session_id<>?", userID, keep)
	return err
}
