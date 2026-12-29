package serverconfig

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Off-site copies: each daily backup is gzipped and uploaded to S3-compatible
// object storage (Cloudflare R2, Backblaze B2, Oracle Object Storage, AWS S3,
// MinIO) when these are set:
//
//	BACKUP_S3_ENDPOINT    https://<account>.r2.cloudflarestorage.com
//	BACKUP_S3_BUCKET      forum-backups
//	BACKUP_S3_ACCESS_KEY  key ID with write access to that bucket only
//	BACKUP_S3_SECRET_KEY  its secret
//	BACKUP_S3_REGION      optional, "auto" by default (R2); e.g. eu-frankfurt-1
//	BACKUP_S3_PREFIX      optional folder inside the bucket, "forum/" by default
//
// How long copies are kept is set with the bucket's lifecycle rules.
type offsiteConfig struct {
	Endpoint, Bucket, AccessKey, SecretKey, Region, Prefix string
}

func offsiteFromEnv() (offsiteConfig, bool, error) {
	c := offsiteConfig{
		Endpoint:  strings.TrimRight(os.Getenv("BACKUP_S3_ENDPOINT"), "/"),
		Bucket:    os.Getenv("BACKUP_S3_BUCKET"),
		AccessKey: os.Getenv("BACKUP_S3_ACCESS_KEY"),
		SecretKey: os.Getenv("BACKUP_S3_SECRET_KEY"),
		Region:    os.Getenv("BACKUP_S3_REGION"),
		Prefix:    os.Getenv("BACKUP_S3_PREFIX"),
	}
	if c.Endpoint == "" && c.Bucket == "" && c.AccessKey == "" && c.SecretKey == "" {
		return c, false, nil
	}
	if c.Endpoint == "" || c.Bucket == "" || c.AccessKey == "" || c.SecretKey == "" {
		return c, false, errors.New("off-site backup needs BACKUP_S3_ENDPOINT, BACKUP_S3_BUCKET, BACKUP_S3_ACCESS_KEY and BACKUP_S3_SECRET_KEY together")
	}
	u, err := url.Parse(c.Endpoint)
	if err != nil || u.Host == "" || (u.Scheme != "https" && !(u.Scheme == "http" && isLoopbackHost(u.Hostname()))) {
		return c, false, errors.New("BACKUP_S3_ENDPOINT must be an https:// address")
	}
	if c.Region == "" {
		c.Region = "auto"
	}
	if c.Prefix == "" {
		c.Prefix = "forum/"
	}
	return c, true, nil
}

func isLoopbackHost(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

// uploadOffsite sends a backup file once; a marker file next to it records
// that it arrived, so an upload that failed is tried again next hour.
func uploadOffsite(ctx context.Context, client *http.Client, c offsiteConfig, path string) error {
	marker := path + ".uploaded"
	if _, err := os.Stat(marker); err == nil {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var packed bytes.Buffer
	zw := gzip.NewWriter(&packed)
	if _, err = zw.Write(raw); err == nil {
		err = zw.Close()
	}
	if err != nil {
		return err
	}
	key := c.Prefix + filepath.Base(path) + ".gz"
	if err = putObject(ctx, client, c, key, packed.Bytes(), time.Now().UTC()); err != nil {
		return err
	}
	return os.WriteFile(marker, []byte(time.Now().UTC().Format(time.RFC3339)+" "+key+"\n"), 0o600)
}

// putObject uploads with an AWS Signature Version 4 header, path-style
// (endpoint/bucket/key), which every S3-compatible service accepts.
func putObject(ctx context.Context, client *http.Client, c offsiteConfig, key string, body []byte, now time.Time) error {
	escapedKey := (&url.URL{Path: key}).EscapedPath()
	target := c.Endpoint + "/" + url.PathEscape(c.Bucket) + "/" + escapedKey
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, target, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.ContentLength = int64(len(body))
	req.Header.Set("Content-Type", "application/gzip")
	signRequest(req, c, body, now)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("off-site backup upload: %s: %s", resp.Status, strings.TrimSpace(string(detail)))
	}
	return nil
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func hmacSHA256(key []byte, data string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(data))
	return mac.Sum(nil)
}

// signingKey derives the SigV4 key for one day, region and service.
func signingKey(secret, date, region, service string) []byte {
	k := hmacSHA256([]byte("AWS4"+secret), date)
	k = hmacSHA256(k, region)
	k = hmacSHA256(k, service)
	return hmacSHA256(k, "aws4_request")
}

func signRequest(req *http.Request, c offsiteConfig, body []byte, now time.Time) {
	amzDate := now.Format("20060102T150405Z")
	date := now.Format("20060102")
	payloadHash := sha256Hex(body)
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	host := req.URL.Host
	signed := "content-type;host;x-amz-content-sha256;x-amz-date"
	canonical := strings.Join([]string{
		req.Method,
		req.URL.EscapedPath(),
		"",
		"content-type:" + req.Header.Get("Content-Type") + "\nhost:" + host + "\nx-amz-content-sha256:" + payloadHash + "\nx-amz-date:" + amzDate + "\n",
		signed,
		payloadHash,
	}, "\n")
	scope := date + "/" + c.Region + "/s3/aws4_request"
	toSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + sha256Hex([]byte(canonical))
	signature := hex.EncodeToString(hmacSHA256(signingKey(c.SecretKey, date, c.Region, "s3"), toSign))
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+c.AccessKey+"/"+scope+", SignedHeaders="+signed+", Signature="+signature)
}
