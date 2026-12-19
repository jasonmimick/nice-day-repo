// SPDX-License-Identifier: Apache-2.0

package billing

import (
	"context"
	"fmt"
	"time"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/store"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tenant"
)

// MonthStart is the first day of t's month, UTC.
func MonthStart(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// ActiveNodes counts distinct nodes with an accepted report in the month that
// starts at period, inside tx (the org's tenant transaction).
func ActiveNodes(ctx context.Context, tx store.Tx, period time.Time) (int, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT count(DISTINCT node_id) FROM node_activity
		WHERE org_id = $1 AND day >= $2::date AND day < ($2::date + interval '1 month')`, string(tx.Org()), period).Scan(&n)
	return n, err
}

// Meter records the org's active nodes for the period in usage_periods and
// reports them to p. The idempotency key is org:period:count, so a repeat with
// the same count is a no-op at the provider and a higher count is a new report
// (providers take the latest value for a period).
func Meter(ctx context.Context, db store.DB, p Provider, org tenant.OrgID, period time.Time) (Usage, error) {
	period = MonthStart(period)
	u := Usage{Org: org, PeriodStart: period}
	err := db.InTenant(tenant.WithOrg(ctx, org), func(ctx context.Context, tx store.Tx) error {
		n, err := ActiveNodes(ctx, tx, period)
		if err != nil {
			return err
		}
		u.ActiveNodes = n
		u.IdempotencyKey = fmt.Sprintf("%s:%s:%d", org, period.Format("2006-01"), n)
		_, err = tx.Exec(ctx, `INSERT INTO usage_periods (org_id, period, active_nodes) VALUES ($1, $2::date, $3)
			ON CONFLICT (org_id, period) DO UPDATE SET active_nodes = EXCLUDED.active_nodes`, string(org), period, n)
		return err
	})
	if err != nil {
		return u, err
	}
	if err := p.ReportUsage(ctx, u); err != nil {
		return u, err
	}
	err = db.InTenant(tenant.WithOrg(ctx, org), func(ctx context.Context, tx store.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE usage_periods SET reported_at = now(), provider_ref = $3 WHERE org_id = $1 AND period = $2::date`,
			string(org), period, p.Name())
		return err
	})
	return u, err
}
