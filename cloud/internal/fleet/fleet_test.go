// SPDX-License-Identifier: Apache-2.0

package fleet_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/audit"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/fleet"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity/rbac"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/ratelimit"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/store"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/store/pgtest"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tenant"
)

var env *pgtest.Env

func TestMain(m *testing.M) { pgtest.Main(m, &env) }

// recorder keeps every response body the ingest host sent.
type recorder struct {
	mu     sync.Mutex
	bodies []string
}

type recW struct {
	http.ResponseWriter
	buf bytes.Buffer
}

func (w *recW) Write(b []byte) (int, error) { w.buf.Write(b); return w.ResponseWriter.Write(b) }

func (rc *recorder) wrap(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rw := &recW{ResponseWriter: w}
		h.ServeHTTP(rw, r)
		rc.mu.Lock()
		rc.bodies = append(rc.bodies, r.Method+" "+r.URL.Path+" "+rw.buf.String())
		rc.mu.Unlock()
	})
}

type world struct {
	db      *store.PG
	st      *fleet.PGStore
	srv     *httptest.Server
	rec     *recorder
	orgA    tenant.OrgID
	orgB    tenant.OrgID
	fleetA  tenant.FleetID
	fleetB  tenant.FleetID
	nodeA   tenant.NodeID
	tokA    string
	tokB    string
	adminA  string // fleet-scoped admin key, org A
	viewerB string // fleet-scoped viewer key, org B
}

var slugN int

func uniq(s string) string {
	slugN++
	return s + "-" + strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "") + "-" + string(rune('a'+slugN%26))
}

func newWorld(t *testing.T, limit bool) *world {
	t.Helper()
	pgtest.Need(t, env)
	w := &world{db: env.Open(t), rec: &recorder{}}
	w.st = &fleet.PGStore{DB: w.db, Audit: &audit.PG{DB: w.db}, PathKey: fleet.OrgPathKey([]byte("test-cell-secret"))}
	w.orgA = pgtest.Org(t, w.db, uniq("orga"), "free")
	w.orgB = pgtest.Org(t, w.db, uniq("orgb"), "team")
	w.fleetA = pgtest.Fleet(t, w.db, w.orgA, "ci")
	w.fleetB = pgtest.Fleet(t, w.db, w.orgB, "ci")
	w.nodeA, w.tokA = pgtest.Node(t, w.db, w.orgA, w.fleetA, "build-07")
	_, w.tokB = pgtest.Node(t, w.db, w.orgB, w.fleetB, "build-07")
	w.adminA = pgtest.APIKey(t, w.db, w.orgA, w.fleetA, rbac.Admin, time.Now().Add(time.Hour))
	w.viewerB = pgtest.APIKey(t, w.db, w.orgB, w.fleetB, rbac.Viewer, time.Now().Add(time.Hour))
	h := &fleet.Handler{Store: w.st, Admin: w.st, Keys: pgtest.KeyAuth{DB: w.db}}
	if limit {
		h.NodeLimit, h.KeyLimit = ratelimit.NodeReports(), ratelimit.APIKeys()
	}
	mux := http.NewServeMux()
	h.Routes(mux)
	w.srv = httptest.NewServer(w.rec.wrap(mux))
	t.Cleanup(w.srv.Close)
	return w
}

func (w *world) do(t *testing.T, method, path, tok, ctype, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, w.srv.URL+path, strings.NewReader(body))
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func (w *world) count(t *testing.T, org tenant.OrgID, sql string, args ...any) int {
	t.Helper()
	var n int
	err := w.db.InTenant(tenant.WithOrg(context.Background(), org), func(ctx context.Context, tx store.Tx) error {
		return tx.QueryRow(ctx, sql, append([]any{string(org)}, args...)...).Scan(&n)
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// buildOSS builds the unmodified OSS binary from cmd/niceday.
func buildOSS(t *testing.T) string {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(file), "..", "..", "..") // repo root
	if _, err := os.Stat(filepath.Join(root, "cmd", "niceday", "node.go")); err != nil {
		t.Skip("OSS source not found")
	}
	bin := filepath.Join(t.TempDir(), "niceday")
	cmd := exec.Command("go", "build", "-o", bin, "./cmd/niceday")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOFLAGS=", "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build OSS: %v\n%s", err, out)
	}
	return bin
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.test",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.test")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

type ossFixture struct {
	root, src, repo, junk, review, cfg string
}

// newOSSFixture makes a repo with an old untracked scratch file (tow) and an
// old git worktree (review: a dirty worktree is never auto-towed).
func newOSSFixture(t *testing.T) ossFixture {
	t.Helper()
	root, _ := filepath.EvalSymlinks(t.TempDir())
	f := ossFixture{root: root, src: filepath.Join(root, "src"), repo: filepath.Join(root, "src", "app")}
	os.MkdirAll(f.repo, 0o755)
	os.MkdirAll(filepath.Join(root, "home"), 0o755)
	git(t, f.repo, "init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(f.repo, "README"), []byte("x"), 0o644)
	git(t, f.repo, "add", ".")
	git(t, f.repo, "commit", "-qm", "init")
	f.junk = filepath.Join(f.repo, "scratch.bak")
	os.WriteFile(f.junk, []byte("leftover"), 0o644)
	old := time.Now().Add(-1000 * time.Hour)
	filepath.Walk(root, func(p string, i os.FileInfo, err error) error {
		if err == nil {
			os.Chtimes(p, old, old)
		}
		return nil
	})
	cfg := map[string]any{"roots": []string{f.src}, "lot": filepath.Join(root, "lot"),
		"temp_globs": []string{}, "agent_homes": []string{}}
	b, _ := json.Marshal(cfg)
	f.cfg = filepath.Join(root, "config.json")
	os.WriteFile(f.cfg, b, 0o600)
	return f
}

func runNode(t *testing.T, bin, server, tok string, f ossFixture, extra ...string) (string, error) {
	t.Helper()
	args := append([]string{"node", "--once", "--server", server, "--name", "build-07", "--config", f.cfg}, extra...)
	args = append(args, f.src)
	cmd := exec.Command(bin, args...)
	cmd.Env = append(os.Environ(), "NICEDAY_TOKEN="+tok, "HOME="+filepath.Join(f.root, "home"))
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// TestOSSCompatibility is the acceptance test in docs/PLAN.md: the unmodified
// OSS node, a cloud-issued ndt_ token, real Postgres.
func TestOSSCompatibility(t *testing.T) {
	w := newWorld(t, false)
	bin := buildOSS(t)
	f := newOSSFixture(t)

	// 1. Observe (the org default): policy fetched, report stored, nothing towed.
	if out, err := runNode(t, bin, w.srv.URL, w.tokA, f, "--allow-tow"); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	if _, err := os.Stat(f.junk); err != nil {
		t.Fatal("towed while policy is observe")
	}
	if n := w.count(t, w.orgA, `SELECT count(*) FROM node_latest_reports WHERE org_id = $1 AND node_id = $2`, string(w.nodeA)); n != 1 {
		t.Fatalf("report not stored under org A: %d", n)
	}
	var mode string
	w.db.InTenant(tenant.WithOrg(context.Background(), w.orgA), func(ctx context.Context, tx store.Tx) error {
		return tx.QueryRow(ctx, `SELECT last_mode FROM nodes WHERE org_id = $1 AND id = $2`, string(w.orgA), string(w.nodeA)).Scan(&mode)
	})
	if mode != "observe" {
		t.Fatalf("last_mode %q", mode)
	}

	// 2. The off switch's opposite through the OSS-compatible PUT with a
	// fleet-scoped admin key; then the node tows.
	if code, body := w.do(t, "PUT", "/v1/policy", w.adminA, "application/json", `{"mode":"tow"}`); code != 200 || !strings.Contains(body, `"mode":"tow"`) {
		t.Fatalf("put policy: %d %s", code, body)
	}
	// Without --allow-tow the node only observes, and the cloud records that.
	if out, err := runNode(t, bin, w.srv.URL, w.tokA, f); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	if _, err := os.Stat(f.junk); err != nil {
		t.Fatal("towed without --allow-tow")
	}
	if out, err := runNode(t, bin, w.srv.URL, w.tokA, f, "--allow-tow"); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	if _, err := os.Stat(f.junk); err == nil {
		t.Fatal("junk not towed with policy tow and --allow-tow")
	}
	if n := w.count(t, w.orgA, `SELECT count(*) FROM node_actions WHERE org_id = $1 AND action = 'tow' AND path = $2`, f.junk); n != 1 {
		t.Fatalf("tow not in node_actions: %d", n)
	}
	if n := w.count(t, w.orgA, `SELECT count(*) FROM audit_events WHERE org_id = $1 AND action = 'node.tow' AND actor_type = 'node'`); n != 1 {
		t.Fatalf("tow not in audit: %d", n)
	}
	if n := w.count(t, w.orgA, `SELECT count(*) FROM audit_events WHERE org_id = $1 AND action = 'policy.update' AND actor_type = 'api_key'`); n != 1 {
		t.Fatalf("policy change not audited: %d", n)
	}
	if n := w.count(t, w.orgA, `SELECT count(*) FROM node_activity WHERE org_id = $1`); n != 1 {
		t.Fatalf("activity rows %d", n)
	}
	// Org B sees none of it.
	for _, tbl := range []string{"node_actions", "node_latest_reports", "audit_events", "node_activity", "report_summaries"} {
		if n := w.count(t, w.orgB, `SELECT count(*) FROM `+tbl+` WHERE org_id = $1 OR true`); n != 0 {
			t.Fatalf("org B sees %d rows of %s", n, tbl)
		}
	}
	// The audit chain verifies.
	res, err := (&audit.PG{DB: w.db}).Verify(tenant.WithOrg(context.Background(), w.orgA), 0, 0)
	if err != nil || !res.OK || res.To < 2 {
		t.Fatalf("verify: %+v %v", res, err)
	}

	// 3. Revoked, expired and other-org tokens.
	w.db.InTenant(tenant.WithOrg(context.Background(), w.orgA), func(ctx context.Context, tx store.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE node_tokens SET revoked_at = now() WHERE org_id = $1`, string(w.orgA))
		return err
	})
	if out, err := runNode(t, bin, w.srv.URL, w.tokA, f); err == nil {
		t.Fatalf("revoked token accepted\n%s", out)
	}
	if code, _ := w.do(t, "GET", "/v1/policy", w.tokA, "", ""); code != 401 {
		t.Fatalf("revoked: %d", code)
	}

	// 4. Nothing the ingest host ever sent contains a path or a pattern.
	w.rec.mu.Lock()
	defer w.rec.mu.Unlock()
	if len(w.rec.bodies) < 5 {
		t.Fatalf("only %d responses recorded", len(w.rec.bodies))
	}
	for _, b := range w.rec.bodies {
		for _, bad := range []string{f.root, "/", "*", "root", "glob", "pattern", "regenerable", "agent_home"} {
			body := b[strings.Index(b, " ")+1:]
			body = body[strings.Index(body, " ")+1:]
			if strings.Contains(body, bad) {
				t.Errorf("response contains %q: %s", bad, b)
			}
		}
		if strings.HasPrefix(b, "GET /v1/policy {\"mode") {
			var m map[string]any
			body := strings.TrimPrefix(b, "GET /v1/policy ")
			if err := json.Unmarshal([]byte(body), &m); err == nil && len(m) != 6 {
				t.Errorf("policy has %d keys: %s", len(m), body)
			}
		}
	}
}

func TestReportDedupeAndRules(t *testing.T) {
	w := newWorld(t, false)
	at := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339Nano)
	rep := `{"node":"build-07","mode":"tow","totals":{"tow":{"count":1,"bytes":5},"lot":{"count":1,"bytes":9}},"items":[
		{"kind":"worktree","path":"/home/dev/wt/a","repo":"/home/dev/app","agent":"claude-code","bytes":5,"verdict":"review","reason":"dirty"},
		{"kind":"future-kind","path":"/x","bytes":1,"verdict":"tow","reason":"new"}],
		"actions":[{"time":"` + at + `","action":"tow","id":"L1","kind":"junk","path":"/home/dev/app/a.bak","bytes":9}]}`
	// No Content-Type, as the OSS node sends it; twice (a resend).
	for i := 0; i < 2; i++ {
		if code, body := w.do(t, "POST", "/v1/report", w.tokA, "", rep); code != 204 {
			t.Fatalf("report %d: %d %s", i, code, body)
		}
	}
	if n := w.count(t, w.orgA, `SELECT count(*) FROM node_actions WHERE org_id = $1`); n != 1 {
		t.Fatalf("duplicate actions stored: %d", n)
	}
	if n := w.count(t, w.orgA, `SELECT count(*) FROM audit_events WHERE org_id = $1 AND action = 'node.tow'`); n != 1 {
		t.Fatalf("duplicate audit rows: %d", n)
	}
	if n := w.count(t, w.orgA, `SELECT count(*) FROM review_items WHERE org_id = $1 AND agent = 'claude-code'`); n != 1 {
		t.Fatalf("review items %d", n)
	}
	// items null; the review backlog empties.
	if code, _ := w.do(t, "POST", "/v1/report", w.tokA, "", `{"node":"","mode":"observe","totals":{},"items":null}`); code != 204 {
		t.Fatalf("items null: %d", code)
	}
	if n := w.count(t, w.orgA, `SELECT count(*) FROM review_items WHERE org_id = $1`); n != 0 {
		t.Fatalf("review items not replaced: %d", n)
	}
	cases := []struct {
		name, tok, body string
		code            int
	}{
		{"other node in body", w.tokA, `{"node":"build-08","mode":"observe","totals":{},"items":null}`, 403},
		{"bad action", w.tokA, `{"mode":"observe","totals":{},"items":null,"actions":[{"time":"` + at + `","action":"policy","id":"x"}]}`, 400},
		{"bad json", w.tokA, `{`, 400},
		{"too large", w.tokA, `{"node":"` + strings.Repeat("a", fleet.MaxReportBytes) + `"}`, 413},
		{"api key", w.adminA, `{}`, 403},
		{"no token", "", `{}`, 401},
		{"admin-style token", "test-token-0123456789", `{}`, 401},
		{"malformed ndt", "ndt_zz", `{}`, 401},
		{"wrong secret", w.tokA[:len(w.tokA)-2] + "xx", `{}`, 401},
	}
	for _, c := range cases {
		if code, body := w.do(t, "POST", "/v1/report", c.tok, "", c.body); code != c.code {
			t.Errorf("%s: %d %s", c.name, code, body)
		}
	}
	// Org B's token reporting "build-07" lands in org B only.
	if code, _ := w.do(t, "POST", "/v1/report", w.tokB, "", `{"node":"build-07","mode":"observe","totals":{},"items":null}`); code != 204 {
		t.Fatal("org B report")
	}
	if n := w.count(t, w.orgA, `SELECT count(*) FROM node_latest_reports WHERE org_id = $1`); n != 1 {
		t.Fatalf("org A latest reports %d", n)
	}
}

func TestTokenLifecycle(t *testing.T) {
	w := newWorld(t, false)
	set := func(sql string) {
		w.db.InTenant(tenant.WithOrg(context.Background(), w.orgA), func(ctx context.Context, tx store.Tx) error {
			_, err := tx.Exec(ctx, sql, string(w.orgA))
			return err
		})
	}
	get := func() int { c, _ := w.do(t, "GET", "/v1/policy", w.tokA, "", ""); return c }
	if get() != 200 {
		t.Fatal("fresh token")
	}
	set(`UPDATE node_tokens SET valid_until = now() + interval '1 hour' WHERE org_id = $1`)
	if get() != 200 {
		t.Fatal("token in rotation grace refused")
	}
	set(`UPDATE node_tokens SET valid_until = now() - interval '1 second' WHERE org_id = $1`)
	if get() != 401 {
		t.Fatal("token past rotation grace accepted")
	}
	set(`UPDATE node_tokens SET valid_until = NULL, expires_at = now() - interval '1 second' WHERE org_id = $1`)
	if get() != 401 {
		t.Fatal("expired token accepted")
	}
	set(`UPDATE node_tokens SET expires_at = NULL WHERE org_id = $1`)
	if get() != 200 {
		t.Fatal("restored token")
	}
	set(`UPDATE nodes SET deleted_at = now() WHERE org_id = $1`)
	if get() != 401 {
		t.Fatal("deleted node's token accepted")
	}
}

func TestPolicyRoutes(t *testing.T) {
	w := newWorld(t, false)
	code, body := w.do(t, "GET", "/v1/policy", w.tokA, "", "")
	var m map[string]any
	json.Unmarshal([]byte(body), &m)
	if code != 200 || len(m) != 6 || m["mode"] != "observe" {
		t.Fatalf("%d %s", code, body)
	}
	orgWide := pgtest.APIKey(t, w.db, w.orgA, "", rbac.Admin, time.Now().Add(time.Hour))
	viewerA := pgtest.APIKey(t, w.db, w.orgA, w.fleetA, rbac.Viewer, time.Now().Add(time.Hour))
	enrollerA := pgtest.APIKey(t, w.db, w.orgA, w.fleetA, rbac.Enroller, time.Now().Add(time.Hour))
	expired := pgtest.APIKey(t, w.db, w.orgA, w.fleetA, rbac.Admin, time.Now().Add(-time.Second))
	revoked := pgtest.APIKey(t, w.db, w.orgA, w.fleetA, rbac.Admin, time.Now().Add(time.Hour))
	pgtest.RevokeKey(t, w.db, w.orgA, revoked)
	cases := []struct {
		name, method, path, tok, ctype, body string
		code                                 int
	}{
		{"viewer key reads policy", "GET", "/v1/policy", viewerA, "", "", 200},
		{"org-wide key names no fleet", "GET", "/v1/policy", orgWide, "", "", 403},
		{"enroller cannot read", "GET", "/v1/policy", enrollerA, "", "", 403},
		{"node token cannot put", "PUT", "/v1/policy", w.tokA, "application/json", `{"mode":"tow"}`, 403},
		{"viewer cannot put", "PUT", "/v1/policy", viewerA, "application/json", `{"mode":"tow"}`, 403},
		{"org-wide admin cannot put", "PUT", "/v1/policy", orgWide, "application/json", `{"mode":"tow"}`, 403},
		{"expired key", "PUT", "/v1/policy", expired, "application/json", `{"mode":"tow"}`, 401},
		{"revoked key", "PUT", "/v1/policy", revoked, "application/json", `{"mode":"tow"}`, 401},
		{"no content type", "PUT", "/v1/policy", w.adminA, "", `{"mode":"tow"}`, 415},
		{"unknown field", "PUT", "/v1/policy", w.adminA, "application/json", `{"roots":["/"]}`, 400},
		{"off switch never fails", "PUT", "/v1/policy", w.adminA, "application/json", `{"mode":"off","lot_days":0}`, 200},
		{"node token lists nodes", "GET", "/v1/nodes", w.tokA, "", "", 403},
		{"no credential", "GET", "/v1/nodes", "", "", "", 401},
		{"scim token", "GET", "/v1/nodes", "nds_0123456789abcdef_xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx", "", "", 401},
	}
	for _, c := range cases {
		if code, body := w.do(t, c.method, c.path, c.tok, c.ctype, c.body); code != c.code {
			t.Errorf("%s: %d %s", c.name, code, body)
		}
	}
	_, body = w.do(t, "GET", "/v1/policy", w.tokA, "", "")
	if !strings.Contains(body, `"mode":"observe"`) || !strings.Contains(body, `"lot_days":1`) {
		t.Fatalf("off switch result: %s", body)
	}
	// Kill switch lowers tow to observe for nodes.
	w.do(t, "PUT", "/v1/policy", w.adminA, "application/json", `{"mode":"tow"}`)
	pgtest.Need(t, env)
	w.db.InTenant(tenant.WithOrg(context.Background(), w.orgA), func(ctx context.Context, tx store.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE orgs SET force_observe = true WHERE id = $1`, string(w.orgA))
		return err
	})
	if _, body := w.do(t, "GET", "/v1/policy", w.tokA, "", ""); !strings.Contains(body, `"mode":"observe"`) {
		t.Fatalf("kill switch ignored: %s", body)
	}
	// GET /v1/nodes: each key sees only its own fleet's nodes.
	w.do(t, "POST", "/v1/report", w.tokA, "", `{"mode":"observe","totals":{},"items":null}`)
	_, body = w.do(t, "GET", "/v1/nodes", viewerA, "", "")
	var reps []fleet.Report
	if err := json.Unmarshal([]byte(body), &reps); err != nil || len(reps) != 1 || reps[0].Node != "build-07" {
		t.Fatalf("nodes A: %s", body)
	}
	_, body = w.do(t, "GET", "/v1/nodes", w.viewerB, "", "")
	if strings.TrimSpace(body) != "[]" {
		t.Fatalf("org B key sees: %s", body)
	}
}

func TestPathModes(t *testing.T) {
	w := newWorld(t, false)
	rep := func(lot string) string {
		return `{"mode":"tow","totals":{},"items":[{"kind":"worktree","path":"/home/dev/acme-secret/wt","repo":"/home/dev/acme-secret","branch":"agent/x","bytes":5,"verdict":"review","reason":"cannot check /home/dev/acme-secret/wt"}],
		"actions":[{"time":"2026-01-02T03:04:05Z","action":"crush","id":"` + lot + `","kind":"junk","path":"/home/dev/acme-secret/a.bak","bytes":9}]}`
	}
	for i, mode := range []string{"hashed", "none"} {
		w.db.InTenant(tenant.WithOrg(context.Background(), w.orgA), func(ctx context.Context, tx store.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE orgs SET path_mode = $2 WHERE id = $1`, string(w.orgA), mode)
			return err
		})
		if code, b := w.do(t, "POST", "/v1/report", w.tokA, "", rep(mode)); code != 204 {
			t.Fatalf("%s: %d %s", mode, code, b)
		}
		needle := "/home/dev/acme-secret" // hashed keeps basenames only
		if mode == "none" {
			needle = "acme-secret"
		}
		for _, q := range []string{
			`SELECT count(*) FROM node_latest_reports WHERE org_id = $1 AND items::text LIKE '%' || $2 || '%'`,
			`SELECT count(*) FROM node_actions WHERE org_id = $1 AND (coalesce(path, '') || coalesce(repo, '')) LIKE '%' || $2 || '%'`,
			`SELECT count(*) FROM review_items WHERE org_id = $1 AND (coalesce(path, '') || coalesce(repo, '') || reason) LIKE '%' || $2 || '%'`,
			`SELECT count(*) FROM audit_events WHERE org_id = $1 AND data::text LIKE '%' || $2 || '%'`,
		} {
			if n := w.count(t, w.orgA, q, needle); n != 0 {
				t.Errorf("%s: full path stored: %s", mode, q)
			}
		}
		if n := w.count(t, w.orgA, `SELECT count(*) FROM node_actions WHERE org_id = $1 AND path_hmac IS NOT NULL`); n != 1 {
			t.Errorf("%s (%d): hashed actions %d", mode, i, n)
		}
	}
}

func TestRateLimit(t *testing.T) {
	w := newWorld(t, true)
	for i := 0; i < 5; i++ {
		if code, _ := w.do(t, "POST", "/v1/report", w.tokA, "", `{"mode":"observe","totals":{},"items":null}`); code != 204 {
			t.Fatalf("report %d: %d", i, code)
		}
	}
	req, _ := http.NewRequest("POST", w.srv.URL+"/v1/report", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+w.tokA)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 429 || res.Header.Get("Retry-After") == "" {
		t.Fatalf("6th report: %d", res.StatusCode)
	}
	// Another node is not affected.
	if code, _ := w.do(t, "POST", "/v1/report", w.tokB, "", `{"mode":"observe","totals":{},"items":null}`); code != 204 {
		t.Fatal("limit shared across nodes")
	}
}
