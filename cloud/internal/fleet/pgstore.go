// SPDX-License-Identifier: Apache-2.0

package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/audit"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/policy"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/store"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tenant"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tokens"
)

// NodeTTL drops nodes from GET /v1/nodes after this long without a report, like
// the OSS server.
const NodeTTL = 7 * 24 * time.Hour

// PGStore implements Store (and AdminStore) on Postgres.
type PGStore struct {
	DB      store.DB
	Audit   audit.Appender
	PathKey PathKeyFunc
	Now     func() time.Time
}

var _ Store = (*PGStore)(nil)

func (s *PGStore) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// AuthenticateNode implements Store. The one pre-tenant lookup goes through the
// auth_node_token SECURITY DEFINER function; a miss still costs one hash compare.
func (s *PGStore) AuthenticateNode(ctx context.Context, tok string) (NodeIdentity, bool, error) {
	id, ok := tokens.ID(tokens.Node, tok)
	if !ok {
		tokens.Equal(tok, nil)
		return NodeIdentity{}, false, nil
	}
	var ni NodeIdentity
	var hash []byte
	var expires, validUntil, revoked *time.Time
	found := false
	err := s.DB.System(ctx, "auth_node_token", func(ctx context.Context, tx store.Tx) error {
		var org, fleet, node string
		err := tx.QueryRow(ctx, `SELECT org_id::text, fleet_id::text, node_id::text, node_name, sha256,
			expires_at, valid_until, revoked_at FROM auth_node_token($1)`, id).
			Scan(&org, &fleet, &node, &ni.Name, &hash, &expires, &validUntil, &revoked)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		ni.Org, ni.Fleet, ni.Node = tenant.OrgID(org), tenant.FleetID(fleet), tenant.NodeID(node)
		return nil
	})
	if err != nil {
		return NodeIdentity{}, false, err
	}
	match := tokens.Equal(tok, hash)
	if !found || !match {
		return NodeIdentity{}, false, nil
	}
	now := s.now()
	if revoked != nil || (expires != nil && !now.Before(*expires)) || (validUntil != nil && !now.Before(*validUntil)) {
		return NodeIdentity{}, false, nil
	}
	return ni, true, nil
}

// orgState is what ingest needs from the orgs row.
type orgState struct {
	forceObserve bool
	pathMode     string
}

func loadOrg(ctx context.Context, tx store.Tx) (orgState, error) {
	var o orgState
	err := tx.QueryRow(ctx, `SELECT force_observe, path_mode FROM orgs WHERE id = $1`, string(tx.Org())).Scan(&o.forceObserve, &o.pathMode)
	return o, err
}

// LoadPolicy reads the org default, the fleet override and the kill switch in
// tx. It is shared with the console API.
func LoadPolicy(ctx context.Context, tx store.Tx, fleet tenant.FleetID) (def policy.Policy, o policy.Override, force bool, err error) {
	org := string(tx.Org())
	err = tx.QueryRow(ctx, `SELECT p.mode, p.worktree_idle_hours, p.temp_idle_hours, p.branch_idle_hours,
		p.junk_idle_hours, p.lot_days, o.force_observe
		FROM org_policies p JOIN orgs o ON o.id = p.org_id WHERE p.org_id = $1`, org).
		Scan(&def.Mode, &def.WorktreeIdleHours, &def.TempIdleHours, &def.BranchIdleHours, &def.JunkIdleHours, &def.LotDays, &force)
	if err != nil {
		return
	}
	if fleet == "" {
		return
	}
	err = tx.QueryRow(ctx, `SELECT mode, worktree_idle_hours, temp_idle_hours, branch_idle_hours, junk_idle_hours, lot_days
		FROM fleet_policy_overrides WHERE org_id = $1 AND fleet_id = $2`, org, string(fleet)).
		Scan(&o.Mode, &o.WorktreeIdleHours, &o.TempIdleHours, &o.BranchIdleHours, &o.JunkIdleHours, &o.LotDays)
	if errors.Is(err, store.ErrNotFound) {
		err = nil
	}
	return
}

// EffectivePolicy implements Store.
func (s *PGStore) EffectivePolicy(ctx context.Context, fleet tenant.FleetID) (policy.Policy, error) {
	var p policy.Policy
	err := s.DB.InTenant(ctx, func(ctx context.Context, tx store.Tx) error {
		def, o, force, err := LoadPolicy(ctx, tx, fleet)
		p = policy.Effective(def, o, force)
		return err
	})
	return p, err
}

// tallyOf reads a verdict's tally from report totals.
func tallyOf(t map[string]Tally, k string) Tally { return t[k] }

// SaveReport implements Store. Everything for one report commits together.
func (s *PGStore) SaveReport(ctx context.Context, id NodeIdentity, r Report) error {
	ctx = tenant.WithOrg(ctx, id.Org)
	return s.DB.InTenant(ctx, func(ctx context.Context, tx store.Tx) error {
		org := string(id.Org)
		// Serialize reports per node and make sure the node is still live.
		var dummy string
		if err := tx.QueryRow(ctx, `SELECT id::text FROM nodes WHERE org_id = $1 AND id = $2 AND deleted_at IS NULL FOR UPDATE`,
			org, string(id.Node)).Scan(&dummy); err != nil {
			return err
		}
		os, err := loadOrg(ctx, tx)
		if err != nil {
			return err
		}
		var key []byte
		if s.PathKey != nil {
			key = s.PathKey(id.Org)
		}
		if os.pathMode != PathFull && len(key) == 0 {
			return errors.New("fleet: path_mode needs a path key, none configured")
		}
		red := redactor{mode: os.pathMode, key: key}
		now := r.Time

		// Agents of the previous report's items, for actions (Action has no agent).
		agentOf := map[string]string{}
		var prevItems []byte
		err = tx.QueryRow(ctx, `SELECT items FROM node_latest_reports WHERE org_id = $1 AND node_id = $2`, org, string(id.Node)).Scan(&prevItems)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if len(prevItems) > 0 {
			var prev []storedItem
			json.Unmarshal(prevItems, &prev)
			for _, it := range prev {
				if it.Agent == "" {
					continue
				}
				switch {
				case red.mode == PathFull && it.Path != "":
					agentOf[it.Path] = it.Agent
				case red.mode == PathHashed && it.PathHash != "":
					agentOf[it.PathHash] = it.Agent
				}
			}
		}

		items := make([]storedItem, 0, len(r.Items))
		type review struct {
			it   Item
			key  []byte
			hash []byte
		}
		var reviews []review
		for _, it := range r.Items {
			ri, h := red.item(it)
			items = append(items, storedItem{Item: ri, PathHash: hexOrEmpty(h)})
			if it.Verdict == "review" {
				reviews = append(reviews, review{ri, red.itemKey(it.Kind, it.Repo, it.Path), h})
			}
		}
		itemsJSON, _ := json.Marshal(items)
		totals := r.Totals
		if totals == nil {
			totals = map[string]Tally{}
		}
		totalsJSON, _ := json.Marshal(totals)
		if _, err := tx.Exec(ctx, `INSERT INTO node_latest_reports (org_id, node_id, fleet_id, received_at, mode, auth, totals, items)
			VALUES ($1, $2, $3, $4, $5, 'node', $6::jsonb, $7::jsonb)
			ON CONFLICT (org_id, node_id) DO UPDATE SET fleet_id = EXCLUDED.fleet_id, received_at = EXCLUDED.received_at,
			  mode = EXCLUDED.mode, auth = EXCLUDED.auth, totals = EXCLUDED.totals, items = EXCLUDED.items`,
			org, string(id.Node), string(id.Fleet), now, r.Mode, string(totalsJSON), string(itemsJSON)); err != nil {
			return err
		}
		tw, rv, kp, lt := tallyOf(totals, "tow"), tallyOf(totals, "review"), tallyOf(totals, "keep"), tallyOf(totals, "lot")
		if _, err := tx.Exec(ctx, `INSERT INTO report_summaries (org_id, fleet_id, node_id, received_at, mode,
			tow_count, tow_bytes, review_count, review_bytes, keep_count, keep_bytes, lot_count, lot_bytes)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
			org, string(id.Fleet), string(id.Node), now, r.Mode, tw.Count, tw.Bytes, rv.Count, rv.Bytes, kp.Count, kp.Bytes, lt.Count, lt.Bytes); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE nodes SET last_report_at = $3, last_mode = $4 WHERE org_id = $1 AND id = $2`,
			org, string(id.Node), now, r.Mode); err != nil {
			return err
		}

		for _, a := range r.Actions {
			n, err := tx.Exec(ctx, `INSERT INTO node_action_keys (org_id, node_id, lot_id, action, action_time, received_at)
				VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT DO NOTHING`,
				org, string(id.Node), a.ID, a.Action, a.Time, now)
			if err != nil {
				return err
			}
			if n == 0 {
				continue // a resend of an action already recorded
			}
			ra, h := red.action(a)
			agent := ""
			switch red.mode {
			case PathFull:
				agent = agentOf[a.Path]
			case PathHashed:
				agent = agentOf[hexOrEmpty(h)]
			}
			var pathArg, repoArg any
			if red.mode != PathNone {
				pathArg = ra.Path
				if ra.Repo != "" {
					repoArg = ra.Repo
				}
			}
			if _, err := tx.Exec(ctx, `INSERT INTO node_actions (org_id, fleet_id, node_id, received_at, action_time, action,
				lot_id, kind, path, path_hmac, repo, agent, bytes) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
				org, string(id.Fleet), string(id.Node), now, a.Time, a.Action, a.ID, a.Kind, pathArg, h, repoArg, agent, a.Bytes); err != nil {
				return err
			}
			data := map[string]any{"node": id.Name, "lot_id": a.ID, "kind": a.Kind, "bytes": a.Bytes,
				"action_time": a.Time.UTC().Format(time.RFC3339Nano)}
			if agent != "" {
				data["agent"] = agent
			}
			switch red.mode {
			case PathFull:
				data["path"] = a.Path
				if a.Repo != "" {
					data["repo"] = a.Repo
				}
			case PathHashed:
				data["path"], data["path_hash"] = ra.Path, hexOrEmpty(h)
			}
			if _, err := s.Audit.Append(ctx, tx, audit.Event{
				Actor:  audit.Actor{Type: audit.ActorNode, ID: string(id.Node), Label: id.Name},
				Action: "node." + a.Action, TargetType: "node", TargetID: string(id.Node), Fleet: id.Fleet, Data: data,
			}); err != nil {
				return err
			}
		}

		// Review backlog: the current set replaces the old one; first_seen_at stays.
		keys := make([][]byte, 0, len(reviews))
		for _, rv := range reviews {
			keys = append(keys, rv.key)
			var pathArg any
			if red.mode != PathNone {
				pathArg = rv.it.Path
			}
			var last any
			if !rv.it.Last.IsZero() {
				last = rv.it.Last
			}
			if _, err := tx.Exec(ctx, `INSERT INTO review_items (org_id, fleet_id, node_id, item_key, kind, path, path_hmac,
				repo, branch, agent, bytes, last_used, reason, first_seen_at, last_seen_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, nullif($8, ''), nullif($9, ''), $10, $11, $12, $13, $14, $14)
				ON CONFLICT (org_id, node_id, item_key) DO UPDATE SET fleet_id = EXCLUDED.fleet_id, kind = EXCLUDED.kind,
				  path = EXCLUDED.path, path_hmac = EXCLUDED.path_hmac, repo = EXCLUDED.repo, branch = EXCLUDED.branch,
				  agent = EXCLUDED.agent, bytes = EXCLUDED.bytes, last_used = EXCLUDED.last_used, reason = EXCLUDED.reason,
				  last_seen_at = EXCLUDED.last_seen_at`,
				org, string(id.Fleet), string(id.Node), rv.key, rv.it.Kind, pathArg, rv.hash, rv.it.Repo, rv.it.Branch,
				rv.it.Agent, rv.it.Bytes, last, rv.it.Reason, now); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM review_items WHERE org_id = $1 AND node_id = $2 AND NOT (item_key = ANY($3::bytea[]))`,
			org, string(id.Node), keys); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO node_activity (org_id, node_id, day) VALUES ($1, $2, $3::date) ON CONFLICT DO NOTHING`,
			org, string(id.Node), now.Format("2006-01-02"))
		return err
	})
}

// storedItem is an Item as kept in node_latest_reports.items: after path_mode
// redaction, plus the path HMAC in hashed mode.
type storedItem struct {
	Item
	PathHash string `json:"path_hash,omitempty"`
}

// PolicyPatch is the OSS PUT /v1/policy body: fields left out keep their value.
type PolicyPatch struct {
	Mode              *string `json:"mode"`
	WorktreeIdleHours *int    `json:"worktree_idle_hours"`
	TempIdleHours     *int    `json:"temp_idle_hours"`
	BranchIdleHours   *int    `json:"branch_idle_hours"`
	JunkIdleHours     *int    `json:"junk_idle_hours"`
	LotDays           *int    `json:"lot_days"`
}

// SaveOverride writes a fleet override in tx (shared with the console API).
func SaveOverride(ctx context.Context, tx store.Tx, fleet tenant.FleetID, o policy.Override, by string) error {
	_, err := tx.Exec(ctx, `INSERT INTO fleet_policy_overrides (org_id, fleet_id, mode, worktree_idle_hours, temp_idle_hours,
		branch_idle_hours, junk_idle_hours, lot_days, updated_at, updated_by) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, now(), $9)
		ON CONFLICT (org_id, fleet_id) DO UPDATE SET mode = EXCLUDED.mode, worktree_idle_hours = EXCLUDED.worktree_idle_hours,
		  temp_idle_hours = EXCLUDED.temp_idle_hours, branch_idle_hours = EXCLUDED.branch_idle_hours,
		  junk_idle_hours = EXCLUDED.junk_idle_hours, lot_days = EXCLUDED.lot_days, updated_at = now(), updated_by = EXCLUDED.updated_by`,
		string(tx.Org()), string(fleet), o.Mode, o.WorktreeIdleHours, o.TempIdleHours, o.BranchIdleHours, o.JunkIdleHours, o.LotDays, by)
	return err
}

// PatchFleetPolicy applies an OSS-style patch to the fleet's override: each
// field present is clamped and set; fields left out keep their override value.
// Mode: anything other than "tow" is observe, so an off switch always works.
func (s *PGStore) PatchFleetPolicy(ctx context.Context, fleet tenant.FleetID, p PolicyPatch, actor audit.Actor, ip, ua string) (policy.Policy, error) {
	var eff policy.Policy
	err := s.DB.InTenant(ctx, func(ctx context.Context, tx store.Tx) error {
		def, o, force, err := LoadPolicy(ctx, tx, fleet)
		if err != nil {
			return err
		}
		before := o
		cur := policy.Effective(def, o, false)
		apply := func(dst *int, src *int) {
			if src != nil {
				*dst = *src
			}
		}
		if p.Mode != nil {
			cur.Mode = *p.Mode
		}
		apply(&cur.WorktreeIdleHours, p.WorktreeIdleHours)
		apply(&cur.TempIdleHours, p.TempIdleHours)
		apply(&cur.BranchIdleHours, p.BranchIdleHours)
		apply(&cur.JunkIdleHours, p.JunkIdleHours)
		apply(&cur.LotDays, p.LotDays)
		c := cur.Clamp()
		if p.Mode != nil {
			o.Mode = &c.Mode
		}
		if p.WorktreeIdleHours != nil {
			o.WorktreeIdleHours = &c.WorktreeIdleHours
		}
		if p.TempIdleHours != nil {
			o.TempIdleHours = &c.TempIdleHours
		}
		if p.BranchIdleHours != nil {
			o.BranchIdleHours = &c.BranchIdleHours
		}
		if p.JunkIdleHours != nil {
			o.JunkIdleHours = &c.JunkIdleHours
		}
		if p.LotDays != nil {
			o.LotDays = &c.LotDays
		}
		if err := SaveOverride(ctx, tx, fleet, o, actor.Type+":"+actor.ID); err != nil {
			return err
		}
		eff = policy.Effective(def, o, force)
		_, err = s.Audit.Append(ctx, tx, audit.Event{Actor: actor, Action: "policy.update", TargetType: "fleet",
			TargetID: string(fleet), Fleet: fleet, IP: ip, UserAgent: ua,
			Data: map[string]any{"via": "v1", "before": before, "after": o, "effective": eff}})
		return err
	})
	return eff, err
}

// LatestReports returns the latest report of each live node in fleet that
// reported within NodeTTL, as the OSS GET /v1/nodes does.
func (s *PGStore) LatestReports(ctx context.Context, fleet tenant.FleetID) ([]Report, error) {
	out := []Report{}
	err := s.DB.InTenant(ctx, func(ctx context.Context, tx store.Tx) error {
		rows, err := tx.Query(ctx, `SELECT n.name, r.mode, r.received_at, r.auth, r.totals, r.items
			FROM node_latest_reports r JOIN nodes n ON n.org_id = r.org_id AND n.id = r.node_id
			WHERE r.org_id = $1 AND n.fleet_id = $2 AND n.deleted_at IS NULL AND r.received_at > $3
			ORDER BY n.name`, string(tx.Org()), string(fleet), s.now().Add(-NodeTTL))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r Report
			var totals, items []byte
			if err := rows.Scan(&r.Node, &r.Mode, &r.Time, &r.Auth, &totals, &items); err != nil {
				return err
			}
			r.Time = r.Time.UTC()
			json.Unmarshal(totals, &r.Totals)
			json.Unmarshal(items, &r.Items)
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}
