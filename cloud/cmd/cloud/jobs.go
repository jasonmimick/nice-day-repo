// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/redact"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/store"
)

// runMigrate: NICEDAY_DB_SECRET is the owner URL; the three login secrets say
// which logins to create or update (each optional).
func runMigrate(ctx context.Context, c config, cmd string, log *slog.Logger) error {
	prov, err := provider(ctx, c)
	if err != nil {
		return err
	}
	owner, err := secret(ctx, prov, c.DBSecret, "NICEDAY_DB_SECRET")
	if err != nil {
		return err
	}
	if cmd == "status" {
		st, err := store.Status(ctx, owner)
		if err != nil {
			return err
		}
		for _, s := range st {
			mark := "pending"
			if s.Applied {
				mark = "applied"
			}
			fmt.Printf("%-8s %s\n", mark, s.Version)
		}
		return nil
	}
	var urls [3]redact.Secret
	for i, n := range []struct{ name, what string }{
		{c.APIDBSecret, "NICEDAY_API_DB_SECRET"}, {c.WorkerDBSecret, "NICEDAY_WORKER_DB_SECRET"},
		{c.RetentionDBSecret, "NICEDAY_RETENTION_DB_SECRET"},
	} {
		if n.name == "" {
			continue
		}
		if urls[i], err = secret(ctx, prov, n.name, n.what); err != nil {
			return err
		}
	}
	if err := store.Migrate(ctx, owner, store.LoginsFor(urls[0], urls[1], urls[2]), log); err != nil {
		return err
	}
	log.Info("migrate: up to date")
	return nil
}

// runRetention deletes audit rows past each org's retention. It connects with
// its own login (a member of niceday_retention): the row policy lets it see only
// expired rows, and a trigger rejects any other delete. Batched to keep
// transactions short.
func runRetention(ctx context.Context, c config, log *slog.Logger) error {
	prov, err := provider(ctx, c)
	if err != nil {
		return err
	}
	name := c.DBSecret
	if c.RetentionDBSecret != "" {
		name = c.RetentionDBSecret // `cloud all` runs retention in-process
	}
	db, err := openDB(ctx, prov, name, "retention DB secret", store.Options{Logger: log, AllowRetention: true, MaxConns: 2})
	if err != nil {
		return err
	}
	defer db.Close()
	total := int64(0)
	for {
		var n int64
		err := db.System(ctx, "audit retention", func(ctx context.Context, tx store.Tx) error {
			var err error
			// Past retention (the policy and trigger enforce this too), and
			// already exported to every enabled sink and, if configured, to
			// our archive.
			n, err = tx.Exec(ctx, `DELETE FROM audit_events WHERE ctid IN (
				SELECT e.ctid FROM audit_events e
				WHERE e.time < now() - make_interval(days => audit_retention_days(e.org_id))
				  AND NOT EXISTS (SELECT 1 FROM audit_sinks s WHERE s.org_id = e.org_id AND s.enabled AND s.exported_seq < e.seq)
				  AND (NOT $1 OR EXISTS (SELECT 1 FROM audit_heads h WHERE h.org_id = e.org_id AND h.archived_seq >= e.seq))
				LIMIT 5000)`, c.AuditBucket != "")
			return err
		})
		if err != nil {
			return err
		}
		total += n
		if n < 5000 || ctx.Err() != nil {
			break
		}
	}
	log.Info("retention: deleted expired audit events", "count", total)
	return nil
}
