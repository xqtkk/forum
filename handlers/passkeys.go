package handlers

import (
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Passkeys: signing in with a fingerprint, face, PIN or security key
// instead of a password (WebAuthn). The browser and the authenticator do
// the cryptography; the server sends a random challenge and checks the
// answer with webauthn.go.

const (
	passkeyChallengeLife = 5 * time.Minute
	passkeyLoginCookie   = "passkey_login"
	maxPasskeys          = 10
)

// relyingPartyFor is the site passkeys belong to: PUBLIC_BASE_URL when it is
// set (production), otherwise the address the browser used (development).
func relyingPartyFor(r *http.Request) relyingParty {
	if base := strings.TrimRight(publicBaseURL(), "/"); base != "" {
		if u, err := url.Parse(base); err == nil && u.Host != "" {
			return relyingParty{ID: u.Hostname(), Origin: u.Scheme + "://" + u.Host}
		}
	}
	scheme := "http"
	if secureRequest(r) {
		scheme = "https"
	}
	host := r.Host
	name := host
	if h, _, ok := strings.Cut(host, ":"); ok && !strings.HasPrefix(host, "[") {
		name = h
	}
	return relyingParty{ID: name, Origin: scheme + "://" + host}
}

var publicBaseURL = func() string { return os.Getenv("PUBLIC_BASE_URL") }

// userHandle is the opaque user ID given to authenticators.
func userHandle(id int) []byte {
	b := make([]byte, 8)
	binary.BigEndian.PutUint64(b, uint64(id))
	return b
}

func newChallenge() string {
	return randomToken() // 32 random bytes, base64url
}

func saveChallenge(db *sql.DB, token string, userID int, purpose, challenge string) error {
	_, _ = db.Exec("DELETE FROM webauthn_challenges WHERE expires_at<=CURRENT_TIMESTAMP")
	expires := time.Now().UTC().Add(passkeyChallengeLife).Format("2006-01-02 15:04:05")
	_, err := db.Exec("INSERT INTO webauthn_challenges(token_hash,user_id,challenge,purpose,expires_at) VALUES(?,?,?,?,?)", tokenHash(token), userID, challenge, purpose, expires)
	return err
}

// takeChallenge returns and deletes a pending challenge: each works once.
func takeChallenge(db *sql.DB, token, purpose string) (userID int, challenge string, ok bool) {
	err := db.QueryRow("DELETE FROM webauthn_challenges WHERE token_hash=? AND purpose=? AND expires_at>CURRENT_TIMESTAMP RETURNING user_id,challenge", tokenHash(token), purpose).Scan(&userID, &challenge)
	return userID, challenge, err == nil
}

type passkeyJSON struct {
	ID                string `json:"id"`
	ClientDataJSON    string `json:"clientDataJSON"`
	AttestationObject string `json:"attestationObject"`
	AuthenticatorData string `json:"authenticatorData"`
	Signature         string `json:"signature"`
	UserHandle        string `json:"userHandle"`
	Name              string `json:"name"`
	Password          string `json:"password"`
}

func readPasskeyJSON(w http.ResponseWriter, r *http.Request) (passkeyJSON, bool) {
	var in passkeyJSON
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		apiError(w, http.StatusBadRequest, "bad request")
		return in, false
	}
	return in, true
}

// PasskeyRegisterBeginHandler (POST, JSON {password}) starts adding a
// passkey to the signed-in account. The password is asked again so that a
// stolen session cannot plant a way back in.
func PasskeyRegisterBeginHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		apiError(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	v := currentViewer(r)
	if !v.LoggedIn {
		apiError(w, http.StatusUnauthorized, translate(langOf(w), "Sign in first."))
		return
	}
	in, ok := readPasskeyJSON(w, r)
	if !ok {
		return
	}
	db, release, err := requestDB(r)
	if err != nil {
		apiError(w, 500, "database unavailable")
		return
	}
	defer release()
	if !checkPassword(db, v.ID, in.Password) {
		apiError(w, http.StatusForbidden, translate(langOf(w), settingsMessages["wrong-password"]))
		return
	}
	var count int
	_ = db.QueryRow("SELECT COUNT(*) FROM passkeys WHERE user_id=?", v.ID).Scan(&count)
	if count >= maxPasskeys {
		apiError(w, 422, translate(langOf(w), "You can have at most 10 passkeys. Remove one first."))
		return
	}
	var exclude []map[string]string
	rows, err := db.Query("SELECT credential_id FROM passkeys WHERE user_id=?", v.ID)
	if err == nil {
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil {
				exclude = append(exclude, map[string]string{"type": "public-key", "id": id})
			}
		}
		rows.Close()
	}
	challenge := newChallenge()
	token := randomToken()
	if err = saveChallenge(db, token, v.ID, "register", challenge); err != nil {
		apiError(w, 500, "unable to start")
		return
	}
	rp := relyingPartyFor(r)
	apiJSON(w, 200, map[string]interface{}{
		"token": token,
		"publicKey": map[string]interface{}{
			"challenge": challenge,
			"rp":        map[string]string{"id": rp.ID, "name": "Forum"},
			"user":      map[string]string{"id": b64url.EncodeToString(userHandle(v.ID)), "name": v.Name, "displayName": v.Name},
			"pubKeyCredParams": []map[string]interface{}{
				{"type": "public-key", "alg": coseES256}, {"type": "public-key", "alg": coseEdDSA}, {"type": "public-key", "alg": coseRS256},
			},
			"timeout":                int(passkeyChallengeLife / time.Millisecond),
			"attestation":            "none",
			"excludeCredentials":     exclude,
			"authenticatorSelection": map[string]interface{}{"residentKey": "required", "requireResidentKey": true, "userVerification": "preferred"},
		},
	})
}

// PasskeyRegisterFinishHandler (POST, JSON) checks and stores the new passkey.
func PasskeyRegisterFinishHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		apiError(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	v := currentViewer(r)
	if !v.LoggedIn {
		apiError(w, http.StatusUnauthorized, translate(langOf(w), "Sign in first."))
		return
	}
	in, ok := readPasskeyJSON(w, r)
	if !ok {
		return
	}
	db, release, err := requestDB(r)
	if err != nil {
		apiError(w, 500, "database unavailable")
		return
	}
	defer release()
	owner, challenge, ok := takeChallenge(db, r.URL.Query().Get("token"), "register")
	if !ok || owner != v.ID {
		apiError(w, 400, translate(langOf(w), "That took too long. Try again."))
		return
	}
	clientDataJSON, err1 := b64url.DecodeString(in.ClientDataJSON)
	attestation, err2 := b64url.DecodeString(in.AttestationObject)
	if err1 != nil || err2 != nil {
		apiError(w, 400, "bad request")
		return
	}
	a, err := verifyRegistration(relyingPartyFor(r), challenge, clientDataJSON, attestation)
	if err != nil {
		apiError(w, 422, translate(langOf(w), "The passkey could not be checked: %s", err.Error()))
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = deviceLabel(langOf(w), r.UserAgent())
	}
	if len([]rune(name)) > 40 {
		name = string([]rune(name)[:40])
	}
	if _, err = db.Exec("INSERT INTO passkeys(user_id,credential_id,public_key,sign_count,name) VALUES(?,?,?,?,?)", v.ID, b64url.EncodeToString(a.CredentialID), a.PublicKey, a.SignCount, name); err != nil {
		apiError(w, 422, translate(langOf(w), "This passkey is already registered."))
		return
	}
	apiJSON(w, 200, map[string]string{"redirect": "/settings?notice=passkey#passkeys"})
}

// PasskeyLoginBeginHandler (POST) starts a passkey sign-in. The browser
// offers the passkeys it has for this site, so no email is needed.
func PasskeyLoginBeginHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		apiError(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	db, release, err := requestDB(r)
	if err != nil {
		apiError(w, 500, "database unavailable")
		return
	}
	defer release()
	challenge, token := newChallenge(), randomToken()
	if err = saveChallenge(db, token, 0, "login", challenge); err != nil {
		apiError(w, 500, "unable to start")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: passkeyLoginCookie, Value: token, Path: "/passkeys/login", HttpOnly: true, Secure: secureRequest(r), SameSite: http.SameSiteStrictMode, MaxAge: int(passkeyChallengeLife.Seconds())})
	apiJSON(w, 200, map[string]interface{}{"publicKey": map[string]interface{}{
		"challenge":        challenge,
		"rpId":             relyingPartyFor(r).ID,
		"timeout":          int(passkeyChallengeLife / time.Millisecond),
		"userVerification": "preferred",
		"allowCredentials": []interface{}{},
	}})
}

// PasskeyLoginFinishHandler (POST, JSON) checks the signature and signs in.
// A passkey that verified the person (fingerprint, face, PIN) counts as
// two factors; otherwise an account with two-factor codes still asks one.
func PasskeyLoginFinishHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		apiError(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	in, ok := readPasskeyJSON(w, r)
	if !ok {
		return
	}
	cookie, err := r.Cookie(passkeyLoginCookie)
	if err != nil {
		apiError(w, 400, translate(langOf(w), "That took too long. Try again."))
		return
	}
	http.SetCookie(w, &http.Cookie{Name: passkeyLoginCookie, Value: "", Path: "/passkeys/login", HttpOnly: true, Secure: secureRequest(r), MaxAge: -1})
	db, release, err := requestDB(r)
	if err != nil {
		apiError(w, 500, "database unavailable")
		return
	}
	defer release()
	_, challenge, ok := takeChallenge(db, cookie.Value, "login")
	if !ok {
		apiError(w, 400, translate(langOf(w), "That took too long. Try again."))
		return
	}
	refuse := func() {
		apiError(w, 401, translate(langOf(w), "This passkey is not registered here, or it could not be checked."))
	}
	var keyID, userID int
	var publicKey []byte
	var count int64
	err = db.QueryRow(`SELECT k.id,k.user_id,k.public_key,k.sign_count FROM passkeys k JOIN users u ON u.id=k.user_id
		WHERE k.credential_id=? AND u.deleted_at IS NULL`, in.ID).Scan(&keyID, &userID, &publicKey, &count)
	if err != nil {
		refuse()
		return
	}
	clientDataJSON, e1 := b64url.DecodeString(in.ClientDataJSON)
	authData, e2 := b64url.DecodeString(in.AuthenticatorData)
	signature, e3 := b64url.DecodeString(in.Signature)
	if e1 != nil || e2 != nil || e3 != nil {
		refuse()
		return
	}
	if in.UserHandle != "" && in.UserHandle != b64url.EncodeToString(userHandle(userID)) {
		refuse()
		return
	}
	a, err := verifyAssertion(relyingPartyFor(r), challenge, publicKey, uint32(count), clientDataJSON, authData, signature)
	if err != nil {
		refuse()
		return
	}
	if _, err = db.Exec("UPDATE passkeys SET sign_count=?, last_used=? WHERE id=?", a.SignCount, time.Now().UTC().Format("2006-01-02 15:04:05"), keyID); err != nil {
		apiError(w, 500, "unable to sign in")
		return
	}
	if os.Getenv("REQUIRE_EMAIL_VERIFICATION") == "1" {
		var verified bool
		if db.QueryRow("SELECT email_verified FROM users WHERE id=?", userID).Scan(&verified); !verified {
			apiError(w, 403, translate(langOf(w), "Verify your email before signing in. Use the link sent when you registered, or request a password reset to verify and recover your account."))
			return
		}
	}
	target := "/"
	if a.Flags&flagUserVerified != 0 {
		err = startSession(w, r, userID)
	} else {
		target, err = signInNextStep(w, r, db, userID)
	}
	if err != nil {
		apiError(w, 500, "unable to sign in")
		return
	}
	apiJSON(w, 200, map[string]string{"redirect": target})
}

// passkeyInfo is one passkey as Settings lists it.
type passkeyInfo struct {
	ID       int
	Name     string
	Created  string
	LastUsed string
}

func listPasskeys(db *sql.DB, userID int) ([]passkeyInfo, error) {
	rows, err := db.Query("SELECT id,name,created_at,COALESCE(last_used,'') FROM passkeys WHERE user_id=? ORDER BY id", userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []passkeyInfo
	for rows.Next() {
		var p passkeyInfo
		if err = rows.Scan(&p.ID, &p.Name, &p.Created, &p.LastUsed); err != nil {
			return nil, err
		}
		list = append(list, p)
	}
	return list, rows.Err()
}

// PasskeysHandler removes a passkey (POST action=delete, id).
func PasskeysHandler(w http.ResponseWriter, r *http.Request) {
	v, h, ok := settingsForm(w, r)
	if !ok {
		return
	}
	defer h.release()
	if r.FormValue("action") != "delete" {
		ErrorHandler(w, "Unknown action", http.StatusBadRequest)
		return
	}
	id, _ := strconv.Atoi(r.FormValue("id"))
	if _, err := h.Exec("DELETE FROM passkeys WHERE id=? AND user_id=?", id, v.ID); err != nil {
		ErrorHandler(w, "Unable to remove the passkey", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/settings?notice=passkey-removed#passkeys", http.StatusSeeOther)
}
