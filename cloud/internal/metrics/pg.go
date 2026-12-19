// SPDX-License-Identifier: Apache-2.0

package metrics

import (
	"context"
	"fmt"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/store"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tenant"
)

// PG reads metrics from Postgres.
type PG struct{ DB store.DB }

var _ Reader = (*PG)(nil)

// Metrics implements Reader. Actions are counted by action_time in [From, To);
// latest-state numbers (impounded, ready to tow, review, towing nodes) are as of
// now. Reclaimed is crush bytes only (I6).
func (m *PG) Metrics(ctx context.Context, q Query) (Summary, []Point, error) {
	var s Summary
	points := []Point{}
	var keyExpr, join string
	switch q.GroupBy {
	case "", ByDay:
		keyExpr = `to_char(a.action_time AT TIME ZONE 'UTC', 'YYYY-MM-DD')`
	case ByFleet:
		keyExpr, join = `f.slug`, `JOIN fleets f ON f.org_id = a.org_id AND f.id = a.fleet_id`
	case ByNode:
		keyExpr, join = `n.name`, `JOIN nodes n ON n.org_id = a.org_id AND n.id = a.node_id`
	case ByAgent:
		keyExpr = `CASE WHEN a.agent = '' THEN 'unknown' ELSE a.agent END`
	default:
		return s, nil, fmt.Errorf("metrics: bad group_by %q", q.GroupBy)
	}
	err := m.DB.InTenant(ctx, func(ctx context.Context, tx store.Tx) error {
		org := string(tx.Org())
		var fleet any
		if q.Fleet != "" {
			fleet = string(q.Fleet)
		}
		if err := tx.QueryRow(ctx, `SELECT
			coalesce(sum(bytes) FILTER (WHERE action = 'crush'), 0),
			count(*) FILTER (WHERE action = 'tow'), coalesce(sum(bytes) FILTER (WHERE action = 'tow'), 0),
			count(*) FILTER (WHERE action = 'crush'), coalesce(sum(bytes) FILTER (WHERE action = 'crush'), 0)
			FROM node_actions WHERE org_id = $1 AND ($2::uuid IS NULL OR fleet_id = $2::uuid)
			AND action_time >= $3 AND action_time < $4`, org, fleet, q.From, q.To).
			Scan(&s.ReclaimedBytes, &s.Towed.Count, &s.Towed.Bytes, &s.Crushed.Count, &s.Crushed.Bytes); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT
			coalesce(sum((r.totals->'lot'->>'bytes')::bigint), 0),
			coalesce(sum((r.totals->'tow'->>'count')::bigint), 0), coalesce(sum((r.totals->'tow'->>'bytes')::bigint), 0),
			count(*) FILTER (WHERE n.last_mode = 'tow')
			FROM node_latest_reports r JOIN nodes n ON n.org_id = r.org_id AND n.id = r.node_id
			WHERE r.org_id = $1 AND n.deleted_at IS NULL AND ($2::uuid IS NULL OR n.fleet_id = $2::uuid)`, org, fleet).
			Scan(&s.ImpoundedBytes, &s.ReadyToTow.Count, &s.ReadyToTow.Bytes, &s.TowingNodes); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT count(*), coalesce(sum(bytes), 0) FROM review_items
			WHERE org_id = $1 AND ($2::uuid IS NULL OR fleet_id = $2::uuid)`, org, fleet).Scan(&s.Review.Count, &s.Review.Bytes); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT count(DISTINCT a.node_id) FROM node_activity a
			JOIN nodes n ON n.org_id = a.org_id AND n.id = a.node_id
			WHERE a.org_id = $1 AND ($2::uuid IS NULL OR n.fleet_id = $2::uuid) AND a.day >= $3::date AND a.day < $4::date`,
			org, fleet, q.From, q.To).Scan(&s.ActiveNodes); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT `+keyExpr+` AS k,
			count(*) FILTER (WHERE a.action = 'tow'), coalesce(sum(a.bytes) FILTER (WHERE a.action = 'tow'), 0),
			count(*) FILTER (WHERE a.action = 'crush'), coalesce(sum(a.bytes) FILTER (WHERE a.action = 'crush'), 0)
			FROM node_actions a `+join+`
			WHERE a.org_id = $1 AND ($2::uuid IS NULL OR a.fleet_id = $2::uuid) AND a.action_time >= $3 AND a.action_time < $4
			GROUP BY 1 ORDER BY 1 LIMIT 1000`, org, fleet, q.From, q.To)
		if err != nil {
			return err
		}
		idx := map[string]int{}
		for rows.Next() {
			var p Point
			if err := rows.Scan(&p.Key, &p.Towed.Count, &p.Towed.Bytes, &p.Crushed.Count, &p.Crushed.Bytes); err != nil {
				rows.Close()
				return err
			}
			idx[p.Key] = len(points)
			points = append(points, p)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		// Review backlog per key (not per day: it is current state).
		var rkey, rjoin string
		switch q.GroupBy {
		case ByFleet:
			rkey, rjoin = `f.slug`, `JOIN fleets f ON f.org_id = i.org_id AND f.id = i.fleet_id`
		case ByNode:
			rkey, rjoin = `n.name`, `JOIN nodes n ON n.org_id = i.org_id AND n.id = i.node_id`
		case ByAgent:
			rkey = `CASE WHEN i.agent = '' THEN 'unknown' ELSE i.agent END`
		default:
			return nil
		}
		rows, err = tx.Query(ctx, `SELECT `+rkey+`, count(*), coalesce(sum(i.bytes), 0) FROM review_items i `+rjoin+`
			WHERE i.org_id = $1 AND ($2::uuid IS NULL OR i.fleet_id = $2::uuid) GROUP BY 1 ORDER BY 1 LIMIT 1000`, org, fleet)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k string
			var t Tally
			if err := rows.Scan(&k, &t.Count, &t.Bytes); err != nil {
				return err
			}
			if i, ok := idx[k]; ok {
				points[i].Review = t
			} else {
				points = append(points, Point{Key: k, Review: t})
			}
		}
		return rows.Err()
	})
	return s, points, err
}

var _ = tenant.FleetID("")
