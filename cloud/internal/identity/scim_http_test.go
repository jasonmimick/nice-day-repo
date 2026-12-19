// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"net/url"
	"strings"
	"testing"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity/scim"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tokens"
)

func (e *env) scimToken(o user, grace int) string {
	e.t.Helper()
	return e.expect(e.do("POST", "/api/v1/orgs/"+o.slug+"/scim-tokens", map[string]any{"grace_seconds": grace}, o.c), 201).json(e.t)["token"].(string)
}

func scimUser(email string) map[string]any {
	return map[string]any{"schemas": []string{scim.UserSchema}, "userName": email, "externalId": "ext-" + email, "active": true}
}

func patchActive(v any) map[string]any {
	return map[string]any{"schemas": []string{scim.PatchSchema},
		"Operations": []map[string]any{{"op": "replace", "path": "active", "value": v}}}
}

func TestSCIMUsersLifecycle(t *testing.T) {
	e := newEnv(t)
	o := e.signup("acme", "owner@acme.test")
	c := creds{bearer: e.scimToken(o, 0)}
	u := e.expect(e.do("POST", "/scim/v2/Users", scimUser("Alice@Acme.test"), c), 201).json(t)
	id := u["id"].(string)
	if u["userName"] != "alice@acme.test" || u["active"] != true {
		t.Fatal(u)
	}
	e.expect(e.do("POST", "/scim/v2/Users", scimUser("alice@acme.test"), c), 409)
	l := e.expect(e.do("GET", "/scim/v2/Users?filter="+url.QueryEscape(`userName eq "alice@acme.test"`), nil, c), 200).json(t)
	if l["totalResults"].(float64) != 1 {
		t.Fatal(l)
	}
	l = e.expect(e.do("GET", "/scim/v2/Users?filter="+url.QueryEscape(`externalId eq "ext-Alice@Acme.test"`), nil, c), 200).json(t)
	if l["totalResults"].(float64) != 1 {
		t.Fatal(l)
	}
	// Alice signs in, then is deactivated (Entra sends "False" as a string):
	// her session dies in the same request.
	alice := e.login("alice@acme.test")
	e.expect(e.do("GET", "/api/v1/me", nil, alice.c), 200)
	r := e.expect(e.do("PATCH", "/scim/v2/Users/"+id, patchActive("False"), c), 200).json(t)
	if r["active"] != false {
		t.Fatal(r)
	}
	e.expect(e.do("GET", "/api/v1/me", nil, alice.c), 401)
	// She cannot log back in while inactive.
	e.expect(e.do("POST", "/auth/login", map[string]string{"email": "alice@acme.test"}, creds{}), 200)
	if e.mail.link("alice@acme.test") != "" {
		t.Fatal("link mailed to a deactivated member")
	}
	// Okta style (no path) reactivates.
	e.expect(e.do("PATCH", "/scim/v2/Users/"+id, map[string]any{"schemas": []string{scim.PatchSchema},
		"Operations": []map[string]any{{"op": "replace", "value": map[string]any{"active": true}}}}, c), 200)
	e.login("alice@acme.test")
	// DELETE removes the membership.
	e.expect(e.do("DELETE", "/scim/v2/Users/"+id, nil, c), 204)
	e.expect(e.do("GET", "/scim/v2/Users/"+id, nil, c), 404)
	for _, a := range []string{"scim.user.create", "scim.user.deactivate", "scim.user.reactivate", "scim.user.delete"} {
		if e.auditCount(o.org, a) != 1 {
			t.Errorf("%s not audited", a)
		}
	}
	// SCIM-managed members' roles are not editable in the console.
	m := e.expect(e.do("POST", "/scim/v2/Users", scimUser("bob@acme.test"), c), 201).json(t)
	bob := e.db.scalar(t, `SELECT user_id::text FROM memberships WHERE scim_id = $1`, m["id"]).(string)
	e.expect(e.do("PATCH", "/api/v1/orgs/acme/members/"+bob, map[string]string{"role": "admin"}, o.c), 409)
}

func TestSCIMMustFail(t *testing.T) {
	e := newEnv(t)
	a := e.signup("acme", "owner@acme.test")
	b := e.signup("beta", "owner@beta.test")
	ta, tb := creds{bearer: e.scimToken(a, 0)}, creds{bearer: e.scimToken(b, 0)}
	u := e.expect(e.do("POST", "/scim/v2/Users", scimUser("alice@acme.test"), ta), 201).json(t)
	id := u["id"].(string)
	// Org B's token cannot see, change or delete org A's user.
	e.expect(e.do("GET", "/scim/v2/Users/"+id, nil, tb), 404)
	e.expect(e.do("PATCH", "/scim/v2/Users/"+id, patchActive(false), tb), 404)
	e.expect(e.do("DELETE", "/scim/v2/Users/"+id, nil, tb), 404)
	l := e.expect(e.do("GET", "/scim/v2/Users?filter="+url.QueryEscape(`userName eq "alice@acme.test"`), nil, tb), 200).json(t)
	if l["totalResults"].(float64) != 0 {
		t.Fatal("B sees A's user")
	}
	// No, malformed, unknown, revoked/replaced and expired tokens.
	for _, c := range []creds{{}, {bearer: "nds_bad"}, {bearer: "nds_0123456789abcdef_" + strings.Repeat("x", 43)}} {
		e.expect(e.do("GET", "/scim/v2/Users", nil, c), 401)
	}
	newA := creds{bearer: e.scimToken(a, 0)} // replaces the old one at once (grace 0)
	e.expect(e.do("GET", "/scim/v2/Users", nil, ta), 401)
	e.expect(e.do("GET", "/scim/v2/Users", nil, newA), 200)
	graceA := creds{bearer: e.scimToken(a, 3600)}
	e.expect(e.do("GET", "/scim/v2/Users", nil, newA), 200) // still in grace
	e.db.sql(t, `UPDATE scim_tokens SET expires_at = now() - interval '1 second' WHERE id = $1`, mustID(newA.bearer))
	e.expect(e.do("GET", "/scim/v2/Users", nil, newA), 401)
	e.expect(e.do("GET", "/scim/v2/Users", nil, graceA), 200)
	// Filter injection and unsupported filters.
	for _, f := range []string{`userName eq "a" or userName pr`, `userName eq "x' OR '1'='1"x`, `active eq true`, `userName sw "a"`} {
		e.expect(e.do("GET", "/scim/v2/Users?filter="+url.QueryEscape(f), nil, graceA), 400)
	}
	// Bad bodies.
	e.expect(e.do("POST", "/scim/v2/Users", map[string]any{"userName": "not-an-email"}, graceA), 400)
	e.expect(e.do("PATCH", "/scim/v2/Users/"+id, patchActive("maybe"), graceA), 400)
}

func mustID(tok string) string { id, _ := tokens.ID(tokens.SCIM, tok); return id }

func TestSCIMGroupsRoles(t *testing.T) {
	e := newEnv(t)
	o := e.signup("acme", "owner@acme.test")
	c := creds{bearer: e.scimToken(o, 0)}
	// Map group "Platform" -> admin, "Audit" -> auditor through PUT /sso.
	e.setupSAML(o, map[string]any{"group_roles": map[string]string{"Platform": "admin", "Audit": "auditor"}})
	u := e.expect(e.do("POST", "/scim/v2/Users", scimUser("alice@acme.test"), c), 201).json(t)
	uid := u["id"].(string)
	role := func() string {
		return e.db.scalar(t, `SELECT role FROM memberships WHERE scim_id = $1`, uid).(string)
	}
	if role() != "viewer" {
		t.Fatal(role())
	}
	g := e.expect(e.do("POST", "/scim/v2/Groups", map[string]any{"schemas": []string{scim.GroupSchema}, "displayName": "Audit",
		"members": []map[string]string{{"value": uid}}}, c), 201).json(t)
	if role() != "auditor" {
		t.Fatal(role())
	}
	p := e.expect(e.do("POST", "/scim/v2/Groups", map[string]any{"schemas": []string{scim.GroupSchema}, "displayName": "Platform"}, c), 201).json(t)
	e.expect(e.do("PATCH", "/scim/v2/Groups/"+p["id"].(string), map[string]any{"schemas": []string{scim.PatchSchema},
		"Operations": []map[string]any{{"op": "add", "path": "members", "value": []map[string]string{{"value": uid}}}}}, c), 200)
	if role() != "admin" { // highest wins
		t.Fatal(role())
	}
	e.expect(e.do("PATCH", "/scim/v2/Groups/"+p["id"].(string), map[string]any{"schemas": []string{scim.PatchSchema},
		"Operations": []map[string]any{{"op": "remove", "path": `members[value eq "` + uid + `"]`}}}, c), 200)
	if role() != "auditor" {
		t.Fatal(role())
	}
	e.expect(e.do("DELETE", "/scim/v2/Groups/"+g["id"].(string), nil, c), 204)
	if role() != "viewer" {
		t.Fatal(role())
	}
	// Owner cannot be granted through groups: owner never appears in a
	// mapping (422 at PUT /sso), and an owner's role is never recomputed.
	e.expect(e.do("PUT", "/api/v1/orgs/acme/sso", map[string]any{"kind": "saml", "group_roles": map[string]string{"Platform": "owner"},
		"saml": map[string]string{"idp_metadata_xml": string(testidpMetadata())}}, o.c), 422)
	ownerSCIM := e.db.scalar(t, `SELECT scim_id::text FROM memberships WHERE user_id = $1`, o.id).(string)
	e.expect(e.do("PATCH", "/scim/v2/Groups/"+p["id"].(string), map[string]any{"schemas": []string{scim.PatchSchema},
		"Operations": []map[string]any{{"op": "add", "path": "members", "value": []map[string]string{{"value": ownerSCIM}}}}}, c), 200)
	if r := e.db.scalar(t, `SELECT role FROM memberships WHERE user_id = $1`, o.id); r != "owner" {
		t.Fatalf("owner recomputed to %v", r)
	}
	// The IdP cannot deactivate or delete the last owner.
	e.expect(e.do("PATCH", "/scim/v2/Users/"+ownerSCIM, patchActive(false), c), 409)
	e.expect(e.do("DELETE", "/scim/v2/Users/"+ownerSCIM, nil, c), 409)
	// Members from another org cannot be added to a group.
	b := e.signup("beta", "owner@beta.test")
	bs := e.db.scalar(t, `SELECT scim_id::text FROM memberships WHERE user_id = $1`, b.id).(string)
	e.expect(e.do("PATCH", "/scim/v2/Groups/"+p["id"].(string), map[string]any{"schemas": []string{scim.PatchSchema},
		"Operations": []map[string]any{{"op": "add", "path": "members", "value": []map[string]string{{"value": bs}}}}}, c), 400)
	// Another org's token cannot see the group.
	tb := creds{bearer: e.scimToken(b, 0)}
	e.expect(e.do("GET", "/scim/v2/Groups/"+p["id"].(string), nil, tb), 404)
}

func testidpMetadata() []byte {
	return testidpNew().MetadataXML()
}

// TestEmailChangeCannotTakeOverOtherOrg: org A's IdP renames its member to
// the email of org B's owner. The membership in A moves to that user row;
// nothing in B changes, B's sessions keep working only in B, and A's
// sessions never reach B.
func TestEmailChangeCannotTakeOverOtherOrg(t *testing.T) {
	e := newEnv(t)
	a := e.signup("acme", "owner@acme.test")
	b := e.signup("beta", "victim@beta.test")
	c := creds{bearer: e.scimToken(a, 0)}
	u := e.expect(e.do("POST", "/scim/v2/Users", scimUser("mallory@acme.test"), c), 201).json(t)
	id := u["id"].(string)
	mallory := e.login("mallory@acme.test")
	r := e.expect(e.do("PATCH", "/scim/v2/Users/"+id, map[string]any{"schemas": []string{scim.PatchSchema},
		"Operations": []map[string]any{{"op": "replace", "path": "userName", "value": "victim@beta.test"}}}, c), 200).json(t)
	if r["userName"] != "victim@beta.test" || r["id"] != id {
		t.Fatalf("relink: %v", r)
	}
	// The shared user rows keep their emails.
	if n := e.db.scalar(t, `SELECT count(*) FROM users WHERE email IN ('mallory@acme.test', 'victim@beta.test')`).(int64); n != 2 {
		t.Fatal("a users row changed email")
	}
	// The renamed member's old session is gone.
	e.expect(e.do("GET", "/api/v1/me", nil, mallory.c), 401)
	// B's owner is still B's owner, and B's session works only on B.
	e.expect(e.do("GET", "/api/v1/orgs/beta/members", nil, b.c), 200)
	if role := e.db.scalar(t, `SELECT role FROM memberships WHERE org_id = $1 AND user_id = $2`, b.org, b.id); role != "owner" {
		t.Fatal(role)
	}
	// A login for victim@beta.test into A gives an A session (viewer), never B access.
	va := e.login("victim@beta.test", "acme")
	e.expect(e.do("GET", "/api/v1/orgs/beta/fleets", nil, va.c), 404)
	e.expect(e.do("GET", "/api/v1/orgs/beta/members", nil, va.c), 404)
	if m := e.do("GET", "/api/v1/me", nil, va.c).json(t); m["role"] != "viewer" {
		t.Fatal(m["role"])
	}
	if e.auditCount(a.org, "scim.user.relink") != 1 || e.auditCount(b.org, "scim.user.relink") != 0 {
		t.Fatal("relink audit")
	}
	// Renaming onto an existing member of A is a conflict.
	e.expect(e.do("POST", "/scim/v2/Users", scimUser("carol@acme.test"), c), 201)
	e.expect(e.do("PATCH", "/scim/v2/Users/"+id, map[string]any{"schemas": []string{scim.PatchSchema},
		"Operations": []map[string]any{{"op": "replace", "path": "userName", "value": "carol@acme.test"}}}, c), 409)
}

// TestSCIMCannotReachOwner: a SCIM token can neither re-link an owner's
// membership to another email (which would hand the org to that address)
// nor produce owner through groups.
func TestSCIMCannotReachOwner(t *testing.T) {
	e := newEnv(t)
	o := e.signup("acme", "owner@acme.test")
	e.invite(o, "second@acme.test", "owner") // not the last owner: only the relink rule applies
	c := creds{bearer: e.scimToken(o, 0)}
	ownerSCIM := e.db.scalar(t, `SELECT scim_id::text FROM memberships WHERE user_id = $1`, o.id).(string)
	e.expect(e.do("PATCH", "/scim/v2/Users/"+ownerSCIM, map[string]any{"schemas": []string{scim.PatchSchema},
		"Operations": []map[string]any{{"op": "replace", "path": "userName", "value": "attacker@evil.test"}}}, c), 409)
	put := scimUser("attacker@evil.test")
	e.expect(e.do("PUT", "/scim/v2/Users/"+ownerSCIM, put, c), 409)
	if n := e.db.scalar(t, `SELECT count(*) FROM memberships m JOIN users u ON u.id = m.user_id
		WHERE m.org_id = $1 AND u.email = 'attacker@evil.test'`, o.org).(int64); n != 0 {
		t.Fatal("owner membership re-linked")
	}
	e.login("owner@acme.test") // the owner still signs in
}

// TestSCIMRoleMappingChangesApplyNow: renaming a group or changing the
// group -> role mapping recomputes members' roles immediately.
func TestSCIMRoleMappingChangesApplyNow(t *testing.T) {
	e := newEnv(t)
	o := e.signup("acme", "owner@acme.test")
	c := creds{bearer: e.scimToken(o, 0)}
	md := string(testidpMetadata())
	sso := func(roles map[string]string) {
		e.expect(e.do("PUT", "/api/v1/orgs/acme/sso", map[string]any{"kind": "saml", "group_roles": roles,
			"saml": map[string]string{"idp_metadata_xml": md}}, o.c), 200)
	}
	sso(map[string]string{"Platform": "admin"})
	uid := e.expect(e.do("POST", "/scim/v2/Users", scimUser("alice@acme.test"), c), 201).json(t)["id"].(string)
	role := func() string { return e.db.scalar(t, `SELECT role FROM memberships WHERE scim_id = $1`, uid).(string) }
	g := e.expect(e.do("POST", "/scim/v2/Groups", map[string]any{"schemas": []string{scim.GroupSchema}, "displayName": "Platform",
		"members": []map[string]string{{"value": uid}}}, c), 201).json(t)["id"].(string)
	if role() != "admin" {
		t.Fatal(role())
	}
	// Rename away from the mapped name: admin is removed.
	e.expect(e.do("PATCH", "/scim/v2/Groups/"+g, map[string]any{"schemas": []string{scim.PatchSchema},
		"Operations": []map[string]any{{"op": "replace", "path": "displayName", "value": "Interns"}}}, c), 200)
	if role() != "viewer" {
		t.Fatalf("after rename: %s", role())
	}
	// Mapping changed in the console to cover the new name: granted now.
	sso(map[string]string{"Interns": "auditor"})
	if role() != "auditor" {
		t.Fatalf("after mapping change: %s", role())
	}
	// Mapping removed: back to viewer now.
	sso(map[string]string{})
	if role() != "viewer" {
		t.Fatalf("after mapping removal: %s", role())
	}
}

// TestSCIMNULIsBadRequest: NUL in a filter or body is a 400, not a database
// error (500).
func TestSCIMNULIsBadRequest(t *testing.T) {
	e := newEnv(t)
	o := e.signup("acme", "owner@acme.test")
	c := creds{bearer: e.scimToken(o, 0)}
	e.expect(e.do("GET", "/scim/v2/Users?filter="+url.QueryEscape(`externalId eq "a\u0000b"`), nil, c), 400)
	e.expect(e.do("POST", "/scim/v2/Groups", map[string]any{"displayName": "G\x00"}, c), 400)
	u := scimUser("nul@acme.test")
	u["displayName"] = "a\x00b"
	e.expect(e.do("POST", "/scim/v2/Users", u, c), 400)
}
