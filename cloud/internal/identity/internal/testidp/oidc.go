// SPDX-License-Identifier: Apache-2.0

// Package testidp holds local identity providers for tests: an OIDC provider
// on httptest and a SAML IdP built on crewjam/saml. Never used by production
// code.
package testidp

import (
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"time"
)

// OIDC is a minimal OpenID provider: discovery, JWKS, token endpoint with
// PKCE. Authorize skips the browser: it reads the auth URL and returns the
// callback URL with a code.
type OIDC struct {
	Server       *httptest.Server
	Key          *rsa.PrivateKey
	ClientID     string
	ClientSecret string
	// Issuer is what discovery and tokens claim; defaults to the server URL.
	// Set DiscoveryIssuer to make discovery lie.
	DiscoveryIssuer string
	// Mutate, if set, changes the ID token claims before signing.
	Mutate func(claims map[string]any)
	// SignWith, if set, signs ID tokens with this key instead (bad signature).
	SignWith *rsa.PrivateKey
	// Alg, if set to "none" or "HS256", produces an unsigned token or one
	// HMAC-signed with the client secret, and discovery advertises it (a
	// hostile or misconfigured IdP).
	Alg string

	mu    sync.Mutex
	codes map[string]grant
}

type grant struct {
	challenge, nonce, email, redirect string
}

// NewOIDC starts a provider. Close it with o.Server.Close().
func NewOIDC(clientID, clientSecret string) *OIDC {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	o := &OIDC{Key: k, ClientID: clientID, ClientSecret: clientSecret, codes: map[string]grant{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", o.discovery)
	mux.HandleFunc("GET /jwks", o.jwks)
	mux.HandleFunc("POST /token", o.token)
	o.Server = httptest.NewTLSServer(mux)
	return o
}

// Issuer is the provider's real issuer URL.
func (o *OIDC) Issuer() string { return o.Server.URL }

func (o *OIDC) discovery(w http.ResponseWriter, r *http.Request) {
	iss := o.Issuer()
	if o.DiscoveryIssuer != "" {
		iss = o.DiscoveryIssuer
	}
	json.NewEncoder(w).Encode(map[string]any{
		"issuer":                                iss,
		"authorization_endpoint":                o.Issuer() + "/authorize",
		"token_endpoint":                        o.Issuer() + "/token",
		"jwks_uri":                              o.Issuer() + "/jwks",
		"id_token_signing_alg_values_supported": o.algs(),
	})
}

func (o *OIDC) jwks(w http.ResponseWriter, r *http.Request) {
	pub := o.Key.PublicKey
	json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]any{{
		"kty": "RSA", "alg": "RS256", "use": "sig", "kid": "k1",
		"n": b64(pub.N.Bytes()), "e": b64(big.NewInt(int64(pub.E)).Bytes()),
	}}})
}

// Authorize simulates the user signing in as email at authURL and returns
// the redirect back to the relying party.
func (o *OIDC) Authorize(authURL, email string) (string, error) {
	u, err := url.Parse(authURL)
	if err != nil {
		return "", err
	}
	q := u.Query()
	if q.Get("client_id") != o.ClientID || q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" {
		return "", fmt.Errorf("testidp: bad authorize request %v", q)
	}
	code := b64(randBytes(16))
	o.mu.Lock()
	o.codes[code] = grant{challenge: q.Get("code_challenge"), nonce: q.Get("nonce"), email: email, redirect: q.Get("redirect_uri")}
	o.mu.Unlock()
	cb, _ := url.Parse(q.Get("redirect_uri"))
	cq := cb.Query()
	cq.Set("code", code)
	cq.Set("state", q.Get("state"))
	cb.RawQuery = cq.Encode()
	return cb.String(), nil
}

func (o *OIDC) token(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	id, sec, ok := r.BasicAuth()
	if !ok {
		id, sec = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}
	if id != o.ClientID || sec != o.ClientSecret {
		http.Error(w, `{"error":"invalid_client"}`, 401)
		return
	}
	o.mu.Lock()
	g, ok := o.codes[r.PostForm.Get("code")]
	delete(o.codes, r.PostForm.Get("code"))
	o.mu.Unlock()
	sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	if !ok || b64(sum[:]) != g.challenge || r.PostForm.Get("redirect_uri") != g.redirect {
		http.Error(w, `{"error":"invalid_grant"}`, 400)
		return
	}
	now := time.Now()
	claims := map[string]any{
		"iss": o.Issuer(), "aud": o.ClientID, "sub": "sub-" + g.email, "email": g.email,
		"email_verified": true, "nonce": g.nonce, "iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(),
	}
	if o.Mutate != nil {
		o.Mutate(claims)
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"access_token": "at", "token_type": "Bearer", "expires_in": 300, "id_token": o.Sign(claims),
	})
}

func (o *OIDC) algs() []string {
	if o.Alg != "" {
		return []string{o.Alg, "RS256"}
	}
	return []string{"RS256"}
}

// Sign returns an RS256 JWT of claims (or per Alg).
func (o *OIDC) Sign(claims map[string]any) string {
	switch o.Alg {
	case "none", "HS256":
		h, _ := json.Marshal(map[string]string{"alg": o.Alg, "typ": "JWT", "kid": "k1"})
		c, _ := json.Marshal(claims)
		in := b64(h) + "." + b64(c)
		if o.Alg == "none" {
			return in + "."
		}
		m := hmac.New(sha256.New, []byte(o.ClientSecret))
		m.Write([]byte(in))
		return in + "." + b64(m.Sum(nil))
	}
	k := o.Key
	if o.SignWith != nil {
		k = o.SignWith
	}
	h, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": "k1"})
	c, _ := json.Marshal(claims)
	in := b64(h) + "." + b64(c)
	sum := sha256.Sum256([]byte(in))
	sig, err := rsa.SignPKCS1v15(rand.Reader, k, crypto.SHA256, sum[:])
	if err != nil {
		panic(err)
	}
	return in + "." + b64(sig)
}

func b64(b []byte) string { return strings.TrimRight(base64.RawURLEncoding.EncodeToString(b), "=") }

func randBytes(n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}
