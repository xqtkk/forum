package handlers

import (
	"database/sql"
	"errors"
	"forum/database"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// settingsForm reads a small account form from a signed-in user.
func settingsForm(w http.ResponseWriter, r *http.Request) (viewer, *dbHandle, bool) {
	if r.Method != http.MethodPost {
		ErrorHandler(w, "Method not allowed", http.StatusMethodNotAllowed)
		return viewer{}, nil, false
	}
	v, ok := signedInViewer(w, r)
	if !ok {
		return viewer{}, nil, false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	if err := r.ParseForm(); err != nil {
		ErrorHandler(w, "Invalid form", http.StatusBadRequest)
		return viewer{}, nil, false
	}
	db, release, err := requestDB(r)
	if err != nil {
		ErrorHandler(w, "Database error", http.StatusInternalServerError)
		return viewer{}, nil, false
	}
	return v, &dbHandle{DB: db, release: release}, true
}

// checkPassword compares the user's current password. Accounts created
// through Google, GitHub or Discord have a random one they never saw; they
// set a real one through the reset-by-email link first.
func checkPassword(db *sql.DB, userID int, password string) bool {
	var hash string
	if err := db.QueryRow("SELECT password FROM users WHERE id=?", userID).Scan(&hash); err != nil {
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

func settingsError(w http.ResponseWriter, r *http.Request, code string) {
	http.Redirect(w, r, "/settings?settings="+code, http.StatusSeeOther)
}

// ChangePasswordHandler sets a new password after checking the current one.
func ChangePasswordHandler(w http.ResponseWriter, r *http.Request) {
	v, h, ok := settingsForm(w, r)
	if !ok {
		return
	}
	defer h.release()
	if !checkPassword(h.DB, v.ID, r.FormValue("current_password")) {
		settingsError(w, r, "wrong-password")
		return
	}
	password := r.FormValue("new_password")
	if password != r.FormValue("confirm_password") {
		settingsError(w, r, "mismatch")
		return
	}
	if err := validateCredentials(RegisterRequest{Email: "valid@example.test", Username: "valid_user", Password: password}); err != nil {
		settingsError(w, r, "weak-password")
		return
	}
	if pwnedCount(r.Context(), password) > 0 {
		settingsError(w, r, "pwned-password")
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		settingsError(w, r, "weak-password")
		return
	}
	if _, err = h.Exec("UPDATE users SET password=? WHERE id=?", string(hash), v.ID); err != nil {
		ErrorHandler(w, "Unable to update password", http.StatusInternalServerError)
		return
	}
	_, _ = h.Exec("DELETE FROM account_tokens WHERE user_id=? AND purpose='reset'", v.ID)
	// A fresh session; every other sign-in that knew the old password ends.
	token, err := newSession(w, r, v.ID)
	if err != nil {
		ErrorHandler(w, "Password changed. Sign in again.", http.StatusInternalServerError)
		return
	}
	_ = endOtherSessions(h.DB, v.ID, token)
	http.Redirect(w, r, "/settings?notice=password", http.StatusSeeOther)
}

// ChangeEmailHandler sends a confirmation link to a new address. The address
// changes only when that link is opened.
func ChangeEmailHandler(w http.ResponseWriter, r *http.Request) {
	v, h, ok := settingsForm(w, r)
	if !ok {
		return
	}
	defer h.release()
	email := strings.ToLower(strings.TrimSpace(r.FormValue("new_email")))
	if err := validateCredentials(RegisterRequest{Email: email, Username: "valid_user", Password: "Valid1!pass"}); err != nil {
		settingsError(w, r, "bad-email")
		return
	}
	if !checkPassword(h.DB, v.ID, r.FormValue("current_password")) {
		settingsError(w, r, "wrong-password")
		return
	}
	var current string
	var taken int
	if err := h.QueryRow("SELECT email FROM users WHERE id=?", v.ID).Scan(&current); err != nil {
		ErrorHandler(w, "Unable to read account", http.StatusInternalServerError)
		return
	}
	if strings.EqualFold(current, email) {
		settingsError(w, r, "same-email")
		return
	}
	if err := h.QueryRow("SELECT COUNT(*) FROM users WHERE LOWER(email)=LOWER(?)", email).Scan(&taken); err != nil || taken > 0 {
		settingsError(w, r, "email-taken")
		return
	}
	token := randomToken()
	expires := time.Now().UTC().Add(24 * time.Hour).Format("2006-01-02 15:04:05")
	if _, err := h.Exec("DELETE FROM email_changes WHERE user_id=?", v.ID); err != nil {
		ErrorHandler(w, "Database error", http.StatusInternalServerError)
		return
	}
	if _, err := h.Exec("INSERT INTO email_changes(token_hash,user_id,new_email,expires_at) VALUES(?,?,?,?)", tokenHash(token), v.ID, email, expires); err != nil {
		ErrorHandler(w, "Database error", http.StatusInternalServerError)
		return
	}
	body := "Someone asked to use this address for the Forum account " + v.Name + ".\n\nTo confirm, open:\n\n" + baseURL() + "/confirm-email?token=" + token + "\n\nThe link works for 24 hours. If this was not you, ignore this email.\n"
	if err := sendAccountMail(email, "Confirm your new Forum email", body); err != nil {
		log.Printf("email change delivery: %v", err)
		_, _ = h.Exec("DELETE FROM email_changes WHERE token_hash=?", tokenHash(token))
		ErrorHandler(w, "Email delivery is not configured or is temporarily unavailable", http.StatusServiceUnavailable)
		return
	}
	// The old address hears about it too, in case the account was taken over.
	_ = sendAccountMail(current, "Your Forum email is being changed", "A change of the email address on your Forum account "+v.Name+" to "+email+" was requested. If this was not you, reset your password now: "+baseURL()+"/forgot-password\n")
	http.Redirect(w, r, "/settings?notice=email-sent", http.StatusSeeOther)
}

// ConfirmEmailHandler finishes an email change from the link in the email.
func ConfirmEmailHandler(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("token")
	if r.Method == http.MethodGet {
		renderAccount(w, 200, "confirm-email", token, "", "")
		return
	}
	if r.Method != http.MethodPost {
		ErrorHandler(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	_ = r.ParseForm()
	token = r.FormValue("token")
	db, release, err := requestDB(r)
	if err != nil {
		ErrorHandler(w, "Database error", http.StatusInternalServerError)
		return
	}
	defer release()
	tx, err := db.Begin()
	if err != nil {
		ErrorHandler(w, "Database error", http.StatusInternalServerError)
		return
	}
	defer tx.Rollback()
	var userID int
	var email string
	if err = tx.QueryRow("DELETE FROM email_changes WHERE token_hash=? AND expires_at>CURRENT_TIMESTAMP RETURNING user_id,new_email", tokenHash(token)).Scan(&userID, &email); err != nil {
		renderAccount(w, 400, "confirm-email", "", "This link is invalid or expired. Request the change again from your profile.", "")
		return
	}
	if _, err = tx.Exec("UPDATE users SET email=?,email_verified=1 WHERE id=? AND deleted_at IS NULL", email, userID); err != nil {
		renderAccount(w, 409, "confirm-email", "", "That address is already used by another account.", "")
		return
	}
	if _, err = tx.Exec("DELETE FROM account_tokens WHERE user_id=?", userID); err != nil {
		ErrorHandler(w, "Database error", http.StatusInternalServerError)
		return
	}
	if err = tx.Commit(); err != nil {
		ErrorHandler(w, "Database error", http.StatusInternalServerError)
		return
	}
	renderAccount(w, 200, "done", "", "", "Your email address is now "+email+".")
}

// DeleteAccountHandler removes the signed-in user's account after they type
// their username to confirm.
func DeleteAccountHandler(w http.ResponseWriter, r *http.Request) {
	v, h, ok := settingsForm(w, r)
	if !ok {
		return
	}
	defer h.release()
	if strings.TrimSpace(r.FormValue("confirm_username")) != v.Name {
		settingsError(w, r, "confirm-delete")
		return
	}
	avatar := database.AvatarPath(h.DB, v.ID)
	name := v.Name
	if err := database.DeleteAccount(h.DB, v.ID); err != nil {
		if errors.Is(err, database.ErrLastAdmin) {
			settingsError(w, r, "last-admin")
			return
		}
		ErrorHandler(w, "Unable to delete the account", http.StatusInternalServerError)
		return
	}
	if strings.HasPrefix(avatar, "uploads/") && !strings.Contains(avatar, "..") {
		_ = os.Remove(avatar)
	}
	if v.IsStaff() {
		database.Audit(h.DB, v.ID, database.AuditAccountDeleted, "user", v.ID, name+" ("+v.Role+")")
	}
	http.SetCookie(w, sessionCookie(r, "", -1))
	renderAccount(w, 200, "done", "", "", "Your account was deleted. Your posts and comments stay on the forum without your name.")
}

// settingsMessages explain why an account form was refused.
var settingsMessages = map[string]string{
	"wrong-password": "The current password is not correct. If you signed up with Google, GitHub or Discord, set a password with “Reset password by email” first.",
	"mismatch":       "The new passwords do not match.",
	"weak-password":  "The new password needs at least 8 characters, an uppercase letter, a number and one of !@#$%^&*.",
	"bad-email":      "That does not look like an email address.",
	"same-email":     "That is already your email address.",
	"email-taken":    "That address is used by another account.",
	"confirm-delete": "Type your username exactly to delete the account.",
	"last-admin":     "You are the only administrator. Make someone else an administrator before deleting your account.",
	"wrong-code":     "That authenticator or recovery code is not right.",
	"pwned-password": "This password has appeared in known data breaches, so attackers try it first. Choose a different one.",
}

// SettingsHandler shows the signed-in user's account settings: email,
// password, connected sign-in services and account deletion.
func SettingsHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		ErrorHandler(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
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
	data, err := pageData(db, v)
	if err != nil {
		ErrorHandler(w, "Unable to load the page", http.StatusInternalServerError)
		return
	}
	var email string
	var verified bool
	if err = db.QueryRow("SELECT email,email_verified FROM users WHERE id=?", v.ID).Scan(&email, &verified); err != nil {
		ErrorHandler(w, "Unable to read account", http.StatusInternalServerError)
		return
	}
	data["AccountEmail"], data["EmailVerified"], data["AccountName"] = email, verified, v.Name
	data["GoogleEnabled"], data["GitHubEnabled"], data["DiscordEnabled"] = oauthConfigured("google"), oauthConfigured("github"), oauthConfigured("discord")
	rows, err := db.Query("SELECT provider FROM oauth_accounts WHERE user_id=?", v.ID)
	if err != nil {
		ErrorHandler(w, "Unable to read connections", http.StatusInternalServerError)
		return
	}
	for rows.Next() {
		var provider string
		if err = rows.Scan(&provider); err != nil {
			rows.Close()
			ErrorHandler(w, "Unable to read connections", http.StatusInternalServerError)
			return
		}
		data["Connected"+strings.ToUpper(provider[:1])+provider[1:]] = true
	}
	rows.Close()
	data["Notice"] = map[string]string{
		"linked":          "Provider connected successfully.",
		"verification":    "Verification email requested. Check your inbox.",
		"password":        "Password updated.",
		"email-sent":      "We sent a confirmation link to the new address. Your email changes when you open it.",
		"2fa-off":         "Two-factor authentication is off. Signing in needs only your password again.",
		"notifications":   "Notification settings saved.",
		"sessions":        "Done. That sign-in has ended.",
		"alerts":          "Sign-in email setting saved.",
		"telegram":        "Telegram settings saved.",
		"tokens":          "The token was revoked.",
		"passkey":         "Passkey added. Next time choose “Sign in with a passkey”.",
		"passkey-removed": "Passkey removed.",
	}[r.URL.Query().Get("notice")]
	var twoFactor bool
	var recoveryLeft int
	if err = db.QueryRow("SELECT totp_enabled,(SELECT COUNT(*) FROM recovery_codes WHERE user_id=users.id) FROM users WHERE id=?", v.ID).Scan(&twoFactor, &recoveryLeft); err != nil {
		ErrorHandler(w, "Unable to read account", http.StatusInternalServerError)
		return
	}
	data["TwoFactor"], data["RecoveryLeft"] = twoFactor, recoveryLeft
	muted, err := database.MutedGroups(db, v.ID)
	if err != nil {
		ErrorHandler(w, "Unable to read account", http.StatusInternalServerError)
		return
	}
	var groups []map[string]interface{}
	for _, g := range database.MuteGroups {
		groups = append(groups, map[string]interface{}{"Key": g.Key, "Label": g.Label, "On": !muted[g.Key]})
	}
	data["NotificationGroups"] = groups
	var digest bool
	_ = db.QueryRow("SELECT digest_weekly FROM users WHERE id=?", v.ID).Scan(&digest)
	data["DigestWeekly"], data["MailConfigured"] = digest, mailConfigured()
	if data["Blocked"], err = database.BlockedMembers(db, v.ID); err != nil {
		ErrorHandler(w, "Unable to read account", http.StatusInternalServerError)
		return
	}
	current := ""
	if c, err := r.Cookie("session_id"); err == nil {
		current = c.Value
	}
	if data["Sessions"], err = listSessions(db, langOf(w), v.ID, current); err != nil {
		ErrorHandler(w, "Unable to read account", http.StatusInternalServerError)
		return
	}
	var alerts bool
	_ = db.QueryRow("SELECT login_alerts FROM users WHERE id=?", v.ID).Scan(&alerts)
	data["LoginAlerts"] = alerts
	if data["Passkeys"], err = listPasskeys(db, v.ID); err != nil {
		ErrorHandler(w, "Unable to read account", http.StatusInternalServerError)
		return
	}
	if data["APITokens"], err = listAPITokens(db, v.ID); err != nil {
		ErrorHandler(w, "Unable to read account", http.StatusInternalServerError)
		return
	}
	if telegramConfigured() {
		var chatID int64
		var forwardMessages bool
		_ = db.QueryRow("SELECT telegram_chat_id,telegram_messages FROM users WHERE id=?", v.ID).Scan(&chatID, &forwardMessages)
		data["Telegram"] = map[string]interface{}{"Bot": telegramUsername(), "Linked": chatID != 0, "Messages": forwardMessages}
	}
	data["SettingsError"] = settingsMessages[r.URL.Query().Get("settings")]
	renderPage(w, "settings.html", data)
}

// NotificationSettingsHandler saves which kinds of notifications a member
// gets. Each group arrives as a checkbox; an unticked box turns it off.
func NotificationSettingsHandler(w http.ResponseWriter, r *http.Request) {
	v, h, ok := settingsForm(w, r)
	if !ok {
		return
	}
	defer h.release()
	off := map[string]bool{}
	for _, g := range database.MuteGroups {
		if r.FormValue("notify_"+g.Key) != "on" {
			off[g.Key] = true
		}
	}
	if err := database.SetMutedGroups(h.DB, v.ID, off); err != nil {
		ErrorHandler(w, "Unable to save settings", http.StatusInternalServerError)
		return
	}
	digest := r.FormValue("digest_weekly") == "on"
	if _, err := h.Exec("UPDATE users SET digest_weekly=?, lang=? WHERE id=?", digest, langOf(w), v.ID); err != nil {
		ErrorHandler(w, "Unable to save settings", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/settings?notice=notifications#notifications", http.StatusSeeOther)
}
