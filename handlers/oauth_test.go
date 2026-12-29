package handlers

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestPKCEChallengeMatchesRFC7636(t *testing.T) {
	// Test vector from RFC 7636, appendix B.
	if got := pkceChallenge("dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"); got != "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM" {
		t.Fatalf("challenge %s", got)
	}
	if v := pkceVerifier(); len(v) != 43 || v == pkceVerifier() {
		t.Fatalf("bad verifier %q", v)
	}
}

func TestAuthCodeURLCarriesStateAndPKCE(t *testing.T) {
	cfg := oauthSettings{ClientID: "id", RedirectURL: "https://localhost:4000/github/callback", AuthURL: "https://github.com/login/oauth/authorize", Scopes: []string{"read:user", "user:email"}}
	u, err := url.Parse(cfg.authCodeURL("the-state", "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"))
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if q.Get("state") != "the-state" || q.Get("client_id") != "id" || q.Get("scope") != "read:user user:email" || q.Get("code_challenge") != "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM" || q.Get("response_type") != "code" {
		t.Fatalf("bad authorization URL: %s", u)
	}
}

func TestExchangeRejectsProviderErrors(t *testing.T) {
	cfg := oauthSettings{ClientID: "id", ClientSecret: "secret", TokenURL: "https://github.com/login/oauth/access_token"}
	for name, body := range map[string]string{
		"github error with 200": `{"error":"bad_verification_code"}`,
		"no token":              `{"token_type":"bearer"}`,
		"odd token type":        `{"access_token":"x","token_type":"mac"}`,
		"not json":              `access_token=x`,
	} {
		client := &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
		})}
		if _, err := cfg.exchange(context.Background(), client, "code", "verifier"); err == nil {
			t.Fatalf("%s: accepted", name)
		}
	}
}
