package handlers

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
)

// A small WebAuthn (passkey) verifier written against the W3C
// specification, using only Go's standard library: a CBOR decoder for the
// authenticator's binary data, COSE public keys (ES256, RS256, Ed25519),
// and the checks of §7.1 (registration) and §7.2 (authentication).
//
// Attestation is not verified: the forum asks for "none", accepts whatever
// format the authenticator sends and trusts the key it registered, as most
// websites do. What matters for signing in is that later signatures are
// made by the same key.

var b64url = base64.RawURLEncoding

// --- CBOR (RFC 8949), only what authenticators use -----------------------

var errCBOR = errors.New("malformed CBOR")

const cborMaxDepth = 16

// cborDecode reads one data item and returns it with the bytes after it.
// Integers become int64, byte strings []byte, text strings string, arrays
// []interface{}, maps map[interface{}]interface{}.
func cborDecode(b []byte) (interface{}, []byte, error) { return cborItem(b, 0) }

func cborItem(b []byte, depth int) (interface{}, []byte, error) {
	if depth > cborMaxDepth || len(b) == 0 {
		return nil, nil, errCBOR
	}
	major, info := b[0]>>5, b[0]&0x1f
	b = b[1:]
	var arg uint64
	switch {
	case info < 24:
		arg = uint64(info)
	case info == 24:
		if len(b) < 1 {
			return nil, nil, errCBOR
		}
		arg, b = uint64(b[0]), b[1:]
	case info == 25:
		if len(b) < 2 {
			return nil, nil, errCBOR
		}
		arg, b = uint64(binary.BigEndian.Uint16(b)), b[2:]
	case info == 26:
		if len(b) < 4 {
			return nil, nil, errCBOR
		}
		arg, b = uint64(binary.BigEndian.Uint32(b)), b[4:]
	case info == 27:
		if len(b) < 8 {
			return nil, nil, errCBOR
		}
		arg, b = binary.BigEndian.Uint64(b), b[8:]
	default:
		return nil, nil, errCBOR // indefinite lengths are not used here
	}
	switch major {
	case 0:
		if arg > math.MaxInt64 {
			return nil, nil, errCBOR
		}
		return int64(arg), b, nil
	case 1:
		if arg > math.MaxInt64 {
			return nil, nil, errCBOR
		}
		return -1 - int64(arg), b, nil
	case 2, 3:
		if arg > uint64(len(b)) {
			return nil, nil, errCBOR
		}
		data := b[:arg]
		if major == 3 {
			return string(data), b[arg:], nil
		}
		return append([]byte(nil), data...), b[arg:], nil
	case 4:
		if arg > uint64(len(b)) {
			return nil, nil, errCBOR
		}
		list := make([]interface{}, 0, arg)
		for i := uint64(0); i < arg; i++ {
			var v interface{}
			var err error
			if v, b, err = cborItem(b, depth+1); err != nil {
				return nil, nil, err
			}
			list = append(list, v)
		}
		return list, b, nil
	case 5:
		if arg > uint64(len(b)) {
			return nil, nil, errCBOR
		}
		m := make(map[interface{}]interface{}, arg)
		for i := uint64(0); i < arg; i++ {
			var k, v interface{}
			var err error
			if k, b, err = cborItem(b, depth+1); err != nil {
				return nil, nil, err
			}
			switch k.(type) {
			case int64, string:
			default:
				return nil, nil, errCBOR
			}
			if v, b, err = cborItem(b, depth+1); err != nil {
				return nil, nil, err
			}
			m[k] = v
		}
		return m, b, nil
	case 6: // tag: return the tagged item
		return cborItem(b, depth+1)
	case 7:
		switch info {
		case 20:
			return false, b, nil
		case 21:
			return true, b, nil
		case 22, 23:
			return nil, b, nil
		}
		return nil, nil, errCBOR
	}
	return nil, nil, errCBOR
}

// --- COSE public keys (RFC 9053) ----------------------------------------

const (
	coseES256 = -7
	coseEdDSA = -8
	coseRS256 = -257
)

// verifyCOSE checks sig over data with a COSE_Key.
func verifyCOSE(coseKey, data, sig []byte) error {
	v, rest, err := cborDecode(coseKey)
	if err != nil || len(rest) != 0 {
		return errors.New("bad public key")
	}
	m, ok := v.(map[interface{}]interface{})
	if !ok {
		return errors.New("bad public key")
	}
	num := func(k int64) int64 { n, _ := m[k].(int64); return n }
	bin := func(k int64) []byte { b, _ := m[k].([]byte); return b }
	switch kty, alg := num(1), num(3); {
	case kty == 2 && alg == coseES256 && num(-1) == 1:
		x, y := bin(-2), bin(-3)
		if len(x) != 32 || len(y) != 32 {
			return errors.New("bad EC key")
		}
		pub := &ecdsa.PublicKey{Curve: elliptic.P256(), X: new(big.Int).SetBytes(x), Y: new(big.Int).SetBytes(y)}
		if !pub.Curve.IsOnCurve(pub.X, pub.Y) {
			return errors.New("EC point not on the curve")
		}
		if sig == nil {
			return nil
		}
		digest := sha256.Sum256(data)
		if !ecdsa.VerifyASN1(pub, digest[:], sig) {
			return errors.New("signature does not match")
		}
		return nil
	case kty == 3 && alg == coseRS256:
		n, e := bin(-1), bin(-2)
		if len(n) < 256 || len(e) == 0 || len(e) > 4 {
			return errors.New("bad RSA key")
		}
		exp := 0
		for _, c := range e {
			exp = exp<<8 | int(c)
		}
		pub := &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: exp}
		if sig == nil {
			return nil
		}
		digest := sha256.Sum256(data)
		return rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest[:], sig)
	case kty == 1 && alg == coseEdDSA && num(-1) == 6:
		x := bin(-2)
		if len(x) != ed25519.PublicKeySize {
			return errors.New("bad Ed25519 key")
		}
		if sig == nil {
			return nil
		}
		if !ed25519.Verify(ed25519.PublicKey(x), data, sig) {
			return errors.New("signature does not match")
		}
		return nil
	}
	return errors.New("unsupported key type")
}

// --- Authenticator data (§6.1) ------------------------------------------

const (
	flagUserPresent  = 0x01
	flagUserVerified = 0x04
	flagAttested     = 0x40
)

type authenticatorData struct {
	RPIDHash     []byte
	Flags        byte
	SignCount    uint32
	CredentialID []byte
	PublicKey    []byte // COSE_Key, raw
}

func parseAuthData(b []byte) (authenticatorData, error) {
	var a authenticatorData
	if len(b) < 37 {
		return a, errors.New("authenticator data too short")
	}
	a.RPIDHash, a.Flags, a.SignCount = b[:32], b[32], binary.BigEndian.Uint32(b[33:37])
	if a.Flags&flagAttested != 0 {
		rest := b[37:]
		if len(rest) < 18 {
			return a, errors.New("attested data too short")
		}
		n := int(binary.BigEndian.Uint16(rest[16:18]))
		rest = rest[18:]
		if n == 0 || n > 1023 || len(rest) < n {
			return a, errors.New("bad credential ID")
		}
		a.CredentialID, rest = rest[:n], rest[n:]
		_, after, err := cborDecode(rest)
		if err != nil {
			return a, errors.New("bad credential public key")
		}
		a.PublicKey = rest[:len(rest)-len(after)]
	}
	return a, nil
}

// --- Client data (§5.8.1) -------------------------------------------------

type clientData struct {
	Type        string `json:"type"`
	Challenge   string `json:"challenge"`
	Origin      string `json:"origin"`
	CrossOrigin bool   `json:"crossOrigin"`
}

func checkClientData(raw []byte, wantType, challenge, origin string) error {
	var c clientData
	if err := json.Unmarshal(raw, &c); err != nil {
		return errors.New("bad client data")
	}
	if c.Type != wantType {
		return fmt.Errorf("wrong ceremony %q", c.Type)
	}
	if subtle.ConstantTimeCompare([]byte(c.Challenge), []byte(challenge)) != 1 {
		return errors.New("challenge does not match")
	}
	if c.Origin != origin || c.CrossOrigin {
		return fmt.Errorf("wrong origin %q", c.Origin)
	}
	return nil
}

// --- Ceremonies -----------------------------------------------------------

type relyingParty struct {
	ID     string // host name, e.g. forum.example.com
	Origin string // https://forum.example.com
}

// verifyRegistration checks a new credential (§7.1) and returns its ID,
// public key and signature counter.
func verifyRegistration(rp relyingParty, challenge string, clientDataJSON, attestationObject []byte) (authenticatorData, error) {
	if err := checkClientData(clientDataJSON, "webauthn.create", challenge, rp.Origin); err != nil {
		return authenticatorData{}, err
	}
	v, rest, err := cborDecode(attestationObject)
	if err != nil || len(rest) != 0 {
		return authenticatorData{}, errors.New("bad attestation object")
	}
	m, _ := v.(map[interface{}]interface{})
	raw, _ := m["authData"].([]byte)
	if _, ok := m["fmt"].(string); !ok || raw == nil {
		return authenticatorData{}, errors.New("bad attestation object")
	}
	a, err := parseAuthData(raw)
	if err != nil {
		return a, err
	}
	want := sha256.Sum256([]byte(rp.ID))
	if !bytes.Equal(a.RPIDHash, want[:]) {
		return a, errors.New("credential is for another site")
	}
	if a.Flags&flagUserPresent == 0 {
		return a, errors.New("the user was not present")
	}
	if a.Flags&flagAttested == 0 || a.PublicKey == nil {
		return a, errors.New("no credential in the response")
	}
	if err = verifyCOSE(a.PublicKey, nil, nil); err != nil {
		return a, err
	}
	return a, nil
}

// verifyAssertion checks a sign-in (§7.2) against a stored public key and
// returns the authenticator data (flags and new counter).
func verifyAssertion(rp relyingParty, challenge string, publicKey []byte, storedCount uint32, clientDataJSON, authData, signature []byte) (authenticatorData, error) {
	if err := checkClientData(clientDataJSON, "webauthn.get", challenge, rp.Origin); err != nil {
		return authenticatorData{}, err
	}
	a, err := parseAuthData(authData)
	if err != nil {
		return a, err
	}
	want := sha256.Sum256([]byte(rp.ID))
	if !bytes.Equal(a.RPIDHash, want[:]) {
		return a, errors.New("signed for another site")
	}
	if a.Flags&flagUserPresent == 0 {
		return a, errors.New("the user was not present")
	}
	digest := sha256.Sum256(clientDataJSON)
	if err = verifyCOSE(publicKey, append(append([]byte(nil), authData...), digest[:]...), signature); err != nil {
		return a, err
	}
	// A counter that does not grow means a copied authenticator. Passkeys
	// synced between devices always report 0, which is allowed.
	if (a.SignCount != 0 || storedCount != 0) && a.SignCount <= storedCount {
		return a, errors.New("signature counter went backwards: the passkey may have been copied")
	}
	return a, nil
}
