// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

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
	e.expect(e.useLink(e.mail.link("x@other.test")), 409)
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
	e.expect(e.useLink(l), 302)
	e.expect(e.useLink(l), 401)
	// Expired link.
	e.expect(e.do("POST", "/auth/login", map[string]string{"email": "owner@acme.test"}, creds{}), 200)
	l = e.mail.link("owner@acme.test")
	e.db.sql(t, `UPDATE magic_links SET expires_at = now() - interval '1 second' WHERE used_at IS NULL`)
	e.expect(e.useLink(l), 401)
	// Malformed and unknown.
	e.expect(e.do("GET", "/auth/magic/short", nil, creds{}), 401)
	e.expect(e.useLink("/auth/magic/"+session.NewSecret().Reveal()), 401)
	// Link for a member deactivated after it was sent.
	v := e.invite(o, "v@acme.test", "viewer")
	e.expect(e.do("POST", "/auth/login", map[string]string{"email": "v@acme.test"}, creds{}), 200)
	l = e.mail.link("v@acme.test")
	e.db.sql(t, `UPDATE memberships SET active = false WHERE user_id = $1`, v.id)
	e.expect(e.useLink(l), 401)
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
	r := e.expect(e.useLink(l, b.c.cookie), 302)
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
	r := e.expect(e.useLink(e.mail.link("o@a.test")), 302)
	sc := ""
	for _, h := range r.hdr.Values("Set-Cookie") {
		if strings.HasPrefix(h, "nd_session=") {
			sc = h
		}
	}
	for _, want := range []string{"nd_session=", "HttpOnly", "Secure", "SameSite=Lax", "Path=/"} {
		if !strings.Contains(sc, want) {
			t.Errorf("cookie %q lacks %s", sc, want)
		}
	}
	if r.hdr.Get("Location") != publicURL+"/" {
		t.Errorf("redirect to %q", r.hdr.Get("Location"))
	}
}

// TestMagicLinkGetDoesNotConsume: opening a link (a mail scanner's GET, any
// number of times) leaves it usable; only the confirm POST consumes it, and
// that POST needs the confirm cookie and the matching form value.
func TestMagicLinkGetDoesNotConsume(t *testing.T) {
	e := newEnv(t)
	e.signup("acme", "owner@acme.test")
	e.expect(e.do("POST", "/auth/login", map[string]string{"email": "owner@acme.test"}, creds{}), 200)
	l := e.mail.link("owner@acme.test")
	for i := 0; i < 3; i++ {
		g := e.expect(e.do("GET", l, nil, creds{}), 200)
		if g.cookie() != "" {
			t.Fatal("GET set a session")
		}
		for _, h := range []string{"Cache-Control", "Referrer-Policy", "Content-Security-Policy"} {
			if g.hdr.Get(h) == "" {
				t.Errorf("confirm page lacks %s", h)
			}
		}
	}
	if n := e.db.scalar(t, `SELECT count(*) FROM magic_links WHERE email = 'owner@acme.test' AND used_at IS NOT NULL AND purpose = 'login'`).(int64); n != 0 {
		t.Fatalf("GET consumed the link (%d used)", n)
	}
	// JSON confirm for API clients.
	j := e.expect(e.do("GET", l, nil, creds{}, "Accept", "application/json"), 200).json(t)
	if j["next"] != "confirm" || j["method"] != "POST" || j["confirm"] == "" {
		t.Fatal(j)
	}

	g := e.expect(e.do("GET", l, nil, creds{}), 200)
	ck, val := e.confirmOf(g)
	other := session.NewSecret().Reveal()
	form := func(v string) string { return url.Values{"confirm": {v}}.Encode() }
	// Must fail, and must not consume the link.
	e.expect(e.do("POST", l, form(val), creds{}), 403)                                              // no confirm cookie (cross-site)
	e.expect(e.do("POST", l, "", creds{}, "Cookie", ck), 403)                                       // no form value
	e.expect(e.do("POST", l, form(other), creds{}, "Cookie", ck), 403)                              // wrong form value
	e.expect(e.do("POST", l, form(val), creds{}, "Cookie", ck, "Origin", "https://evil.test"), 403) // cross-origin
	e.expect(e.do("POST", l, form(val), creds{}, "Cookie", ck, "Sec-Fetch-Site", "cross-site"), 403)
	e.expect(e.do("POST", l, nil, creds{}, "Cookie", ck), 403) // no body
	// The right POST works once.
	r := e.expect(e.do("POST", l, form(val), creds{}, "Cookie", ck, "Origin", publicURL, "Sec-Fetch-Site", "same-origin"), 302)
	if r.cookie() == "" {
		t.Fatal("no session")
	}
	e.expect(e.do("POST", l, form(val), creds{}, "Cookie", ck), 401)
	// JSON POST form of the confirm works too.
	e.expect(e.do("POST", "/auth/login", map[string]string{"email": "owner@acme.test"}, creds{}), 200)
	l = e.mail.link("owner@acme.test")
	var jck string
	// The cookie that goes with this JSON answer is the one it set.
	jr := e.do("GET", l, nil, creds{}, "Accept", "application/json")
	for _, c := range (&http.Response{Header: jr.hdr}).Cookies() {
		if strings.HasSuffix(c.Name, "nd_magic") {
			jck = c.Name + "=" + c.Value
		}
	}
	jv := jr.json(t)["confirm"].(string)
	e.expect(e.do("POST", l, map[string]string{"confirm": jv}, creds{}, "Cookie", jck), 302)
}

// TestLoginEnforcedOrgDoesNotRevealMembership: with an org named, an
// SSO-enforced org answers redirect for members, non-members and owners
// alike; owners are additionally mailed a break-glass link.
func TestLoginEnforcedOrgDoesNotRevealMembership(t *testing.T) {
	e, idp := oidcEnv(t)
	o := e.signup("acme", "owner@acme.test")
	e.invite(o, "v@gmail.test", "viewer")
	e.setupOIDC(o, idp, nil)
	e.verifyDomain(o, "acme.test")
	e.expect(e.do("PUT", "/api/v1/orgs/acme/sso", map[string]any{"kind": "oidc", "enabled": true, "sso_enforced": true,
		"oidc": map[string]string{"issuer": idp.Issuer(), "client_id": "client-1"}}, o.c), 200)
	var first map[string]any
	for _, em := range []string{"v@gmail.test", "stranger@gmail.test", "owner@acme.test", "nobody@acme.test"} {
		m := e.expect(e.do("POST", "/auth/login", map[string]string{"email": em, "org": "acme"}, creds{}), 200).json(t)
		u, _ := url.Parse(fmt.Sprint(m["redirect_url"]))
		m["redirect_url"] = u.Path // login_hint differs by email
		if first == nil {
			first = m
		} else if fmt.Sprint(m) != fmt.Sprint(first) {
			t.Fatalf("%s: %v differs from %v", em, m, first)
		}
	}
	if first["next"] != "redirect" {
		t.Fatal(first)
	}
	if e.mail.link("owner@acme.test") == "" {
		t.Fatal("owner got no break-glass link")
	}
	if e.mail.link("v@gmail.test") != "" || e.mail.link("stranger@gmail.test") != "" {
		t.Fatal("link mailed to a member of an enforced org")
	}
}

// gateMailer blocks Send while gate is closed (nil gate: no blocking).
type gateMailer struct {
	*captureMailer
	gate chan struct{}
}

func (g *gateMailer) Send(ctx context.Context, m Message) error {
	if g.gate != nil {
		<-g.gate
	}
	return g.captureMailer.Send(ctx, m)
}

// TestLoginAnswersBeforeMailing: the answer for a member does not wait for
// the mail server (or the link insert), so response time does not tell a
// member from a stranger.
func TestLoginAnswersBeforeMailing(t *testing.T) {
	gm := &gateMailer{captureMailer: &captureMailer{}}
	e := newEnv(t, func(c *Config) { c.Mailer = gm })
	gm.captureMailer.wait = e.svc.Wait
	e.mail = gm.captureMailer
	e.signup("acme", "owner@acme.test")
	for _, body := range []map[string]string{{"email": "owner@acme.test"}, {"email": "owner@acme.test", "org": "acme"}} {
		gm.gate = make(chan struct{})
		done := make(chan resp, 1)
		go func() { done <- e.do("POST", "/auth/login", body, creds{}) }()
		select {
		case r := <-done:
			if r.code != 200 {
				t.Fatalf("%d %s", r.code, r.body)
			}
		case <-time.After(5 * time.Second):
			close(gm.gate) // let the blocked handler finish so cleanup does not hang
			<-done
			t.Fatalf("%v: login waited for the mailer", body)
		}
		close(gm.gate)
		if e.mail.link("owner@acme.test") == "" {
			t.Fatal("link not mailed")
		}
		gm.gate = nil
	}
}
