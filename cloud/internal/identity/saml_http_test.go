// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"net/url"
	"testing"
	"time"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity/internal/testidp"
)

// setupSAML configures a SAML connection backed by a test IdP.
func (e *env) setupSAML(o user, extra map[string]any) (*testidp.SAML, string) {
	e.t.Helper()
	idp := testidp.NewSAML("https://idp.test/metadata")
	body := map[string]any{"kind": "saml", "enabled": true, "saml": map[string]string{"idp_metadata_xml": string(idp.MetadataXML())}}
	for k, v := range extra {
		body[k] = v
	}
	m := e.expect(e.do("PUT", "/api/v1/orgs/"+o.slug+"/sso", body, o.c), 200).json(e.t)
	conn := m["connection"].(map[string]any)["id"].(string)
	md := e.expect(e.do("GET", "/auth/saml/"+conn+"/metadata", nil, creds{}), 200)
	if err := idp.AddSP(md.body); err != nil {
		e.t.Fatal(err)
	}
	return idp, conn
}

func (e *env) samlStart(conn string) string {
	e.t.Helper()
	return e.expect(e.do("GET", "/auth/saml/"+conn+"/start", nil, creds{}), 302).hdr.Get("Location")
}

func (e *env) acs(conn, form string) resp {
	return e.do("POST", "/auth/saml/"+conn+"/acs", url.Values{"SAMLResponse": {form}}.Encode(), creds{})
}

func TestSAMLLogin(t *testing.T) {
	e := newEnv(t)
	o := e.signup("acme", "owner@acme.test")
	idp, conn := e.setupSAML(o, map[string]any{"jit_role": "auditor"})
	form, err := idp.Respond(e.samlStart(conn), testidp.Opts{Email: "owner@acme.test"})
	if err != nil {
		t.Fatal(err)
	}
	r := e.expect(e.acs(conn, form), 302)
	if u := e.sessionFor(r.cookie(), "owner@acme.test"); u.slug != "acme" {
		t.Fatal(u.slug)
	}
	// JIT for a verified domain, with the configured role.
	e.verifyDomain(o, "acme.test")
	form, _ = idp.Respond(e.samlStart(conn), testidp.Opts{Email: "new@acme.test"})
	r = e.expect(e.acs(conn, form), 302)
	n := e.sessionFor(r.cookie(), "new@acme.test")
	if m := e.do("GET", "/api/v1/me", nil, n.c).json(t); m["role"] != "auditor" {
		t.Fatalf("role %v", m["role"])
	}
}

func TestSAMLMustFail(t *testing.T) {
	e := newEnv(t)
	o := e.signup("acme", "owner@acme.test")
	idp, conn := e.setupSAML(o, nil)
	other := testidp.NewSAML("https://idp.test/metadata")
	cases := map[string]testidp.Opts{
		"unsigned assertion":        {UnsignedAssert: true},
		"response-only signature":   {UnsignedAssert: true, SignResponse: true},
		"signed by another IdP key": {SignWith: other},
		"forged after signing":      {Tamper: [2]string{"owner@acme.test", "evil@acme.test"}},
		"wrong audience":            {Audience: "https://other.test/metadata"},
		"wrong recipient":           {Recipient: "https://other.test/acs"},
		"expired":                   {Expire: -10 * time.Minute},
	}
	for name, o := range cases {
		o.Email = "owner@acme.test"
		form, err := idp.Respond(e.samlStart(conn), o)
		if err != nil {
			t.Fatal(err)
		}
		if r := e.acs(conn, form); r.code != 401 {
			t.Errorf("%s: %d %s", name, r.code, r.body)
		}
	}
	// Replayed response: the request ID is consumed on first use.
	form, _ := idp.Respond(e.samlStart(conn), testidp.Opts{Email: "owner@acme.test"})
	e.expect(e.acs(conn, form), 302)
	e.expect(e.acs(conn, form), 401)
	// Unsolicited (IdP-initiated) when disabled.
	md := e.expect(e.do("GET", "/auth/saml/"+conn+"/metadata", nil, creds{}), 200)
	_ = md
	form, _ = idp.Unsolicited(samlEntity(conn), testidp.Opts{Email: "owner@acme.test"})
	e.expect(e.acs(conn, form), 401)
	// Garbage.
	e.expect(e.acs(conn, "not base64!"), 401)
	e.expect(e.acs(conn, ""), 401)
	// Another org's connection id cannot take this org's response.
	b := e.signup("beta", "owner@beta.test")
	_, bconn := e.setupSAML(b, nil)
	form, _ = idp.Respond(e.samlStart(conn), testidp.Opts{Email: "owner@acme.test"})
	e.expect(e.acs(bconn, form), 401)
	if e.auditCount(o.org, "auth.login_failed") < int64(len(cases)) {
		t.Fatal("failures not audited")
	}
}

func TestSAMLReplayCacheIdPInitiated(t *testing.T) {
	e := newEnv(t)
	o := e.signup("acme", "owner@acme.test")
	idp, conn := e.setupSAML(o, nil)
	// Turn IdP-initiated on (stored config; there is no API knob for it yet).
	e.db.sql(t, `UPDATE sso_connections SET config = config || '{"allow_idp_initiated": true}'::jsonb WHERE id = $1`, conn)
	form, err := idp.Unsolicited(samlEntity(conn), testidp.Opts{Email: "owner@acme.test"})
	if err != nil {
		t.Fatal(err)
	}
	e.expect(e.acs(conn, form), 302)
	e.expect(e.acs(conn, form), 401) // same assertion ID: replay cache
	if n := e.db.scalar(t, `SELECT count(*) FROM saml_replay WHERE org_id = $1`, o.org).(int64); n != 1 {
		t.Fatalf("replay rows %d", n)
	}
}

func samlEntity(conn string) string { return publicURL + "/auth/saml/" + conn + "/metadata" }
