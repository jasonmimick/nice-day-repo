// SPDX-License-Identifier: Apache-2.0

// Package store owns the Postgres connection, migrations and the tenant
// transaction. Owner: builder A. The DB and Tx interfaces are a frozen contract;
// builder D implements identity tables on top of them in internal/identity.
//
// Tenant isolation (T1):
//   - InTenant opens a transaction, runs
//     SELECT set_config('app.org_id', $1, true) with the org from ctx (SET LOCAL
//     cannot take a bind parameter; never build that SQL by string), and passes a
//     Tx to fn. Every query inside still names org_id explicitly;
//     RLS is the second wall, not the first.
//   - There is no way to get a Tx without a tenant except System, which is for
//     the worker iterating orgs and for the SECURITY DEFINER auth lookups.
//     Every System call names a reason that is logged.
//   - api and ingest connect as a login in niceday_app; the worker as a login in
//     niceday_app and niceday_worker. None is the owner or a member of
//     niceday_retention (the retention job has its own login). A superuser login
//     bypasses RLS, so the app refuses to start as one (check rolsuper and
//     rolbypassrls at startup).
//   - `cloud migrate up` also creates monthly partitions for this month and the
//     next two; the worker keeps two months ahead. A row that lands in a DEFAULT
//     partition blocks creating that month's partition later.
//
// pgx (D-11) is used inside this package only; the interfaces expose no pgx types.
package store

import (
	"context"
	"embed"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/tenant"
)

// Migrations are applied in file-name order by `cloud migrate up`, under
// pg_advisory_lock, recording versions in schema_migrations. New files are named
// <UTC timestamp YYYYMMDDHHMM>_<builder letter>_<what>.sql, e.g.
// 202701041200_d_scim_groups.sql, so parallel builders never collide.
//
//go:embed migrations/*.sql
var Migrations embed.FS

// Row is one result row.
type Row interface {
	Scan(dest ...any) error
}

// Rows is a result set. Close must be called.
type Rows interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
	Close()
}

// Tx is a transaction already scoped to one org.
type Tx interface {
	Org() tenant.OrgID
	Exec(ctx context.Context, sql string, args ...any) (rowsAffected int64, err error)
	Query(ctx context.Context, sql string, args ...any) (Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) Row
}

// DB is the database handle the rest of the code depends on.
type DB interface {
	// InTenant runs fn in a transaction for the org in ctx (tenant.Org). It
	// returns tenant.ErrNoTenant if ctx has no org. fn's error rolls back.
	InTenant(ctx context.Context, fn func(ctx context.Context, tx Tx) error) error
	// System runs fn without a tenant. Only RLS-free functions and explicit
	// per-org loops may run here. reason is logged.
	System(ctx context.Context, reason string, fn func(ctx context.Context, tx Tx) error) error
	Close()
}
