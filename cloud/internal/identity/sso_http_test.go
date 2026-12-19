// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity/internal/testidp"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity/session"
)

// verifyDomain adds and verifies d for owner via the fake resolver.
func (e *env) verifyDomain(o user, d string) {
	e.t.Helper()
	m := e.expect(e.do("POST", "/api/v1/orgs/"+o.slug+"/domains", map[string]string{"domain": d}, o.c), 201).json(e.t)
	e.dns[m["txt_name"].(string)] = []string{m["txt_value"].(string)}
	r := e.expect(e.do("POST", "/api/v1/orgs/"+o.slug+"/domains/"+d+"/verify", map[string]string{}, o.c), 200).json(e.t)
	if r["verified"] != true {
		e.t.Fatalf("not verified: %v", r)
	}
}

func oidcEnv(t *testing.T) (*env, *testidp.OIDC) {
	idp := testidp.NewOIDC("client-1", "secret-1")
	t.Cleanup(idp.Server.Close)
	e := newEnv(t, func(c *Config) { c.IdPClient = idp.Server.Client() })
	return e, idp
}

// setupOIDC configures an OIDC connection for o and returns its id.
func (e *env) setupOIDC(o user, idp *testidp.OIDC, extra map[string]any) string {
	e.t.Helper()
	body := map[string]any{"kind": "oidc", "enabled": true,
		"oidc": map[string]string{"issuer": idp.Issuer(), "client_id": "client-1", "client_secret": "secret-1"}}
	for k, v := range extra {
		body[k] = v
	}
	m := e.expect(e.do("PUT", "/api/v1/orgs/"+o.slug+"/sso", body, o.c), 200).json(e.t)
	return m["connection"].(map[string]any)["id"].(string)
}

// local maps a public URL to the test server.
func (e *env) local(u string) string { return strings.TrimPrefix(u, publicURL) }

// oidcLogin runs start -> IdP -> callback and returns the callback response.
func (e *env) oidcLogin(idp *testidp.OIDC, conn, email string) resp {
	e.t.Helper()
	start := e.expect(e.do("GET", "/auth/oidc/"+conn+"/start", nil, creds{}), 302)
	var state string
	for _, c := range (startCookies{start}).all() {
		if c[0] == stateCookie {
			state = c[1]
		}
	}
	cb, err := idp.Authorize(start.hdr.Get("Location"), email)
	if err != nil {
		e.t.Fatal(err)
	}
	return e.do("GET", e.local(cb), nil, creds{}, "Cookie", stateCookie+"="+state)
}

type startCookies struct{ r resp }

func (s startCookies) all() [][2]string {
	var out [][2]string
	for _, h := range s.r.hdr.Values("Set-Cookie") {
		kv := strings.SplitN(strings.SplitN(h, ";", 2)[0], "=", 2)
		if len(kv) == 2 {
			out = append(out, [2]string{kv[0], kv[1]})
		}
	}
	return out
}

func TestOIDCLoginAndJIT(t *testing.T) {
	e, idp := oidcEnv(t)
	o := e.signup("acme", "owner@acme.test")
	conn := e.setupOIDC(o, idp, map[string]any{"jit_role": "viewer"})
	// Client secret is stored encrypted, bound to org and connection.
	ct := e.db.scalar(t, `SELECT secret_ciphertext FROM sso_connections WHERE id = $1`, conn).([]byte)
	if strings.Contains(string(ct), "secret-1") {
		t.Fatal("client secret stored in clear")
	}
	if _, err := e.kms.Decrypt(t.Context(), ct, secretAAD(tenantOrg("00000000-0000-4000-8000-000000000000"), conn)); err == nil {
		t.Fatal("ciphertext decrypts under another org")
	}
	// Existing member signs in.
	r := e.expect(e.oidcLogin(idp, conn, "owner@acme.test"), 302)
	u := e.sessionFor(r.cookie(), "owner@acme.test")
	if u.slug != "acme" {
		t.Fatal(u.slug)
	}
	// JIT refused: domain not verified.
	e.expect(e.oidcLogin(idp, conn, "new@acme.test"), 401)
	// JIT works once the domain is verified, with the configured role.
	e.verifyDomain(o, "acme.test")
	r = e.expect(e.oidcLogin(idp, conn, "new@acme.test"), 302)
	n := e.sessionFor(r.cookie(), "new@acme.test")
	if m := e.do("GET", "/api/v1/me", nil, n.c).json(t); m["role"] != "viewer" {
		t.Fatalf("jit role %v", m["role"])
	}
	// Verified domain, but an email outside it: refused.
	e.expect(e.oidcLogin(idp, conn, "someone@gmail.test"), 401)
	if e.auditCount(o.org, "member.jit") != 1 || e.auditCount(o.org, "auth.login_failed") < 2 {
		t.Fatal("JIT / failures not audited")
	}
	// Login routing: a verified domain goes to SSO.
	m := e.expect(e.do("POST", "/auth/login", map[string]string{"email": "x@acme.test"}, creds{}), 200).json(t)
	if m["next"] != "redirect" || !strings.Contains(m["redirect_url"].(string), "/auth/oidc/"+conn+"/start") {
		t.Fatalf("routing: %v", m)
	}
}

func TestOIDCJITDisabledRefused(t *testing.T) {
	e, idp := oidcEnv(t)
	o := e.signup("acme", "owner@acme.test")
	conn := e.setupOIDC(o, idp, nil)
	e.verifyDomain(o, "acme.test")
	e.expect(e.oidcLogin(idp, conn, "new@acme.test"), 401)
}

func TestOIDCMustFail(t *testing.T) {
	e, idp := oidcEnv(t)
	o := e.signup("acme", "owner@acme.test")
	conn := e.setupOIDC(o, idp, nil)

	start := func() (state, loc string) {
		s := e.expect(e.do("GET", "/auth/oidc/"+conn+"/start", nil, creds{}), 302)
		for _, c := range (startCookies{s}).all() {
			if c[0] == stateCookie {
				state = c[1]
			}
		}
		return state, s.hdr.Get("Location")
	}
	cbFor := func(loc string) (string, url.Values) {
		cb, _ := idp.Authorize(loc, "owner@acme.test")
		u, _ := url.Parse(cb)
		return u.Path, u.Query()
	}
	// State cookie missing (login CSRF) or different from the state param.
	st, loc := start()
	p, q := cbFor(loc)
	e.expect(e.do("GET", p+"?"+q.Encode(), nil, creds{}), 401)
	e.expect(e.do("GET", p+"?"+q.Encode(), nil, creds{}, "Cookie", stateCookie+"="+session.NewSecret().Reveal()), 401)
	// Replayed state: the first use consumes it.
	st, loc = start()
	p, q = cbFor(loc)
	e.expect(e.do("GET", p+"?"+q.Encode(), nil, creds{}, "Cookie", stateCookie+"="+st), 302)
	e.expect(e.do("GET", p+"?"+q.Encode(), nil, creds{}, "Cookie", stateCookie+"="+st), 401)
	// Forged state (cookie and param agree but never issued).
	forged := session.NewSecret().Reveal()
	q.Set("state", forged)
	e.expect(e.do("GET", p+"?"+q.Encode(), nil, creds{}, "Cookie", stateCookie+"="+forged), 401)
	// Expired state.
	st, loc = start()
	p, q = cbFor(loc)
	e.db.sql(t, `UPDATE sso_login_states SET expires_at = now() - interval '1 second'`)
	e.expect(e.do("GET", p+"?"+q.Encode(), nil, creds{}, "Cookie", stateCookie+"="+st), 401)
	// Bad nonce, wrong issuer, wrong audience, unverified email: all 401.
	for name, mut := range map[string]func(map[string]any){
		"nonce":    func(m map[string]any) { m["nonce"] = "other" },
		"issuer":   func(m map[string]any) { m["iss"] = "https://evil.test" },
		"audience": func(m map[string]any) { m["aud"] = "other" },
		"expired":  func(m map[string]any) { m["exp"] = time.Now().Add(-time.Hour).Unix() },
		"email":    func(m map[string]any) { m["email_verified"] = false },
	} {
		idp.Mutate = mut
		if r := e.oidcLogin(idp, conn, "owner@acme.test"); r.code != 401 {
			t.Errorf("%s: %d", name, r.code)
		}
	}
	idp.Mutate = nil
	// Connection disabled.
	e.expect(e.do("PUT", "/api/v1/orgs/acme/sso", map[string]any{"kind": "oidc", "enabled": false,
		"oidc": map[string]string{"issuer": idp.Issuer(), "client_id": "client-1"}}, o.c), 200)
	e.expect(e.do("GET", "/auth/oidc/"+conn+"/start", nil, creds{}), 404)
	// Unknown / malformed connection ids.
	e.expect(e.do("GET", "/auth/oidc/not-a-uuid/start", nil, creds{}), 404)
	e.expect(e.do("GET", "/auth/oidc/00000000-0000-4000-8000-000000000000/start", nil, creds{}), 404)
}

func TestOIDCIdPOfOrgAOnlyLogsIntoOrgA(t *testing.T) {
	e, idp := oidcEnv(t)
	a := e.signup("acme", "owner@acme.test")
	b := e.signup("beta", "owner@beta.test")
	conn := e.setupOIDC(a, idp, map[string]any{"jit_role": "viewer"})
	e.verifyDomain(a, "acme.test")
	// Org A's IdP asserts the owner of org B: no membership in A, domain not A's.
	e.expect(e.oidcLogin(idp, conn, "owner@beta.test"), 401)
	// Even if B's owner is a member of A, the session is A's only.
	e.expect(e.do("POST", "/api/v1/orgs/acme/invitations", map[string]string{"email": "owner@beta.test", "role": "viewer"}, a.c), 201)
	r := e.expect(e.oidcLogin(idp, conn, "owner@beta.test"), 302)
	s := e.sessionFor(r.cookie(), "owner@beta.test")
	e.expect(e.do("GET", "/api/v1/orgs/beta/fleets", nil, s.c), 404)
	e.expect(e.do("GET", "/api/v1/orgs/beta/fleets", nil, b.c), 200)
}

func TestSSOSettingsRules(t *testing.T) {
	e, idp := oidcEnv(t)
	o := e.signup("acme", "owner@acme.test")
	put := func(body map[string]any) resp { return e.do("PUT", "/api/v1/orgs/acme/sso", body, o.c) }
	// http issuer, missing client, failing discovery, bad SAML metadata, owner via group mapping.
	e.expect(put(map[string]any{"kind": "oidc", "oidc": map[string]string{"issuer": "http://idp.test", "client_id": "c", "client_secret": "s"}}), 422)
	e.expect(put(map[string]any{"kind": "oidc", "oidc": map[string]string{"issuer": idp.Issuer()}}), 422)
	e.expect(put(map[string]any{"kind": "oidc", "oidc": map[string]string{"issuer": idp.Issuer() + "/nope", "client_id": "c", "client_secret": "s"}}), 422)
	e.expect(put(map[string]any{"kind": "saml", "saml": map[string]string{"idp_metadata_xml": "<x/>"}}), 422)
	e.expect(put(map[string]any{"kind": "oidc", "group_roles": map[string]string{"g": "owner"},
		"oidc": map[string]string{"issuer": idp.Issuer(), "client_id": "c", "client_secret": "s"}}), 422)
	e.expect(put(map[string]any{"kind": "oidc", "jit_role": "admin",
		"oidc": map[string]string{"issuer": idp.Issuer(), "client_id": "c", "client_secret": "s"}}), 422)
	// sso_enforced needs an enabled connection and a verified domain.
	ok := map[string]any{"kind": "oidc", "enabled": true, "sso_enforced": true,
		"oidc": map[string]string{"issuer": idp.Issuer(), "client_id": "client-1", "client_secret": "secret-1"}}
	e.expect(put(ok), 422)
	e.verifyDomain(o, "acme.test")
	m := e.expect(put(ok), 200).json(t)
	if m["sso_enforced"] != true {
		t.Fatal(m)
	}
	// C-4: a PUT without oidc keeps the stored issuer, client and secret, and
	// an omitted jit_role keeps its value; explicit null clears it.
	// C-5: group_roles come back on GET.
	e.expect(put(map[string]any{"kind": "oidc", "jit_role": "viewer", "group_roles": map[string]string{"Platform": "admin"},
		"oidc": map[string]string{"issuer": idp.Issuer(), "client_id": "client-1"}}), 200)
	m = e.expect(put(map[string]any{"kind": "oidc", "enabled": true, "sso_enforced": false}), 200).json(t)
	c := m["connection"].(map[string]any)
	if m["sso_enforced"] != false || c["enabled"] != true || c["jit_role"] != "viewer" ||
		c["oidc"].(map[string]any)["client_id"] != "client-1" || c["group_roles"].(map[string]any)["Platform"] != "admin" {
		t.Fatalf("keep semantics: %v", m)
	}
	if n := e.db.scalar(t, `SELECT count(*) FROM sso_connections WHERE org_id = $1 AND secret_ciphertext IS NOT NULL`, o.org); n != int64(1) {
		t.Fatalf("stored secret dropped: %v", n)
	}
	m = e.expect(put(map[string]any{"kind": "oidc", "jit_role": nil}), 200).json(t)
	if _, ok := m["connection"].(map[string]any)["jit_role"]; ok {
		t.Fatalf("jit_role null kept: %v", m)
	}
	e.expect(put(map[string]any{"kind": "saml", "enabled": true}), 422) // nothing stored to keep
	// Secrets never come back.
	if strings.Contains(string(e.do("GET", "/api/v1/orgs/acme/sso", nil, o.c).body), "secret-1") {
		t.Fatal("client secret returned")
	}
	// DELETE removes the connection and turns enforcement off.
	e.expect(e.do("DELETE", "/api/v1/orgs/acme/sso", map[string]string{}, o.c), 204)
	if e.db.scalar(t, `SELECT sso_enforced FROM orgs WHERE id = $1`, o.org).(bool) {
		t.Fatal("still enforced")
	}
	if e.auditCount(o.org, "sso.update") != 4 || e.auditCount(o.org, "sso.delete") != 1 {
		t.Fatal("sso changes not audited")
	}
}

func TestEnforcedSSOAndBreakGlass(t *testing.T) {
	e, idp := oidcEnv(t)
	o := e.signup("acme", "owner@acme.test")
	v := e.invite(o, "v@gmail.test", "viewer") // member outside the verified domain
	conn := e.setupOIDC(o, idp, nil)
	e.verifyDomain(o, "acme.test")
	// A link mailed before enforcement is refused after it for non-owners.
	e.expect(e.do("POST", "/auth/login", map[string]string{"email": "v@gmail.test", "org": "acme"}, creds{}), 200)
	pending := e.mail.link("v@gmail.test")
	e.expect(e.do("PUT", "/api/v1/orgs/acme/sso", map[string]any{"kind": "oidc", "enabled": true, "sso_enforced": true,
		"oidc": map[string]string{"issuer": idp.Issuer(), "client_id": "client-1"}}, o.c), 200)
	e.expect(e.useLink(pending), 401)
	// Members are sent to SSO; no link is mailed.
	m := e.expect(e.do("POST", "/auth/login", map[string]string{"email": "v@gmail.test", "org": "acme"}, creds{}), 200).json(t)
	if m["next"] != "redirect" || e.mail.link("v@gmail.test") != "" {
		t.Fatalf("member not routed to SSO: %v", m)
	}
	e.expect(e.oidcLogin(idp, conn, "v@gmail.test"), 302)
	_ = v
	// Owner keeps an audited break-glass link (the answer is still the
	// redirect everyone gets, so it does not reveal who is an owner).
	m = e.expect(e.do("POST", "/auth/login", map[string]string{"email": "owner@acme.test", "org": "acme"}, creds{}), 200).json(t)
	if m["next"] != "redirect" {
		t.Fatal(m)
	}
	bg := e.follow("owner@acme.test")
	if e.auditCount(o.org, "auth.break_glass") != 1 {
		t.Fatal("break glass not audited")
	}
	if via := e.db.scalar(t, `SELECT via FROM sessions WHERE sha256 = $1`, session.Hash(bg.c.cookie)); via != "break_glass" {
		t.Fatalf("via %v", via)
	}
}

func TestDomainVerification(t *testing.T) {
	e := newEnv(t)
	a := e.signup("acme", "owner@acme.test")
	b := e.signup("beta", "owner@beta.test")
	// Bad domains.
	for _, d := range []string{"", "localhost", "1.2.3.4", "-a.test", "a..test", "a_b.test"} {
		e.expect(e.do("POST", "/api/v1/orgs/acme/domains", map[string]string{"domain": d}, a.c), 422)
	}
	// Without the TXT record: not verified.
	m := e.expect(e.do("POST", "/api/v1/orgs/acme/domains", map[string]string{"domain": "shared.test"}, a.c), 201).json(t)
	if m["txt_name"] != "_niceday-verify.shared.test" || m["verified"] != false {
		t.Fatal(m)
	}
	r := e.expect(e.do("POST", "/api/v1/orgs/acme/domains/shared.test/verify", map[string]string{}, a.c), 200).json(t)
	if r["verified"] != false {
		t.Fatal("verified without TXT")
	}
	// Org B claims the same domain and publishes A's token: still not B's.
	e.expect(e.do("POST", "/api/v1/orgs/beta/domains", map[string]string{"domain": "shared.test"}, b.c), 201)
	e.dns["_niceday-verify.shared.test"] = []string{m["txt_value"].(string)}
	r = e.expect(e.do("POST", "/api/v1/orgs/beta/domains/shared.test/verify", map[string]string{}, b.c), 200).json(t)
	if r["verified"] != false {
		t.Fatal("B verified with A's token")
	}
	e.expect(e.do("POST", "/api/v1/orgs/acme/domains/shared.test/verify", map[string]string{}, a.c), 200)
	// Once A verified it, B cannot, even with its own record.
	bm := e.expect(e.do("POST", "/api/v1/orgs/beta/domains", map[string]string{"domain": "shared.test"}, b.c), 201).json(t)
	e.dns["_niceday-verify.shared.test"] = []string{bm["txt_value"].(string)}
	e.expect(e.do("POST", "/api/v1/orgs/beta/domains/shared.test/verify", map[string]string{}, b.c), 409)
	// Unknown domain for this org.
	e.expect(e.do("POST", "/api/v1/orgs/acme/domains/other.test/verify", map[string]string{}, a.c), 404)
}

func TestSSOStartIsSSRFSafe(t *testing.T) {
	// The default IdP client refuses loopback: discovery against a local
	// server fails on a hosted cell.
	idp := testidp.NewOIDC("c", "s")
	defer idp.Server.Close()
	e := newEnv(t)
	o := e.signup("acme", "owner@acme.test")
	e.expect(e.do("PUT", "/api/v1/orgs/acme/sso", map[string]any{"kind": "oidc",
		"oidc": map[string]string{"issuer": idp.Issuer(), "client_id": "c", "client_secret": "s"}}, o.c), 422)
	e.expect(e.do("PUT", "/api/v1/orgs/acme/sso", map[string]any{"kind": "saml",
		"saml": map[string]string{"idp_metadata_url": "https://169.254.169.254/latest/meta-data"}}, o.c), 422)
}
