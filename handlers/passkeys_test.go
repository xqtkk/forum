package handlers

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"forum/database"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
)

// A tiny CBOR encoder, enough to play an authenticator in tests.
func cbor(v interface{}) []byte {
	head := func(major byte, n uint64) []byte {
		switch {
		case n < 24:
			return []byte{major<<5 | byte(n)}
		case n < 256:
			return []byte{major<<5 | 24, byte(n)}
		case n < 65536:
			return binary.BigEndian.AppendUint16([]byte{major<<5 | 25}, uint16(n))
		}
		return binary.BigEndian.AppendUint32([]byte{major<<5 | 26}, uint32(n))
	}
	switch x := v.(type) {
	case int:
		if x < 0 {
			return head(1, uint64(-1-x))
		}
		return head(0, uint64(x))
	case []byte:
		return append(head(2, uint64(len(x))), x...)
	case string:
		return append(head(3, uint64(len(x))), x...)
	case map[interface{}]interface{}:
		var keys []interface{}
		for k := range x {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { return string(cbor(keys[i])) < string(cbor(keys[j])) })
		out := head(5, uint64(len(x)))
		for _, k := range keys {
			out = append(out, cbor(k)...)
			out = append(out, cbor(x[k])...)
		}
		return out
	}
	panic("cbor: unsupported")
}

type fakeAuthenticator struct {
	ec      *ecdsa.PrivateKey
	ed      ed25519.PrivateKey
	rsa     *rsa.PrivateKey
	credID  []byte
	counter uint32
	rpID    string
	origin  string
}

func newAuthenticator(kind string) *fakeAuthenticator {
	a := &fakeAuthenticator{credID: make([]byte, 32), rpID: "localhost", origin: "https://localhost:4000"}
	rand.Read(a.credID)
	switch kind {
	case "ec":
		a.ec, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	case "ed":
		_, a.ed, _ = ed25519.GenerateKey(rand.Reader)
	case "rsa":
		a.rsa, _ = rsa.GenerateKey(rand.Reader, 2048)
	}
	return a
}

func (a *fakeAuthenticator) coseKey() []byte {
	switch {
	case a.ec != nil:
		x, y := make([]byte, 32), make([]byte, 32)
		a.ec.X.FillBytes(x)
		a.ec.Y.FillBytes(y)
		return cbor(map[interface{}]interface{}{1: 2, 3: -7, -1: 1, -2: x, -3: y})
	case a.ed != nil:
		return cbor(map[interface{}]interface{}{1: 1, 3: -8, -1: 6, -2: []byte(a.ed.Public().(ed25519.PublicKey))})
	default:
		e := []byte{1, 0, 1}
		return cbor(map[interface{}]interface{}{1: 3, 3: -257, -1: a.rsa.N.Bytes(), -2: e})
	}
}

func (a *fakeAuthenticator) authData(flags byte, attested bool) []byte {
	h := sha256.Sum256([]byte(a.rpID))
	out := append(h[:], flags)
	out = binary.BigEndian.AppendUint32(out, a.counter)
	if attested {
		out = append(out, make([]byte, 16)...)
		out = binary.BigEndian.AppendUint16(out, uint16(len(a.credID)))
		out = append(out, a.credID...)
		out = append(out, a.coseKey()...)
	}
	return out
}

func (a *fakeAuthenticator) sign(data []byte) []byte {
	switch {
	case a.ec != nil:
		d := sha256.Sum256(data)
		sig, _ := ecdsa.SignASN1(rand.Reader, a.ec, d[:])
		return sig
	case a.ed != nil:
		return ed25519.Sign(a.ed, data)
	default:
		d := sha256.Sum256(data)
		sig, _ := rsa.SignPKCS1v15(rand.Reader, a.rsa, 5, d[:])
		return sig
	}
}

func clientDataFor(kind, challenge, origin string) []byte {
	b, _ := json.Marshal(map[string]interface{}{"type": kind, "challenge": challenge, "origin": origin, "crossOrigin": false})
	return b
}

func postJSON(h http.HandlerFunc, path string, body interface{}, cookies ...*http.Cookie) (*httptest.ResponseRecorder, map[string]interface{}) {
	b, _ := json.Marshal(body)
	r := httptest.NewRequest("POST", "https://localhost:4000"+path, bytes.NewReader(b))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", "https://localhost:4000")
	for _, c := range cookies {
		if c != nil {
			r.AddCookie(c)
		}
	}
	w := httptest.NewRecorder()
	ProtectRequests(h).ServeHTTP(w, r)
	var out map[string]interface{}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w, out
}

func cookieNamed(w *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, c := range w.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func registerPasskey(t *testing.T, a *fakeAuthenticator, session *http.Cookie, flags byte) *httptest.ResponseRecorder {
	t.Helper()
	w, begin := postJSON(PasskeyRegisterBeginHandler, "/passkeys/register/begin", map[string]string{"password": "Goodpass1!"}, session)
	if w.Code != 200 {
		t.Fatalf("register begin: %d %s", w.Code, w.Body.String())
	}
	pk := begin["publicKey"].(map[string]interface{})
	if pk["rp"].(map[string]interface{})["id"] != "localhost" {
		t.Fatalf("rp %v", pk["rp"])
	}
	att := cbor(map[interface{}]interface{}{"fmt": "none", "attStmt": map[interface{}]interface{}{}, "authData": a.authData(flags, true)})
	w, _ = postJSON(PasskeyRegisterFinishHandler, "/passkeys/register/finish?token="+begin["token"].(string), map[string]string{
		"id": b64url.EncodeToString(a.credID), "clientDataJSON": b64url.EncodeToString(clientDataFor("webauthn.create", pk["challenge"].(string), a.origin)),
		"attestationObject": b64url.EncodeToString(att), "name": "Test key",
	}, session)
	return w
}

func passkeyLogin(t *testing.T, a *fakeAuthenticator, flags byte, tamper func(cd *[]byte, ad *[]byte)) *httptest.ResponseRecorder {
	t.Helper()
	w, begin := postJSON(PasskeyLoginBeginHandler, "/passkeys/login/begin", nil)
	cookie := cookieNamed(w, passkeyLoginCookie)
	challenge := begin["publicKey"].(map[string]interface{})["challenge"].(string)
	a.counter++
	cd := clientDataFor("webauthn.get", challenge, a.origin)
	ad := a.authData(flags, false)
	if tamper != nil {
		tamper(&cd, &ad)
	}
	digest := sha256.Sum256(cd)
	sig := a.sign(append(append([]byte{}, ad...), digest[:]...))
	w, _ = postJSON(PasskeyLoginFinishHandler, "/passkeys/login/finish", map[string]string{
		"id": b64url.EncodeToString(a.credID), "clientDataJSON": b64url.EncodeToString(cd),
		"authenticatorData": b64url.EncodeToString(ad), "signature": b64url.EncodeToString(sig),
	}, cookie)
	return w
}

func TestPasskeys(t *testing.T) {
	testDB(t)
	userID := addUser(t, "pk@example.test", "pk_user", "user")
	session := loginCookie(t, "pk@example.test")

	// The password is asked again before a passkey is added.
	if w, _ := postJSON(PasskeyRegisterBeginHandler, "/passkeys/register/begin", map[string]string{"password": "wrong"}, session); w.Code != 403 {
		t.Fatalf("wrong password: %d", w.Code)
	}
	for _, kind := range []string{"ec", "ed", "rsa"} {
		a := newAuthenticator(kind)
		if w := registerPasskey(t, a, session, flagUserPresent|flagUserVerified|flagAttested); w.Code != 200 {
			t.Fatalf("%s register: %d %s", kind, w.Code, w.Body.String())
		}
		w := passkeyLogin(t, a, flagUserPresent|flagUserVerified, nil)
		if w.Code != 200 || cookieNamed(w, "session_id") == nil {
			t.Fatalf("%s sign-in: %d %s", kind, w.Code, w.Body.String())
		}
		if user, ok := lookupSession(cookieNamed(w, "session_id").Value); !ok || user.ID != userID {
			t.Fatalf("%s: signed in as the wrong user", kind)
		}
	}
	db, _ := database.OpenDB()
	defer db.Close()
	var n int
	db.QueryRow("SELECT COUNT(*) FROM passkeys WHERE user_id=?", userID).Scan(&n)
	if n != 3 {
		t.Fatalf("%d passkeys stored", n)
	}

	a := newAuthenticator("ec")
	registerPasskey(t, a, session, flagUserPresent|flagUserVerified|flagAttested)
	// The same credential cannot be registered twice.
	if w := registerPasskey(t, a, session, flagUserPresent|flagUserVerified|flagAttested); w.Code != 422 {
		t.Fatalf("duplicate credential: %d", w.Code)
	}
	bad := map[string]func(cd *[]byte, ad *[]byte){
		"wrong origin": func(cd *[]byte, ad *[]byte) {
			*cd = bytes.Replace(*cd, []byte("https://localhost:4000"), []byte("https://evil.example"), 1)
		},
		"wrong ceremony": func(cd *[]byte, ad *[]byte) {
			*cd = bytes.Replace(*cd, []byte("webauthn.get"), []byte("webauthn.create"), 1)
		},
		"other site": func(cd *[]byte, ad *[]byte) { (*ad)[0] ^= 1 },
		"wrong challenge": func(cd *[]byte, ad *[]byte) {
			*cd = bytes.Replace(*cd, []byte(`"challenge":"`), []byte(`"challenge":"x`), 1)
		},
	}
	for name, tamper := range bad {
		if w := passkeyLogin(t, a, flagUserPresent|flagUserVerified, tamper); w.Code != 401 {
			t.Fatalf("%s accepted: %d", name, w.Code)
		}
	}
	// A signature that does not match.
	w := passkeyLogin(t, a, flagUserPresent|flagUserVerified, func(cd *[]byte, ad *[]byte) {})
	if w.Code != 200 {
		t.Fatalf("good sign-in after refusals: %d", w.Code)
	}
	// Counter going backwards (a cloned key).
	a.counter = 0
	if w := passkeyLogin(t, a, flagUserPresent|flagUserVerified, func(cd *[]byte, ad *[]byte) { binary.BigEndian.PutUint32((*ad)[33:], 1) }); w.Code != 401 {
		t.Fatalf("counter went back, accepted: %d", w.Code)
	}
	a.counter = 100
	// Without user verification an account with two-factor codes still asks one.
	db.Exec("UPDATE users SET totp_enabled=1,totp_secret='JBSWY3DPEHPK3PXP' WHERE id=?", userID)
	w = passkeyLogin(t, a, flagUserPresent, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "/login/2fa") || cookieNamed(w, "session_id") != nil {
		t.Fatalf("2FA not asked: %d %s", w.Code, w.Body.String())
	}
	// With verification (fingerprint, PIN) it counts as both factors.
	w = passkeyLogin(t, a, flagUserPresent|flagUserVerified, nil)
	if !strings.Contains(w.Body.String(), `"redirect": "/"`) || cookieNamed(w, "session_id") == nil {
		t.Fatalf("verified passkey: %s", w.Body.String())
	}
	// A challenge works once and needs its cookie.
	w, begin := postJSON(PasskeyLoginBeginHandler, "/passkeys/login/begin", nil)
	cookie := cookieNamed(w, passkeyLoginCookie)
	challenge := begin["publicKey"].(map[string]interface{})["challenge"].(string)
	a.counter++
	cd := clientDataFor("webauthn.get", challenge, a.origin)
	ad := a.authData(flagUserPresent|flagUserVerified, false)
	digest := sha256.Sum256(cd)
	body := map[string]string{"id": b64url.EncodeToString(a.credID), "clientDataJSON": b64url.EncodeToString(cd), "authenticatorData": b64url.EncodeToString(ad), "signature": b64url.EncodeToString(a.sign(append(append([]byte{}, ad...), digest[:]...)))}
	if w, _ := postJSON(PasskeyLoginFinishHandler, "/passkeys/login/finish", body); w.Code != 400 {
		t.Fatalf("no cookie: %d", w.Code)
	}
	if w, _ := postJSON(PasskeyLoginFinishHandler, "/passkeys/login/finish", body, cookie); w.Code != 200 {
		t.Fatalf("first use: %d", w.Code)
	}
	if w, _ := postJSON(PasskeyLoginFinishHandler, "/passkeys/login/finish", body, cookie); w.Code != 400 {
		t.Fatalf("replayed: %d", w.Code)
	}
	// Settings lists the passkeys; removing one stops it working.
	page := getPage(SettingsHandler, "/settings", session).Body.String()
	if !strings.Contains(page, "Test key") {
		t.Fatal("passkeys not listed")
	}
	var id int
	db.QueryRow("SELECT id FROM passkeys WHERE credential_id=?", b64url.EncodeToString(a.credID)).Scan(&id)
	submit(PasskeysHandler, "/account/passkeys", map[string][]string{"action": {"delete"}, "id": {itoa(id)}}, session)
	db.Exec("UPDATE users SET totp_enabled=0 WHERE id=?", userID)
	if w := passkeyLogin(t, a, flagUserPresent|flagUserVerified, nil); w.Code != 401 {
		t.Fatalf("removed passkey still signs in: %d", w.Code)
	}
}

func TestCBORDecoderRefusesGarbage(t *testing.T) {
	for _, b := range [][]byte{{}, {0x5f}, {0x9b, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff}, {0x62, 'a'}, {0xa1, 0x40, 0x01}, bytes.Repeat([]byte{0x81}, 40)} {
		if _, _, err := cborDecode(b); err == nil {
			t.Fatalf("% x accepted", b)
		}
	}
	v, rest, err := cborDecode(cbor(map[interface{}]interface{}{1: -7, "a": []byte{1, 2}}))
	if err != nil || len(rest) != 0 || v.(map[interface{}]interface{})[int64(1)] != int64(-7) {
		t.Fatalf("round trip: %v %v", v, err)
	}
}
