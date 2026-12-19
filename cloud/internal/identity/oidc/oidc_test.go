// SPDX-License-Identifier: Apache-2.0

package oidc

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity/internal/testidp"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/redact"
)

func setup(t *testing.T) (*testidp.OIDC, *RP, Connection) {
	t.Helper()
	idp := testidp.NewOIDC("client-1", "secret-1")
	t.Cleanup(idp.Server.Close)
	rp := New(idp.Server.Client())
	c := Connection{Issuer: idp.Issuer(), ClientID: "client-1", ClientSecret: redact.Secret("secret-1"),
		RedirectURL: "https://app.test/auth/oidc/x/callback"}
	return idp, rp, c
}

// login runs the flow and returns the identity or error.
func login(t *testing.T, idp *testidp.OIDC, rp *RP, c Connection, email string, nonceOverride string) (Identity, error) {
	t.Helper()
	ctx := context.Background()
	verifier := NewVerifier()
	au, err := rp.AuthURL(ctx, c, "state-1", "nonce-1", verifier, email)
	if err != nil {
		return Identity{}, err
	}
	cb, err := idp.Authorize(au, email)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(cb)
	nonce := "nonce-1"
	if nonceOverride != "" {
		nonce = nonceOverride
	}
	return rp.Exchange(ctx, c, u.Query().Get("code"), verifier, nonce)
}

func TestLoginOK(t *testing.T) {
	idp, rp, c := setup(t)
	id, err := login(t, idp, rp, c, "Alice@Example.com", "")
	if err != nil || id.Email != "alice@example.com" {
		t.Fatalf("got %+v %v", id, err)
	}
}

func TestMustFail(t *testing.T) {
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	cases := []struct {
		name   string
		mutate func(m map[string]any)
		sign   *rsa.PrivateKey
		nonce  string
		want   error
	}{
		{"wrong issuer", func(m map[string]any) { m["iss"] = "https://evil.test" }, nil, "", ErrToken},
		{"wrong audience", func(m map[string]any) { m["aud"] = "other-client" }, nil, "", ErrToken},
		{"expired", func(m map[string]any) { m["exp"] = time.Now().Add(-time.Hour).Unix() }, nil, "", ErrToken},
		{"bad signature", nil, other, "", ErrToken},
		{"missing nonce", func(m map[string]any) { delete(m, "nonce") }, nil, "", ErrNonce},
		{"bad nonce", nil, nil, "nonce-other", ErrNonce},
		{"email not verified", func(m map[string]any) { m["email_verified"] = false }, nil, "", ErrEmail},
		{"no email", func(m map[string]any) { delete(m, "email") }, nil, "", ErrEmail},
		{"multi aud wrong azp", func(m map[string]any) { m["aud"] = []string{"client-1", "x"}; m["azp"] = "x" }, nil, "", ErrToken},
		{"iat in the future", func(m map[string]any) { m["iat"] = time.Now().Add(time.Hour).Unix() }, nil, "", ErrToken},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			idp, rp, c := setup(t)
			idp.Mutate, idp.SignWith = tc.mutate, tc.sign
			_, err := login(t, idp, rp, c, "a@example.com", tc.nonce)
			if !errors.Is(err, tc.want) {
				t.Fatalf("want %v, got %v", tc.want, err)
			}
		})
	}
}

// TestAlgRestrictions: an unsigned token and one HMAC-signed with the client
// secret are refused even when discovery advertises those algorithms.
func TestAlgRestrictions(t *testing.T) {
	for _, alg := range []string{"none", "HS256"} {
		t.Run(alg, func(t *testing.T) {
			idp, rp, c := setup(t)
			idp.Alg = alg
			if _, err := login(t, idp, rp, c, "a@example.com", ""); !errors.Is(err, ErrToken) {
				t.Fatalf("want ErrToken, got %v", err)
			}
		})
	}
}

func TestDiscoveryIssuerMismatch(t *testing.T) {
	idp, rp, c := setup(t)
	idp.DiscoveryIssuer = "https://evil.test"
	if _, err := rp.AuthURL(context.Background(), c, "s", "n", NewVerifier(), ""); !errors.Is(err, ErrDiscovery) {
		t.Fatalf("want ErrDiscovery, got %v", err)
	}
}

func TestHTTPIssuerRefused(t *testing.T) {
	rp := New(http.DefaultClient)
	if _, err := rp.Provider(context.Background(), "http://idp.test"); !errors.Is(err, ErrNotHTTPS) {
		t.Fatal(err)
	}
}

func TestPKCEWrongVerifier(t *testing.T) {
	idp, rp, c := setup(t)
	ctx := context.Background()
	au, _ := rp.AuthURL(ctx, c, "s", "n", NewVerifier(), "")
	cb, _ := idp.Authorize(au, "a@example.com")
	u, _ := url.Parse(cb)
	if _, err := rp.Exchange(ctx, c, u.Query().Get("code"), NewVerifier(), "n"); !errors.Is(err, ErrExchange) {
		t.Fatalf("want ErrExchange, got %v", err)
	}
}
