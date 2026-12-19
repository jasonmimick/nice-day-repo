// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity/internal/testidp"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity/rbac"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity/session"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tenant"
)

const publicURL = "https://app.test"

type captureMailer struct {
	mu   sync.Mutex
	last map[string]Message
	n    int
	wait func() // waits for the service's background mail
}

func (m *captureMailer) Send(_ context.Context, msg Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.last == nil {
		m.last = map[string]Message{}
	}
	m.last[msg.To] = msg
	m.n++
	return nil
}

var linkRe = regexp.MustCompile(`/auth/magic/([A-Za-z0-9_-]{43})`)

// link returns the path of the last link mailed to email and forgets it.
func (m *captureMailer) link(email string) string {
	if m.wait != nil {
		m.wait()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	msg, ok := m.last[email]
	if !ok {
		return ""
	}
	delete(m.last, email)
	if s := linkRe.FindStringSubmatch(msg.Body.Reveal()); s != nil {
		return "/auth/magic/" + s[1]
	}
	return ""
}

type env struct {
	t    *testing.T
	db   *testDB
	svc  *Service
	srv  *httptest.Server
	mail *captureMailer
	dns  fakeResolver
	kms  *fakeKMS

	samlBind map[string]string // SAML binding cookie per connection (samlStart)
}

func newEnv(t *testing.T, mod ...func(*Config)) *env {
	t.Helper()
	db := newTestDB(t)
	e := &env{t: t, db: db, mail: &captureMailer{}, dns: fakeResolver{}, kms: newFakeKMS()}
	cfg := Config{PublicURL: publicURL, Hosted: true, Region: "us", Mailer: e.mail, Bootstrap: testBootstrap,
		Resolver: e.dns, SetupTokenSecret: "setup-token"}
	for _, f := range mod {
		f(&cfg)
	}
	svc, err := New(cfg, db, e.kms, fakeSecrets{"setup-token": "setup-token-value-0123456789"}, testAudit{})
	if err != nil {
		t.Fatal(err)
	}
	e.svc = svc
	e.mail.wait = svc.Wait
	mux := http.NewServeMux()
	svc.Routes(mux)
	// Stand-ins for builder A's routes, mounted the way cmd/cloud will.
	mw := svc.Middleware()
	mux.Handle("GET /api/v1/orgs/{org}/fleets", mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, _ := From(r.Context())
		if !p.Can(rbac.ReadFleet, "") && len(p.FleetRoles) == 0 {
			writeErr(w, 403, "forbidden", "")
			return
		}
		writeJSON(w, 200, map[string]string{"org": string(p.Org), "kind": p.Kind})
	})))
	mux.Handle("PUT /api/v1/orgs/{org}/policy", mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, _ := From(r.Context())
		if !p.Can(rbac.WritePolicy, "") {
			writeErr(w, 403, "forbidden", "")
			return
		}
		writeJSON(w, 200, map[string]string{"ok": "true"})
	})))
	mux.Handle("GET /api/v1/orgs/{org}/audit", mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, _ := From(r.Context())
		if !p.Can(rbac.ReadAudit, "") {
			writeErr(w, 403, "forbidden", "")
			return
		}
		writeJSON(w, 200, map[string]any{"items": []any{}})
	})))
	e.srv = httptest.NewServer(mux)
	t.Cleanup(e.srv.Close)
	return e
}

// creds is how a request authenticates.
type creds struct {
	cookie string
	csrf   string
	bearer string
}

type resp struct {
	code int
	body []byte
	hdr  http.Header
}

func (r resp) json(t *testing.T) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(r.body, &m); err != nil {
		t.Fatalf("not JSON (%d): %s", r.code, r.body)
	}
	return m
}

func (r resp) cookie() string {
	for _, c := range (&http.Response{Header: r.hdr}).Cookies() {
		if c.Name == session.CookieName && c.Value != "" {
			return c.Value
		}
	}
	return ""
}

// do sends a request. body may be nil, a string (sent as is) or a value (JSON).
func (e *env) do(method, path string, body any, c creds, hdr ...string) resp {
	e.t.Helper()
	var rd io.Reader
	ct := ""
	switch b := body.(type) {
	case nil:
	case string:
		rd, ct = strings.NewReader(b), "application/x-www-form-urlencoded"
	default:
		j, _ := json.Marshal(b)
		rd, ct = bytes.NewReader(j), "application/json"
	}
	req, _ := http.NewRequest(method, e.srv.URL+path, rd)
	if ct != "" {
		req.Header.Set("Content-Type", ct)
	}
	if c.cookie != "" {
		req.AddCookie(&http.Cookie{Name: session.CookieName, Value: c.cookie})
	}
	if c.csrf != "" {
		req.Header.Set(session.CSRFHeader, c.csrf)
	}
	if c.bearer != "" {
		req.Header.Set("Authorization", "Bearer "+c.bearer)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	cl := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := cl.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return resp{code: res.StatusCode, body: b, hdr: res.Header}
}

func (e *env) expect(r resp, code int) resp {
	e.t.Helper()
	if r.code != code {
		e.t.Fatalf("want %d, got %d: %s", code, r.code, r.body)
	}
	return r
}

// user is a signed-in console user.
type user struct {
	email, id string
	org, slug string
	c         creds
}

// sessionFor turns a session cookie into creds (CSRF from /me).
func (e *env) sessionFor(cookie, email string) user {
	e.t.Helper()
	m := e.expect(e.do("GET", "/api/v1/me", nil, creds{cookie: cookie}), 200).json(e.t)
	u := user{email: email, c: creds{cookie: cookie, csrf: m["csrf"].(string)}}
	u.id = m["user"].(map[string]any)["id"].(string)
	o := m["org"].(map[string]any)
	u.org, u.slug = o["id"].(string), o["slug"].(string)
	return u
}

// follow follows a mailed link and returns the session.
func (e *env) follow(email string) user {
	e.t.Helper()
	l := e.mail.link(email)
	if l == "" {
		e.t.Fatalf("no link mailed to %s", email)
	}
	r := e.expect(e.useLink(l), 302)
	return e.sessionFor(r.cookie(), email)
}

// useLink opens a mailed link like a browser: GET the confirm page, then POST
// its form with the confirm cookie.
// session, if set, is a session cookie the browser already holds.
func (e *env) useLink(l string, session ...string) resp {
	e.t.Helper()
	g := e.do("GET", l, nil, creds{})
	if g.code != 200 {
		return g
	}
	// Browsers send "Origin: null" on a form POST from a no-referrer page, so
	// the confirm page must not be one (the check refuses null).
	if rp := g.hdr.Get("Referrer-Policy"); rp == "no-referrer" || strings.Contains(string(g.body), `content="no-referrer"`) {
		e.t.Fatalf("confirm page is no-referrer (%q): browsers would post Origin: null", rp)
	}
	ck, val := e.confirmOf(g)
	for _, sc := range session {
		ck += "; nd_session=" + sc
	}
	return e.do("POST", l, url.Values{"confirm": {val}}.Encode(), creds{}, "Cookie", ck)
}

var confirmRe = regexp.MustCompile(`name="confirm" value="([A-Za-z0-9_-]{43})"`)

// confirmOf returns the confirm cookie ("name=value") and the form value of a
// confirm page.
func (e *env) confirmOf(g resp) (string, string) {
	e.t.Helper()
	var ck string
	for _, c := range (&http.Response{Header: g.hdr}).Cookies() {
		if strings.HasSuffix(c.Name, "nd_magic") {
			ck = c.Name + "=" + c.Value
		}
	}
	m := confirmRe.FindStringSubmatch(string(g.body))
	if ck == "" || m == nil {
		e.t.Fatalf("not a confirm page: %s", g.body)
	}
	return ck, m[1]
}

var seq int

func uniq(prefix string) string { seq++; return fmt.Sprintf("%s%d", prefix, seq) }

// signup creates an org through /auth/signup and returns its owner.
func (e *env) signup(slug, email string) user {
	e.t.Helper()
	e.expect(e.do("POST", "/auth/signup", map[string]string{"email": email, "org_name": slug, "org_slug": slug}, creds{}), 202)
	return e.follow(email)
}

// invite adds email with role through owner and returns the new member's session.
func (e *env) invite(owner user, email, role string) user {
	e.t.Helper()
	e.expect(e.do("POST", "/api/v1/orgs/"+owner.slug+"/invitations", map[string]string{"email": email, "role": role}, owner.c), 201)
	return e.follow(email)
}

// apiKey creates a key and returns its secret.
func (e *env) apiKey(owner user, role, fleet string, expires int) (string, string) {
	e.t.Helper()
	body := map[string]any{"name": uniq("k"), "role": role, "expires_in_seconds": expires}
	if fleet != "" {
		body["fleet"] = fleet
	}
	m := e.expect(e.do("POST", "/api/v1/orgs/"+owner.slug+"/api-keys", body, owner.c), 201).json(e.t)
	return m["secret"].(string), m["id"].(string)
}

func (e *env) fleet(org, slug string) string {
	e.t.Helper()
	var id string
	if err := e.db.super.QueryRow(context.Background(), `INSERT INTO fleets (org_id, slug, name) VALUES ($1, $2, $2) RETURNING id::text`, org, slug).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	return id
}

func (e *env) auditCount(org, action string) int64 {
	return e.db.scalar(e.t, `SELECT count(*) FROM audit_events WHERE org_id = $1 AND action = $2`, org, action).(int64)
}

func reqWithCookie(c string) *http.Request {
	r := httptest.NewRequest("GET", "/api/v1/me", nil)
	r.AddCookie(&http.Cookie{Name: session.CookieName, Value: c})
	return r
}

func tenantFleet(id string) tenant.FleetID { return tenant.FleetID(id) }

func tenantOrg(id string) tenant.OrgID { return tenant.OrgID(id) }

func testidpNew() *testidp.SAML { return testidp.NewSAML("https://idp.test/metadata") }
