package handlers

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var oauthHTTPClient = &http.Client{Timeout: 10 * time.Second}

func oauthConfigured(provider string) bool {
	prefix := strings.ToUpper(provider)
	return strings.TrimSpace(os.Getenv(prefix+"_CLIENT_ID")) != "" && strings.TrimSpace(os.Getenv(prefix+"_CLIENT_SECRET")) != ""
}

// oauthSettings is what one provider needs for the authorization-code flow
// with PKCE (RFC 6749 + RFC 7636), implemented with net/http only.
type oauthSettings struct {
	ClientID, ClientSecret, RedirectURL string
	AuthURL, TokenURL                   string
	Scopes                              []string
	// BasicAuth sends the client credentials with HTTP Basic auth instead of
	// the form body (Discord asks for that).
	BasicAuth bool
}

func oauthConfig(provider string) (oauthSettings, error) {
	prefix := strings.ToUpper(provider)
	if !oauthConfigured(provider) {
		return oauthSettings{}, fmt.Errorf("%s sign-in is not configured yet. Use email registration or ask the site owner to configure OAuth.", prefix)
	}
	base := strings.TrimRight(os.Getenv("PUBLIC_BASE_URL"), "/")
	if base == "" {
		base = "https://localhost:4000"
	}
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" {
		return oauthSettings{}, errors.New("Invalid PUBLIC_BASE_URL configuration")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1")) {
		return oauthSettings{}, errors.New("OAuth requires HTTPS except on localhost")
	}
	cfg := oauthSettings{ClientID: os.Getenv(prefix + "_CLIENT_ID"), ClientSecret: os.Getenv(prefix + "_CLIENT_SECRET"), RedirectURL: base + "/" + provider + "/callback"}
	switch provider {
	case "google":
		cfg.AuthURL, cfg.TokenURL = "https://accounts.google.com/o/oauth2/auth", "https://oauth2.googleapis.com/token"
		cfg.Scopes = []string{"openid", "profile", "email"}
	case "github":
		cfg.AuthURL, cfg.TokenURL = "https://github.com/login/oauth/authorize", "https://github.com/login/oauth/access_token"
		cfg.Scopes = []string{"read:user", "user:email"}
	case "discord":
		cfg.AuthURL, cfg.TokenURL = "https://discord.com/oauth2/authorize", "https://discord.com/api/oauth2/token"
		cfg.Scopes = []string{"identify", "email"}
		cfg.BasicAuth = true
	default:
		return oauthSettings{}, errors.New("Unknown identity provider")
	}
	return cfg, nil
}

// pkceVerifier returns a random code verifier (43 URL-safe characters).
func pkceVerifier() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// authCodeURL is the provider page the user is sent to.
func (c oauthSettings) authCodeURL(state, verifier string) string {
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {c.ClientID},
		"redirect_uri":          {c.RedirectURL},
		"scope":                 {strings.Join(c.Scopes, " ")},
		"state":                 {state},
		"code_challenge":        {pkceChallenge(verifier)},
		"code_challenge_method": {"S256"},
	}
	sep := "?"
	if strings.Contains(c.AuthURL, "?") {
		sep = "&"
	}
	return c.AuthURL + sep + q.Encode()
}

// exchange trades the authorization code for an access token.
func (c oauthSettings) exchange(ctx context.Context, client *http.Client, code, verifier string) (string, error) {
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {c.RedirectURL},
		"client_id":     {c.ClientID},
		"code_verifier": {verifier},
	}
	if !c.BasicAuth {
		form.Set("client_secret", c.ClientSecret)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if c.BasicAuth {
		req.SetBasicAuth(url.QueryEscape(c.ClientID), url.QueryEscape(c.ClientSecret))
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var token struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
		Error       string `json:"error"`
	}
	if err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&token); err != nil {
		return "", fmt.Errorf("token response: %w", err)
	}
	// GitHub reports errors with HTTP 200 and an "error" field.
	if resp.StatusCode != http.StatusOK || token.Error != "" || token.AccessToken == "" {
		return "", fmt.Errorf("token exchange failed: HTTP %d %s", resp.StatusCode, token.Error)
	}
	if token.TokenType != "" && !strings.EqualFold(token.TokenType, "bearer") {
		return "", fmt.Errorf("unsupported token type %q", token.TokenType)
	}
	return token.AccessToken, nil
}

func GoogleLogin(w http.ResponseWriter, r *http.Request)     { beginOAuth(w, r, "google") }
func GitHubLogin(w http.ResponseWriter, r *http.Request)     { beginOAuth(w, r, "github") }
func GoogleCallback(w http.ResponseWriter, r *http.Request)  { finishOAuth(w, r, "google") }
func GitHubCallback(w http.ResponseWriter, r *http.Request)  { finishOAuth(w, r, "github") }
func DiscordLogin(w http.ResponseWriter, r *http.Request)    { beginOAuth(w, r, "discord") }
func DiscordCallback(w http.ResponseWriter, r *http.Request) { finishOAuth(w, r, "discord") }

func oauthCookie(r *http.Request, provider, value string, age int) *http.Cookie {
	return &http.Cookie{Name: "oauth_" + provider, Value: value, Path: "/", HttpOnly: true, Secure: secureRequest(r), SameSite: http.SameSiteLaxMode, MaxAge: age}
}

func beginOAuth(w http.ResponseWriter, r *http.Request, provider string) {
	if r.Method != http.MethodGet {
		ErrorHandler(w, "Method not allowed", 405)
		return
	}
	beginOAuthFlow(w, r, provider, 0, "")
}
func ConnectOAuthHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		ErrorHandler(w, "Method not allowed", 405)
		return
	}
	provider := r.URL.Query().Get("provider")
	if provider != "google" && provider != "github" && provider != "discord" {
		ErrorHandler(w, "Unknown provider", 400)
		return
	}
	cookie, _ := GetSessionID(w, r)
	user, ok := lookupSessionRequest(r, cookie.Value)
	if !ok {
		ErrorHandler(w, "Sign in before connecting a provider", 401)
		return
	}
	beginOAuthFlow(w, r, provider, user.ID, cookie.Value)
}
func beginOAuthFlow(w http.ResponseWriter, r *http.Request, provider string, userID int, session string) {
	cfg, err := oauthConfig(provider)
	if err != nil {
		renderAuth(w, "login.html", 503, authForm{Check: err.Error()})
		return
	}
	db, release, err := requestDB(r)
	if err != nil {
		ErrorHandler(w, "Database error", 500)
		return
	}
	defer release()
	state, verifier := randomToken(), pkceVerifier()
	var linkID interface{}
	sessionHash := ""
	if userID > 0 {
		linkID = userID
		sessionHash = tokenHash(session)
	}
	if _, err = db.Exec("INSERT INTO oauth_flows(state_hash,provider,verifier,expires_at,link_user_id,session_hash) VALUES(?,?,?,?,?,?)", tokenHash(state), provider, verifier, time.Now().UTC().Add(10*time.Minute).Format("2006-01-02 15:04:05"), linkID, sessionHash); err != nil {
		ErrorHandler(w, "Unable to start sign-in", 500)
		return
	}
	http.SetCookie(w, oauthCookie(r, provider, state, 600))
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, cfg.authCodeURL(state, verifier), 302)
}

func finishOAuth(w http.ResponseWriter, r *http.Request, provider string) {
	if r.Method != http.MethodGet {
		ErrorHandler(w, "Method not allowed", 405)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	cookie, err := r.Cookie("oauth_" + provider)
	http.SetCookie(w, oauthCookie(r, provider, "", -1))

	state := r.URL.Query().Get("state")
	if err != nil || len(state) < 32 || subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(state)) != 1 {
		renderAuth(w, "login.html", 400, authForm{Check: "Sign-in expired or could not be verified. Please try again."})
		return
	}
	db, release, err := requestDB(r)
	if err != nil {
		ErrorHandler(w, "Database error", 500)
		return
	}
	defer release()
	var verifier, sessionHash string
	var linkID sql.NullInt64
	if err = db.QueryRow("DELETE FROM oauth_flows WHERE state_hash=? AND provider=? AND expires_at>CURRENT_TIMESTAMP RETURNING verifier,link_user_id,session_hash", tokenHash(state), provider).Scan(&verifier, &linkID, &sessionHash); err != nil {
		renderAuth(w, "login.html", 400, authForm{Check: "Sign-in expired or has already been used. Please try again."})
		return
	}
	if linkID.Valid {
		session, err := r.Cookie("session_id")
		if err != nil || subtle.ConstantTimeCompare([]byte(tokenHash(session.Value)), []byte(sessionHash)) != 1 {
			ErrorHandler(w, "Your session changed. Start account linking again.", 403)
			return
		}
		user, ok := lookupSessionRequest(r, session.Value)
		if !ok || user.ID != int(linkID.Int64) {
			ErrorHandler(w, "Sign in again before connecting this provider", 403)
			return
		}
	}
	if r.URL.Query().Get("error") != "" {
		renderAuth(w, "login.html", 400, authForm{Check: "Sign-in was cancelled or permission was not granted. You can try again."})
		return
	}
	code := r.URL.Query().Get("code")
	if code == "" {
		renderAuth(w, "login.html", 400, authForm{Check: "No authorization code was received. Please try again."})
		return
	}
	cfg, err := oauthConfig(provider)
	if err != nil {
		renderAuth(w, "login.html", 503, authForm{Check: err.Error()})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	token, err := cfg.exchange(ctx, oauthHTTPClient, code, verifier)
	if err != nil {
		renderAuth(w, "login.html", 502, authForm{Check: "Unable to complete provider sign-in. Please retry or use email sign-in."})
		return
	}
	identity, err := fetchIdentity(ctx, oauthHTTPClient, token, provider)
	if err != nil {
		renderAuth(w, "login.html", 502, authForm{Check: err.Error()})
		return
	}

	if linkID.Valid {
		if err = linkIdentity(db, int(linkID.Int64), identity); err != nil {
			renderAuth(w, "login.html", 409, authForm{Check: "This provider identity is already connected to another account, or could not be linked."})
			return
		}
		http.Redirect(w, r, "/settings?notice=linked", 303)
		return
	}
	userID, err := resolveIdentityRequest(r, identity)
	if err != nil {
		status := 500
		message := "Unable to save your account. Please try again."
		if errors.Is(err, errEmailRegistered) {
			status = 409
			message = "An account with this email already exists. Sign in using its original method. Accounts are not linked automatically."
		}
		renderAuth(w, "login.html", status, authForm{Check: message})
		return
	}
	if err = startSession(w, r, userID); err != nil {
		ErrorHandler(w, "Unable to create session", 500)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

type providerIdentity struct{ Provider, Subject, Email, Name string }

func getProviderJSON(ctx context.Context, client *http.Client, token, endpoint string, target interface{}) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("User-Agent", "Forum")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("Identity provider returned HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(target)
}

func fetchIdentity(ctx context.Context, client *http.Client, token, provider string) (providerIdentity, error) {
	result := providerIdentity{Provider: provider}
	if provider == "google" {
		var info struct {
			Sub, Email, Name string
			Verified         bool `json:"email_verified"`
		}
		if err := getProviderJSON(ctx, client, token, "https://www.googleapis.com/oauth2/v3/userinfo", &info); err != nil {
			return result, errors.New("Unable to fetch your Google profile. Please try again.")
		}
		if info.Sub == "" || info.Email == "" || !info.Verified {
			return result, errors.New("A verified Google email address is required.")
		}
		result.Subject = info.Sub
		result.Email = info.Email
		result.Name = info.Name
	} else if provider == "discord" {
		var info struct {
			ID         string `json:"id"`
			Username   string `json:"username"`
			GlobalName string `json:"global_name"`
			Email      string `json:"email"`
			Verified   bool   `json:"verified"`
		}
		if err := getProviderJSON(ctx, client, token, "https://discord.com/api/users/@me", &info); err != nil {
			return result, errors.New("Unable to fetch your Discord profile. Please try again.")
		}
		if info.ID == "" || info.Email == "" || !info.Verified {
			return result, errors.New("A verified Discord email address is required.")
		}
		result.Subject, result.Email, result.Name = info.ID, info.Email, info.Username
	} else {
		var info struct {
			ID    int64
			Login string
		}
		if err := getProviderJSON(ctx, client, token, "https://api.github.com/user", &info); err != nil {
			return result, errors.New("Unable to fetch your GitHub profile. Please try again.")
		}
		if info.ID == 0 {
			return result, errors.New("GitHub did not return an account identifier.")
		}
		var emails []struct {
			Email             string
			Primary, Verified bool
		}
		if err := getProviderJSON(ctx, client, token, "https://api.github.com/user/emails", &emails); err != nil {
			return result, errors.New("Unable to read your GitHub email. Please grant email access and retry.")
		}
		for _, email := range emails {
			if email.Verified && (result.Email == "" || email.Primary) {
				result.Email = email.Email
				if email.Primary {
					break
				}
			}
		}
		if result.Email == "" {
			return result, errors.New("Add and verify an email address on GitHub, then try again.")
		}
		result.Subject = strconv.FormatInt(info.ID, 10)
		result.Name = info.Login
	}
	result.Email = strings.ToLower(strings.TrimSpace(result.Email))
	return result, nil
}

var errEmailRegistered = errors.New("email already registered")
var invalidUsername = regexp.MustCompile(`[^a-zA-Z0-9_]`)

func resolveIdentity(identity providerIdentity) (int, error) {
	return resolveIdentityRequest(nil, identity)
}
func resolveIdentityRequest(r *http.Request, identity providerIdentity) (int, error) {
	db, release, err := requestDB(r)
	if err != nil {
		return 0, err
	}
	defer release()
	var userID int
	err = db.QueryRow("SELECT user_id FROM oauth_accounts WHERE provider=? AND subject=?", identity.Provider, identity.Subject).Scan(&userID)
	if err == nil {
		return userID, nil
	}
	if err != sql.ErrNoRows {
		return 0, err
	}
	tx, err := db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var count int
	if err = tx.QueryRow("SELECT COUNT(*) FROM users WHERE LOWER(email)=LOWER(?)", identity.Email).Scan(&count); err != nil {
		return 0, err
	}
	if count != 0 {
		return 0, errEmailRegistered
	}
	base := invalidUsername.ReplaceAllString(identity.Name, "_")
	if len(base) < 3 {
		base = identity.Provider + "_user"
	}
	if len(base) > 12 {
		base = base[:12]
	}
	username := base
	for attempt := 0; attempt < 5; attempt++ {
		if err = tx.QueryRow("SELECT COUNT(*) FROM users WHERE username=?", username).Scan(&count); err != nil {
			return 0, err
		}
		if count == 0 {
			break
		}
		username = base + "_" + randomToken()[:6]
	}
	// Invalid bcrypt marker: social accounts have no usable local password.
	result, err := tx.Exec("INSERT INTO users(email,username,password,role,email_verified) VALUES(?,?,?,'user',1)", identity.Email, username, "!oauth")
	if err != nil {
		return 0, err
	}
	newID, err := result.LastInsertId()
	if err != nil {
		return 0, err
	}
	if _, err = tx.Exec("INSERT INTO oauth_accounts(provider,subject,user_id) VALUES(?,?,?)", identity.Provider, identity.Subject, newID); err != nil {
		return 0, err
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	return int(newID), nil
}

func linkIdentity(db *sql.DB, userID int, identity providerIdentity) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var owner int
	err = tx.QueryRow("SELECT user_id FROM oauth_accounts WHERE provider=? AND subject=?", identity.Provider, identity.Subject).Scan(&owner)
	if err == nil && owner != userID {
		return fmt.Errorf("identity already linked")
	}
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	if _, err = tx.Exec("INSERT INTO oauth_accounts(provider,subject,user_id) VALUES(?,?,?) ON CONFLICT(provider,subject) DO NOTHING", identity.Provider, identity.Subject, userID); err != nil {
		return err
	}
	return tx.Commit()
}
