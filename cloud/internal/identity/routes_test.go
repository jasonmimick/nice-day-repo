// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"bufio"
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/store"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tenant"
)

type route struct{ method, path string }

// openapiRoutes reads (method, path) pairs from api/openapi.yaml.
func openapiRoutes(t *testing.T) []route {
	t.Helper()
	f, err := os.Open("../../api/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []route
	var cur string
	in := false
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		l := sc.Text()
		switch {
		case l == "paths:":
			in = true
		case in && len(l) > 0 && l[0] != ' ' && l[0] != '#':
			in = false
		case in && strings.HasPrefix(l, "  /"):
			cur = strings.TrimSuffix(strings.TrimSpace(l), ":")
		case in && cur != "" && strings.HasPrefix(l, "    ") && !strings.HasPrefix(l, "     "):
			m := strings.SplitN(strings.TrimSpace(l), ":", 2)[0]
			switch m {
			case "get", "post", "put", "patch", "delete":
				out = append(out, route{strings.ToUpper(m), cur})
			}
		}
	}
	if len(out) < 40 {
		t.Fatalf("parsed only %d routes", len(out))
	}
	return out
}

func identityOwned(p string) bool {
	if p == "/setup" || p == "/api/v1/me" || strings.HasPrefix(p, "/auth/") || strings.HasPrefix(p, "/scim/") {
		return true
	}
	for _, s := range []string{"/members", "/invitations", "/api-keys", "/sso", "/domains", "/scim-tokens"} {
		if strings.Contains(p, "/orgs/{org}"+s) {
			return true
		}
	}
	return false
}

func dummyService(t *testing.T) *Service {
	s, err := New(Config{PublicURL: publicURL, Mailer: &captureMailer{}, Bootstrap: testBootstrap},
		nopDB{}, newFakeKMS(), fakeSecrets{}, testAudit{})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

type nopDB struct{}

func (nopDB) InTenant(context.Context, func(context.Context, store.Tx) error) error {
	return tenant.ErrNoTenant
}
func (nopDB) System(context.Context, string, func(context.Context, store.Tx) error) error {
	return tenant.ErrNoTenant
}
func (nopDB) Close() {}

// TestRoutesDoNotCollide mounts identity's routes next to a stub for every
// other route in api/openapi.yaml, as cmd/cloud will; Go's mux panics on a
// conflicting pattern.
func TestRoutesDoNotCollide(t *testing.T) {
	mux := http.NewServeMux()
	dummyService(t).Routes(mux)
	stub := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	for _, r := range openapiRoutes(t) {
		if !identityOwned(r.path) {
			mux.Handle(r.method+" "+r.path, stub)
		}
	}
}

// TestRoutesCoverContract checks that every identity-owned route in the
// contract is served by Routes.
func TestRoutesCoverContract(t *testing.T) {
	mux := http.NewServeMux()
	dummyService(t).Routes(mux)
	fill := strings.NewReplacer("{org}", "acme", "{user}", "00000000-0000-4000-8000-000000000000", "{key}", "0123456789abcdef",
		"{domain}", "acme.test", "{connection}", "00000000-0000-4000-8000-000000000000", "{token}", "x", "{id}", "1")
	for _, r := range openapiRoutes(t) {
		if !identityOwned(r.path) {
			continue
		}
		req := httptest.NewRequest(r.method, fill.Replace(r.path), nil)
		if _, pat := mux.Handler(req); pat == "" {
			t.Errorf("%s %s not served", r.method, r.path)
		}
	}
}

// TestNoSecretsInLogs drives failing auth paths with real-looking secrets
// and checks none reaches the log.
func TestNoSecretsInLogs(t *testing.T) {
	var buf bytes.Buffer
	e := newEnv(t, func(c *Config) { c.Logger = slog.New(slog.NewJSONHandler(&buf, nil)) })
	o := e.signup("acme", "owner@acme.test")
	k, _ := e.apiKey(o, "admin", "", 3600)
	e.do("GET", "/api/v1/orgs/acme/fleets", nil, creds{bearer: k + "x"})
	e.do("GET", "/scim/v2/Users", nil, creds{bearer: "nds_0123456789abcdef_" + strings.Repeat("s", 43)})
	e.do("POST", "/auth/saml/00000000-0000-4000-8000-000000000000/acs", "SAMLResponse=PHNhbWw%2B", creds{})
	for _, secret := range []string{k, o.c.cookie, o.c.csrf, "SAMLResponse"} {
		if strings.Contains(buf.String(), secret) {
			t.Fatalf("log contains a secret: %s", buf.String())
		}
	}
	// Error bodies never echo the credential either.
	r := e.do("GET", "/api/v1/orgs/acme/fleets", nil, creds{bearer: k + "x"})
	if strings.Contains(string(r.body), k) {
		t.Fatal("error echoes the key")
	}
}

// TestRLSOnIdentityTables: as the app role, org B sees none of org A's rows in
// the tables this builder added, and magic_links is not readable at all.
func TestRLSOnIdentityTables(t *testing.T) {
	e := newEnv(t)
	a := e.signup("acme", "owner@acme.test")
	b := e.signup("beta", "owner@beta.test")
	c := creds{bearer: e.scimToken(a, 0)}
	e.expect(e.do("POST", "/scim/v2/Groups", map[string]any{"displayName": "G"}, c), 201)
	_, conn := e.setupSAML(a, nil)
	e.samlStart(conn)
	e.db.sql(t, `INSERT INTO saml_replay (org_id, assertion_id, expires_at) VALUES ($1, 'x', now() + interval '1 hour')`, a.org)
	ctx := tenant.WithOrg(context.Background(), tenant.OrgID(b.org))
	err := e.db.InTenant(ctx, func(ctx context.Context, tx store.Tx) error {
		for _, tbl := range []string{"sso_login_states", "saml_replay", "scim_groups", "scim_group_members"} {
			var n int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM `+tbl).Scan(&n); err != nil {
				return err
			} else if n != 0 {
				t.Errorf("org B sees %d rows of %s", n, tbl)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// magic_links: no grant to the app role at all.
	err = e.db.System(context.Background(), "test", func(ctx context.Context, tx store.Tx) error {
		var n int
		return tx.QueryRow(ctx, `SELECT count(*) FROM magic_links`).Scan(&n)
	})
	if err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("app role can read magic_links: %v", err)
	}
}
