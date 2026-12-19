// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"encoding/hex"
	"net/http"
	"strconv"
	"time"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity/rbac"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/metrics"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/store"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tenant"
)

// scopeFromQuery resolves an optional ?fleet= slug against what p may read.
// It returns all=true for the whole org, or the fleet ids to restrict to.
func scopeFromQuery(ctx context.Context, tx store.Tx, p identity.Principal, slug string) (all bool, ids []tenant.FleetID, err error) {
	if slug != "" {
		f, err := loadFleet(ctx, tx, p, slug, rbac.ReadFleet)
		if err != nil {
			return false, nil, err
		}
		return false, []tenant.FleetID{f.ID}, nil
	}
	all, ids = fleetScope(p, rbac.ReadFleet)
	if !all && len(ids) == 0 {
		return false, nil, forbidden()
	}
	return all, ids, nil
}

type reviewOut struct {
	Node        string     `json:"node"`
	Fleet       string     `json:"fleet"`
	Kind        string     `json:"kind"`
	Path        *string    `json:"path,omitempty"`
	PathHash    string     `json:"path_hash,omitempty"`
	Repo        string     `json:"repo,omitempty"`
	Branch      string     `json:"branch,omitempty"`
	Agent       string     `json:"agent"`
	Bytes       int64      `json:"bytes"`
	LastUsed    *time.Time `json:"last_used,omitempty"`
	Reason      string     `json:"reason"`
	FirstSeenAt time.Time  `json:"first_seen_at"`
}

func (a *API) reviewItems(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	q := r.URL.Query()
	limit, err := limitOf(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	cur, err := decCursor(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	offset := 0
	if cur != "" {
		if offset, err = strconv.Atoi(cur); err != nil || offset < 0 || offset > 1_000_000 {
			a.fail(w, r, invalid("bad cursor"))
			return
		}
	}
	order := `i.bytes DESC, i.node_id, i.item_key`
	switch q.Get("sort") {
	case "", "bytes":
	case "age":
		order = `i.first_seen_at, i.node_id, i.item_key`
	default:
		a.fail(w, r, invalid("sort must be bytes or age"))
		return
	}
	agent, hasAgent := q.Get("agent"), q.Has("agent")
	if agent == "unknown" {
		agent = ""
	}
	out := struct {
		Items      []reviewOut      `json:"items"`
		Total      tally            `json:"total"`
		ByAgent    map[string]tally `json:"by_agent"`
		NextCursor string           `json:"next_cursor,omitempty"`
	}{Items: []reviewOut{}, ByAgent: map[string]tally{}}
	err = a.c.DB.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		all, ids, err := scopeFromQuery(ctx, tx, p, q.Get("fleet"))
		if err != nil {
			return err
		}
		org := string(tx.Org())
		where := `i.org_id = $1 AND ($2 OR i.fleet_id::text = ANY($3::text[])) AND (NOT $4 OR i.agent = $5)`
		args := []any{org, all, fleetIDs(ids), hasAgent, agent}
		rows, err := tx.Query(ctx, `SELECT CASE WHEN i.agent = '' THEN 'unknown' ELSE i.agent END, count(*), coalesce(sum(i.bytes), 0)
			FROM review_items i WHERE `+where+` GROUP BY 1`, args...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var k string
			var t tally
			if err := rows.Scan(&k, &t.Count, &t.Bytes); err != nil {
				rows.Close()
				return err
			}
			out.ByAgent[k] = t
			out.Total.Count += t.Count
			out.Total.Bytes += t.Bytes
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT n.name, f.slug, i.kind, i.path, i.path_hmac, coalesce(i.repo, ''), coalesce(i.branch, ''),
			i.agent, i.bytes, i.last_used, i.reason, i.first_seen_at
			FROM review_items i JOIN nodes n ON n.org_id = i.org_id AND n.id = i.node_id
			JOIN fleets f ON f.org_id = i.org_id AND f.id = i.fleet_id
			WHERE `+where+` AND n.deleted_at IS NULL AND f.deleted_at IS NULL
			ORDER BY `+order+` OFFSET $6 LIMIT $7`, append(args, offset, limit+1)...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var it reviewOut
			var hm []byte
			var last *time.Time
			if err := rows.Scan(&it.Node, &it.Fleet, &it.Kind, &it.Path, &hm, &it.Repo, &it.Branch, &it.Agent, &it.Bytes,
				&last, &it.Reason, &it.FirstSeenAt); err != nil {
				return err
			}
			if hm != nil {
				it.PathHash = hex.EncodeToString(hm)
			}
			it.LastUsed = ptrTime(last)
			it.FirstSeenAt = it.FirstSeenAt.UTC()
			out.Items = append(out.Items, it)
		}
		if len(out.Items) > limit {
			out.Items = out.Items[:limit]
			out.NextCursor = encCursor(strconv.Itoa(offset + limit))
		}
		return rows.Err()
	})
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, 200, out)
}

func (a *API) getMetrics(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	q := r.URL.Query()
	from, err1 := time.Parse("2006-01-02", q.Get("from"))
	to, err2 := time.Parse("2006-01-02", q.Get("to"))
	if err1 != nil || err2 != nil || to.Before(from) || to.Sub(from) > 400*24*time.Hour {
		a.fail(w, r, invalid("from and to are required dates (YYYY-MM-DD), to >= from, at most 400 days apart"))
		return
	}
	gb := q.Get("group_by")
	switch gb {
	case "", metrics.ByDay, metrics.ByFleet, metrics.ByNode, metrics.ByAgent:
	default:
		a.fail(w, r, invalid("group_by must be day, fleet, node or agent"))
		return
	}
	mq := metrics.Query{From: from, To: to.Add(24 * time.Hour), GroupBy: gb}
	err := a.c.DB.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		all, ids, err := scopeFromQuery(ctx, tx, p, q.Get("fleet"))
		if err != nil {
			return err
		}
		if !all {
			if len(ids) != 1 {
				return invalid("pass ?fleet= : your access covers more than one fleet but not the whole org")
			}
			mq.Fleet = ids[0]
		}
		return nil
	})
	if err != nil {
		a.fail(w, r, err)
		return
	}
	if a.c.Metrics == nil {
		a.fail(w, r, &httpErr{http.StatusNotImplemented, "not_implemented", "metrics are not configured"})
		return
	}
	s, pts, err := a.c.Metrics.Metrics(r.Context(), mq)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, 200, map[string]any{"summary": s, "series": pts})
}
