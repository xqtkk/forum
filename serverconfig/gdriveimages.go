package serverconfig

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Uploaded images in Google Drive. An image never changes after it is
// saved and has a random name, so each one is encrypted and uploaded once,
// into the folder "Images" inside "Forum backups", instead of being sent
// again with every daily copy. An image deleted from the forum stays in
// Drive for GDRIVE_KEEP_DAYS more, because older database copies still
// show it: the file is renamed to say when it was found missing.

const (
	uploadsDir          = "uploads"
	driveImagesFolder   = "Images"
	gdriveImagesMarker  = ".gdrive-images"
	encryptedSuffix     = ".enc"
	deletedImageMark    = ".enc.deleted-"
	unsettledImageAge   = 10 * time.Minute
	deletedImageDateFmt = "20060102"
)

// imageName matches the names the forum gives to uploads. Anything else is
// neither sent nor, on restore, written to disk.
var imageName = regexp.MustCompile(`^[A-Za-z0-9_-]+\.(png|jpg|gif)$`)

// driveImage reads the image's own name from its name in Drive. deleted is
// the date it was found missing, or "" while the forum still has it.
func driveImage(remote string) (name, deleted string, ok bool) {
	if base, date, found := strings.Cut(remote, deletedImageMark); found {
		_, err := time.Parse(deletedImageDateFmt, date)
		return base, date, err == nil && imageName.MatchString(base)
	}
	base, found := strings.CutSuffix(remote, encryptedSuffix)
	return base, "", found && imageName.MatchString(base)
}

func (d *driveSession) rename(id, name string) error {
	body, _ := json.Marshal(map[string]string{"name": name})
	return d.do(http.MethodPatch, driveAPI+"/files/"+url.PathEscape(id), strings.NewReader(string(body)), "application/json", nil)
}

func (d *driveSession) remove(id string) error {
	return d.do(http.MethodDelete, driveAPI+"/files/"+url.PathEscape(id), nil, "", nil)
}

// download saves a file from Drive to dst.
func (d *driveSession) download(id, dst string) error {
	req, err := http.NewRequestWithContext(d.ctx, http.MethodGet, driveAPI+"/files/"+url.PathEscape(id)+"?alt=media", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+d.token)
	resp, err := d.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return &googleError{Status: resp.StatusCode, Body: "could not download the file"}
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, resp.Body)
	return errors.Join(err, out.Close())
}

func (d *driveSession) imagesFolder() (string, error) {
	parent, err := d.folder()
	if err != nil {
		return "", err
	}
	return d.childFolder(driveImagesFolder, parent)
}

// gdriveImages sends the images Drive does not have yet, once a day. The
// marker next to the day's backup is written only when everything arrived,
// so whatever is missing is tried again the next hour.
func gdriveImages(ctx context.Context, client *http.Client, c gdriveConfig, dir, backup string, now time.Time) error {
	marker := backup + gdriveImagesMarker
	if _, err := os.Stat(marker); err == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	d, err := newDriveSession(ctx, client, c)
	if err != nil {
		return err
	}
	complete, err := d.syncImages(c, dir, backup+".image.tmp", now)
	if err != nil {
		return fmt.Errorf("images: %w", err)
	}
	if !complete {
		return nil
	}
	return os.WriteFile(marker, []byte(now.UTC().Format(time.RFC3339)+"\n"), 0o600)
}

// syncImages reports false when an image was too new to send: it may still
// be being written, or have its metadata (such as the location) in it.
func (d *driveSession) syncImages(c gdriveConfig, dir, temp string, now time.Time) (bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		return false, err
	}
	local := map[string]bool{}
	for _, e := range entries {
		if e.Type().IsRegular() && imageName.MatchString(e.Name()) {
			local[e.Name()] = true
		}
	}
	// No images at all looks more like a lost disk than like a clean-up:
	// leave Drive alone.
	if len(local) == 0 {
		return true, nil
	}
	folderID, err := d.imagesFolder()
	if err != nil {
		return false, fmt.Errorf("Drive folder: %w", err)
	}
	remote, err := d.list("'" + folderID + "' in parents and trashed=false")
	if err != nil {
		return false, err
	}
	sent := map[string]bool{}
	cutoff := now.UTC().AddDate(0, 0, -c.KeepDays).Format(deletedImageDateFmt)
	for _, f := range remote {
		name, deleted, ok := driveImage(f.Name)
		switch {
		case !ok:
		case local[name] && sent[name]:
			// A retry after a lost answer left a second copy.
			err = d.remove(f.ID)
		case local[name]:
			sent[name] = true
			if deleted != "" {
				err = d.rename(f.ID, name+encryptedSuffix)
			}
		case deleted == "":
			err = d.rename(f.ID, name+deletedImageMark+now.UTC().Format(deletedImageDateFmt))
		case deleted < cutoff:
			err = d.remove(f.ID)
		}
		if err != nil {
			return false, err
		}
	}
	defer os.Remove(temp)
	complete := true
	for name := range local {
		if sent[name] {
			continue
		}
		path := filepath.Join(dir, name)
		info, err := os.Stat(path)
		if os.IsNotExist(err) {
			continue // deleted meanwhile
		}
		if err != nil {
			return false, err
		}
		if now.Sub(info.ModTime()) < unsettledImageAge {
			complete = false
			continue
		}
		if err = EncryptBackup(path, temp, c.Key); os.IsNotExist(err) {
			continue
		} else if err != nil {
			return false, fmt.Errorf("encrypting: %w", err)
		}
		if err = d.upload(folderID, name+encryptedSuffix, temp); err != nil {
			return false, fmt.Errorf("Drive upload: %w", err)
		}
	}
	return complete, nil
}

// GDriveRestoreImages brings the images in Drive back into uploads/ and
// returns how many it restored. Images already there are left as they are.
// withDeleted adds those deleted from the forum lately, which an older
// database copy may still show.
func GDriveRestoreImages(ctx context.Context, withDeleted bool) (int, error) {
	c, ok, err := gdriveFromEnv()
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, errors.New("Google Drive backup is not set up")
	}
	d, err := newDriveSession(ctx, &http.Client{Timeout: 30 * time.Minute}, c)
	if err != nil {
		return 0, err
	}
	return d.restoreImages(c, uploadsDir, withDeleted)
}

func (d *driveSession) restoreImages(c gdriveConfig, dir string, withDeleted bool) (int, error) {
	folderID, err := d.imagesFolder()
	if err != nil {
		return 0, fmt.Errorf("Drive folder: %w", err)
	}
	remote, err := d.list("'" + folderID + "' in parents and trashed=false")
	if err != nil {
		return 0, err
	}
	if err = os.MkdirAll(dir, 0o755); err != nil {
		return 0, err
	}
	temp := filepath.Join(dir, ".restore.tmp")
	defer os.Remove(temp)
	restored := 0
	for _, f := range remote {
		name, deleted, ok := driveImage(f.Name)
		if !ok || (deleted != "" && !withDeleted) {
			continue
		}
		path := filepath.Join(dir, name)
		if _, err = os.Stat(path); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return restored, err
		}
		if err = d.download(f.ID, temp); err != nil {
			return restored, fmt.Errorf("%s: %w", name, err)
		}
		if err = DecryptBackup(temp, path, c.Key); err != nil {
			return restored, fmt.Errorf("%s: %w", name, err)
		}
		restored++
	}
	return restored, nil
}
