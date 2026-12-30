// Command oracle-launch keeps asking Oracle Cloud for a free server for the
// forum until one is free: an Ampere A1 (1 OCPU, 6 GB) or, failing that, an
// AMD E2.1.Micro (1 GB), in any availability domain of the home region.
//
// It reads an OCI config file (the [DEFAULT] profile: user, fingerprint,
// tenancy, region, key_file), signs requests with the API key and talks to
// the REST API directly, so nothing else needs installing. It stops as soon
// as an instance named "forum" exists and prints its public IP address.
//
//	oracle-launch.exe [-config path] [-ssh public-key-file]
package main

import (
	"bufio"
	"bytes"
	"crypto"
	"crypto/md5"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type config struct {
	User, Fingerprint, Tenancy, Region, KeyFile string
	key                                         *rsa.PrivateKey
}

func readConfig(path string) (*config, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	c := &config{}
	section := ""
	scan := bufio.NewScanner(f)
	for scan.Scan() {
		line := strings.TrimSpace(scan.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") {
			section = strings.Trim(line, "[]")
			continue
		}
		if section != "DEFAULT" {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch strings.TrimSpace(k) {
		case "user":
			c.User = v
		case "fingerprint":
			c.Fingerprint = v
		case "tenancy":
			c.Tenancy = v
		case "region":
			c.Region = v
		case "key_file":
			c.KeyFile = v
		}
	}
	if c.User == "" || c.Fingerprint == "" || c.Tenancy == "" || c.Region == "" || c.KeyFile == "" {
		return nil, errors.New("config needs user, fingerprint, tenancy, region and key_file")
	}
	if !filepath.IsAbs(c.KeyFile) {
		c.KeyFile = filepath.Join(filepath.Dir(path), c.KeyFile)
	}
	raw, err := os.ReadFile(c.KeyFile)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, errors.New("key_file is not a PEM key")
	}
	if k, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		c.key = k
	} else if k8, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		rk, ok := k8.(*rsa.PrivateKey)
		if !ok {
			return nil, errors.New("key_file must be an RSA key")
		}
		c.key = rk
	} else {
		return nil, fmt.Errorf("key_file: %v", err)
	}
	der, _ := x509.MarshalPKIXPublicKey(&c.key.PublicKey)
	sum := md5.Sum(der)
	parts := make([]string, len(sum))
	for i, b := range sum {
		parts[i] = fmt.Sprintf("%02x", b)
	}
	if got := strings.Join(parts, ":"); got != c.Fingerprint {
		return nil, fmt.Errorf("the key's fingerprint is %s, the config says %s", got, c.Fingerprint)
	}
	return c, nil
}

type apiError struct {
	Status  int
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *apiError) Error() string { return fmt.Sprintf("%d %s: %s", e.Status, e.Code, e.Message) }

var client = &http.Client{Timeout: 60 * time.Second}

// call sends a request signed with OCI's HTTP signature scheme.
func (c *config) call(method, rawURL string, body interface{}, out interface{}) error {
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return err
		}
	}
	req, err := http.NewRequest(method, rawURL, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	date := time.Now().UTC().Format(http.TimeFormat)
	req.Header.Set("Date", date)
	req.Header.Set("Accept", "application/json")
	target := strings.ToLower(method) + " " + req.URL.RequestURI()
	signing := "date: " + date + "\n(request-target): " + target + "\nhost: " + req.URL.Host
	headers := "date (request-target) host"
	if method == http.MethodPost || method == http.MethodPut {
		sum := sha256.Sum256(payload)
		hash := base64.StdEncoding.EncodeToString(sum[:])
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Content-Sha256", hash)
		req.ContentLength = int64(len(payload))
		signing += fmt.Sprintf("\ncontent-length: %d\ncontent-type: application/json\nx-content-sha256: %s", len(payload), hash)
		headers += " content-length content-type x-content-sha256"
	}
	digest := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, c.key, crypto.SHA256, digest[:])
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", fmt.Sprintf(`Signature version="1",keyId="%s/%s/%s",algorithm="rsa-sha256",headers="%s",signature="%s"`,
		c.Tenancy, c.User, c.Fingerprint, headers, base64.StdEncoding.EncodeToString(sig)))
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode/100 != 2 {
		e := &apiError{Status: resp.StatusCode}
		_ = json.Unmarshal(data, e)
		if e.Message == "" {
			e.Message = strings.TrimSpace(string(data))
		}
		return e
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}

func (c *config) iaas(path string, q url.Values) string {
	u := "https://iaas." + c.Region + ".oraclecloud.com/20160918" + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	return u
}

type shape struct {
	Name   string
	Config map[string]float64
	image  string
}

func main() {
	exe, _ := os.Executable()
	dir := filepath.Dir(exe)
	cfgPath := flag.String("config", filepath.Join(dir, "config"), "OCI config file")
	sshPath := flag.String("ssh", filepath.Join(dir, "oracle-forum.pub"), "SSH public key put on the server")
	flag.Parse()
	logFile, err := os.OpenFile(filepath.Join(dir, "oracle-launch.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err == nil {
		log.SetOutput(io.MultiWriter(os.Stdout, logFile))
	}
	log.SetFlags(log.Ldate | log.Ltime)
	if err := run(*cfgPath, *sshPath, dir); err != nil {
		log.Printf("stopped: %v", err)
		os.Exit(1)
	}
}

func run(cfgPath, sshPath, dir string) error {
	c, err := readConfig(cfgPath)
	if err != nil {
		return err
	}
	sshKey, err := os.ReadFile(sshPath)
	if err != nil {
		return err
	}
	// Who am I: also proves the key and the IDs are right.
	var user struct {
		Name string `json:"name"`
	}
	if err = c.call("GET", "https://identity."+c.Region+".oraclecloud.com/20160918/users/"+c.User, nil, &user); err != nil {
		return fmt.Errorf("signing in with the API key failed: %w", err)
	}
	log.Printf("signed in as %s, region %s", user.Name, c.Region)
	var ads []struct {
		Name string `json:"name"`
	}
	if err = c.call("GET", "https://identity."+c.Region+".oraclecloud.com/20160918/availabilityDomains?compartmentId="+url.QueryEscape(c.Tenancy), nil, &ads); err != nil {
		return err
	}
	var subnets []struct {
		ID           string `json:"id"`
		Name         string `json:"displayName"`
		NoPublicIP   bool   `json:"prohibitPublicIpOnVnic"`
		LifecycleSta string `json:"lifecycleState"`
	}
	if err = c.call("GET", c.iaas("/subnets", url.Values{"compartmentId": {c.Tenancy}}), nil, &subnets); err != nil {
		return err
	}
	subnet := ""
	for _, s := range subnets {
		if !s.NoPublicIP && s.LifecycleSta == "AVAILABLE" {
			subnet = s.ID
			log.Printf("using subnet %s", s.Name)
			break
		}
	}
	if subnet == "" {
		return errors.New("no public subnet: run deploy/oracle-launch.sh once in Cloud Shell to create the network")
	}
	shapes := []*shape{
		{Name: "VM.Standard.A1.Flex", Config: map[string]float64{"ocpus": 1, "memoryInGBs": 6}},
		{Name: "VM.Standard.E2.1.Micro"},
	}
	for _, s := range shapes {
		var images []struct {
			ID   string `json:"id"`
			Name string `json:"displayName"`
		}
		q := url.Values{"compartmentId": {c.Tenancy}, "operatingSystem": {"Canonical Ubuntu"}, "operatingSystemVersion": {"24.04"},
			"shape": {s.Name}, "sortBy": {"TIMECREATED"}, "sortOrder": {"DESC"}, "limit": {"1"}}
		if err = c.call("GET", c.iaas("/images", q), nil, &images); err != nil {
			return err
		}
		if len(images) == 0 {
			return fmt.Errorf("no Ubuntu 24.04 image for %s", s.Name)
		}
		s.image = images[0].ID
		log.Printf("%s: image %s", s.Name, images[0].Name)
	}
	// skip remembers shape/AD pairs the tenancy is not allowed to use
	// (LimitExceeded), so they stop costing requests.
	skip := map[string]bool{}
	for round := 1; ; round++ {
		if id, err := existing(c); err != nil {
			log.Printf("could not list instances: %v", err)
		} else if id != "" {
			return finish(c, id, dir)
		}
		for _, s := range shapes {
			for i := 0; i < len(ads); i++ {
				ad := ads[i]
				short := ad.Name[strings.LastIndex(ad.Name, "-")+1:]
				if skip[s.Name+ad.Name] {
					continue
				}
				body := map[string]interface{}{
					"availabilityDomain": ad.Name, "compartmentId": c.Tenancy, "shape": s.Name, "displayName": "forum",
					"sourceDetails":     map[string]string{"sourceType": "image", "imageId": s.image},
					"createVnicDetails": map[string]interface{}{"subnetId": subnet, "assignPublicIp": true},
					"metadata":          map[string]string{"ssh_authorized_keys": strings.TrimSpace(string(sshKey))},
				}
				if s.Config != nil {
					body["shapeConfig"] = s.Config
				}
				var inst struct {
					ID string `json:"id"`
				}
				err := c.call("POST", c.iaas("/instances", nil), body, &inst)
				if err == nil {
					log.Printf("round %d: CREATED %s in AD-%s", round, s.Name, short)
					return finish(c, inst.ID, dir)
				}
				log.Printf("round %d: %s AD-%s: %v", round, s.Name, short, err)
				var ae *apiError
				switch {
				case errors.As(err, &ae) && ae.Status == 429:
					// Too fast: wait, then try the same zone again.
					time.Sleep(3 * time.Minute)
					i--
				case errors.As(err, &ae) && ae.Code == "LimitExceeded":
					log.Printf("%s is not allowed in AD-%s for this account; skipping it from now on", s.Name, short)
					skip[s.Name+ad.Name] = true
				case errors.As(err, &ae) && (ae.Status == 401 || ae.Status == 404 && ae.Code == "NotAuthorizedOrNotFound"):
					return err
				default:
					time.Sleep(30 * time.Second)
				}
			}
		}
		time.Sleep(90 * time.Second)
	}
}

// existing returns the ID of a live instance named "forum", if any.
func existing(c *config) (string, error) {
	var list []struct {
		ID    string `json:"id"`
		State string `json:"lifecycleState"`
	}
	if err := c.call("GET", c.iaas("/instances", url.Values{"compartmentId": {c.Tenancy}, "displayName": {"forum"}}), nil, &list); err != nil {
		return "", err
	}
	for _, i := range list {
		if i.State != "TERMINATED" && i.State != "TERMINATING" {
			return i.ID, nil
		}
	}
	return "", nil
}

// finish waits for the instance to run and reports its public address.
func finish(c *config, id, dir string) error {
	log.Printf("instance %s — waiting for it to start", id)
	for i := 0; i < 60; i++ {
		var inst struct {
			State string `json:"lifecycleState"`
			Shape string `json:"shape"`
		}
		if err := c.call("GET", c.iaas("/instances/"+id, nil), nil, &inst); err == nil && inst.State == "RUNNING" {
			var attachments []struct {
				VnicID string `json:"vnicId"`
			}
			ip := ""
			if err := c.call("GET", c.iaas("/vnicAttachments", url.Values{"compartmentId": {c.Tenancy}, "instanceId": {id}}), nil, &attachments); err == nil && len(attachments) > 0 {
				var vnic struct {
					PublicIP string `json:"publicIp"`
				}
				if c.call("GET", c.iaas("/vnics/"+attachments[0].VnicID, nil), nil, &vnic) == nil {
					ip = vnic.PublicIP
				}
			}
			msg := fmt.Sprintf("server is RUNNING: shape %s, public IP %s\nssh -i oracle-forum.key ubuntu@%s\n", inst.Shape, ip, ip)
			log.Print(msg)
			_ = os.WriteFile(filepath.Join(dir, "server.txt"), []byte(msg), 0o600)
			return nil
		}
		time.Sleep(10 * time.Second)
	}
	return errors.New("the instance did not start within 10 minutes; check the console")
}
