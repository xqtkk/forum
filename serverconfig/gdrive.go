package serverconfig

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Off-site copies in Google Drive. The forum signs in as an OAuth app with
// the drive.file scope, so it can only see and change the files it made
// itself, never the rest of the owner's Drive. Each daily copy is
// encrypted (backupcrypt.go) and put in a folder "Forum backups"; copies
// older than GDRIVE_KEEP_DAYS (30 by default) are deleted from Drive.
//
// Setup: forum-manage -gdrive-setup (see OPERATIONS_RU.md).

var (
	googleTokenURL  = "https://oauth2.googleapis.com/token"
	googleDeviceURL = "https://oauth2.googleapis.com/device/code"
	driveAPI        = "https://www.googleapis.com/drive/v3"
	driveUploadAPI  = "https://www.googleapis.com/upload/drive/v3"
)

const (
	driveScope       = "https://www.googleapis.com/auth/drive.file"
	driveFolderName  = "Forum backups"
	driveFolderMIME  = "application/vnd.google-apps.folder"
	defaultKeepDays  = 30
	gdriveMarkerName = ".gdrive"
)

type gdriveConfig struct {
	ClientID, ClientSecret, RefreshToken string
	Key                                  []byte
	KeepDays                             int
}

// gdriveFromEnv reads the Google Drive settings. ok is false when none are
// set; a partial setup is an error so it is noticed at start.
func gdriveFromEnv() (gdriveConfig, bool, error) {
	c := gdriveConfig{ClientID: os.Getenv("GDRIVE_CLIENT_ID"), ClientSecret: os.Getenv("GDRIVE_CLIENT_SECRET"), RefreshToken: os.Getenv("GDRIVE_REFRESH_TOKEN"), KeepDays: defaultKeepDays}
	if c.ClientID == "" && c.ClientSecret == "" && c.RefreshToken == "" {
		return c, false, nil
	}
	if c.ClientID == "" || c.ClientSecret == "" || c.RefreshToken == "" {
		return c, false, errors.New("Google Drive backup needs GDRIVE_CLIENT_ID, GDRIVE_CLIENT_SECRET and GDRIVE_REFRESH_TOKEN together (run forum-manage -gdrive-setup)")
	}
	key, err := ParseBackupKey(os.Getenv("BACKUP_ENCRYPTION_KEY"))
	if err != nil {
		return c, false, fmt.Errorf("Google Drive backup: %w", err)
	}
	c.Key = key
	if d, err := strconv.Atoi(os.Getenv("GDRIVE_KEEP_DAYS")); err == nil && d > 0 {
		c.KeepDays = d
	}
	return c, true, nil
}

type googleError struct {
	Status int
	Body   string
}

func (e *googleError) Error() string { return fmt.Sprintf("google: %d %s", e.Status, e.Body) }

// googleJSON sends a request and decodes a JSON answer into out.
func googleJSON(client *http.Client, req *http.Request, out interface{}) error {
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		return &googleError{Status: resp.StatusCode, Body: strings.TrimSpace(string(body))}
	}
	if out != nil && len(body) > 0 {
		return json.Unmarshal(body, out)
	}
	return nil
}

func postForm(ctx context.Context, client *http.Client, target string, form url.Values, out interface{}) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return googleJSON(client, req, out)
}

// driveSession is a signed-in Drive client.
type driveSession struct {
	ctx    context.Context
	client *http.Client
	token  string
}

func newDriveSession(ctx context.Context, client *http.Client, c gdriveConfig) (*driveSession, error) {
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	err := postForm(ctx, client, googleTokenURL, url.Values{"client_id": {c.ClientID}, "client_secret": {c.ClientSecret}, "refresh_token": {c.RefreshToken}, "grant_type": {"refresh_token"}}, &tok)
	if err != nil {
		var ge *googleError
		if errors.As(err, &ge) && strings.Contains(ge.Body, "invalid_grant") {
			return nil, errors.New("Google refused the saved sign-in (revoked, or the app is still in testing mode, where sign-ins last 7 days): run forum-manage -gdrive-setup again")
		}
		return nil, fmt.Errorf("Google sign-in: %w", err)
	}
	return &driveSession{ctx: ctx, client: client, token: tok.AccessToken}, nil
}

func (d *driveSession) do(method, target string, body io.Reader, contentType string, out interface{}) error {
	req, err := http.NewRequestWithContext(d.ctx, method, target, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+d.token)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	return googleJSON(d.client, req, out)
}

type driveFile struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (d *driveSession) list(query string) ([]driveFile, error) {
	var all []driveFile
	page := ""
	for {
		v := url.Values{"q": {query}, "fields": {"nextPageToken,files(id,name)"}, "pageSize": {"200"}, "spaces": {"drive"}}
		if page != "" {
			v.Set("pageToken", page)
		}
		var res struct {
			NextPageToken string      `json:"nextPageToken"`
			Files         []driveFile `json:"files"`
		}
		if err := d.do(http.MethodGet, driveAPI+"/files?"+v.Encode(), nil, "", &res); err != nil {
			return nil, err
		}
		all = append(all, res.Files...)
		if res.NextPageToken == "" {
			return all, nil
		}
		page = res.NextPageToken
	}
}

// folder finds the backup folder the app made, or makes it.
func (d *driveSession) folder() (string, error) {
	return d.childFolder(driveFolderName, "")
}

// childFolder finds or makes a folder inside parent ("" for anywhere).
func (d *driveSession) childFolder(name, parent string) (string, error) {
	query := "name='" + name + "' and mimeType='" + driveFolderMIME + "' and trashed=false"
	folder := map[string]interface{}{"name": name, "mimeType": driveFolderMIME}
	if parent != "" {
		query += " and '" + parent + "' in parents"
		folder["parents"] = []string{parent}
	}
	found, err := d.list(query)
	if err != nil {
		return "", err
	}
	if len(found) > 0 {
		return found[0].ID, nil
	}
	meta, _ := json.Marshal(folder)
	var f driveFile
	if err = d.do(http.MethodPost, driveAPI+"/files?fields=id", bytes.NewReader(meta), "application/json", &f); err != nil {
		return "", err
	}
	return f.ID, nil
}

// upload sends a file with a resumable upload (two requests).
func (d *driveSession) upload(folderID, name, path string) error {
	meta, _ := json.Marshal(map[string]interface{}{"name": name, "parents": []string{folderID}, "mimeType": "application/octet-stream"})
	req, err := http.NewRequestWithContext(d.ctx, http.MethodPost, driveUploadAPI+"/files?uploadType=resumable&fields=id", bytes.NewReader(meta))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+d.token)
	req.Header.Set("Content-Type", "application/json; charset=UTF-8")
	req.Header.Set("X-Upload-Content-Type", "application/octet-stream")
	resp, err := d.client.Do(req)
	if err != nil {
		return err
	}
	io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	resp.Body.Close()
	location := resp.Header.Get("Location")
	if resp.StatusCode/100 != 2 || location == "" {
		return &googleError{Status: resp.StatusCode, Body: "could not start the upload"}
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	put, err := http.NewRequestWithContext(d.ctx, http.MethodPut, location, f)
	if err != nil {
		return err
	}
	put.ContentLength = info.Size()
	put.Header.Set("Content-Type", "application/octet-stream")
	return googleJSON(d.client, put, nil)
}

// prune deletes copies older than keep days, judged by the date in their
// names (forum-YYYYMMDD.db.enc), so other files are never touched.
func (d *driveSession) prune(folderID string, keep int, now time.Time) (int, error) {
	files, err := d.list("'" + folderID + "' in parents and trashed=false")
	if err != nil {
		return 0, err
	}
	cutoff := now.UTC().AddDate(0, 0, -keep)
	sort.Slice(files, func(i, j int) bool { return files[i].Name < files[j].Name })
	removed := 0
	for _, f := range files {
		stamp, ok := strings.CutPrefix(f.Name, "forum-")
		if !ok || !strings.HasSuffix(stamp, ".db.enc") {
			continue
		}
		date, err := time.Parse("20060102", strings.TrimSuffix(stamp, ".db.enc"))
		if err != nil || !date.Before(cutoff) {
			continue
		}
		if err = d.do(http.MethodDelete, driveAPI+"/files/"+url.PathEscape(f.ID), nil, "", nil); err != nil {
			return removed, err
		}
		removed++
	}
	return removed, nil
}

// GDriveBackup encrypts today's backup and uploads it once; a marker file
// next to the backup records that it arrived, so a failed upload is tried
// again the next hour. New images follow (gdriveimages.go). It does nothing
// when Drive is not set up.
func GDriveBackup(ctx context.Context) error {
	c, ok, err := gdriveFromEnv()
	if err != nil || !ok {
		return err
	}
	client := &http.Client{Timeout: 30 * time.Minute}
	if err = gdriveUpload(ctx, client, c, todayBackup(), time.Now()); err != nil {
		return err
	}
	return gdriveImages(ctx, client, c, uploadsDir, todayBackup(), time.Now())
}

func gdriveUpload(ctx context.Context, client *http.Client, c gdriveConfig, path string, now time.Time) error {
	marker := path + gdriveMarkerName
	if _, err := os.Stat(marker); err == nil {
		return nil
	}
	if _, err := os.Stat(path); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	encrypted := path + ".enc.tmp"
	defer os.Remove(encrypted)
	if err := EncryptBackup(path, encrypted, c.Key); err != nil {
		return fmt.Errorf("encrypting the backup: %w", err)
	}
	d, err := newDriveSession(ctx, client, c)
	if err != nil {
		return err
	}
	folderID, err := d.folder()
	if err != nil {
		return fmt.Errorf("Drive folder: %w", err)
	}
	name := filepath.Base(path) + ".enc"
	// A retry after a lost answer must not leave two copies of one day.
	existing, err := d.list("name='" + name + "' and '" + folderID + "' in parents and trashed=false")
	if err != nil {
		return err
	}
	for _, f := range existing {
		_ = d.do(http.MethodDelete, driveAPI+"/files/"+url.PathEscape(f.ID), nil, "", nil)
	}
	if err = d.upload(folderID, name, encrypted); err != nil {
		return fmt.Errorf("Drive upload: %w", err)
	}
	if _, err = d.prune(folderID, c.KeepDays, now); err != nil {
		return fmt.Errorf("removing old copies from Drive: %w", err)
	}
	return os.WriteFile(marker, []byte(now.UTC().Format(time.RFC3339)+" "+name+"\n"), 0o600)
}

// DeviceSignIn runs Google's sign-in for devices without a browser: it
// shows a code to enter at google.com/device and waits for the owner to
// allow access, then returns the refresh token to keep in
// GDRIVE_REFRESH_TOKEN.
func DeviceSignIn(ctx context.Context, clientID, clientSecret string, show func(verificationURL, code string)) (string, error) {
	client := &http.Client{Timeout: 30 * time.Second}
	var start struct {
		DeviceCode      string `json:"device_code"`
		UserCode        string `json:"user_code"`
		VerificationURL string `json:"verification_url"`
		ExpiresIn       int    `json:"expires_in"`
		Interval        int    `json:"interval"`
	}
	if err := postForm(ctx, client, googleDeviceURL, url.Values{"client_id": {clientID}, "scope": {driveScope}}, &start); err != nil {
		return "", fmt.Errorf("starting Google sign-in (is the OAuth client of type “TVs and Limited Input devices”?): %w", err)
	}
	show(start.VerificationURL, start.UserCode)
	interval := time.Duration(max(start.Interval, 5)) * time.Second
	deadline := time.Now().Add(time.Duration(max(start.ExpiresIn, 60)) * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(interval):
		}
		var tok struct {
			RefreshToken string `json:"refresh_token"`
		}
		err := postForm(ctx, client, googleTokenURL, url.Values{"client_id": {clientID}, "client_secret": {clientSecret}, "device_code": {start.DeviceCode}, "grant_type": {"urn:ietf:params:oauth:grant-type:device_code"}}, &tok)
		if err == nil {
			if tok.RefreshToken == "" {
				return "", errors.New("Google did not return a refresh token")
			}
			return tok.RefreshToken, nil
		}
		var ge *googleError
		if !errors.As(err, &ge) {
			return "", err
		}
		switch {
		case strings.Contains(ge.Body, "authorization_pending"):
		case strings.Contains(ge.Body, "slow_down"):
			interval += 5 * time.Second
		case strings.Contains(ge.Body, "access_denied"):
			return "", errors.New("access was not allowed")
		default:
			return "", err
		}
	}
	return "", errors.New("the code expired; run the setup again")
}

// TestGDrive signs in, makes sure the folder exists and reports it.
func TestGDrive(ctx context.Context) (string, error) {
	c, ok, err := gdriveFromEnv()
	if err != nil {
		return "", err
	}
	if !ok {
		return "", errors.New("Google Drive backup is not set up")
	}
	d, err := newDriveSession(ctx, &http.Client{Timeout: time.Minute}, c)
	if err != nil {
		return "", err
	}
	return d.folder()
}
