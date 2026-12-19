// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/redact"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tenant"
)

// Errors callers can test with errors.Is.
var (
	// ErrConflict is a unique-constraint violation (409).
	ErrConflict = errors.New("store: conflict")
	// ErrNotFound means no visible row (other tenants' rows are invisible too).
	ErrNotFound = errors.New("store: not found")
	// ErrNoRows is ErrNotFound under the name callers outside A use (D-5).
	ErrNoRows = ErrNotFound
	// ErrUnsafeLogin is returned by Open when the login could bypass RLS.
	ErrUnsafeLogin = errors.New("store: unsafe database login")
)

// Options control Open.
type Options struct {
	// Logger receives System reasons. Nil means slog.Default().
	Logger *slog.Logger
	// MaxConns caps the pool. Zero means pgx's default.
	MaxConns int32
	// AllowRetention permits a login that is a member of niceday_retention
	// (only `cloud retention` sets it).
	AllowRetention bool
	// AllowWorker permits a login that is a member of niceday_worker (the
	// worker, and `cloud all` without a separate worker login). api and ingest
	// leave it false: the worker functions read every org's outbox (D-26).
	AllowWorker bool
	// SkipSafetyCheck is for the migrate role, which connects as the owner.
	SkipSafetyCheck bool
}

// PG is the pgx implementation of DB.
type PG struct {
	pool *pgxpool.Pool
	log  *slog.Logger
}

var _ DB = (*PG)(nil)

// Open connects with url (held as a Secret so it never prints) and refuses a
// login that is a superuser, has BYPASSRLS, owns tables, or (unless
// AllowRetention) is a member of niceday_retention: any of those would turn
// tenant isolation off.
func Open(ctx context.Context, url redact.Secret, o Options) (*PG, error) {
	cfg, err := pgxpool.ParseConfig(url.Reveal())
	if err != nil {
		return nil, errors.New("store: invalid database URL") // never echo the URL
	}
	if o.MaxConns > 0 {
		cfg.MaxConns = o.MaxConns
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("store: connect: %w", scrub(err))
	}
	db := &PG{pool: pool, log: o.Logger}
	if db.log == nil {
		db.log = slog.Default()
	}
	if !o.SkipSafetyCheck {
		if err := db.checkLogin(ctx, o); err != nil {
			pool.Close()
			return nil, err
		}
	}
	return db, nil
}

func (db *PG) checkLogin(ctx context.Context, o Options) error {
	var super, bypass, owns, retention, worker bool
	var user string
	// Owning a table, or being a member of its owner (inherited or through SET
	// ROLE), exempts a login from row-level security, so membership counts.
	err := db.pool.QueryRow(ctx, `
		SELECT current_user, r.rolsuper, r.rolbypassrls,
		       EXISTS (SELECT 1 FROM pg_tables WHERE schemaname = 'public'
		                 AND pg_has_role(current_user, tableowner, 'MEMBER')),
		       EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'niceday_retention')
		         AND pg_has_role(current_user, 'niceday_retention', 'MEMBER'),
		       EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'niceday_worker')
		         AND pg_has_role(current_user, 'niceday_worker', 'MEMBER')
		FROM pg_roles r WHERE r.rolname = current_user`).Scan(&user, &super, &bypass, &owns, &retention, &worker)
	if err != nil {
		return fmt.Errorf("store: check login: %w", scrub(err))
	}
	switch {
	case super:
		return fmt.Errorf("%w: %s is a superuser, which bypasses row-level security", ErrUnsafeLogin, user)
	case bypass:
		return fmt.Errorf("%w: %s has BYPASSRLS", ErrUnsafeLogin, user)
	case owns:
		return fmt.Errorf("%w: %s owns tables or is a member of their owner; row-level security does not apply to owners", ErrUnsafeLogin, user)
	case retention && !o.AllowRetention:
		return fmt.Errorf("%w: %s is a member of niceday_retention", ErrUnsafeLogin, user)
	case worker && !o.AllowWorker:
		return fmt.Errorf("%w: %s is a member of niceday_worker; only the worker login may be", ErrUnsafeLogin, user)
	}
	return nil
}

// Close closes the pool.
func (db *PG) Close() { db.pool.Close() }

// InTenant implements DB.
func (db *PG) InTenant(ctx context.Context, fn func(ctx context.Context, tx Tx) error) error {
	org, err := tenant.Org(ctx)
	if err != nil {
		return err
	}
	if !ValidUUID(string(org)) {
		return tenant.ErrNoTenant
	}
	return db.run(ctx, org, fn)
}

// System implements DB.
func (db *PG) System(ctx context.Context, reason string, fn func(ctx context.Context, tx Tx) error) error {
	db.log.Debug("store: system transaction", "reason", reason)
	return db.run(ctx, "", fn)
}

func (db *PG) run(ctx context.Context, org tenant.OrgID, fn func(ctx context.Context, tx Tx) error) (err error) {
	ptx, err := db.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("store: begin: %w", scrub(err))
	}
	defer func() {
		if err != nil {
			ptx.Rollback(context.WithoutCancel(ctx))
		}
	}()
	if org != "" {
		// set_config with is_local=true lasts for this transaction only. SET LOCAL
		// cannot take a bind parameter, and building it as a string is an injection.
		if _, err = ptx.Exec(ctx, `SELECT set_config('app.org_id', $1, true)`, string(org)); err != nil {
			return mapErr(err)
		}
	}
	if err = fn(ctx, &pgTx{tx: ptx, org: org}); err != nil {
		return err
	}
	if err = ptx.Commit(ctx); err != nil {
		return mapErr(err)
	}
	return nil
}

type pgTx struct {
	tx  pgx.Tx
	org tenant.OrgID
}

func (t *pgTx) Org() tenant.OrgID { return t.org }

func (t *pgTx) Exec(ctx context.Context, sql string, args ...any) (int64, error) {
	tag, err := t.tx.Exec(ctx, sql, args...)
	if err != nil {
		return 0, mapErr(err)
	}
	return tag.RowsAffected(), nil
}

func (t *pgTx) Query(ctx context.Context, sql string, args ...any) (Rows, error) {
	rows, err := t.tx.Query(ctx, sql, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	return &pgRows{rows}, nil
}

func (t *pgTx) QueryRow(ctx context.Context, sql string, args ...any) Row {
	return pgRow{t.tx.QueryRow(ctx, sql, args...)}
}

type pgRow struct{ r pgx.Row }

func (r pgRow) Scan(dest ...any) error { return mapErr(r.r.Scan(dest...)) }

type pgRows struct{ r pgx.Rows }

func (r *pgRows) Next() bool             { return r.r.Next() }
func (r *pgRows) Scan(dest ...any) error { return mapErr(r.r.Scan(dest...)) }
func (r *pgRows) Err() error             { return mapErr(r.r.Err()) }
func (r *pgRows) Close()                 { r.r.Close() }

// mapErr turns driver errors into store errors and drops connection details.
func mapErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		switch pe.Code {
		case "23505":
			return sqlError{fmt.Errorf("%w: %s", ErrConflict, pe.ConstraintName), pe.Code}
		case "42501": // insufficient_privilege, e.g. an RLS WITH CHECK failure
			return sqlError{fmt.Errorf("store: permission denied: %s", pe.Message), pe.Code}
		}
		return sqlError{fmt.Errorf("store: %s (%s)", pe.Message, pe.Code), pe.Code}
	}
	return scrub(err)
}

// sqlError keeps the SQLSTATE of a mapped driver error, so callers can test
// codes with interface{ SQLState() string } (D-5) as well as errors.Is.
type sqlError struct {
	err  error
	code string
}

func (e sqlError) Error() string    { return e.err.Error() }
func (e sqlError) Unwrap() error    { return e.err }
func (e sqlError) SQLState() string { return e.code }

// scrub removes connection strings from driver errors. pgconn errors can name
// the host and user; never the password, but keep it short anyway.
func scrub(err error) error {
	var ce *pgconn.ConnectError
	if errors.As(err, &ce) {
		return errors.New("cannot connect to the database")
	}
	return err
}

// NewOrgID returns a random UUID for a new org: the caller puts it in the
// context with tenant.WithOrg and then calls Bootstrap inside InTenant.
func NewOrgID() tenant.OrgID { return tenant.OrgID(NewUUID()) }

// NewUUID returns a random (v4) UUID in canonical form.
func NewUUID() string {
	var b [16]byte
	rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// ValidUUID reports whether s is a canonical lower-case UUID.
func ValidUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < 36; i++ {
		c := s[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
				return false
			}
		}
	}
	return true
}
