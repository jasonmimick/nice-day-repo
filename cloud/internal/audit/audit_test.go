// SPDX-License-Identifier: Apache-2.0

package audit_test

import (
	"context"
	"testing"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/audit"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/store"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/store/pgtest"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tenant"
)

var env *pgtest.Env

func TestMain(m *testing.M) { pgtest.Main(m, &env) }

func TestChain(t *testing.T) {
	pgtest.Need(t, env)
	db := env.Open(t)
	a := &audit.PG{DB: db}
	org := pgtest.Org(t, db, "audit-a", "")
	other := pgtest.Org(t, db, "audit-b", "")
	ctx := tenant.WithOrg(context.Background(), org)
	datas := []map[string]any{
		{"n": 1, "big": int64(1) << 60, "f": 1.5, "s": "<tag>&", "nested": map[string]any{"z": 1, "a": []any{1, "x"}}},
		{"e": 1e21, "u": "ünï"},
		nil,
	}
	for i, d := range datas {
		err := db.InTenant(ctx, func(ctx context.Context, tx store.Tx) error {
			seq, err := a.Append(ctx, tx, audit.Event{Actor: audit.Actor{Type: audit.ActorSystem, ID: "t", Label: "test"},
				Action: "test.event", TargetType: "x", TargetID: "y", Data: d, IP: "::ffff:10.0.0.1", UserAgent: "ua"})
			if seq != int64(i+1) {
				t.Errorf("seq %d", seq)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	res, err := a.Verify(ctx, 0, 0)
	if err != nil || !res.OK || res.From != 1 || res.To != 3 {
		t.Fatalf("%+v %v", res, err)
	}
	evs, err := a.List(ctx, audit.Filter{Limit: 2})
	if err != nil || len(evs) != 2 || evs[0].Seq != 3 || evs[0].IP != "10.0.0.1" {
		t.Fatalf("list %+v %v", evs, err)
	}
	evs, _ = a.List(ctx, audit.Filter{Before: 2})
	if len(evs) != 1 || evs[0].Seq != 1 {
		t.Fatalf("cursor %+v", evs)
	}
	// Another org sees nothing and has its own chain.
	if evs, _ := a.List(tenant.WithOrg(context.Background(), other), audit.Filter{}); len(evs) != 0 {
		t.Fatal("other org sees events")
	}
	// The app cannot change a row; a tampered row (by the owner, with the
	// trigger off) is detected.
	err = db.InTenant(ctx, func(ctx context.Context, tx store.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE audit_events SET action = 'x' WHERE org_id = $1`, string(org))
		return err
	})
	if err == nil {
		t.Fatal("app updated audit_events")
	}
	env.Exec(t, `ALTER TABLE audit_events DISABLE TRIGGER audit_events_immutable`)
	env.Exec(t, `UPDATE audit_events SET data = '{"n":2}' WHERE org_id = $1 AND seq = 2`, string(org))
	env.Exec(t, `ALTER TABLE audit_events ENABLE TRIGGER audit_events_immutable`)
	res, _ = a.Verify(ctx, 0, 0)
	if res.OK || res.FirstBadSeq != 2 {
		t.Fatalf("tamper not detected: %+v", res)
	}
	// Append outside a tenant is refused.
	db.System(context.Background(), "test", func(ctx context.Context, tx store.Tx) error {
		if _, err := a.Append(ctx, tx, audit.Event{Actor: audit.Actor{Type: audit.ActorSystem}, Action: "x"}); err == nil {
			t.Error("append without tenant")
		}
		return nil
	})
	var n int
	db.InTenant(ctx, func(ctx context.Context, tx store.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM outbox WHERE org_id = $1 AND topic = 'audit'`, string(org)).Scan(&n)
	})
	if n != 3 {
		t.Fatalf("outbox rows %d", n)
	}
}
