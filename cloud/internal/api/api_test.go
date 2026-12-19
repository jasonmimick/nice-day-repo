// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/api"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/audit"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/billing"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/fleet"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity/rbac"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/metrics"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/store"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/store/pgtest"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tenant"
)

var env *pgtest.Env

func TestMain(m *testing.M) { pgtest.Main(m, &env) }

// auth accepts ndk_ keys (pgtest.KeyAuth) and "user:<name>" test principals
// standing in for D's sessions (users with fleet bindings).
type auth struct {
	keys  pgtest.KeyAuth
	users map[string]identity.Principal
}

func (a *auth) Authenticate(r *http.Request) (identity.Principal, bool, error) {
	h := r.Header.Get("Authorization")
	if u, ok := strings.CutPrefix(h, "Bearer user:"); ok {
		p, ok := a.users[u]
		return p, ok, nil
	}
	return a.keys.Authenticate(r)
}

type fakeKMS struct{}

func (fakeKMS) Encrypt(_ context.Context, pt, aad []byte) ([]byte, error) {
	return append(append([]byte("enc:"), aad...), pt...), nil
}
func (fakeKMS) Decrypt(_ context.Context, ct, aad []byte) ([]byte, error) {
	return ct[len("enc:")+len(aad):], nil
}

type world struct {
	db                   *store.PG
	srv, ingest          *httptest.Server
	orgA, orgB           tenant.OrgID
	slugA, slugB         string
	ciA, webA, ciB       tenant.FleetID
	admin, viewer, audit string // org A, org-wide
	enroller, ciAdmin    string // org A, fleet ci
	expired, revoked     string // org A admin
	adminB               string // org B admin, org-wide
	auth                 *auth
	bill                 *billing.Fake
}

var n int

func newWorld(t *testing.T) *world {
	t.Helper()
	pgtest.Need(t, env)
	n++
	w := &world{db: env.Open(t), bill: &billing.Fake{WebhookSecret: "whsec-test"}}
	sfx := strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	w.slugA, w.slugB = "a-"+sfx, "b-"+sfx
	w.orgA = pgtest.Org(t, w.db, w.slugA, "team")
	w.orgB = pgtest.Org(t, w.db, w.slugB, "team")
	w.ciA = pgtest.Fleet(t, w.db, w.orgA, "ci")
	w.webA = pgtest.Fleet(t, w.db, w.orgA, "web")
	w.ciB = pgtest.Fleet(t, w.db, w.orgB, "ci")
	hour := time.Now().Add(time.Hour)
	w.admin = pgtest.APIKey(t, w.db, w.orgA, "", rbac.Admin, hour)
	w.viewer = pgtest.APIKey(t, w.db, w.orgA, "", rbac.Viewer, hour)
	w.audit = pgtest.APIKey(t, w.db, w.orgA, "", rbac.Auditor, hour)
	w.enroller = pgtest.APIKey(t, w.db, w.orgA, w.ciA, rbac.Enroller, hour)
	w.ciAdmin = pgtest.APIKey(t, w.db, w.orgA, w.ciA, rbac.Admin, hour)
	w.expired = pgtest.APIKey(t, w.db, w.orgA, "", rbac.Admin, time.Now().Add(-time.Minute))
	w.revoked = pgtest.APIKey(t, w.db, w.orgA, "", rbac.Admin, hour)
	pgtest.RevokeKey(t, w.db, w.orgA, w.revoked)
	w.adminB = pgtest.APIKey(t, w.db, w.orgB, "", rbac.Admin, hour)
	w.auth = &auth{keys: pgtest.KeyAuth{DB: w.db}, users: map[string]identity.Principal{
		"owner":     {Kind: identity.KindUser, ID: "u-owner", Label: "owner@example.test", Org: w.orgA, OrgSlug: w.slugA, Role: rbac.Owner},
		"ci-member": {Kind: identity.KindUser, ID: "u-m", Label: "m@example.test", Org: w.orgA, OrgSlug: w.slugA, Role: rbac.Member, FleetRoles: map[tenant.FleetID]rbac.Role{w.ciA: rbac.Viewer}},
		"ci-admin":  {Kind: identity.KindUser, ID: "u-ca", Label: "ca@example.test", Org: w.orgA, OrgSlug: w.slugA, Role: rbac.Member, FleetRoles: map[tenant.FleetID]rbac.Role{w.ciA: rbac.Admin}},
	}}
	ap := &audit.PG{DB: w.db}
	a := api.New(api.Config{DB: w.db, Audit: ap, Metrics: &metrics.PG{DB: w.db}, Billing: w.bill, KMS: fakeKMS{},
		IngestURL: "https://ingest.example.test", PathKey: true, WebhookCheck: func(context.Context, string) error { return nil }})
	mux := http.NewServeMux()
	a.Routes(mux, pgtest.Middleware(w.auth))
	w.srv = httptest.NewServer(api.RequestID(mux))
	t.Cleanup(w.srv.Close)
	st := &fleet.PGStore{DB: w.db, Audit: ap, PathKey: fleet.OrgPathKey([]byte("k"))}
	imux := http.NewServeMux()
	(&fleet.Handler{Store: st, Admin: st}).Routes(imux)
	w.ingest = httptest.NewServer(imux)
	t.Cleanup(w.ingest.Close)
	return w
}

func call(t *testing.T, base, method, path, tok, body string) (int, string) {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, _ := http.NewRequest(method, base+path, rd)
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func (w *world) do(t *testing.T, method, path, tok, body string) (int, string) {
	t.Helper()
	return call(t, w.srv.URL, method, strings.ReplaceAll(path, "{org}", w.slugA), tok, body)
}

func (w *world) mustJSON(t *testing.T, code int, want int, body string, v any) {
	t.Helper()
	if code != want {
		t.Fatalf("status %d, want %d: %s", code, want, body)
	}
	if v != nil {
		if err := json.Unmarshal([]byte(body), v); err != nil {
			t.Fatalf("%v: %s", err, body)
		}
	}
}

// route is one console route and the weakest role that may use it.
type route struct {
	method, path, body string
	// lower is a credential that must get 403 (or 404 when it may not even see
	// the fleet); "" skips the check.
	lower     string
	lowerCode int
}

// TestMustFail runs the must-fail set from internal/api/doc.go on every route.
func TestMustFail(t *testing.T) {
	w := newWorld(t)
	// A node in fleet ci, for node routes, and its token (wrong token type).
	_, nodeTok := pgtest.Node(t, w.db, w.orgA, w.ciA, "n1")
	routes := []route{
		{"GET", "/api/v1/orgs/{org}", "", "", 0},
		{"PATCH", "/api/v1/orgs/{org}", `{"force_observe":true}`, w.viewer, 403},
		{"GET", "/api/v1/orgs/{org}/fleets", "", w.enroller, 403},
		{"POST", "/api/v1/orgs/{org}/fleets", `{"slug":"x1","name":"x"}`, w.viewer, 403},
		{"GET", "/api/v1/orgs/{org}/fleets/ci", "", w.enroller, 403},
		{"PATCH", "/api/v1/orgs/{org}/fleets/ci", `{"name":"y"}`, w.viewer, 403},
		{"DELETE", "/api/v1/orgs/{org}/fleets/web", "", w.viewer, 403},
		{"GET", "/api/v1/orgs/{org}/policy", "", w.enroller, 403},
		{"PUT", "/api/v1/orgs/{org}/policy", `{"mode":"observe","worktree_idle_hours":72,"temp_idle_hours":24,"branch_idle_hours":168,"junk_idle_hours":72,"lot_days":7}`, w.viewer, 403},
		{"GET", "/api/v1/orgs/{org}/fleets/ci/policy", "", w.enroller, 403},
		{"PUT", "/api/v1/orgs/{org}/fleets/ci/policy", `{"mode":"tow"}`, w.viewer, 403},
		{"DELETE", "/api/v1/orgs/{org}/fleets/ci/policy", "", w.viewer, 403},
		{"GET", "/api/v1/orgs/{org}/fleets/ci/nodes", "", w.enroller, 403},
		{"POST", "/api/v1/orgs/{org}/fleets/ci/nodes", `{"name":"n2"}`, w.viewer, 403},
		{"GET", "/api/v1/orgs/{org}/fleets/ci/nodes/n1", "", w.enroller, 403},
		{"POST", "/api/v1/orgs/{org}/fleets/ci/nodes/n1/rotate", `{}`, w.enroller, 403},
		{"POST", "/api/v1/orgs/{org}/fleets/ci/nodes/n1/revoke", "", w.viewer, 403},
		{"DELETE", "/api/v1/orgs/{org}/fleets/ci/nodes/n1", "", w.viewer, 403},
		{"GET", "/api/v1/orgs/{org}/fleets/ci/nodes/n1/report", "", w.enroller, 403},
		{"GET", "/api/v1/orgs/{org}/review-items", "", w.enroller, 403},
		{"GET", "/api/v1/orgs/{org}/metrics?from=2026-01-01&to=2026-01-31", "", w.enroller, 403},
		{"GET", "/api/v1/orgs/{org}/audit", "", w.viewer, 403},
		{"GET", "/api/v1/orgs/{org}/audit/verify", "", w.viewer, 403},
		{"GET", "/api/v1/orgs/{org}/audit-sinks", "", w.viewer, 403},
		{"POST", "/api/v1/orgs/{org}/audit-sinks", `{"kind":"gcs","config":{"bucket":"bkt-1"}}`, w.audit, 403},
		{"DELETE", "/api/v1/orgs/{org}/audit-sinks/00000000-0000-4000-8000-000000000000", "", w.audit, 403},
		{"POST", "/api/v1/orgs/{org}/audit-sinks/00000000-0000-4000-8000-000000000000/test", "", w.audit, 403},
		{"GET", "/api/v1/orgs/{org}/billing", "", w.admin, 403},
		{"POST", "/api/v1/orgs/{org}/billing/portal", "", w.admin, 403},
	}
	creds := []struct {
		name, tok string
		code      int
	}{
		{"no credential", "", 401},
		{"malformed", "ndk_nothex_x", 401},
		{"unknown", "ndk_0123456789abcdef_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", 401},
		{"wrong secret", w.admin[:len(w.admin)-3] + "zzz", 401},
		{"expired", w.expired, 401},
		{"revoked", w.revoked, 401},
		{"node token", nodeTok, 401},
		{"other org's key", w.adminB, 404},
	}
	for _, rt := range routes {
		for _, c := range creds {
			if code, body := w.do(t, rt.method, rt.path, c.tok, rt.body); code != c.code {
				t.Errorf("%s %s with %s: %d %s", rt.method, rt.path, c.name, code, body)
			}
		}
		if rt.lower != "" {
			if code, body := w.do(t, rt.method, rt.path, rt.lower, rt.body); code != rt.lowerCode {
				t.Errorf("%s %s with a lower role: %d %s", rt.method, rt.path, code, body)
			}
		}
		// Fleet-scoped admin key outside its fleet: web is invisible (404).
		if strings.Contains(rt.path, "/fleets/ci") {
			p := strings.Replace(rt.path, "/fleets/ci", "/fleets/web", 1)
			if code, body := w.do(t, rt.method, p, w.ciAdmin, rt.body); code != 404 {
				t.Errorf("%s %s with a key for fleet ci: %d %s", rt.method, p, code, body)
			}
		}
		// Org-wide routes refuse a fleet-scoped key (it can do nothing org-wide).
		if !strings.Contains(rt.path, "/fleets/") && rt.method != "GET" || strings.Contains(rt.path, "/audit") || strings.Contains(rt.path, "/billing") {
			if rt.path != "/api/v1/orgs/{org}" {
				if code, body := w.do(t, rt.method, rt.path, w.ciAdmin, rt.body); code != 403 && code != 404 {
					t.Errorf("%s %s with a fleet-scoped key: %d %s", rt.method, rt.path, code, body)
				}
			}
		}
	}
	// A session-less principal cannot reach another org's data by naming it.
	if code, _ := call(t, w.srv.URL, "GET", "/api/v1/orgs/"+w.slugB+"/fleets", w.admin, ""); code != 404 {
		t.Fatalf("org A key on org B path: %d", code)
	}
	// Unknown orgs look the same as other orgs.
	if code, _ := call(t, w.srv.URL, "GET", "/api/v1/orgs/no-such-org/fleets", w.admin, ""); code != 404 {
		t.Fatalf("unknown org: %d", code)
	}
}

func TestTenantIsolation(t *testing.T) {
	w := newWorld(t)
	// Both orgs have a fleet "ci"; each key sees only its own.
	var fa, fb struct{ ID string }
	code, body := w.do(t, "GET", "/api/v1/orgs/{org}/fleets/ci", w.admin, "")
	w.mustJSON(t, code, 200, body, &fa)
	code, body = call(t, w.srv.URL, "GET", "/api/v1/orgs/"+w.slugB+"/fleets/ci", w.adminB, "")
	w.mustJSON(t, code, 200, body, &fb)
	if fa.ID != string(w.ciA) || fb.ID != string(w.ciB) {
		t.Fatalf("fleet ids crossed: %s %s", fa.ID, fb.ID)
	}
	// B enrolls a node; A cannot see, rotate, revoke or delete it via any path.
	code, body = call(t, w.srv.URL, "POST", "/api/v1/orgs/"+w.slugB+"/fleets/ci/nodes", w.adminB, `{"name":"b-node"}`)
	w.mustJSON(t, code, 201, body, nil)
	for _, rt := range []struct{ m, p, b string }{
		{"GET", "/fleets/ci/nodes/b-node", ""}, {"POST", "/fleets/ci/nodes/b-node/rotate", `{}`},
		{"POST", "/fleets/ci/nodes/b-node/revoke", ""}, {"DELETE", "/fleets/ci/nodes/b-node", ""},
		{"GET", "/fleets/ci/nodes/b-node/report", ""},
	} {
		if code, body := w.do(t, rt.m, "/api/v1/orgs/{org}"+rt.p, w.admin, rt.b); code != 404 {
			t.Errorf("A reached B's node via %s %s: %d %s", rt.m, rt.p, code, body)
		}
	}
	var nodes struct{ Items []struct{ Name string } }
	code, body = w.do(t, "GET", "/api/v1/orgs/{org}/fleets/ci/nodes", w.admin, "")
	w.mustJSON(t, code, 200, body, &nodes)
	if len(nodes.Items) != 0 {
		t.Fatalf("A sees B's nodes: %s", body)
	}
	// B's audit log has B's enrollment; A's has none of it.
	var al struct{ Items []audit.WireEvent }
	code, body = w.do(t, "GET", "/api/v1/orgs/{org}/audit", w.admin, "")
	w.mustJSON(t, code, 200, body, &al)
	for _, e := range al.Items {
		if e.Org != string(w.orgA) || strings.Contains(body, "b-node") {
			t.Fatalf("A's audit shows B data: %s", body)
		}
	}
	// A body cannot name another org: unknown fields are rejected outright.
	if code, _ := w.do(t, "POST", "/api/v1/orgs/{org}/fleets", w.admin, `{"slug":"z","name":"z","org_id":"`+string(w.orgB)+`"}`); code != 400 {
		t.Fatalf("unknown field accepted: %d", code)
	}
	// Fleet-bound member sees only ci.
	var fl struct{ Items []struct{ Slug string } }
	code, body = w.do(t, "GET", "/api/v1/orgs/{org}/fleets", "user:ci-member", "")
	w.mustJSON(t, code, 200, body, &fl)
	if len(fl.Items) != 1 || fl.Items[0].Slug != "ci" {
		t.Fatalf("member fleets: %s", body)
	}
	if code, _ := w.do(t, "GET", "/api/v1/orgs/{org}/fleets/web", "user:ci-member", ""); code != 404 {
		t.Fatalf("member reads web: %d", code)
	}
	if code, _ := w.do(t, "PUT", "/api/v1/orgs/{org}/fleets/ci/policy", "user:ci-member", `{"mode":"tow"}`); code != 403 {
		t.Fatalf("viewer binding writes policy: %d", code)
	}
	if code, _ := w.do(t, "PUT", "/api/v1/orgs/{org}/fleets/ci/policy", "user:ci-admin", `{"mode":"tow"}`); code != 200 {
		t.Fatalf("admin binding cannot write fleet policy: %d", code)
	}
	if code, _ := w.do(t, "PUT", "/api/v1/orgs/{org}/fleets/web/policy", "user:ci-admin", `{"mode":"tow"}`); code != 404 {
		t.Fatalf("ci admin writes web policy: %d", code)
	}
	if code, _ := w.do(t, "PATCH", "/api/v1/orgs/{org}", "user:ci-admin", `{"force_observe":true}`); code != 403 {
		t.Fatalf("fleet admin flips the org kill switch: %d", code)
	}
}

func TestNodeLifecycle(t *testing.T) {
	w := newWorld(t)
	var nw struct {
		Name, Token, Command, Status string
	}
	code, body := w.do(t, "POST", "/api/v1/orgs/{org}/fleets/ci/nodes", w.admin, `{"name":"build-07"}`)
	w.mustJSON(t, code, 201, body, &nw)
	if !strings.HasPrefix(nw.Token, "ndt_") || strings.Contains(nw.Command, nw.Token) || nw.Status != "never_reported" {
		t.Fatalf("enroll: %s", body)
	}
	if code, _ := w.do(t, "POST", "/api/v1/orgs/{org}/fleets/ci/nodes", w.admin, `{"name":"build-07"}`); code != 409 {
		t.Fatalf("duplicate: %d", code)
	}
	for _, bad := range []string{`{"name":"admin"}`, `{"name":"-x"}`, `{"name":"a b"}`, `{"name":"x","expires_in_seconds":5}`} {
		if code, _ := w.do(t, "POST", "/api/v1/orgs/{org}/fleets/ci/nodes", w.admin, bad); code != 422 {
			t.Errorf("%s: %d", bad, code)
		}
	}
	// Enroller keys: expiry required (max 7 days), only in their fleet.
	if code, _ := w.do(t, "POST", "/api/v1/orgs/{org}/fleets/ci/nodes", w.enroller, `{"name":"ci-1"}`); code != 422 {
		t.Fatalf("enroller without expiry: %d", code)
	}
	if code, _ := w.do(t, "POST", "/api/v1/orgs/{org}/fleets/ci/nodes", w.enroller, `{"name":"ci-1","expires_in_seconds":700000}`); code != 422 {
		t.Fatalf("enroller long expiry: %d", code)
	}
	if code, _ := w.do(t, "POST", "/api/v1/orgs/{org}/fleets/ci/nodes", w.enroller, `{"name":"ci-1","expires_in_seconds":3600}`); code != 201 {
		t.Fatalf("enroller: %d", code)
	}
	if code, _ := w.do(t, "POST", "/api/v1/orgs/{org}/fleets/web/nodes", w.enroller, `{"name":"ci-2","expires_in_seconds":3600}`); code != 404 {
		t.Fatalf("enroller outside fleet: %d", code)
	}
	// The token works on ingest.
	if code, _ := call(t, w.ingest.URL, "GET", "/v1/policy", nw.Token, ""); code != 200 {
		t.Fatalf("new token on ingest: %d", code)
	}
	if code, _ := call(t, w.ingest.URL, "POST", "/v1/report", nw.Token, `{"mode":"observe","totals":{"tow":{"count":2,"bytes":10}},"items":null}`); code != 204 {
		t.Fatal("report")
	}
	var node struct {
		Status string
		Towing bool
	}
	code, body = w.do(t, "GET", "/api/v1/orgs/{org}/fleets/ci/nodes/build-07", w.viewer, "")
	w.mustJSON(t, code, 200, body, &node)
	if node.Status != "active" || !strings.Contains(body, `"reported_mode":"observe"`) || node.Towing {
		t.Fatalf("node: %s", body)
	}
	// Policy tow + node observing: shown as both, never "towing".
	w.do(t, "PUT", "/api/v1/orgs/{org}/fleets/ci/policy", w.admin, `{"mode":"tow"}`)
	_, body = w.do(t, "GET", "/api/v1/orgs/{org}/fleets/ci/nodes/build-07", w.viewer, "")
	if !strings.Contains(body, `"policy_mode":"tow"`) || !strings.Contains(body, `"towing":false`) {
		t.Fatalf("policy vs reported: %s", body)
	}
	code, body = w.do(t, "GET", "/api/v1/orgs/{org}/fleets/ci/nodes/build-07/report", w.viewer, "")
	if code != 200 || !strings.Contains(body, `"node":"build-07"`) {
		t.Fatalf("report: %d %s", code, body)
	}
	// Rotate with grace: both tokens work; without: only the new one.
	var rot struct{ Token string }
	code, body = w.do(t, "POST", "/api/v1/orgs/{org}/fleets/ci/nodes/build-07/rotate", w.admin, `{"grace_seconds":600}`)
	w.mustJSON(t, code, 200, body, &rot)
	for _, tok := range []string{nw.Token, rot.Token} {
		if code, _ := call(t, w.ingest.URL, "GET", "/v1/policy", tok, ""); code != 200 {
			t.Fatalf("token during grace: %d", code)
		}
	}
	var rot2 struct{ Token string }
	code, body = w.do(t, "POST", "/api/v1/orgs/{org}/fleets/ci/nodes/build-07/rotate", w.admin, "")
	w.mustJSON(t, code, 200, body, &rot2)
	for _, tok := range []string{nw.Token, rot.Token} {
		if code, _ := call(t, w.ingest.URL, "GET", "/v1/policy", tok, ""); code != 401 {
			t.Fatalf("old token after rotate without grace: %d", code)
		}
	}
	if code, _ := w.do(t, "POST", "/api/v1/orgs/{org}/fleets/ci/nodes/build-07/revoke", w.admin, ""); code != 204 {
		t.Fatal("revoke")
	}
	if code, _ := call(t, w.ingest.URL, "GET", "/v1/policy", rot2.Token, ""); code != 401 {
		t.Fatal("revoked token works")
	}
	_, body = w.do(t, "GET", "/api/v1/orgs/{org}/fleets/ci/nodes?status=revoked", w.viewer, "")
	if !strings.Contains(body, "build-07") {
		t.Fatalf("revoked filter: %s", body)
	}
	if code, _ := w.do(t, "DELETE", "/api/v1/orgs/{org}/fleets/ci/nodes/build-07", w.admin, ""); code != 204 {
		t.Fatal("delete")
	}
	if code, _ := w.do(t, "GET", "/api/v1/orgs/{org}/fleets/ci/nodes/build-07", w.admin, ""); code != 404 {
		t.Fatal("deleted node visible")
	}
	// The name can be enrolled again; the old tokens stay dead.
	if code, body := w.do(t, "POST", "/api/v1/orgs/{org}/fleets/ci/nodes", w.admin, `{"name":"build-07"}`); code != 201 {
		t.Fatalf("re-enroll: %d %s", code, body)
	}
	if code, _ := call(t, w.ingest.URL, "GET", "/v1/policy", rot2.Token, ""); code != 401 {
		t.Fatal("old token works for the re-enrolled node")
	}
	// Every change is in the audit log, with a verifying chain.
	var al struct{ Items []audit.WireEvent }
	code, body = w.do(t, "GET", "/api/v1/orgs/{org}/audit?limit=200", w.audit, "")
	w.mustJSON(t, code, 200, body, &al)
	seen := map[string]bool{}
	for _, e := range al.Items {
		seen[e.Action] = true
	}
	for _, a := range []string{"node.enroll", "node.rotate", "node.revoke", "node.delete", "policy.update"} {
		if !seen[a] {
			t.Errorf("%s not audited", a)
		}
	}
	if strings.Contains(body, "ndt_") {
		t.Fatal("a token is in the audit log")
	}
	code, body = w.do(t, "GET", "/api/v1/orgs/{org}/audit/verify", w.audit, "")
	if code != 200 || !strings.Contains(body, `"ok":true`) {
		t.Fatalf("verify: %s", body)
	}
	code, body = w.do(t, "GET", "/api/v1/orgs/{org}/audit?format=csv", w.audit, "")
	if code != 200 || !strings.HasPrefix(body, "seq,id,time") || !strings.Contains(body, "node.enroll") {
		t.Fatalf("csv: %d %s", code, body)
	}
}

func TestPlanLimits(t *testing.T) {
	w := newWorld(t)
	w.db.InTenant(tenant.WithOrg(context.Background(), w.orgA), func(ctx context.Context, tx store.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE orgs SET plan = 'free' WHERE id = $1`, string(w.orgA))
		return err
	})
	for i := 0; i < api.FreeNodeLimit; i++ {
		if code, body := w.do(t, "POST", "/api/v1/orgs/{org}/fleets/ci/nodes", w.admin, `{"name":"n`+string(rune('a'+i))+`"}`); code != 201 {
			t.Fatalf("node %d: %d %s", i, code, body)
		}
	}
	if code, body := w.do(t, "POST", "/api/v1/orgs/{org}/fleets/ci/nodes", w.admin, `{"name":"n11"}`); code != 402 || !strings.Contains(body, "plan_limit") {
		t.Fatalf("11th node: %d %s", code, body)
	}
	if code, _ := w.do(t, "POST", "/api/v1/orgs/{org}/fleets", w.admin, `{"slug":"third","name":"t"}`); code != 402 {
		t.Fatalf("free fleet limit: %d", code)
	}
}

func TestPolicyAndOrg(t *testing.T) {
	w := newWorld(t)
	var fp struct {
		Override  map[string]any
		Effective map[string]any
	}
	code, body := w.do(t, "PUT", "/api/v1/orgs/{org}/fleets/ci/policy", w.admin, `{"mode":"tow","lot_days":14,"worktree_idle_hours":null}`)
	w.mustJSON(t, code, 200, body, &fp)
	if fp.Effective["mode"] != "tow" || fp.Effective["lot_days"] != float64(14) || fp.Override["worktree_idle_hours"] != nil || len(fp.Effective) != 6 {
		t.Fatalf("%s", body)
	}
	for _, bad := range []string{`{"mode":"delete"}`, `{"lot_days":0}`, `{"temp_idle_hours":99999999}`} {
		if code, _ := w.do(t, "PUT", "/api/v1/orgs/{org}/fleets/ci/policy", w.admin, bad); code != 422 {
			t.Errorf("%s: %d", bad, code)
		}
	}
	if code, _ := w.do(t, "PUT", "/api/v1/orgs/{org}/fleets/ci/policy", w.admin, `{"roots":["/"]}`); code != 400 {
		t.Fatal("unknown policy field accepted")
	}
	// Org default: all six required; ints clamped.
	if code, _ := w.do(t, "PUT", "/api/v1/orgs/{org}/policy", w.admin, `{"mode":"observe"}`); code != 422 {
		t.Fatal("partial org policy")
	}
	code, body = w.do(t, "PUT", "/api/v1/orgs/{org}/policy", w.admin, `{"mode":"observe","worktree_idle_hours":0,"temp_idle_hours":24,"branch_idle_hours":168,"junk_idle_hours":72,"lot_days":99999}`)
	if code != 200 || !strings.Contains(body, `"worktree_idle_hours":1`) || !strings.Contains(body, `"lot_days":3650`) {
		t.Fatalf("clamp: %d %s", code, body)
	}
	// Kill switch.
	code, body = w.do(t, "PATCH", "/api/v1/orgs/{org}", w.admin, `{"force_observe":true}`)
	if code != 200 || !strings.Contains(body, `"force_observe":true`) {
		t.Fatalf("kill switch: %s", body)
	}
	_, body = w.do(t, "GET", "/api/v1/orgs/{org}/fleets/ci/policy", w.viewer, "")
	if !strings.Contains(body, `"effective":{"mode":"observe"`) {
		t.Fatalf("kill switch not applied: %s", body)
	}
	if code, _ := w.do(t, "PATCH", "/api/v1/orgs/{org}", w.admin, `{"audit_retention_days":400}`); code != 403 {
		t.Fatal("admin changed retention (owner only)")
	}
	if code, _ := w.do(t, "PATCH", "/api/v1/orgs/{org}", "user:owner", `{"audit_retention_days":400}`); code != 200 {
		t.Fatal("owner cannot change retention")
	}
	if code, _ := w.do(t, "PATCH", "/api/v1/orgs/{org}", w.admin, `{"sso_enforced":true}`); code != 400 {
		t.Fatal("sso_enforced accepted on PATCH org (belongs to PUT .../sso)")
	}
	if code, _ := w.do(t, "DELETE", "/api/v1/orgs/{org}/fleets/ci/policy", w.admin, ""); code != 204 {
		t.Fatal("delete override")
	}
	var al struct{ Items []audit.WireEvent }
	_, body = w.do(t, "GET", "/api/v1/orgs/{org}/audit?action=org.kill_switch", w.audit, "")
	json.Unmarshal([]byte(body), &al)
	if len(al.Items) != 1 {
		t.Fatalf("kill switch audit: %s", body)
	}
}

func TestFleetsCRUD(t *testing.T) {
	w := newWorld(t)
	var f struct{ Slug string }
	code, body := w.do(t, "POST", "/api/v1/orgs/{org}/fleets", w.admin, `{"slug":"factory-a","name":"Factory A"}`)
	w.mustJSON(t, code, 201, body, &f)
	if code, _ := w.do(t, "POST", "/api/v1/orgs/{org}/fleets", w.admin, `{"slug":"factory-a","name":"x"}`); code != 409 {
		t.Fatal("duplicate fleet")
	}
	if code, _ := w.do(t, "POST", "/api/v1/orgs/{org}/fleets", w.admin, `{"slug":"Bad Slug","name":"x"}`); code != 422 {
		t.Fatal("bad slug")
	}
	if code, _ := w.do(t, "POST", "/api/v1/orgs/{org}/fleets", w.admin, `{"slug":"x2","name":"x"`); code != 400 {
		t.Fatal("bad json")
	}
	if code, _ := w.do(t, "PATCH", "/api/v1/orgs/{org}/fleets/factory-a", w.admin, `{"name":"Factory B"}`); code != 200 {
		t.Fatal("rename")
	}
	// Pagination.
	var pg struct {
		Items      []struct{ Slug string }
		NextCursor string `json:"next_cursor"`
	}
	code, body = w.do(t, "GET", "/api/v1/orgs/{org}/fleets?limit=2", w.viewer, "")
	w.mustJSON(t, code, 200, body, &pg)
	if len(pg.Items) != 2 || pg.NextCursor == "" {
		t.Fatalf("page 1: %s", body)
	}
	cur := pg.NextCursor
	pg.NextCursor = ""
	code, body = w.do(t, "GET", "/api/v1/orgs/{org}/fleets?limit=2&cursor="+cur, w.viewer, "")
	w.mustJSON(t, code, 200, body, &pg)
	if len(pg.Items) != 1 || pg.NextCursor != "" {
		t.Fatalf("page 2: %s", body)
	}
	_, tok := pgtest.Node(t, w.db, w.orgA, tenant.FleetID(mustFleetID(t, w, "factory-a")), "f1")
	if code, _ := w.do(t, "DELETE", "/api/v1/orgs/{org}/fleets/factory-a", w.admin, ""); code != 204 {
		t.Fatal("delete fleet")
	}
	if code, _ := call(t, w.ingest.URL, "GET", "/v1/policy", tok, ""); code != 401 {
		t.Fatal("token of a deleted fleet works")
	}
	if code, _ := w.do(t, "GET", "/api/v1/orgs/{org}/fleets/factory-a", w.admin, ""); code != 404 {
		t.Fatal("deleted fleet visible")
	}
	if code, _ := w.do(t, "POST", "/api/v1/orgs/{org}/fleets", w.admin, `{"slug":"factory-a","name":"again"}`); code != 201 {
		t.Fatal("re-create a deleted fleet's slug")
	}
}

func mustFleetID(t *testing.T, w *world, slug string) string {
	var f struct{ ID string }
	code, body := w.do(t, "GET", "/api/v1/orgs/{org}/fleets/"+slug, w.admin, "")
	w.mustJSON(t, code, 200, body, &f)
	return f.ID
}

func TestReviewAndMetrics(t *testing.T) {
	w := newWorld(t)
	_, tok := pgtest.Node(t, w.db, w.orgA, w.ciA, "n1")
	_, tokWeb := pgtest.Node(t, w.db, w.orgA, w.webA, "w1")
	now := time.Now().UTC()
	rep := `{"mode":"tow","totals":{"tow":{"count":1,"bytes":3},"lot":{"count":1,"bytes":50}},"items":[
		{"kind":"worktree","path":"/a/wt1","agent":"claude-code","bytes":100,"verdict":"review","reason":"dirty"},
		{"kind":"branch","path":"agent/x","bytes":0,"verdict":"review","reason":"unmerged"}],
		"actions":[{"time":"` + now.Format(time.RFC3339) + `","action":"crush","id":"L1","kind":"junk","path":"/a/x.bak","bytes":50},
		           {"time":"` + now.Format(time.RFC3339) + `","action":"tow","id":"L2","kind":"junk","path":"/a/y.bak","bytes":7}]}`
	if code, _ := call(t, w.ingest.URL, "POST", "/v1/report", tok, rep); code != 204 {
		t.Fatal("report")
	}
	if code, _ := call(t, w.ingest.URL, "POST", "/v1/report", tokWeb, `{"mode":"observe","totals":{},"items":[{"kind":"temp","path":"/t","bytes":9,"verdict":"review","reason":"r"}]}`); code != 204 {
		t.Fatal("report web")
	}
	var ri struct {
		Items   []struct{ Node, Agent string }
		Total   struct{ Count, Bytes int64 }
		ByAgent map[string]struct{ Count int64 } `json:"by_agent"`
	}
	code, body := w.do(t, "GET", "/api/v1/orgs/{org}/review-items", w.viewer, "")
	w.mustJSON(t, code, 200, body, &ri)
	if ri.Total.Count != 3 || ri.ByAgent["claude-code"].Count != 1 || ri.ByAgent["unknown"].Count != 2 || ri.Items[0].Agent != "claude-code" {
		t.Fatalf("review: %s", body)
	}
	_, body = w.do(t, "GET", "/api/v1/orgs/{org}/review-items?agent=unknown&fleet=ci", w.viewer, "")
	json.Unmarshal([]byte(body), &ri)
	if ri.Total.Count != 1 {
		t.Fatalf("filtered review: %s", body)
	}
	// The ci member sees only ci's backlog.
	_, body = w.do(t, "GET", "/api/v1/orgs/{org}/review-items", "user:ci-member", "")
	json.Unmarshal([]byte(body), &ri)
	if ri.Total.Count != 2 {
		t.Fatalf("member review: %s", body)
	}
	day := now.Format("2006-01-02")
	var m struct {
		Summary metrics.Summary
		Series  []metrics.Point
	}
	code, body = w.do(t, "GET", "/api/v1/orgs/{org}/metrics?from="+day+"&to="+day, w.viewer, "")
	w.mustJSON(t, code, 200, body, &m)
	if m.Summary.ReclaimedBytes != 50 || m.Summary.Towed.Count != 1 || m.Summary.ImpoundedBytes != 50 || m.Summary.ActiveNodes != 2 ||
		m.Summary.TowingNodes != 1 || m.Summary.Review.Count != 3 || len(m.Series) != 1 {
		t.Fatalf("metrics: %s", body)
	}
	_, body = w.do(t, "GET", "/api/v1/orgs/{org}/metrics?from="+day+"&to="+day+"&group_by=agent", w.viewer, "")
	if !strings.Contains(body, `"key":"claude-code"`) {
		t.Fatalf("by agent: %s", body)
	}
	if code, _ := w.do(t, "GET", "/api/v1/orgs/{org}/metrics?from=x&to="+day, w.viewer, ""); code != 422 {
		t.Fatal("bad date")
	}
	code, body = w.do(t, "GET", "/api/v1/orgs/{org}/metrics?from="+day+"&to="+day, "user:ci-member", "")
	w.mustJSON(t, code, 200, body, &m)
	if m.Summary.ActiveNodes != 1 {
		t.Fatalf("member metrics: %s", body)
	}
}

func TestSinksAndBilling(t *testing.T) {
	w := newWorld(t)
	var s struct {
		ID       string
		Verified bool
	}
	code, body := w.do(t, "POST", "/api/v1/orgs/{org}/audit-sinks", w.admin, `{"kind":"gcs","config":{"bucket":"bkt-1","prefix":"nd/"}}`)
	w.mustJSON(t, code, 201, body, &s)
	if !strings.Contains(body, `"verify_token":"nd-verify-`) || s.Verified {
		t.Fatalf("gcs sink: %s", body)
	}
	code, body = w.do(t, "POST", "/api/v1/orgs/{org}/audit-sinks", w.admin, `{"kind":"webhook","config":{"url":"https://siem.example.test/x"},"secret":"0123456789abcdef-secret"}`)
	if code != 201 || strings.Contains(body, "0123456789abcdef-secret") {
		t.Fatalf("webhook sink: %d %s", code, body)
	}
	if code, _ := w.do(t, "POST", "/api/v1/orgs/{org}/audit-sinks", w.admin, `{"kind":"webhook","config":{"url":"https://x.example.test"}}`); code != 422 {
		t.Fatal("webhook without secret")
	}
	if code, _ := w.do(t, "POST", "/api/v1/orgs/{org}/audit-sinks", w.admin, `{"kind":"s3","config":{"bucket":"b","role_arn":"x"}}`); code != 422 {
		t.Fatal("bad s3")
	}
	code, body = w.do(t, "GET", "/api/v1/orgs/{org}/audit-sinks", w.audit, "")
	if code != 200 || strings.Count(body, `"id"`) != 2 || strings.Contains(body, "secret") {
		t.Fatalf("list sinks: %s", body)
	}
	if code, _ := call(t, w.srv.URL, "DELETE", "/api/v1/orgs/"+w.slugB+"/audit-sinks/"+s.ID, w.adminB, ""); code != 404 {
		t.Fatal("org B deleted org A's sink")
	}
	if code, _ := w.do(t, "DELETE", "/api/v1/orgs/{org}/audit-sinks/"+s.ID, w.admin, ""); code != 204 {
		t.Fatal("delete sink")
	}
	code, body = w.do(t, "GET", "/api/v1/orgs/{org}/billing", "user:owner", "")
	if code != 200 || !strings.Contains(body, `"plan":"team"`) || !strings.Contains(body, `"provider":"none"`) {
		t.Fatalf("billing: %d %s", code, body)
	}
	code, body = w.do(t, "POST", "/api/v1/orgs/{org}/billing/portal", "user:owner", "")
	if code != 200 || !strings.Contains(body, "portal") {
		t.Fatalf("portal: %d %s", code, body)
	}
	// Webhooks go to the configured provider only, which checks the signature.
	if code, _ := call(t, w.srv.URL, "POST", "/webhooks/stripe", "", `{}`); code != 404 {
		t.Fatal("stripe webhook routed to the fake provider")
	}
	if code, _ := call(t, w.srv.URL, "POST", "/marketplace/aws", "", `{}`); code != 501 {
		t.Fatal("marketplace stub")
	}
}

func TestRequestID(t *testing.T) {
	w := newWorld(t)
	req, _ := http.NewRequest("GET", w.srv.URL+"/api/v1/orgs/"+w.slugA, nil)
	req.Header.Set("X-Request-Id", "bad id with spaces")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if id := res.Header.Get("X-Request-Id"); id == "" || strings.Contains(id, " ") {
		t.Fatalf("request id %q", id)
	}
}
