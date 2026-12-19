// SPDX-License-Identifier: Apache-2.0

package identity

// Test harness: a throwaway Postgres 16 (temp dir, unix socket, port 55433),
// migrations applied as a non-superuser owner, and a store.DB on an app login
// that is only in niceday_app, so RLS applies exactly as in production.
//
// NICEDAY_TEST_PG (a superuser URL to a disposable server) is used instead
// when set. Without either, DB tests are skipped with a message.
//
// pgx is used here only until builder A's store.Open lands; then this file
// should switch to it.

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	osuser "os/user"
	"path/filepath"
	"sort"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/audit"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/store"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tenant"
)

var (
	pgSuperURL string // superuser, database postgres
	pgSkip     string
	dbSeq      atomic.Int64
)

const pgPort = 55433

func TestMain(m *testing.M) {
	stop, err := startPG()
	if err != nil {
		pgSkip = err.Error()
	}
	code := m.Run()
	if stop != nil {
		stop()
	}
	os.Exit(code)
}

func pgBin() string {
	if out, err := exec.Command("pg_config", "--bindir").Output(); err == nil {
		d := string(out[:len(out)-1])
		if _, err := os.Stat(filepath.Join(d, "initdb")); err == nil {
			return d
		}
	}
	for _, v := range []string{"17", "16"} {
		d := "/usr/lib/postgresql/" + v + "/bin"
		if _, err := os.Stat(filepath.Join(d, "initdb")); err == nil {
			return d
		}
	}
	return ""
}

// startPG starts a private server and creates the template database.
func startPG() (func(), error) {
	if u := os.Getenv("NICEDAY_TEST_PG"); u != "" {
		pgSuperURL = u
		return nil, makeTemplate()
	}
	bin := pgBin()
	if bin == "" {
		return nil, errors.New("no Postgres binaries (initdb) found and NICEDAY_TEST_PG unset")
	}
	dir, err := os.MkdirTemp("", "nd-identity-pg-")
	if err != nil {
		return nil, err
	}
	run := func(args ...string) *exec.Cmd { return exec.Command(args[0], args[1:]...) }
	if os.Geteuid() == 0 { // initdb refuses root: run as the postgres user
		u, err := osuser.Lookup("postgres")
		if err != nil {
			os.RemoveAll(dir)
			return nil, errors.New("running as root and no postgres user")
		}
		uid, _ := strconv.Atoi(u.Uid)
		gid, _ := strconv.Atoi(u.Gid)
		os.Chown(dir, uid, gid)
		run = func(args ...string) *exec.Cmd {
			return exec.Command("runuser", append([]string{"-u", "postgres", "--"}, args...)...)
		}
	}
	data := filepath.Join(dir, "data")
	if out, err := run(filepath.Join(bin, "initdb"), "-D", data, "-U", "postgres", "-A", "trust", "--no-sync").CombinedOutput(); err != nil {
		os.RemoveAll(dir)
		return nil, fmt.Errorf("initdb: %v: %s", err, out)
	}
	opts := fmt.Sprintf("-p %d -k %s -c listen_addresses='' -c fsync=off -c max_connections=50 -c shared_buffers=32MB", pgPort, dir)
	if out, err := run(filepath.Join(bin, "pg_ctl"), "-D", data, "-o", opts, "-l", filepath.Join(dir, "log"), "-w", "start").CombinedOutput(); err != nil {
		os.RemoveAll(dir)
		return nil, fmt.Errorf("pg_ctl start: %v: %s", err, out)
	}
	stop := func() {
		run(filepath.Join(bin, "pg_ctl"), "-D", data, "-m", "immediate", "stop").Run()
		os.RemoveAll(dir)
	}
	pgSuperURL = fmt.Sprintf("postgres://postgres@/postgres?host=%s&port=%d&sslmode=disable", dir, pgPort)
	if err := makeTemplate(); err != nil {
		stop()
		return nil, err
	}
	return stop, nil
}

func withDB(u, db string) string {
	cfg, _ := pgx.ParseConfig(u)
	cfg.Database = db
	return fmt.Sprintf("postgres://%s@/%s?host=%s&port=%d&sslmode=disable", cfg.User, db, cfg.Host, cfg.Port)
}

const tmplDB = "nd_identity_tmpl"

func makeTemplate() error {
	ctx := context.Background()
	c, err := pgx.Connect(ctx, pgSuperURL)
	if err != nil {
		return err
	}
	defer c.Close(ctx)
	for _, q := range []string{
		`DO $$ BEGIN
		   IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'niceday_owner') THEN CREATE ROLE niceday_owner NOLOGIN CREATEROLE; END IF;
		 END $$`,
		`DROP DATABASE IF EXISTS ` + tmplDB,
		`CREATE DATABASE ` + tmplDB + ` OWNER niceday_owner`,
	} {
		if _, err := c.Exec(ctx, q); err != nil {
			return fmt.Errorf("%s: %w", q, err)
		}
	}
	t, err := pgx.Connect(ctx, withDB(pgSuperURL, tmplDB))
	if err != nil {
		return err
	}
	defer t.Close(ctx)
	if _, err := t.Exec(ctx, `SET ROLE niceday_owner`); err != nil {
		return err
	}
	files, _ := fs.Glob(store.Migrations, "migrations/*.sql")
	sort.Strings(files)
	for _, f := range files {
		b, _ := fs.ReadFile(store.Migrations, f)
		if _, err := t.Exec(ctx, string(b)); err != nil {
			return fmt.Errorf("%s: %w", f, err)
		}
	}
	if _, err := t.Exec(ctx, `RESET ROLE`); err != nil {
		return err
	}
	_, err = t.Exec(ctx, `DO $$ BEGIN
		IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'nd_test_app') THEN CREATE ROLE nd_test_app LOGIN; END IF;
	END $$; GRANT niceday_app TO nd_test_app;`)
	return err
}

// testDB is a store.DB over pgx for tests.
type testDB struct {
	pool  *pgxpool.Pool // app login (RLS applies)
	super *pgxpool.Pool // superuser, for test setup and inspection only
}

type pgTx struct {
	tx  pgx.Tx
	org tenant.OrgID
}

func (t pgTx) Org() tenant.OrgID { return t.org }
func (t pgTx) Exec(ctx context.Context, sql string, args ...any) (int64, error) {
	ct, err := t.tx.Exec(ctx, sql, args...)
	return ct.RowsAffected(), err
}
func (t pgTx) Query(ctx context.Context, sql string, args ...any) (store.Rows, error) {
	return t.tx.Query(ctx, sql, args...)
}
func (t pgTx) QueryRow(ctx context.Context, sql string, args ...any) store.Row {
	return t.tx.QueryRow(ctx, sql, args...)
}

func (d *testDB) run(ctx context.Context, org tenant.OrgID, fn func(context.Context, store.Tx) error) error {
	tx, err := d.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if org != "" {
		if _, err := tx.Exec(ctx, `SELECT set_config('app.org_id', $1, true)`, string(org)); err != nil {
			return err
		}
	}
	if err := fn(ctx, pgTx{tx: tx, org: org}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (d *testDB) InTenant(ctx context.Context, fn func(context.Context, store.Tx) error) error {
	org, err := tenant.Org(ctx)
	if err != nil {
		return err
	}
	return d.run(ctx, org, fn)
}

func (d *testDB) System(ctx context.Context, _ string, fn func(context.Context, store.Tx) error) error {
	return d.run(ctx, "", fn)
}

func (d *testDB) Close() { d.pool.Close(); d.super.Close() }

// newTestDB clones the template into a fresh database.
func newTestDB(t *testing.T) *testDB {
	t.Helper()
	if pgSkip != "" {
		t.Skip("DB tests skipped: " + pgSkip)
	}
	ctx := context.Background()
	name := fmt.Sprintf("nd_identity_%d_%d", os.Getpid(), dbSeq.Add(1))
	c, err := pgx.Connect(ctx, pgSuperURL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Exec(ctx, `CREATE DATABASE `+name+` TEMPLATE `+tmplDB+` OWNER niceday_owner`); err != nil {
		t.Fatal(err)
	}
	c.Close(ctx)
	appURL := withDB(pgSuperURL, name)
	cfg, _ := pgxpool.ParseConfig(appURL)
	cfg.ConnConfig.User = "nd_test_app"
	cfg.MaxConns = 4
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	scfg, _ := pgxpool.ParseConfig(appURL)
	scfg.MaxConns = 2
	super, err := pgxpool.NewWithConfig(ctx, scfg)
	if err != nil {
		t.Fatal(err)
	}
	d := &testDB{pool: pool, super: super}
	t.Cleanup(func() {
		d.Close()
		if c, err := pgx.Connect(ctx, pgSuperURL); err == nil {
			c.Exec(ctx, `DROP DATABASE IF EXISTS `+name+` WITH (FORCE)`)
			c.Close(ctx)
		}
	})
	return d
}

// sql runs a statement as superuser (test setup and assertions only).
func (d *testDB) sql(t *testing.T, q string, args ...any) {
	t.Helper()
	if _, err := d.super.Exec(context.Background(), q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

func (d *testDB) scalar(t *testing.T, q string, args ...any) any {
	t.Helper()
	var v any
	if err := d.super.QueryRow(context.Background(), q, args...).Scan(&v); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return v
}

// ---------------------------------------------------------------- fakes

// testAudit is a minimal hash-chained appender with A's semantics (lock the
// head, chain, insert in the caller's transaction).
type testAudit struct{}

func (testAudit) Append(ctx context.Context, tx store.Tx, e audit.Event) (int64, error) {
	var seq int64
	var prev []byte
	if err := tx.QueryRow(ctx, `SELECT seq, hash FROM audit_heads WHERE org_id = $1 FOR UPDATE`, string(tx.Org())).Scan(&seq, &prev); err != nil {
		return 0, fmt.Errorf("audit head: %w", err)
	}
	seq++
	data, err := json.Marshal(e.Data)
	if err != nil {
		return 0, err
	}
	canon, _ := json.Marshal(struct {
		Seq int64
		E   audit.Event
	}{seq, e})
	h := sha256.Sum256(append(append([]byte{}, prev...), canon...))
	var ip *string
	if e.IP != "" {
		ip = &e.IP
	}
	if _, err := tx.Exec(ctx, `INSERT INTO audit_events (org_id, seq, actor_type, actor_id, actor_label, action, target_type, target_id,
		data, ip, user_agent, prev_hash, hash) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9::jsonb, $10::inet, $11, $12, $13)`,
		string(tx.Org()), seq, e.Actor.Type, e.Actor.ID, e.Actor.Label, e.Action, e.TargetType, e.TargetID, string(data), ip, e.UserAgent, prev, h[:]); err != nil {
		return 0, err
	}
	_, err = tx.Exec(ctx, `UPDATE audit_heads SET seq = $2, hash = $3 WHERE org_id = $1`, string(tx.Org()), seq, h[:])
	return seq, err
}

func testBootstrap(ctx context.Context, tx store.Tx, in OrgInput) error {
	if _, err := tx.Exec(ctx, `INSERT INTO orgs (id, slug, name, region, plan) VALUES ($1::uuid, $2, $3, $4, $5)`,
		string(in.ID), in.Slug, in.Name, in.Region, in.Plan); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO org_policies (org_id) VALUES ($1::uuid)`, string(in.ID)); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO audit_heads (org_id) VALUES ($1::uuid)`, string(in.ID))
	return err
}

// fakeKMS is AES-GCM with the aad bound, like the real envelope.
type fakeKMS struct{ key [32]byte }

func newFakeKMS() *fakeKMS { k := &fakeKMS{}; rand.Read(k.key[:]); return k }

func (k *fakeKMS) gcm() cipher.AEAD {
	b, _ := aes.NewCipher(k.key[:])
	g, _ := cipher.NewGCM(b)
	return g
}
func (k *fakeKMS) Encrypt(_ context.Context, pt, aad []byte) ([]byte, error) {
	g := k.gcm()
	n := make([]byte, g.NonceSize())
	rand.Read(n)
	return g.Seal(n, n, pt, aad), nil
}
func (k *fakeKMS) Decrypt(_ context.Context, ct, aad []byte) ([]byte, error) {
	g := k.gcm()
	if len(ct) < g.NonceSize() {
		return nil, errors.New("short")
	}
	return g.Open(nil, ct[:g.NonceSize()], ct[g.NonceSize():], aad)
}

type fakeSecrets map[string]string

func (f fakeSecrets) Get(_ context.Context, name string) ([]byte, error) {
	v, ok := f[name]
	if !ok {
		return nil, errors.New("no such secret")
	}
	return []byte(v), nil
}

type fakeResolver map[string][]string

func (f fakeResolver) LookupTXT(_ context.Context, name string) ([]string, error) {
	return f[name], nil
}

var _ = time.Second
