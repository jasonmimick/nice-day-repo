// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"strings"
	"testing"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity/session"
)

func TestSignupAndMe(t *testing.T) {
	e := newEnv(t)
	o := e.signup("acme", "owner@acme.test")
	m := e.expect(e.do("GET", "/api/v1/me", nil, o.c), 200).json(t)
	if m["role"] != "owner" || m["org"].(map[string]any)["slug"] != "acme" || m["csrf"] == "" {
		t.Fatalf("me: %v", m)
	}
	if e.auditCount(o.org, "org.create") != 1 || e.auditCount(o.org, "auth.login") != 1 {
		t.Fatal("signup not audited")
	}
	// Taken slug: reported after the link is followed, never before.
	e.expect(e.do("POST", "/auth/signup", map[string]string{"email": "x@other.test", "org_name": "A", "org_slug": "acme"}, creds{}), 202)
	e.expect(e.do("GET", e.mail.link("x@other.test"), nil, creds{}), 409)
}

func TestSignupNotOnSelfManaged(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.Hosted = false })
	e.expect(e.do("POST", "/auth/signup", map[string]string{"email": "a@b.test", "org_name": "A", "org_slug": "aa"}, creds{}), 404)
}

func TestSetup(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.Hosted = false })
	body := map[string]string{"org_name": "Corp", "org_slug": "corp", "admin_email": "admin@corp.test"}
	e.expect(e.do("POST", "/setup", body, creds{}), 401)
	e.expect(e.do("POST", "/setup", body, creds{bearer: "wrong-token-wrong-token"}), 401)
	r := e.expect(e.do("POST", "/setup", body, creds{bearer: "setup-token-value-0123456789"}), 201)
	if r.cookie() == "" {
		t.Fatal("no session cookie")
	}
	e.sessionFor(r.cookie(), "admin@corp.test")
	e.expect(e.do("POST", "/setup", body, creds{bearer: "setup-token-value-0123456789"}), 409)
	// Hosted cells have no /setup.
	h := newEnv(t)
	h.expect(h.do("POST", "/setup", body, creds{bearer: "setup-token-value-0123456789"}), 404)
}

func TestMagicLinkMustFail(t *testing.T) {
	e := newEnv(t)
	o := e.signup("acme", "owner@acme.test")
	// Reused link.
	e.expect(e.do("POST", "/auth/login", map[string]string{"email": "owner@acme.test"}, creds{}), 200)
	l := e.mail.link("owner@acme.test")
	e.expect(e.do("GET", l, nil, creds{}), 302)
	e.expect(e.do("GET", l, nil, creds{}), 401)
	// Expired link.
	e.expect(e.do("POST", "/auth/login", map[string]string{"email": "owner@acme.test"}, creds{}), 200)
	l = e.mail.link("owner@acme.test")
	e.db.sql(t, `UPDATE magic_links SET expires_at = now() - interval '1 second' WHERE used_at IS NULL`)
	e.expect(e.do("GET", l, nil, creds{}), 401)
	// Malformed and unknown.
	e.expect(e.do("GET", "/auth/magic/short", nil, creds{}), 401)
	e.expect(e.do("GET", "/auth/magic/"+session.NewSecret().Reveal(), nil, creds{}), 401)
	// Link for a member deactivated after it was sent.
	v := e.invite(o, "v@acme.test", "viewer")
	e.expect(e.do("POST", "/auth/login", map[string]string{"email": "v@acme.test"}, creds{}), 200)
	l = e.mail.link("v@acme.test")
	e.db.sql(t, `UPDATE memberships SET active = false WHERE user_id = $1`, v.id)
	e.expect(e.do("GET", l, nil, creds{}), 401)
}

func TestLoginDoesNotRevealUsers(t *testing.T) {
	e := newEnv(t)
	e.signup("acme", "owner@acme.test")
	for _, b := range []map[string]string{
		{"email": "nobody@nowhere.test"},
		{"email": "nobody@nowhere.test", "org": "acme"},
		{"email": "owner@acme.test", "org": "no-such-org"},
	} {
		r := e.expect(e.do("POST", "/auth/login", b, creds{}), 200).json(t)
		if r["next"] != "check_email" {
			t.Fatalf("%v: %v", b, r)
		}
	}
	if e.mail.link("nobody@nowhere.test") != "" || e.mail.link("owner@acme.test") != "" {
		t.Fatal("mailed a link to a non-member")
	}
	e.expect(e.do("POST", "/auth/login", map[string]string{"email": "not an email"}, creds{}), 422)
	e.expect(e.do("POST", "/auth/login", map[string]any{"email": "a@b.test", "extra": 1}, creds{}), 422)
	// A cross-site form (no JSON content type) is refused.
	e.expect(e.do("POST", "/auth/login", `{"email":"owner@acme.test"}`, creds{}), 422)
}

func TestMagicLinkRateLimit(t *testing.T) {
	e := newEnv(t)
	e.signup("acme", "owner@acme.test")
	for i := 0; i < 8; i++ {
		e.expect(e.do("POST", "/auth/login", map[string]string{"email": "owner@acme.test"}, creds{}), 200)
	}
	if n := e.db.scalar(t, `SELECT count(*) FROM magic_links WHERE email = 'owner@acme.test' AND created_at > now() - interval '15 minutes'`).(int64); n > 5 {
		t.Fatalf("%d links in 15 minutes", n)
	}
}

func TestSessionMustFail(t *testing.T) {
	e := newEnv(t)
	o := e.signup("acme", "owner@acme.test")
	b := e.signup("beta", "owner@beta.test")
	fleets := "/api/v1/orgs/acme/fleets"
	e.expect(e.do("GET", fleets, nil, o.c), 200)
	// No credential, malformed and unknown cookie.
	e.expect(e.do("GET", fleets, nil, creds{}), 401)
	e.expect(e.do("GET", fleets, nil, creds{cookie: "garbage"}), 401)
	e.expect(e.do("GET", fleets, nil, creds{cookie: session.NewSecret().Reveal()}), 401)
	// Cross-org: org B's session on org A's URL is 404, and vice versa.
	e.expect(e.do("GET", fleets, nil, b.c), 404)
	e.expect(e.do("GET", "/api/v1/orgs/beta/fleets", nil, o.c), 404)
	e.expect(e.do("GET", "/api/v1/orgs/acme/members", nil, b.c), 404)
	// Idle-expired.
	e.db.sql(t, `UPDATE sessions SET last_seen_at = now() - interval '13 hours' WHERE sha256 = $1`, session.Hash(o.c.cookie))
	e.expect(e.do("GET", fleets, nil, o.c), 401)
	// Absolute expiry.
	o2 := e.login("owner@acme.test")
	e.db.sql(t, `UPDATE sessions SET expires_at = now() - interval '1 second' WHERE sha256 = $1`, session.Hash(o2.c.cookie))
	e.expect(e.do("GET", fleets, nil, o2.c), 401)
	// Revoked (logout).
	o3 := e.login("owner@acme.test")
	e.expect(e.do("POST", "/auth/logout", map[string]string{}, o3.c), 204)
	e.expect(e.do("GET", fleets, nil, o3.c), 401)
}

// login signs an existing member in by magic link.
func (e *env) login(email string, org ...string) user {
	e.t.Helper()
	b := map[string]string{"email": email}
	if len(org) > 0 {
		b["org"] = org[0]
	}
	r := e.expect(e.do("POST", "/auth/login", b, creds{}), 200).json(e.t)
	if r["next"] != "check_email" {
		e.t.Fatalf("login: %v", r)
	}
	return e.follow(email)
}

func TestCSRFMustFail(t *testing.T) {
	e := newEnv(t)
	o := e.signup("acme", "owner@acme.test")
	path := "/api/v1/orgs/acme/policy"
	e.expect(e.do("PUT", path, map[string]string{}, o.c), 200)
	e.expect(e.do("PUT", path, map[string]string{}, creds{cookie: o.c.cookie}), 403)               // missing header
	e.expect(e.do("PUT", path, map[string]string{}, creds{cookie: o.c.cookie, csrf: "nope"}), 403) // wrong header
	e.expect(e.do("PUT", path, "mode=tow", creds{cookie: o.c.cookie, csrf: o.c.csrf}), 403)        // form-encoded
	b := e.signup("beta", "owner@beta.test")
	e.expect(e.do("PUT", path, map[string]string{}, creds{cookie: o.c.cookie, csrf: b.c.csrf}), 403) // another session's CSRF
	e.expect(e.do("POST", "/auth/logout", map[string]string{}, creds{cookie: o.c.cookie}), 403)      // logout too
	e.expect(e.do("GET", "/api/v1/orgs/acme/fleets", nil, creds{cookie: o.c.cookie}), 200)           // GET needs none
}

func TestOrgSwitchIsANewLogin(t *testing.T) {
	e := newEnv(t)
	a := e.signup("acme", "owner@acme.test")
	b := e.signup("beta", "owner@beta.test")
	// owner@beta joins acme as viewer.
	e.expect(e.do("POST", "/api/v1/orgs/acme/invitations", map[string]string{"email": "owner@beta.test", "role": "viewer"}, a.c), 201)
	e.mail.link("owner@beta.test")
	m := e.expect(e.do("GET", "/api/v1/me", nil, b.c), 200).json(t)
	if len(m["orgs"].([]any)) != 2 {
		t.Fatalf("orgs: %v", m["orgs"])
	}
	// The beta session never works on acme.
	e.expect(e.do("GET", "/api/v1/orgs/acme/fleets", nil, b.c), 404)
	// Switch: a login for acme, which replaces (revokes) the beta session.
	e.expect(e.do("POST", "/auth/login", map[string]string{"email": "owner@beta.test", "org": "acme"}, creds{}), 200)
	l := e.mail.link("owner@beta.test")
	r := e.expect(e.do("GET", l, nil, creds{cookie: b.c.cookie}), 302)
	sw := e.sessionFor(r.cookie(), "owner@beta.test")
	if sw.slug != "acme" {
		t.Fatalf("switched to %s", sw.slug)
	}
	e.expect(e.do("GET", "/api/v1/orgs/acme/fleets", nil, sw.c), 200)
	e.expect(e.do("GET", "/api/v1/orgs/beta/fleets", nil, sw.c), 404)
	e.expect(e.do("GET", "/api/v1/orgs/beta/fleets", nil, b.c), 401)
	if !strings.Contains(string(e.do("GET", "/api/v1/me", nil, sw.c).body), `"role":"viewer"`) {
		t.Fatal("role in acme should be viewer")
	}
}

func TestSessionCookieFlags(t *testing.T) {
	e := newEnv(t)
	e.expect(e.do("POST", "/auth/signup", map[string]string{"email": "o@a.test", "org_name": "A", "org_slug": "acme"}, creds{}), 202)
	r := e.expect(e.do("GET", e.mail.link("o@a.test"), nil, creds{}), 302)
	sc := r.hdr.Get("Set-Cookie")
	for _, want := range []string{"nd_session=", "HttpOnly", "Secure", "SameSite=Lax", "Path=/"} {
		if !strings.Contains(sc, want) {
			t.Errorf("cookie %q lacks %s", sc, want)
		}
	}
	if r.hdr.Get("Location") != publicURL+"/" {
		t.Errorf("redirect to %q", r.hdr.Get("Location"))
	}
}
