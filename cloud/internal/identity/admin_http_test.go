// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"net/http"
	"strings"
	"testing"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/tokens"
)

func TestAPIKeys(t *testing.T) {
	e := newEnv(t)
	o := e.signup("acme", "owner@acme.test")
	secret, id := e.apiKey(o, "admin", "", 3600)
	if !strings.HasPrefix(secret, "ndk_"+id+"_") {
		t.Fatalf("secret format: %s", secret)
	}
	// Only the hash is stored.
	if n := e.db.scalar(t, `SELECT count(*) FROM api_keys WHERE sha256 = sha256($1::bytea)`, []byte(secret)).(int64); n != 1 {
		t.Fatal("hash not stored")
	}
	// Shown once: the list never has the secret.
	l := e.expect(e.do("GET", "/api/v1/orgs/acme/api-keys", nil, o.c), 200)
	if strings.Contains(string(l.body), secret) || strings.Contains(string(l.body), `"secret"`) {
		t.Fatal("secret listed")
	}
	k := creds{bearer: secret}
	e.expect(e.do("PUT", "/api/v1/orgs/acme/policy", map[string]string{}, k), 200) // no CSRF for keys
	e.expect(e.do("GET", "/api/v1/me", nil, k), 403)                               // documented: keys have no user
	if e.auditCount(o.org, "api_key.create") != 1 {
		t.Fatal("not audited")
	}
}

func TestAPIKeyMustFail(t *testing.T) {
	e := newEnv(t)
	o := e.signup("acme", "owner@acme.test")
	b := e.signup("beta", "owner@beta.test")
	path := "/api/v1/orgs/acme/fleets"
	secret, id := e.apiKey(o, "viewer", "", 3600)
	e.expect(e.do("GET", path, nil, creds{bearer: secret}), 200)

	bad := []string{
		"ndk_" + id + "_wrongsecretwrongsecretwrongsecretwrongsec", // wrong secret
		"ndk_0123456789abcdef_" + strings.Repeat("A", 43),          // unknown id
		"ndk_short", // malformed
		"garbage",   // not a token
		strings.Replace(secret, "ndk_", "ndt_", 1), // node-token prefix
		strings.Replace(secret, "ndk_", "nds_", 1), // SCIM-token prefix
	}
	for _, s := range bad {
		e.expect(e.do("GET", path, nil, creds{bearer: s}), 401)
	}
	// A bad Authorization header never falls back to a valid cookie.
	e.expect(e.do("GET", path, nil, creds{cookie: o.c.cookie, bearer: "garbage"}), 401)
	// Another org's key: 404 on this org's URLs.
	bs, _ := e.apiKey(b, "admin", "", 3600)
	e.expect(e.do("GET", path, nil, creds{bearer: bs}), 404)
	// Expired.
	es, eid := e.apiKey(o, "viewer", "", 3600)
	e.db.sql(t, `UPDATE api_keys SET expires_at = now() - interval '1 second' WHERE id = $1`, eid)
	e.expect(e.do("GET", path, nil, creds{bearer: es}), 401)
	// Revoked.
	rs, rid := e.apiKey(o, "viewer", "", 3600)
	e.expect(e.do("DELETE", "/api/v1/orgs/acme/api-keys/"+rid, map[string]string{}, o.c), 204)
	e.expect(e.do("GET", path, nil, creds{bearer: rs}), 401)
	e.expect(e.do("DELETE", "/api/v1/orgs/acme/api-keys/"+rid, map[string]string{}, o.c), 404)
	// Revoking another org's key id is 404.
	_, bid := e.apiKey(b, "viewer", "", 3600)
	e.expect(e.do("DELETE", "/api/v1/orgs/acme/api-keys/"+bid, map[string]string{}, o.c), 404)
}

func TestAPIKeyCreateRules(t *testing.T) {
	e := newEnv(t)
	o := e.signup("acme", "owner@acme.test")
	e.fleet(o.org, "ci")
	post := func(c creds, body map[string]any) resp {
		return e.do("POST", "/api/v1/orgs/acme/api-keys", body, c)
	}
	base := func(role string) map[string]any {
		return map[string]any{"name": "k", "role": role, "expires_in_seconds": 3600}
	}
	// Keys always expire, within 1 h .. 1 y.
	nx := base("viewer")
	delete(nx, "expires_in_seconds")
	e.expect(post(o.c, nx), 422)
	for _, s := range []int{0, 60, 31536001} {
		b := base("viewer")
		b["expires_in_seconds"] = s
		e.expect(post(o.c, b), 422)
	}
	// Never owner; enroller needs a fleet; unknown fleet.
	e.expect(post(o.c, base("owner")), 422)
	e.expect(post(o.c, base("enroller")), 422)
	b := base("enroller")
	b["fleet"] = "nope"
	e.expect(post(o.c, b), 422)
	b["fleet"] = "ci"
	e.expect(post(o.c, b), 201)
	// A key cannot mint a key above its own role, and viewers cannot manage keys.
	adminKey, _ := e.apiKey(o, "admin", "", 7200) // outlives the 3600 s keys it mints
	e.expect(post(creds{bearer: adminKey}, base("admin")), 201)
	viewerKey, _ := e.apiKey(o, "viewer", "", 3600)
	e.expect(post(creds{bearer: viewerKey}, base("viewer")), 403)
	v := e.invite(o, "v@acme.test", "viewer")
	e.expect(post(v.c, base("viewer")), 403)
	e.expect(e.do("GET", "/api/v1/orgs/acme/api-keys", nil, v.c), 403)
	// A fleet-scoped key has no org-wide permissions (cannot manage keys).
	fk, _ := e.apiKey(o, "admin", "ci", 3600)
	e.expect(post(creds{bearer: fk}, base("viewer")), 403)
	// Unknown body fields are rejected.
	b = base("viewer")
	b["sha256"] = "x"
	e.expect(post(o.c, b), 422)
}

func TestRBACThroughHTTP(t *testing.T) {
	e := newEnv(t)
	o := e.signup("acme", "owner@acme.test")
	admin := e.invite(o, "admin@acme.test", "admin")
	viewer := e.invite(o, "viewer@acme.test", "viewer")
	auditor := e.invite(o, "auditor@acme.test", "auditor")
	member := e.invite(o, "member@acme.test", "member")
	policy, audit, fleets := "/api/v1/orgs/acme/policy", "/api/v1/orgs/acme/audit", "/api/v1/orgs/acme/fleets"
	cases := []struct {
		who                     user
		policy, audit, fleets   int
		sso, members, keys, inv int
	}{
		{o, 200, 200, 200, 200, 200, 200, 201},
		{admin, 200, 200, 200, 403, 200, 200, 201},
		{viewer, 403, 403, 200, 403, 403, 403, 403},
		{auditor, 403, 200, 200, 403, 200, 403, 403},
		{member, 403, 403, 403, 403, 403, 403, 403},
	}
	for _, c := range cases {
		e.expect(e.do("PUT", policy, map[string]string{}, c.who.c), c.policy)
		e.expect(e.do("GET", audit, nil, c.who.c), c.audit)
		e.expect(e.do("GET", fleets, nil, c.who.c), c.fleets)
		e.expect(e.do("GET", "/api/v1/orgs/acme/sso", nil, c.who.c), c.sso)
		e.expect(e.do("GET", "/api/v1/orgs/acme/members", nil, c.who.c), c.members)
		e.expect(e.do("GET", "/api/v1/orgs/acme/api-keys", nil, c.who.c), c.keys)
		e.expect(e.do("POST", "/api/v1/orgs/acme/invitations", map[string]string{"email": uniq("x") + "@acme.test", "role": "viewer"}, c.who.c), c.inv)
	}
	// Auditor is read-only: every identity mutation is refused.
	for _, m := range []struct{ method, path string }{
		{"PATCH", "/api/v1/orgs/acme/members/" + viewer.id},
		{"DELETE", "/api/v1/orgs/acme/members/" + viewer.id},
		{"POST", "/api/v1/orgs/acme/api-keys"},
		{"PUT", "/api/v1/orgs/acme/sso"},
		{"DELETE", "/api/v1/orgs/acme/sso"},
		{"POST", "/api/v1/orgs/acme/domains"},
		{"POST", "/api/v1/orgs/acme/scim-tokens"},
	} {
		r := e.do(m.method, m.path, map[string]any{}, auditor.c)
		if r.code != http.StatusForbidden {
			t.Errorf("auditor %s %s: %d", m.method, m.path, r.code)
		}
	}
	// Enroller keys have nothing but node enrollment.
	e.fleet(o.org, "ci")
	ek, _ := e.apiKey(o, "enroller", "ci", 3600)
	e.expect(e.do("GET", fleets, nil, creds{bearer: ek}), 403)
	e.expect(e.do("PUT", policy, map[string]string{}, creds{bearer: ek}), 403)
}

func TestMembersRules(t *testing.T) {
	e := newEnv(t)
	o := e.signup("acme", "owner@acme.test")
	admin := e.invite(o, "admin@acme.test", "admin")
	v := e.invite(o, "v@acme.test", "viewer")
	mp := func(u string) string { return "/api/v1/orgs/acme/members/" + u }
	// Admin cannot create or touch owners.
	e.expect(e.do("POST", "/api/v1/orgs/acme/invitations", map[string]string{"email": "o2@acme.test", "role": "owner"}, admin.c), 403)
	e.expect(e.do("PATCH", mp(v.id), map[string]string{"role": "owner"}, admin.c), 403)
	e.expect(e.do("PATCH", mp(o.id), map[string]string{"role": "viewer"}, admin.c), 403)
	e.expect(e.do("DELETE", mp(o.id), map[string]string{}, admin.c), 403)
	// Last owner cannot be demoted or removed.
	e.expect(e.do("PATCH", mp(o.id), map[string]string{"role": "admin"}, o.c), 409)
	e.expect(e.do("DELETE", mp(o.id), map[string]string{}, o.c), 409)
	// Admin promotes viewer to admin; invalid role 422; unknown user 404; another org's user 404.
	e.expect(e.do("PATCH", mp(v.id), map[string]string{"role": "admin"}, admin.c), 200)
	e.expect(e.do("PATCH", mp(v.id), map[string]string{"role": "root"}, admin.c), 422)
	e.expect(e.do("PATCH", mp("00000000-0000-4000-8000-000000000000"), map[string]string{"role": "viewer"}, admin.c), 404)
	b := e.signup("beta", "owner@beta.test")
	e.expect(e.do("PATCH", mp(b.id), map[string]string{"role": "viewer"}, o.c), 404)
	e.expect(e.do("DELETE", mp(b.id), map[string]string{}, o.c), 404)
	// Fleet roles: admin or viewer on a known fleet only.
	e.fleet(o.org, "ci")
	e.expect(e.do("PATCH", mp(v.id), map[string]any{"fleet_roles": []map[string]string{{"fleet": "ci", "role": "owner"}}}, o.c), 422)
	e.expect(e.do("PATCH", mp(v.id), map[string]any{"fleet_roles": []map[string]string{{"fleet": "nope", "role": "viewer"}}}, o.c), 422)
	m := e.expect(e.do("PATCH", mp(v.id), map[string]any{"role": "member", "fleet_roles": []map[string]string{{"fleet": "ci", "role": "admin"}}}, o.c), 200).json(t)
	if m["role"] != "member" || len(m["fleet_roles"].([]any)) != 1 {
		t.Fatalf("%v", m)
	}
	// Removal revokes the removed member's sessions at once.
	e.expect(e.do("GET", "/api/v1/me", nil, v.c), 200)
	e.expect(e.do("DELETE", mp(v.id), map[string]string{}, o.c), 204)
	e.expect(e.do("GET", "/api/v1/me", nil, v.c), 401)
	if e.auditCount(o.org, "member.remove") != 1 || e.auditCount(o.org, "member.update") < 2 {
		t.Fatal("member changes not audited")
	}
	// Invite of an existing member is 409.
	e.expect(e.do("POST", "/api/v1/orgs/acme/invitations", map[string]string{"email": "admin@acme.test", "role": "viewer"}, o.c), 409)
}

func TestFleetBindingPrincipal(t *testing.T) {
	e := newEnv(t)
	o := e.signup("acme", "owner@acme.test")
	ci := e.fleet(o.org, "ci")
	m := e.invite(o, "m@acme.test", "member")
	e.expect(e.do("PATCH", "/api/v1/orgs/acme/members/"+m.id, map[string]any{"fleet_roles": []map[string]string{{"fleet": "ci", "role": "admin"}}}, o.c), 200)
	p, ok, err := e.svc.Authenticate(reqWithCookie(m.c.cookie))
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if p.Role != "" || p.FleetRoles[tenantFleet(ci)] != "admin" {
		t.Fatalf("principal %+v", p)
	}
}

func TestSCIMTokenNotAcceptedOnConsoleAPI(t *testing.T) {
	e := newEnv(t)
	o := e.signup("acme", "owner@acme.test")
	tok := e.expect(e.do("POST", "/api/v1/orgs/acme/scim-tokens", map[string]any{}, o.c), 201).json(t)["token"].(string)
	if !strings.HasPrefix(tok, string(tokens.SCIM)) {
		t.Fatal(tok)
	}
	e.expect(e.do("GET", "/api/v1/orgs/acme/fleets", nil, creds{bearer: tok}), 401)
	// And an API key is not a SCIM token.
	k, _ := e.apiKey(o, "admin", "", 3600)
	e.expect(e.do("GET", "/scim/v2/Users", nil, creds{bearer: k}), 401)
}

// TestAPIKeyCannotOutliveCreatorKey: an admin key can mint keys, but not ones
// that expire after it does (no lifetime escalation).
func TestAPIKeyCannotOutliveCreatorKey(t *testing.T) {
	e := newEnv(t)
	o := e.signup("acme", "owner@acme.test")
	k, _ := e.apiKey(o, "admin", "", 7200)
	body := func(exp int) map[string]any {
		return map[string]any{"name": uniq("k"), "role": "viewer", "expires_in_seconds": exp}
	}
	e.expect(e.do("POST", "/api/v1/orgs/acme/api-keys", body(31536000), creds{bearer: k}), 422)
	e.expect(e.do("POST", "/api/v1/orgs/acme/api-keys", body(3600), creds{bearer: k}), 201)
	// Sessions are not bound by this rule.
	e.expect(e.do("POST", "/api/v1/orgs/acme/api-keys", body(31536000), o.c), 201)
}

func TestNULInJSONIsInvalid(t *testing.T) {
	e := newEnv(t)
	o := e.signup("acme", "owner@acme.test")
	e.expect(e.do("POST", "/api/v1/orgs/acme/api-keys", map[string]any{"name": "a\x00", "role": "viewer", "expires_in_seconds": 3600}, o.c), 422)
}
