// SPDX-License-Identifier: Apache-2.0

// Package pgtest starts a throwaway Postgres for tests, applies the migrations as
// a non-superuser owner, and creates the api, worker and retention logins exactly
// as `cloud migrate up` does. Test code only; nothing in a binary imports it.
//
// With NICEDAY_TEST_PG set (a superuser URL to a disposable server) it creates a
// fresh database there. Otherwise it looks for initdb and pg_ctl (PATH or
// /usr/lib/postgresql/*/bin), runs a private server on a free port in a temp dir
// (as the postgres OS user when running as root), and removes it in Stop. With
// neither, Start returns ErrUnavailable and DB tests skip.
package pgtest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/redact"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/store"
)

// ErrUnavailable means no Postgres could be started.
var ErrUnavailable = errors.New("pgtest: no Postgres available (set NICEDAY_TEST_PG or install postgresql)")

// Env is one migrated database.
type Env struct {
	Owner, API, Worker, Retention redact.Secret
	// Super is the superuser URL of the server (test setup only).
	Super redact.Secret
	stop  func()
}

// Stop shuts the server down and deletes its files.
func (e *Env) Stop() {
	if e != nil && e.stop != nil {
		e.stop()
	}
}

// Main runs tests with a database in *env. If none is available, env stays nil
// and tests that need it call Need, which skips.
func Main(m *testing.M, env **Env) {
	e, err := Start()
	if err != nil && !errors.Is(err, ErrUnavailable) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	*env = e
	code := m.Run()
	e.Stop()
	os.Exit(code)
}

// Need skips t without a database.
func Need(t testing.TB, e *Env) {
	t.Helper()
	if e == nil {
		t.Skip(ErrUnavailable)
	}
}

func randHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// Start starts (or connects to) Postgres and returns a migrated database.
func Start() (*Env, error) {
	if u := os.Getenv("NICEDAY_TEST_PG"); u != "" {
		return setup(u, func() {})
	}
	bin := findBin()
	if bin == "" {
		return nil, ErrUnavailable
	}
	dir, err := os.MkdirTemp("", "nd-pgtest-")
	if err != nil {
		return nil, err
	}
	asPG := os.Geteuid() == 0
	if asPG {
		pu, err := user.Lookup("postgres")
		if err != nil {
			os.RemoveAll(dir)
			return nil, ErrUnavailable
		}
		uid, _ := strconv.Atoi(pu.Uid)
		gid, _ := strconv.Atoi(pu.Gid)
		os.Chown(dir, uid, gid)
	}
	run := func(name string, args ...string) error {
		cmd := exec.Command(filepath.Join(bin, name), args...)
		if asPG {
			cmd = exec.Command("runuser", append([]string{"-u", "postgres", "--", filepath.Join(bin, name)}, args...)...)
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("%s: %v: %s", name, err, out)
		}
		return nil
	}
	data := filepath.Join(dir, "data")
	stop := func() {
		run("pg_ctl", "-D", data, "-m", "immediate", "stop")
		os.RemoveAll(dir)
	}
	if err := run("initdb", "-D", data, "-U", "postgres", "--auth=trust", "-E", "UTF8", "--no-sync"); err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	port := freePort()
	opts := fmt.Sprintf("-p %d -k %s -c listen_addresses=127.0.0.1 -c shared_buffers=16MB -c max_connections=60 -c fsync=off -c synchronous_commit=off -c full_page_writes=off", port, dir)
	if err := run("pg_ctl", "-D", data, "-l", filepath.Join(dir, "log"), "-o", opts, "-w", "start"); err != nil {
		stop()
		return nil, err
	}
	e, err := setup(fmt.Sprintf("postgres://postgres@127.0.0.1:%d/postgres?sslmode=disable", port), stop)
	if err != nil {
		stop()
		return nil, err
	}
	return e, nil
}

func findBin() string {
	if p, err := exec.LookPath("initdb"); err == nil {
		return filepath.Dir(p)
	}
	ms, _ := filepath.Glob("/usr/lib/postgresql/*/bin/initdb")
	if len(ms) > 0 {
		return filepath.Dir(ms[len(ms)-1])
	}
	return ""
}

func freePort() int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 55432
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func withUser(base, user, pw, db string) redact.Secret {
	u, _ := url.Parse(base)
	u.User = url.UserPassword(user, pw)
	u.Path = "/" + db
	return redact.Secret(u.String())
}

func setup(super string, stop func()) (*Env, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	conn, err := pgx.Connect(ctx, super)
	if err != nil {
		return nil, fmt.Errorf("pgtest: connect: %w", err)
	}
	defer conn.Close(ctx)
	sfx := randHex(4)
	db, owner := "nd_test_"+sfx, "nd_owner_"+sfx
	ownerPW := randHex(16)
	for _, s := range []string{
		fmt.Sprintf(`CREATE ROLE %s LOGIN CREATEROLE PASSWORD '%s'`, owner, ownerPW),
		fmt.Sprintf(`CREATE DATABASE %s OWNER %s`, db, owner),
	} {
		if _, err := conn.Exec(ctx, s); err != nil {
			return nil, fmt.Errorf("pgtest: %w", err)
		}
	}
	// The niceday_* group roles are cluster-wide. On a shared server
	// (NICEDAY_TEST_PG) an earlier test database's owner created them, and under
	// Postgres 16 only a role's creator (or a holder of ADMIN) may grant it, so
	// give this database's owner ADMIN on any that already exist.
	for _, g := range []string{"niceday_app", "niceday_worker", "niceday_retention"} {
		var exists bool
		if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)`, g).Scan(&exists); err != nil {
			return nil, fmt.Errorf("pgtest: %w", err)
		}
		if exists {
			if _, err := conn.Exec(ctx, fmt.Sprintf(`GRANT %s TO %s WITH ADMIN OPTION`, g, owner)); err != nil {
				return nil, fmt.Errorf("pgtest: %w", err)
			}
		}
	}
	e := &Env{
		Owner:     withUser(super, owner, ownerPW, db),
		API:       withUser(super, "nd_api_"+sfx, randHex(16), db),
		Worker:    withUser(super, "nd_worker_"+sfx, randHex(16), db),
		Retention: withUser(super, "nd_ret_"+sfx, randHex(16), db),
		Super:     redact.Secret(super),
	}
	e.stop = func() {
		if !strings.Contains(super, "127.0.0.1") || os.Getenv("NICEDAY_TEST_PG") != "" {
			c, err := pgx.Connect(context.Background(), super)
			if err == nil {
				c.Exec(context.Background(), `DROP DATABASE IF EXISTS `+db+` WITH (FORCE)`)
				c.Close(context.Background())
			}
		}
		stop()
	}
	if err := store.Migrate(ctx, e.Owner, store.LoginsFor(e.API, e.Worker, e.Retention), nil); err != nil {
		e.Stop()
		return nil, err
	}
	return e, nil
}

// Open opens the API login; it is closed at the end of t.
func (e *Env) Open(t testing.TB) *store.PG {
	t.Helper()
	db, err := store.Open(context.Background(), e.API, store.Options{MaxConns: 8})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db
}

// OpenWorker opens the worker login.
func (e *Env) OpenWorker(t testing.TB) *store.PG {
	t.Helper()
	db, err := store.Open(context.Background(), e.Worker, store.Options{MaxConns: 4, AllowWorker: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db
}

// Exec runs SQL as the owner (test setup only, e.g. ageing rows).
func (e *Env) Exec(t testing.TB, sql string, args ...any) { e.exec(t, e.Owner, sql, args...) }

// ExecSuper runs SQL as the server's superuser.
func (e *Env) ExecSuper(t testing.TB, sql string, args ...any) { e.exec(t, e.Super, sql, args...) }

func (e *Env) exec(t testing.TB, u redact.Secret, sql string, args ...any) {
	t.Helper()
	c, err := pgx.Connect(context.Background(), u.Reveal())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(context.Background())
	if _, err := c.Exec(context.Background(), sql, args...); err != nil {
		t.Fatal(err)
	}
}
