// SPDX-License-Identifier: Apache-2.0

package store_test

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/redact"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/store"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/store/pgtest"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tenant"
)

var env *pgtest.Env

func TestMain(m *testing.M) { pgtest.Main(m, &env) }

func newOrg(t *testing.T, db store.DB, slug string) tenant.OrgID {
	t.Helper()
	id := store.NewOrgID()
	err := db.InTenant(tenant.WithOrg(context.Background(), id), func(ctx context.Context, tx store.Tx) error {
		return store.Bootstrap(ctx, tx, store.OrgInput{Slug: slug, Name: slug, Region: "us"})
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestMigrateIdempotent(t *testing.T) {
	pgtest.Need(t, env)
	ctx := context.Background()
	if err := store.Migrate(ctx, env.Owner, store.LoginsFor(env.API, env.Worker, env.Retention), nil); err != nil {
		t.Fatal(err)
	}
	st, err := store.Status(ctx, env.Owner)
	if err != nil {
		t.Fatal(err)
	}
	if len(st) < 2 {
		t.Fatalf("status %v", st)
	}
	for _, s := range st {
		if !s.Applied {
			t.Fatalf("%s not applied", s.Version)
		}
	}
}

func TestOpenRefusesUnsafeLogins(t *testing.T) {
	pgtest.Need(t, env)
	ctx := context.Background()
	// The owner owns the tables, so RLS does not apply to it.
	if _, err := store.Open(ctx, env.Owner, store.Options{}); !errors.Is(err, store.ErrUnsafeLogin) {
		t.Fatalf("owner login accepted: %v", err)
	}
	// The retention login is refused unless asked for.
	if _, err := store.Open(ctx, env.Retention, store.Options{}); !errors.Is(err, store.ErrUnsafeLogin) {
		t.Fatalf("retention login accepted for the app: %v", err)
	}
	db, err := store.Open(ctx, env.Retention, store.Options{AllowRetention: true})
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	// The worker login is refused unless asked for (api and ingest, D-26).
	if _, err := store.Open(ctx, env.Worker, store.Options{}); !errors.Is(err, store.ErrUnsafeLogin) {
		t.Fatalf("worker login accepted for api/ingest: %v", err)
	}
	// A member of the owner role inherits the owner's RLS exemption.
	ou, _ := url.Parse(env.Owner.Reveal())
	owner := ou.User.Username()
	member := "nd_test_om_" + strings.TrimPrefix(owner, "nd_owner_")
	env.ExecSuper(t, `CREATE ROLE `+member+` LOGIN PASSWORD 'x'`)
	env.ExecSuper(t, `GRANT `+owner+` TO `+member)
	if _, err := store.Open(ctx, replaceUser(t, env.API.Reveal(), member, "x"), store.Options{}); !errors.Is(err, store.ErrUnsafeLogin) {
		t.Fatalf("member of the owner role accepted: %v", err)
	}
	// A superuser is refused (only testable with the private server).
	env.ExecSuper(t, `DO $$ BEGIN IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'nd_test_super') THEN
		CREATE ROLE nd_test_super LOGIN SUPERUSER PASSWORD 'x'; END IF; END $$`)
	su := replaceUser(t, env.API.Reveal(), "nd_test_super", "x")
	if _, err := store.Open(ctx, su, store.Options{}); !errors.Is(err, store.ErrUnsafeLogin) {
		t.Fatalf("superuser accepted: %v", err)
	}
	env.ExecSuper(t, `DO $$ BEGIN IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'nd_test_bypass') THEN
		CREATE ROLE nd_test_bypass LOGIN BYPASSRLS PASSWORD 'x'; END IF; END $$`)
	if _, err := store.Open(ctx, replaceUser(t, env.API.Reveal(), "nd_test_bypass", "x"), store.Options{}); !errors.Is(err, store.ErrUnsafeLogin) {
		t.Fatalf("bypassrls accepted: %v", err)
	}
}

func TestTenantIsolation(t *testing.T) {
	pgtest.Need(t, env)
	db := env.Open(t)
	a := newOrg(t, db, "iso-a")
	b := newOrg(t, db, "iso-b")
	ctxA := tenant.WithOrg(context.Background(), a)
	ctxB := tenant.WithOrg(context.Background(), b)
	if err := db.InTenant(ctxA, func(ctx context.Context, tx store.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO fleets (org_id, slug, name) VALUES ($1, 'ci', 'CI')`, string(a))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// B sees nothing of A's, even without an org_id filter.
	db.InTenant(ctxB, func(ctx context.Context, tx store.Tx) error {
		var n int
		tx.QueryRow(ctx, `SELECT count(*) FROM fleets`).Scan(&n)
		if n != 0 {
			t.Errorf("B sees %d A fleets", n)
		}
		tx.QueryRow(ctx, `SELECT count(*) FROM orgs`).Scan(&n)
		if n != 1 {
			t.Errorf("B sees %d orgs", n)
		}
		return nil
	})
	// B cannot write a row for A.
	err := db.InTenant(ctxB, func(ctx context.Context, tx store.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO fleets (org_id, slug, name) VALUES ($1, 'evil', 'x')`, string(a))
		return err
	})
	if err == nil {
		t.Fatal("cross-tenant insert allowed")
	}
	// No tenant: refused before any query.
	if err := db.InTenant(context.Background(), func(context.Context, store.Tx) error { return nil }); !errors.Is(err, tenant.ErrNoTenant) {
		t.Fatalf("no tenant: %v", err)
	}
	// A malformed org id never reaches set_config.
	if err := db.InTenant(tenant.WithOrg(context.Background(), "x' OR '1'='1"), func(context.Context, store.Tx) error { return nil }); !errors.Is(err, tenant.ErrNoTenant) {
		t.Fatalf("bad org id: %v", err)
	}
	// System sees no tenant rows.
	db.System(context.Background(), "test", func(ctx context.Context, tx store.Tx) error {
		var n int
		tx.QueryRow(ctx, `SELECT count(*) FROM fleets`).Scan(&n)
		if n != 0 {
			t.Errorf("system tx sees %d fleets", n)
		}
		return nil
	})
	// The tenant setting does not leak into the next transaction on a pooled conn.
	for i := 0; i < 20; i++ {
		db.System(context.Background(), "test", func(ctx context.Context, tx store.Tx) error {
			var s *string
			tx.QueryRow(ctx, `SELECT nullif(current_setting('app.org_id', true), '')`).Scan(&s)
			if s != nil {
				t.Fatalf("app.org_id leaked: %s", *s)
			}
			return nil
		})
	}
}

func TestBootstrap(t *testing.T) {
	pgtest.Need(t, env)
	db := env.Open(t)
	newOrg(t, db, "boot-a")
	id := store.NewOrgID()
	err := db.InTenant(tenant.WithOrg(context.Background(), id), func(ctx context.Context, tx store.Tx) error {
		return store.Bootstrap(ctx, tx, store.OrgInput{Slug: "boot-a", Name: "x", Region: "us"})
	})
	if !errors.Is(err, store.ErrConflict) {
		t.Fatalf("duplicate slug: %v", err)
	}
	for _, in := range []store.OrgInput{{Slug: "Bad", Name: "x", Region: "us"}, {Slug: "ok-slug", Name: "x", Region: "mars"}, {Slug: "ok-slug", Name: "", Region: "us"}} {
		err := db.InTenant(tenant.WithOrg(context.Background(), store.NewOrgID()), func(ctx context.Context, tx store.Tx) error {
			return store.Bootstrap(ctx, tx, in)
		})
		if !errors.Is(err, store.ErrInvalid) {
			t.Fatalf("%+v: %v", in, err)
		}
	}
}

func TestUUID(t *testing.T) {
	for i := 0; i < 100; i++ {
		if u := store.NewUUID(); !store.ValidUUID(u) {
			t.Fatal(u)
		}
	}
	for _, s := range []string{"", "x", "AAAAAAAA-0000-0000-0000-000000000000", "aaaaaaaa00000-0000-0000-000000000000"} {
		if store.ValidUUID(s) {
			t.Fatal(s)
		}
	}
}

func replaceUser(t *testing.T, u, user, pw string) redact.Secret {
	t.Helper()
	p, err := url.Parse(u)
	if err != nil {
		t.Fatal(err)
	}
	p.User = url.UserPassword(user, pw)
	return redact.Secret(p.String())
}
