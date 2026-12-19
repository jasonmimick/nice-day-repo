// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/redact"
)

// migrateLock is the pg_advisory_lock key for `cloud migrate` ("niceday" in hex).
const migrateLock = 0x6e6963656461

// Login is a database login that `cloud migrate up` creates or updates. URL is a
// full Postgres URL; only its user name and password are used.
type Login struct {
	URL redact.Secret
	// Groups are the NOLOGIN roles the login is granted, e.g. niceday_app.
	Groups []string
}

// LoginsFor returns the standard logins from the three role URLs. Empty URLs are
// skipped.
func LoginsFor(api, worker, retention redact.Secret) []Login {
	var ls []Login
	if !api.Empty() {
		ls = append(ls, Login{URL: api, Groups: []string{"niceday_app"}})
	}
	if !worker.Empty() {
		ls = append(ls, Login{URL: worker, Groups: []string{"niceday_app", "niceday_worker"}})
	}
	if !retention.Empty() {
		ls = append(ls, Login{URL: retention, Groups: []string{"niceday_retention"}})
	}
	return ls
}

// MigrationStatus is one migration file and whether it is applied.
type MigrationStatus struct {
	Version string
	Applied bool
}

// Migrate applies pending migrations as the owner (ownerURL), creates or updates
// logins, and makes sure monthly partitions exist for this month and the next
// two. It is idempotent and serialized with pg_advisory_lock.
func Migrate(ctx context.Context, ownerURL redact.Secret, logins []Login, log *slog.Logger) error {
	if log == nil {
		log = slog.Default()
	}
	conn, err := pgx.Connect(ctx, ownerURL.Reveal())
	if err != nil {
		return errors.New("migrate: cannot connect to the database as the owner")
	}
	defer conn.Close(context.WithoutCancel(ctx))
	var super bool
	if err := conn.QueryRow(ctx, `SELECT rolsuper FROM pg_roles WHERE rolname = current_user`).Scan(&super); err == nil && super {
		log.Warn("migrate: running as a superuser; use a dedicated owner role in production")
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, int64(migrateLock)); err != nil {
		return mapErr(err)
	}
	defer conn.Exec(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, int64(migrateLock))
	if _, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return mapErr(err)
	}
	applied, err := appliedVersions(ctx, conn)
	if err != nil {
		return err
	}
	files, err := migrationFiles()
	if err != nil {
		return err
	}
	for _, f := range files {
		v := strings.TrimSuffix(f, ".sql")
		if applied[v] {
			continue
		}
		body, err := fs.ReadFile(Migrations, "migrations/"+f)
		if err != nil {
			return err
		}
		tx, err := conn.Begin(ctx)
		if err != nil {
			return mapErr(err)
		}
		if _, err := tx.Exec(ctx, string(body)); err != nil {
			tx.Rollback(ctx)
			return fmt.Errorf("migrate %s: %w", f, mapErr(err))
		}
		if _, err := tx.Exec(ctx, `INSERT INTO schema_migrations (version) VALUES ($1)`, v); err != nil {
			tx.Rollback(ctx)
			return mapErr(err)
		}
		if err := tx.Commit(ctx); err != nil {
			return mapErr(err)
		}
		log.Info("migrate: applied", "version", v)
	}
	for _, l := range logins {
		if err := ensureLogin(ctx, conn, l); err != nil {
			return err
		}
	}
	now := time.Now().UTC()
	for i := 0; i < 3; i++ {
		m := time.Date(now.Year(), now.Month()+time.Month(i), 1, 0, 0, 0, 0, time.UTC)
		if _, err := conn.Exec(ctx, `SELECT ensure_month_partitions($1::date)`, m); err != nil {
			return fmt.Errorf("migrate: partitions: %w", mapErr(err))
		}
	}
	return nil
}

// Status lists migration files and whether each is applied.
func Status(ctx context.Context, ownerURL redact.Secret) ([]MigrationStatus, error) {
	conn, err := pgx.Connect(ctx, ownerURL.Reveal())
	if err != nil {
		return nil, errors.New("migrate: cannot connect to the database as the owner")
	}
	defer conn.Close(context.WithoutCancel(ctx))
	var exists bool
	conn.QueryRow(ctx, `SELECT to_regclass('schema_migrations') IS NOT NULL`).Scan(&exists)
	applied := map[string]bool{}
	if exists {
		if applied, err = appliedVersions(ctx, conn); err != nil {
			return nil, err
		}
	}
	files, err := migrationFiles()
	if err != nil {
		return nil, err
	}
	var out []MigrationStatus
	for _, f := range files {
		v := strings.TrimSuffix(f, ".sql")
		out = append(out, MigrationStatus{Version: v, Applied: applied[v]})
	}
	return out, nil
}

func appliedVersions(ctx context.Context, conn *pgx.Conn) (map[string]bool, error) {
	rows, err := conn.Query(ctx, `SELECT version FROM schema_migrations`)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	m := map[string]bool{}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		m[v] = true
	}
	return m, rows.Err()
}

func migrationFiles() ([]string, error) {
	ents, err := fs.ReadDir(Migrations, "migrations")
	if err != nil {
		return nil, err
	}
	var fs []string
	for _, e := range ents {
		if !e.IsDir() && path.Ext(e.Name()) == ".sql" {
			fs = append(fs, e.Name())
		}
	}
	sort.Strings(fs)
	return fs, nil
}

var allowedGroups = map[string]bool{"niceday_app": true, "niceday_worker": true, "niceday_retention": true}

func ensureLogin(ctx context.Context, conn *pgx.Conn, l Login) error {
	u, err := url.Parse(l.URL.Reveal())
	if err != nil || u.User == nil || u.User.Username() == "" {
		return errors.New("migrate: a login URL has no user name")
	}
	user := u.User.Username()
	pw, ok := u.User.Password()
	if !ok || len(pw) < 16 {
		return fmt.Errorf("migrate: login %s needs a password of at least 16 characters", user)
	}
	var exists bool
	if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)`, user).Scan(&exists); err != nil {
		return mapErr(err)
	}
	// Superuser and BYPASSRLS are off by default and only a superuser can set
	// them; every process checks its own login at start (store.Open).
	// format() quotes the name (%I) and password (%L) on the server, so neither
	// is ever spliced into SQL by this program.
	stmt := `CREATE ROLE %I LOGIN PASSWORD %L`
	if exists {
		stmt = `ALTER ROLE %I LOGIN PASSWORD %L`
	}
	var sql string
	if err := conn.QueryRow(ctx, `SELECT format('`+stmt+`', $1::text, $2::text)`, user, pw).Scan(&sql); err != nil {
		return mapErr(err)
	}
	if _, err := conn.Exec(ctx, sql); err != nil {
		return fmt.Errorf("migrate: login %s: %w", user, mapErr(err))
	}
	// Installs that revoke CONNECT from PUBLIC (compose, hardened servers) need
	// an explicit grant; it is harmless where PUBLIC still has it.
	if err := conn.QueryRow(ctx, `SELECT format('GRANT CONNECT ON DATABASE %I TO %I', current_database(), $1::text)`, user).Scan(&sql); err != nil {
		return mapErr(err)
	}
	if _, err := conn.Exec(ctx, sql); err != nil {
		return fmt.Errorf("migrate: grant connect to %s: %w", user, mapErr(err))
	}
	for _, g := range l.Groups {
		if !allowedGroups[g] {
			return fmt.Errorf("migrate: unknown group %q", g)
		}
		if err := conn.QueryRow(ctx, `SELECT format('GRANT %I TO %I', $1::text, $2::text)`, g, user).Scan(&sql); err != nil {
			return mapErr(err)
		}
		if _, err := conn.Exec(ctx, sql); err != nil {
			return fmt.Errorf("migrate: grant %s to %s: %w", g, user, mapErr(err))
		}
	}
	// Take away any group this login should not have (e.g. retention granted to
	// the api login by hand): policies granted to a role apply to its members.
	want := map[string]bool{}
	for _, g := range l.Groups {
		want[g] = true
	}
	for g := range allowedGroups {
		if want[g] {
			continue
		}
		var member bool
		if err := conn.QueryRow(ctx, `SELECT pg_has_role($1::text, $2::text, 'MEMBER')`, user, g).Scan(&member); err != nil {
			return mapErr(err)
		}
		if !member {
			continue
		}
		if err := conn.QueryRow(ctx, `SELECT format('REVOKE %I FROM %I', $1::text, $2::text)`, g, user).Scan(&sql); err != nil {
			return mapErr(err)
		}
		if _, err := conn.Exec(ctx, sql); err != nil {
			return fmt.Errorf("migrate: revoke %s from %s: %w", g, user, mapErr(err))
		}
	}
	return nil
}
