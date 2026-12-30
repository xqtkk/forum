package handlers

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"database/sql"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"forum/qr"
	"html/template"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Time-based one-time passwords (RFC 6238): 6 digits, 30-second steps,
// HMAC-SHA1 — what Google Authenticator, Aegis, 1Password and others use.
const (
	totpPeriod        = 30
	totpDigits        = 6
	recoveryCodeCount = 10
	challengeAttempts = 5
	challengeLifetime = 5 * time.Minute
	challengeCookie   = "login_challenge"
)

var totpEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

// newTOTPSecret returns a random 160-bit secret in base32.
func newTOTPSecret() string {
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return totpEncoding.EncodeToString(b)
}

// totpCode is the code for one 30-second step.
func totpCode(secret []byte, step int64) string {
	var counter [8]byte
	binary.BigEndian.PutUint64(counter[:], uint64(step))
	mac := hmac.New(sha1.New, secret)
	mac.Write(counter[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	value := binary.BigEndian.Uint32(sum[offset:offset+4]) & 0x7fffffff
	return fmt.Sprintf("%0*d", totpDigits, value%1000000)
}

// checkTOTP accepts the code for now or one step either side (clocks
// drift), but never a step at or before lastStep, so a code works once.
func checkTOTP(secretText, code string, lastStep int64, now time.Time) (int64, bool) {
	code = strings.Join(strings.Fields(code), "")
	secret, err := totpEncoding.DecodeString(strings.ToUpper(secretText))
	if err != nil || len(code) != totpDigits || len(secret) == 0 {
		return 0, false
	}
	current := now.Unix() / totpPeriod
	for _, step := range []int64{current - 1, current, current + 1} {
		if step > lastStep && subtle.ConstantTimeCompare([]byte(totpCode(secret, step)), []byte(code)) == 1 {
			return step, true
		}
	}
	return 0, false
}

// otpauthURI is the link authenticator apps read from the QR code.
func otpauthURI(account, secret string) string {
	issuer := "Forum"
	label := url.PathEscape(issuer + ":" + account)
	return "otpauth://totp/" + label + "?secret=" + secret + "&issuer=" + url.QueryEscape(issuer) + "&algorithm=SHA1&digits=6&period=30"
}

// newRecoveryCodes makes one-use codes like "k7qm-x3vd" for a lost phone.
func newRecoveryCodes() []string {
	const alphabet = "abcdefghjkmnpqrstuvwxyz23456789"
	codes := make([]string, recoveryCodeCount)
	for i := range codes {
		b := make([]byte, 8)
		if _, err := rand.Read(b); err != nil {
			panic(err)
		}
		for j := range b {
			b[j] = alphabet[int(b[j])%len(alphabet)]
		}
		codes[i] = string(b[:4]) + "-" + string(b[4:])
	}
	return codes
}

func normalizeRecoveryCode(code string) string {
	code = strings.ToLower(strings.Join(strings.Fields(code), ""))
	code = strings.ReplaceAll(code, "-", "")
	if len(code) != 8 {
		return ""
	}
	return code[:4] + "-" + code[4:]
}

func saveRecoveryCodes(tx *sql.Tx, userID int, codes []string) error {
	if _, err := tx.Exec("DELETE FROM recovery_codes WHERE user_id=?", userID); err != nil {
		return err
	}
	for _, code := range codes {
		if _, err := tx.Exec("INSERT INTO recovery_codes(user_id,code_hash) VALUES(?,?)", userID, tokenHash(code)); err != nil {
			return err
		}
	}
	return nil
}

type twoFactorState struct {
	Secret   string
	Enabled  bool
	LastStep int64
}

func loadTwoFactor(db *sql.DB, userID int) (twoFactorState, error) {
	var s twoFactorState
	err := db.QueryRow("SELECT totp_secret,totp_enabled,totp_last_step FROM users WHERE id=?", userID).Scan(&s.Secret, &s.Enabled, &s.LastStep)
	return s, err
}

// verifySecondFactor checks an authenticator code, or else uses up a
// recovery code. It records the step so the same code cannot be replayed.
func verifySecondFactor(db *sql.DB, userID int, code string) (bool, error) {
	s, err := loadTwoFactor(db, userID)
	if err != nil || !s.Enabled {
		return false, err
	}
	if step, ok := checkTOTP(s.Secret, code, s.LastStep, time.Now()); ok {
		res, err := db.Exec("UPDATE users SET totp_last_step=? WHERE id=? AND totp_last_step<?", step, userID, step)
		if err != nil {
			return false, err
		}
		n, _ := res.RowsAffected()
		return n == 1, nil
	}
	if recovery := normalizeRecoveryCode(code); recovery != "" {
		res, err := db.Exec("DELETE FROM recovery_codes WHERE user_id=? AND code_hash=?", userID, tokenHash(recovery))
		if err != nil {
			return false, err
		}
		n, _ := res.RowsAffected()
		return n == 1, nil
	}
	return false, nil
}

// beginSignIn finishes a sign-in whose first step passed: accounts with
// two-factor authentication go to the code page, the rest are signed in.
func beginSignIn(w http.ResponseWriter, r *http.Request, db *sql.DB, userID int) {
	target, err := signInNextStep(w, r, db, userID)
	if err != nil {
		ErrorHandler(w, "Unable to sign in", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// signInNextStep signs the user in, or for an account with two-factor
// authentication starts the code step, and returns the page to go to.
func signInNextStep(w http.ResponseWriter, r *http.Request, db *sql.DB, userID int) (string, error) {
	var enabled bool
	if err := db.QueryRow("SELECT totp_enabled FROM users WHERE id=?", userID).Scan(&enabled); err != nil {
		return "", err
	}
	if !enabled {
		if err := startSession(w, r, userID); err != nil {
			return "", err
		}
		return "/", nil
	}
	token := randomToken()
	expires := time.Now().UTC().Add(challengeLifetime).Format("2006-01-02 15:04:05")
	_, _ = db.Exec("DELETE FROM login_challenges WHERE expires_at<=CURRENT_TIMESTAMP OR user_id=?", userID)
	if _, err := db.Exec("INSERT INTO login_challenges(token_hash,user_id,expires_at) VALUES(?,?,?)", tokenHash(token), userID, expires); err != nil {
		return "", err
	}
	http.SetCookie(w, &http.Cookie{Name: challengeCookie, Value: token, Path: "/login/2fa", HttpOnly: true, Secure: secureRequest(r), SameSite: http.SameSiteLaxMode, MaxAge: int(challengeLifetime.Seconds())})
	return "/login/2fa", nil
}

// LoginTwoFactorHandler asks for the code after the password (or provider
// sign-in) was accepted.
func LoginTwoFactorHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		ErrorHandler(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	cookie, err := r.Cookie(challengeCookie)
	if err != nil || cookie.Value == "" {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	db, release, err := requestDB(r)
	if err != nil {
		ErrorHandler(w, "Database error", http.StatusInternalServerError)
		return
	}
	defer release()
	var userID, attempts int
	err = db.QueryRow("SELECT user_id,attempts FROM login_challenges WHERE token_hash=? AND expires_at>CURRENT_TIMESTAMP", tokenHash(cookie.Value)).Scan(&userID, &attempts)
	if err != nil {
		clearChallenge(w, r)
		renderAuth(w, "login.html", http.StatusUnauthorized, authForm{Check: "That sign-in took too long. Enter your password again."})
		return
	}
	if r.Method == http.MethodGet {
		renderAuth(w, "login_2fa.html", http.StatusOK, authForm{})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err = r.ParseForm(); err != nil {
		ErrorHandler(w, "Invalid form", http.StatusBadRequest)
		return
	}
	// The try is counted before the code is checked, so that tries sent at the
	// same moment cannot get past the limit.
	err = db.QueryRow("UPDATE login_challenges SET attempts=attempts+1 WHERE token_hash=? AND attempts<? RETURNING attempts", tokenHash(cookie.Value), challengeAttempts).Scan(&attempts)
	if err == sql.ErrNoRows {
		clearChallenge(w, r)
		renderAuth(w, "login.html", http.StatusUnauthorized, authForm{Check: "Too many wrong codes. Enter your password again."})
		return
	}
	if err != nil {
		ErrorHandler(w, "Unable to check the code", http.StatusInternalServerError)
		return
	}
	ok, err := verifySecondFactor(db, userID, r.FormValue("code"))
	if err != nil {
		ErrorHandler(w, "Unable to check the code", http.StatusInternalServerError)
		return
	}
	if !ok {
		if attempts >= challengeAttempts {
			_, _ = db.Exec("DELETE FROM login_challenges WHERE token_hash=?", tokenHash(cookie.Value))
			clearChallenge(w, r)
			renderAuth(w, "login.html", http.StatusUnauthorized, authForm{Check: "Too many wrong codes. Enter your password again."})
			return
		}
		renderAuth(w, "login_2fa.html", http.StatusUnauthorized, authForm{Check: fmt.Sprintf("That code is not right. %d tries left.", challengeAttempts-attempts)})
		return
	}
	_, _ = db.Exec("DELETE FROM login_challenges WHERE user_id=?", userID)
	clearChallenge(w, r)
	if err = startSession(w, r, userID); err != nil {
		ErrorHandler(w, "Unable to create session", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func clearChallenge(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: challengeCookie, Value: "", Path: "/login/2fa", HttpOnly: true, Secure: secureRequest(r), SameSite: http.SameSiteLaxMode, MaxAge: -1})
}

// TwoFactorHandler sets up, shows and turns off two-factor authentication
// from the settings page. Every change asks for the password or a code.
func TwoFactorHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		twoFactorSetupPage(w, r)
		return
	}
	v, h, ok := settingsForm(w, r)
	if !ok {
		return
	}
	defer h.release()
	state, err := loadTwoFactor(h.DB, v.ID)
	if err != nil {
		ErrorHandler(w, "Unable to read account", http.StatusInternalServerError)
		return
	}
	switch r.FormValue("action") {
	case "start":
		if state.Enabled {
			http.Redirect(w, r, "/settings", http.StatusSeeOther)
			return
		}
		if !checkPassword(h.DB, v.ID, r.FormValue("current_password")) {
			settingsError(w, r, "wrong-password")
			return
		}
		if _, err = h.Exec("UPDATE users SET totp_secret=?, totp_enabled=0, totp_last_step=0 WHERE id=?", newTOTPSecret(), v.ID); err != nil {
			ErrorHandler(w, "Unable to start setup", http.StatusInternalServerError)
			return
		}
		http.Redirect(w, r, "/account/2fa", http.StatusSeeOther)
	case "enable":
		if state.Enabled || state.Secret == "" {
			http.Redirect(w, r, "/settings", http.StatusSeeOther)
			return
		}
		step, valid := checkTOTP(state.Secret, r.FormValue("code"), 0, time.Now())
		if !valid {
			http.Redirect(w, r, "/account/2fa?error=code", http.StatusSeeOther)
			return
		}
		codes := newRecoveryCodes()
		tx, err := h.Begin()
		if err != nil {
			ErrorHandler(w, "Database error", http.StatusInternalServerError)
			return
		}
		defer tx.Rollback()
		if _, err = tx.Exec("UPDATE users SET totp_enabled=1, totp_last_step=? WHERE id=?", step, v.ID); err == nil {
			err = saveRecoveryCodes(tx, v.ID, codes)
		}
		if err == nil {
			err = tx.Commit()
		}
		if err != nil {
			ErrorHandler(w, "Unable to turn on two-factor authentication", http.StatusInternalServerError)
			return
		}
		showRecoveryCodes(w, r, h.DB, v, codes, true)
	case "codes":
		if !state.Enabled {
			http.Redirect(w, r, "/settings", http.StatusSeeOther)
			return
		}
		if ok, err := verifySecondFactor(h.DB, v.ID, r.FormValue("code")); err != nil || !ok {
			settingsError(w, r, "wrong-code")
			return
		}
		codes := newRecoveryCodes()
		tx, err := h.Begin()
		if err != nil {
			ErrorHandler(w, "Database error", http.StatusInternalServerError)
			return
		}
		defer tx.Rollback()
		if err = saveRecoveryCodes(tx, v.ID, codes); err == nil {
			err = tx.Commit()
		}
		if err != nil {
			ErrorHandler(w, "Unable to make new recovery codes", http.StatusInternalServerError)
			return
		}
		showRecoveryCodes(w, r, h.DB, v, codes, false)
	case "disable":
		if !state.Enabled {
			http.Redirect(w, r, "/settings", http.StatusSeeOther)
			return
		}
		if !checkPassword(h.DB, v.ID, r.FormValue("current_password")) {
			settingsError(w, r, "wrong-password")
			return
		}
		if ok, err := verifySecondFactor(h.DB, v.ID, r.FormValue("code")); err != nil || !ok {
			settingsError(w, r, "wrong-code")
			return
		}
		if _, err = h.Exec("UPDATE users SET totp_secret='', totp_enabled=0, totp_last_step=0 WHERE id=?", v.ID); err == nil {
			_, err = h.Exec("DELETE FROM recovery_codes WHERE user_id=?", v.ID)
		}
		if err != nil {
			ErrorHandler(w, "Unable to turn off two-factor authentication", http.StatusInternalServerError)
			return
		}
		http.Redirect(w, r, "/settings?notice=2fa-off", http.StatusSeeOther)
	default:
		ErrorHandler(w, "Unknown action", http.StatusBadRequest)
	}
}

func twoFactorSetupPage(w http.ResponseWriter, r *http.Request) {
	v, ok := signedInViewer(w, r)
	if !ok {
		return
	}
	db, release, err := requestDB(r)
	if err != nil {
		ErrorHandler(w, "Database error", http.StatusInternalServerError)
		return
	}
	defer release()
	state, err := loadTwoFactor(db, v.ID)
	if err != nil || state.Enabled || state.Secret == "" {
		http.Redirect(w, r, "/settings", http.StatusSeeOther)
		return
	}
	data, err := pageData(db, v)
	if err != nil {
		ErrorHandler(w, "Unable to load the page", http.StatusInternalServerError)
		return
	}
	uri := otpauthURI(v.Name, state.Secret)
	code, err := qr.Encode(uri)
	if err != nil {
		ErrorHandler(w, "Unable to draw the QR code", http.StatusInternalServerError)
		return
	}
	// The SVG is built from our own modules and an escaped label only.
	data["QR"] = template.HTML(code.SVG("QR code for your authenticator app"))
	// Our own otpauth: link; html/template refuses unknown schemes otherwise.
	data["URI"], data["AccountName"] = template.URL(uri), v.Name
	var grouped []string
	for i := 0; i < len(state.Secret); i += 4 {
		grouped = append(grouped, state.Secret[i:min(i+4, len(state.Secret))])
	}
	data["Secret"] = strings.Join(grouped, " ")
	if r.URL.Query().Get("error") == "code" {
		data["Error"] = "That code did not match. Check the time on your phone and try the newest code."
	}
	w.Header().Set("Cache-Control", "no-store")
	renderPage(w, "two_factor.html", data)
}

func showRecoveryCodes(w http.ResponseWriter, r *http.Request, db *sql.DB, v viewer, codes []string, justEnabled bool) {
	data, err := pageData(db, v)
	if err != nil {
		ErrorHandler(w, "Unable to load the page", http.StatusInternalServerError)
		return
	}
	data["RecoveryCodes"], data["JustEnabled"] = codes, justEnabled
	w.Header().Set("Cache-Control", "no-store")
	renderPage(w, "two_factor.html", data)
}
