// SPDX-License-Identifier: Apache-2.0

package oidc

import (
	"context"
	"crypto/subtle"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	gooidc "github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/redact"
)

// Connection is one org's OIDC client registration.
type Connection struct {
	Issuer       string
	ClientID     string
	ClientSecret redact.Secret
	RedirectURL  string
}

// Identity is what a verified ID token says about the user.
type Identity struct {
	Subject string
	Email   string // lower case
	Name    string
}

// Errors. Callers answer 401 for all of them and never echo details.
var (
	ErrDiscovery = errors.New("oidc: provider discovery failed")
	ErrExchange  = errors.New("oidc: code exchange failed")
	ErrToken     = errors.New("oidc: id token invalid") // issuer, audience, expiry, signature
	ErrNonce     = errors.New("oidc: nonce mismatch")
	ErrEmail     = errors.New("oidc: no verified email")
	ErrNoIDToken = errors.New("oidc: no id_token in token response")
	ErrNotHTTPS  = errors.New("oidc: issuer must be https")
)

const providerCacheTTL = time.Hour

// maxSkew is how far in the future an ID token's iat may be.
const maxSkew = 5 * time.Minute

// signingAlgs are the ID token algorithms accepted, whatever the discovery
// document advertises: asymmetric only, so never "none" and never an HMAC
// keyed with something public (client secrets are not used to sign).
var signingAlgs = []string{
	gooidc.RS256, gooidc.RS384, gooidc.RS512,
	gooidc.ES256, gooidc.ES384, gooidc.ES512,
	gooidc.PS256, gooidc.PS384, gooidc.PS512, gooidc.EdDSA,
}

// RP is a relying party for any number of connections. Providers (discovery
// documents and JWKS) are cached per issuer.
type RP struct {
	client *http.Client
	now    func() time.Time

	mu        sync.Mutex
	providers map[string]cached
}

type cached struct {
	p  *gooidc.Provider
	at time.Time
}

// New returns an RP that reaches IdPs with client (use safehttp.New).
func New(client *http.Client) *RP {
	return &RP{client: client, providers: map[string]cached{}, now: time.Now}
}

func (rp *RP) ctx(ctx context.Context) context.Context {
	return gooidc.ClientContext(ctx, rp.client)
}

// Provider returns the discovered provider for issuer. Discovery checks that
// the document's issuer equals issuer exactly.
func (rp *RP) Provider(ctx context.Context, issuer string) (*gooidc.Provider, error) {
	if !strings.HasPrefix(issuer, "https://") {
		return nil, ErrNotHTTPS
	}
	rp.mu.Lock()
	c, ok := rp.providers[issuer]
	rp.mu.Unlock()
	if ok && rp.now().Sub(c.at) < providerCacheTTL {
		return c.p, nil
	}
	// The provider keeps this context for later JWKS fetches: keep the client,
	// drop the request's cancellation.
	p, err := gooidc.NewProvider(rp.ctx(context.WithoutCancel(ctx)), issuer)
	if err != nil {
		return nil, ErrDiscovery
	}
	rp.mu.Lock()
	rp.providers[issuer] = cached{p: p, at: rp.now()}
	rp.mu.Unlock()
	return p, nil
}

func (rp *RP) oauth(p *gooidc.Provider, c Connection) *oauth2.Config {
	return &oauth2.Config{
		ClientID:     c.ClientID,
		ClientSecret: c.ClientSecret.Reveal(),
		Endpoint:     p.Endpoint(),
		RedirectURL:  c.RedirectURL,
		Scopes:       []string{gooidc.ScopeOpenID, "email", "profile"},
	}
}

// AuthURL is where to send the browser: authorization code flow with state,
// nonce and PKCE (S256).
func (rp *RP) AuthURL(ctx context.Context, c Connection, state, nonce, verifier, loginHint string) (string, error) {
	p, err := rp.Provider(ctx, c.Issuer)
	if err != nil {
		return "", err
	}
	opts := []oauth2.AuthCodeOption{gooidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier)}
	if loginHint != "" {
		opts = append(opts, oauth2.SetAuthURLParam("login_hint", loginHint))
	}
	return rp.oauth(p, c).AuthCodeURL(state, opts...), nil
}

// NewVerifier returns a PKCE code verifier.
func NewVerifier() string { return oauth2.GenerateVerifier() }

// Exchange redeems code with the PKCE verifier and verifies the ID token:
// signature by the issuer's JWKS, iss, aud (and azp when there are several
// audiences), exp, nonce, and email_verified.
func (rp *RP) Exchange(ctx context.Context, c Connection, code, verifier, nonce string) (Identity, error) {
	p, err := rp.Provider(ctx, c.Issuer)
	if err != nil {
		return Identity{}, err
	}
	tok, err := rp.oauth(p, c).Exchange(rp.ctx(ctx), code, oauth2.VerifierOption(verifier))
	if err != nil {
		return Identity{}, ErrExchange
	}
	raw, ok := tok.Extra("id_token").(string)
	if !ok || raw == "" {
		return Identity{}, ErrNoIDToken
	}
	return rp.verify(ctx, p, c, raw, nonce)
}

func (rp *RP) verify(ctx context.Context, p *gooidc.Provider, c Connection, raw, nonce string) (Identity, error) {
	v := p.Verifier(&gooidc.Config{ClientID: c.ClientID, Now: rp.now, SupportedSigningAlgs: signingAlgs})
	idt, err := v.Verify(rp.ctx(ctx), raw)
	if err != nil {
		return Identity{}, ErrToken
	}
	// go-oidc checks exp (and nbf with 5 minutes of leeway) but not iat.
	if idt.IssuedAt.After(rp.now().Add(maxSkew)) {
		return Identity{}, ErrToken
	}
	if nonce == "" || subtle.ConstantTimeCompare([]byte(idt.Nonce), []byte(nonce)) != 1 {
		return Identity{}, ErrNonce
	}
	var cl struct {
		Email         string `json:"email"`
		EmailVerified any    `json:"email_verified"` // bool, or "true" from some IdPs
		Name          string `json:"name"`
		Azp           string `json:"azp"`
	}
	if err := idt.Claims(&cl); err != nil {
		return Identity{}, ErrToken
	}
	if len(idt.Audience) > 1 && cl.Azp != c.ClientID {
		return Identity{}, ErrToken
	}
	if !slices.Contains(idt.Audience, c.ClientID) {
		return Identity{}, ErrToken
	}
	verified := cl.EmailVerified == true || cl.EmailVerified == "true"
	email := strings.ToLower(strings.TrimSpace(cl.Email))
	if !verified || email == "" || !strings.Contains(email, "@") {
		return Identity{}, ErrEmail
	}
	return Identity{Subject: idt.Subject, Email: email, Name: cl.Name}, nil
}
