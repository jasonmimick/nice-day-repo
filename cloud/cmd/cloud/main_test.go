// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/billing"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/store"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/store/pgtest"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tenant"
)

var env *pgtest.Env

func TestMain(m *testing.M) { pgtest.Main(m, &env) }

func freeAddr(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

func TestRoles(t *testing.T) {
	pgtest.Need(t, env)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	localDirs(t)
	t.Setenv("NICEDAY_SECRET_OWNER", env.Owner.Reveal())
	t.Setenv("NICEDAY_SECRET_API", env.API.Reveal())
	t.Setenv("NICEDAY_SECRET_WORKER", env.Worker.Reveal())
	t.Setenv("NICEDAY_SECRET_RET", env.Retention.Reveal())
	t.Setenv("NICEDAY_SECRET_PATHKEY", "cell-path-secret")
	vars := map[string]string{"NICEDAY_DB_SECRET": "owner", "NICEDAY_API_DB_SECRET": "api",
		"NICEDAY_WORKER_DB_SECRET": "worker", "NICEDAY_RETENTION_DB_SECRET": "ret"}
	get := func(k string) string { return vars[k] }
	ctx := context.Background()
	if err := run(ctx, []string{"migrate", "up"}, get, log); err != nil {
		t.Fatal(err)
	}
	if err := run(ctx, []string{"migrate", "status"}, get, log); err != nil {
		t.Fatal(err)
	}
	// The owner login is refused for serving (it bypasses RLS).
	sctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := run(sctx, []string{"ingest"}, get, log); err == nil || !strings.Contains(err.Error(), "unsafe") {
		t.Fatalf("ingest as owner: %v", err)
	}
	// So is the retention login for api.
	vars["NICEDAY_DB_SECRET"] = "ret"
	if err := run(sctx, []string{"api"}, get, log); err == nil || !strings.Contains(err.Error(), "unsafe") {
		t.Fatalf("api as retention: %v", err)
	}
	if err := run(ctx, []string{"retention"}, get, log); err != nil {
		t.Fatalf("retention: %v", err)
	}
	// The worker login (niceday_worker) is refused for api and ingest (D-26).
	vars["NICEDAY_DB_SECRET"] = "worker"
	for _, role := range []string{"api", "ingest"} {
		if err := run(sctx, []string{role}, get, log); err == nil || !strings.Contains(err.Error(), "unsafe") {
			t.Fatalf("%s as worker: %v", role, err)
		}
	}
	// cloud all: api + ingest + worker.
	vars["NICEDAY_DB_SECRET"] = "api"
	vars["NICEDAY_PATH_KEY_SECRET"] = "pathkey"
	web := t.TempDir() // the console next to identity's routes (no ServeMux conflicts)
	os.WriteFile(filepath.Join(web, "index.html"), []byte("<!doctype html>console"), 0o644)
	vars["NICEDAY_WEB_DIR"] = web
	addr := freeAddr(t)
	vars["NICEDAY_ADDR"] = addr
	actx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- run(actx, []string{"all"}, get, log) }()
	base := "http://" + addr
	var res *http.Response
	var err error
	for i := 0; i < 50; i++ {
		if res, err = http.Get(base + "/healthz"); err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if string(b) != "ok\n" || res.Header.Get("X-Request-Id") == "" {
		t.Fatalf("healthz %q", b)
	}
	db := env.Open(t)
	org := pgtest.Org(t, db, "roles-org", "")
	f := pgtest.Fleet(t, db, org, "ci")
	_, tok := pgtest.Node(t, db, org, f, "n1")
	req, _ := http.NewRequest("GET", base+"/v1/policy", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	res, err = http.DefaultClient.Do(req)
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("policy via cloud all: %v %v", res.StatusCode, err)
	}
	res.Body.Close()
	for _, p := range []string{"/", "/setup", "/fleets/ci"} {
		res, err = http.Get(base + p)
		if err != nil || res.StatusCode != 200 || res.Header.Get("Content-Security-Policy") != consoleCSP {
			t.Fatalf("console %s: %v %v", p, res.StatusCode, err)
		}
		res.Body.Close()
	}
	// Console API without a credential: 401, with security headers.
	res, _ = http.Get(base + "/api/v1/orgs/roles-org")
	res.Body.Close()
	if res.StatusCode != 401 || res.Header.Get("Content-Security-Policy") == "" {
		t.Fatalf("api without identity: %d", res.StatusCode)
	}
	stop()
	if err := <-done; err != nil {
		t.Fatalf("all: %v", err)
	}
}

// localDirs points the local provider at temp dirs.
func localDirs(t *testing.T) {
	t.Setenv("NICEDAY_LOCAL_DIR", t.TempDir())
	t.Setenv("NICEDAY_SECRETS_DIR", t.TempDir())
}

func TestUsage(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, a := range [][]string{nil, {"nope"}, {"migrate"}, {"migrate", "down"}} {
		if err := run(context.Background(), a, func(string) string { return "" }, log); err == nil {
			t.Errorf("%v accepted", a)
		}
	}
	if err := run(context.Background(), []string{"api"}, func(k string) string {
		if k == "NICEDAY_CLOUD" {
			return "mars"
		}
		return ""
	}, log); err == nil {
		t.Error("unknown cloud accepted")
	}
}

func TestWorkerMeter(t *testing.T) {
	pgtest.Need(t, env)
	db := env.Open(t)
	wdb := env.OpenWorker(t)
	org := pgtest.Org(t, db, "meter-org", "team")
	f := pgtest.Fleet(t, db, org, "ci")
	n1, _ := pgtest.Node(t, db, org, f, "n1")
	n2, _ := pgtest.Node(t, db, org, f, "n2")
	now := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	env.Exec(t, `INSERT INTO node_activity (org_id, node_id, day) VALUES ($1, $2, '2027-03-01'), ($1, $3, '2027-02-27'), ($1, $2, '2027-02-27')`,
		string(org), string(n1), string(n2))
	fake := &billing.Fake{}
	w := &worker{db: wdb, bill: fake, log: slog.New(slog.NewTextHandler(io.Discard, nil)), now: func() time.Time { return now }}
	if err := w.partitions(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := w.meter(context.Background()); err != nil {
		t.Fatal(err)
	}
	w.meter(context.Background()) // idempotent
	got := map[string]int{}
	for _, u := range fake.Snapshot() {
		if u.Org == org {
			got[u.PeriodStart.Format("2006-01")] = u.ActiveNodes
		}
	}
	if got["2027-03"] != 1 || got["2027-02"] != 2 || len(got) != 2 {
		t.Fatalf("usage %v (all reports %d)", got, len(fake.Snapshot()))
	}
	// The api login cannot run the worker's cross-org functions.
	w.db = db
	if err := w.meter(context.Background()); err == nil {
		t.Fatal("api login listed every org")
	}
}

func TestRetentionWaitsForExport(t *testing.T) {
	pgtest.Need(t, env)
	db := env.Open(t)
	org := pgtest.Org(t, db, "ret-org", "")
	env.Exec(t, `INSERT INTO audit_events (org_id, seq, actor_type, actor_id, actor_label, action, prev_hash, hash, time)
		VALUES ($1, 1, 'system', 's', 's', 'old', sha256('a'), sha256('b'), now() - interval '400 days'),
		       ($1, 2, 'system', 's', 's', 'old', sha256('b'), sha256('c'), now() - interval '399 days'),
		       ($1, 3, 'system', 's', 's', 'new', sha256('c'), sha256('d'), now())`, string(org))
	env.Exec(t, `INSERT INTO audit_sinks (org_id, kind, config, exported_seq) VALUES ($1, 'webhook', '{}', 1)`, string(org))
	t.Setenv("NICEDAY_SECRET_RET", env.Retention.Reveal())
	localDirs(t)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	get := func(k string) string { return map[string]string{"NICEDAY_DB_SECRET": "ret"}[k] }
	if err := run(context.Background(), []string{"retention"}, get, log); err != nil {
		t.Fatal(err)
	}
	left := countSeqs(t, org)
	if len(left) != 2 || left[0] != 2 || left[1] != 3 {
		t.Fatalf("left %v: want seq 1 deleted (exported), 2 kept (not exported), 3 kept (fresh)", left)
	}
}

func countSeqs(t *testing.T, org tenant.OrgID) []int {
	t.Helper()
	db := env.Open(t)
	var out []int
	db.InTenant(tenant.WithOrg(context.Background(), org), func(ctx context.Context, tx store.Tx) error {
		rows, err := tx.Query(ctx, `SELECT seq FROM audit_events WHERE org_id = $1 ORDER BY seq`, string(org))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s int
			rows.Scan(&s)
			out = append(out, s)
		}
		return nil
	})
	return out
}
