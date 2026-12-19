// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/fleet"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity/rbac"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/policy"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/store"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tenant"
)

type orgOut struct {
	ID                 string `json:"id"`
	Slug               string `json:"slug"`
	Name               string `json:"name"`
	Region             string `json:"region"`
	Plan               string `json:"plan"`
	ForceObserve       bool   `json:"force_observe"`
	PathMode           string `json:"path_mode"`
	SSOEnforced        bool   `json:"sso_enforced"`
	AuditRetentionDays int    `json:"audit_retention_days"`
	IngestURL          string `json:"ingest_url,omitempty"`
}

func (a *API) loadOrg(ctx context.Context, tx store.Tx) (orgOut, error) {
	var o orgOut
	err := tx.QueryRow(ctx, `SELECT id::text, slug, name, region, plan, force_observe, path_mode, sso_enforced, audit_retention_days
		FROM orgs WHERE id = $1 AND deleted_at IS NULL`, string(tx.Org())).
		Scan(&o.ID, &o.Slug, &o.Name, &o.Region, &o.Plan, &o.ForceObserve, &o.PathMode, &o.SSOEnforced, &o.AuditRetentionDays)
	o.IngestURL = a.c.IngestURL
	return o, err
}

// GET /orgs/{org}: any member or key of the org (it names no fleet data).
func (a *API) getOrg(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	var o orgOut
	err := a.c.DB.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) (err error) {
		o, err = a.loadOrg(ctx, tx)
		return err
	})
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, 200, o)
}

type orgPatch struct {
	Name               *string `json:"name"`
	ForceObserve       *bool   `json:"force_observe"`
	PathMode           *string `json:"path_mode"`
	AuditRetentionDays *int    `json:"audit_retention_days"`
}

// PATCH /orgs/{org}: name, force_observe, path_mode need policy.write (owner,
// admin); audit_retention_days needs org.admin (owner). sso_enforced is not
// here: it belongs to PUT .../sso (builder D).
func (a *API) patchOrg(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	var in orgPatch
	if !decode(w, r, &in, true) {
		return
	}
	if (in.Name != nil || in.ForceObserve != nil || in.PathMode != nil) && !p.Can(rbac.WritePolicy, "") {
		a.fail(w, r, forbidden())
		return
	}
	if in.AuditRetentionDays != nil && !p.Can(rbac.ManageOrg, "") {
		a.fail(w, r, forbidden())
		return
	}
	if in.Name != nil && (strings.TrimSpace(*in.Name) == "" || len(*in.Name) > 200) {
		a.fail(w, r, invalid("name must be 1-200 characters"))
		return
	}
	if in.PathMode != nil && *in.PathMode != fleet.PathFull && *in.PathMode != fleet.PathHashed && *in.PathMode != fleet.PathNone {
		a.fail(w, r, invalid("path_mode must be full, hashed or none"))
		return
	}
	if in.PathMode != nil && *in.PathMode != fleet.PathFull && !a.c.PathKey {
		a.fail(w, r, invalid("path_mode hashed or none needs a path key on this server (NICEDAY_PATH_KEY_SECRET)"))
		return
	}
	if in.AuditRetentionDays != nil && (*in.AuditRetentionDays < 90 || *in.AuditRetentionDays > 2557) {
		a.fail(w, r, invalid("audit_retention_days must be 90-2557"))
		return
	}
	var o orgOut
	err := a.c.DB.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		before, err := a.loadOrg(ctx, tx)
		if err != nil {
			return err
		}
		org := string(tx.Org())
		if _, err := tx.Exec(ctx, `UPDATE orgs SET name = coalesce($2, name), force_observe = coalesce($3, force_observe),
			path_mode = coalesce($4, path_mode), audit_retention_days = coalesce($5, audit_retention_days) WHERE id = $1`,
			org, in.Name, in.ForceObserve, in.PathMode, in.AuditRetentionDays); err != nil {
			return err
		}
		if o, err = a.loadOrg(ctx, tx); err != nil {
			return err
		}
		if in.ForceObserve != nil && *in.ForceObserve != before.ForceObserve {
			if _, err := a.c.Audit.Append(ctx, tx, a.event(r, p, "org.kill_switch", "org", org, "",
				map[string]any{"force_observe": o.ForceObserve})); err != nil {
				return err
			}
		}
		changed := map[string]any{}
		if in.Name != nil && *in.Name != before.Name {
			changed["name"] = map[string]any{"before": before.Name, "after": o.Name}
		}
		if in.PathMode != nil && *in.PathMode != before.PathMode {
			changed["path_mode"] = map[string]any{"before": before.PathMode, "after": o.PathMode}
		}
		if in.AuditRetentionDays != nil && *in.AuditRetentionDays != before.AuditRetentionDays {
			changed["audit_retention_days"] = map[string]any{"before": before.AuditRetentionDays, "after": o.AuditRetentionDays}
		}
		if len(changed) > 0 {
			_, err = a.c.Audit.Append(ctx, tx, a.event(r, p, "org.update", "org", org, "", changed))
		}
		return err
	})
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, 200, o)
}

// --- fleets ------------------------------------------------------------------

type fleetOut struct {
	ID            string           `json:"id"`
	Slug          string           `json:"slug"`
	Name          string           `json:"name"`
	NodeCount     int              `json:"node_count"`
	HasOverride   bool             `json:"has_override"`
	EffectiveMode string           `json:"effective_mode"`
	Totals        map[string]tally `json:"totals"`
	CreatedAt     time.Time        `json:"created_at"`
}

type tally struct {
	Count int64 `json:"count"`
	Bytes int64 `json:"bytes"`
}

var fleetSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

func fleetDetail(ctx context.Context, tx store.Tx, f fleetRow) (fleetOut, error) {
	org := string(tx.Org())
	out := fleetOut{ID: string(f.ID), Slug: f.Slug, Name: f.Name, CreatedAt: f.CreatedAt.UTC(), Totals: map[string]tally{}}
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM nodes WHERE org_id = $1 AND fleet_id = $2 AND deleted_at IS NULL`,
		org, string(f.ID)).Scan(&out.NodeCount); err != nil {
		return out, err
	}
	def, o, force, err := fleet.LoadPolicy(ctx, tx, f.ID)
	if err != nil {
		return out, err
	}
	out.HasOverride = o != (policy.Override{})
	out.EffectiveMode = policy.Effective(def, o, force).Mode
	rows, err := tx.Query(ctx, `SELECT k, sum((v->>'count')::bigint), sum((v->>'bytes')::bigint)
		FROM node_latest_reports r JOIN nodes n ON n.org_id = r.org_id AND n.id = r.node_id,
		     jsonb_each(r.totals) AS t(k, v)
		WHERE r.org_id = $1 AND n.fleet_id = $2 AND n.deleted_at IS NULL GROUP BY k`, org, string(f.ID))
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var t tally
		if err := rows.Scan(&k, &t.Count, &t.Bytes); err != nil {
			return out, err
		}
		out.Totals[k] = t
	}
	return out, rows.Err()
}

func (a *API) listFleets(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	all, ids := fleetScope(p, rbac.ReadFleet)
	if !all && len(ids) == 0 {
		a.fail(w, r, forbidden())
		return
	}
	limit, err := limitOf(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	after, err := decCursor(r)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	out := struct {
		Items      []fleetOut `json:"items"`
		NextCursor string     `json:"next_cursor,omitempty"`
	}{Items: []fleetOut{}}
	err = a.c.DB.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id::text, slug, name, created_at FROM fleets
			WHERE org_id = $1 AND deleted_at IS NULL AND slug > $2 AND ($3 OR id::text = ANY($4::text[]))
			ORDER BY slug LIMIT $5`, string(tx.Org()), after, all, fleetIDs(ids), limit+1)
		if err != nil {
			return err
		}
		var fs []fleetRow
		for rows.Next() {
			var f fleetRow
			var id string
			if err := rows.Scan(&id, &f.Slug, &f.Name, &f.CreatedAt); err != nil {
				rows.Close()
				return err
			}
			f.ID = tenant.FleetID(id)
			fs = append(fs, f)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(fs) > limit {
			fs = fs[:limit]
			out.NextCursor = encCursor(fs[limit-1].Slug)
		}
		for _, f := range fs {
			d, err := fleetDetail(ctx, tx, f)
			if err != nil {
				return err
			}
			out.Items = append(out.Items, d)
		}
		return nil
	})
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, 200, out)
}

func (a *API) createFleet(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	if !p.Can(rbac.WriteFleet, "") {
		a.fail(w, r, forbidden())
		return
	}
	var in struct {
		Slug string `json:"slug"`
		Name string `json:"name"`
	}
	if !decode(w, r, &in, true) {
		return
	}
	if !fleetSlug.MatchString(in.Slug) {
		a.fail(w, r, invalid("slug must match ^[a-z0-9][a-z0-9-]{0,62}$"))
		return
	}
	if strings.TrimSpace(in.Name) == "" || len(in.Name) > 200 {
		a.fail(w, r, invalid("name must be 1-200 characters"))
		return
	}
	var out fleetOut
	err := a.c.DB.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		var plan string
		if err := tx.QueryRow(ctx, `SELECT plan FROM orgs WHERE id = $1 FOR UPDATE`, string(tx.Org())).Scan(&plan); err != nil {
			return err
		}
		if plan == "free" {
			var n int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM fleets WHERE org_id = $1 AND deleted_at IS NULL`, string(tx.Org())).Scan(&n); err != nil {
				return err
			}
			if n >= 1 {
				return &httpErr{http.StatusPaymentRequired, "plan_limit", "the Free plan has one fleet"}
			}
		}
		var f fleetRow
		var id string
		if err := tx.QueryRow(ctx, `INSERT INTO fleets (org_id, slug, name) VALUES ($1, $2, $3) RETURNING id::text, slug, name, created_at`,
			string(tx.Org()), in.Slug, in.Name).Scan(&id, &f.Slug, &f.Name, &f.CreatedAt); err != nil {
			return err
		}
		f.ID = tenant.FleetID(id)
		if _, err := a.c.Audit.Append(ctx, tx, a.event(r, p, "fleet.create", "fleet", id, f.ID,
			map[string]any{"slug": f.Slug, "name": f.Name})); err != nil {
			return err
		}
		var err error
		out, err = fleetDetail(ctx, tx, f)
		return err
	})
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, 201, out)
}

func (a *API) getFleet(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	var out fleetOut
	err := a.c.DB.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		f, err := loadFleet(ctx, tx, p, r.PathValue("fleet"), rbac.ReadFleet)
		if err != nil {
			return err
		}
		out, err = fleetDetail(ctx, tx, f)
		return err
	})
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, 200, out)
}

func (a *API) patchFleet(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	var in struct {
		Name *string `json:"name"`
	}
	if !decode(w, r, &in, true) {
		return
	}
	if in.Name != nil && (strings.TrimSpace(*in.Name) == "" || len(*in.Name) > 200) {
		a.fail(w, r, invalid("name must be 1-200 characters"))
		return
	}
	var out fleetOut
	err := a.c.DB.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		f, err := loadFleet(ctx, tx, p, r.PathValue("fleet"), rbac.WriteFleet)
		if err != nil {
			return err
		}
		if in.Name != nil && *in.Name != f.Name {
			if _, err := tx.Exec(ctx, `UPDATE fleets SET name = $3 WHERE org_id = $1 AND id = $2`, string(tx.Org()), string(f.ID), *in.Name); err != nil {
				return err
			}
			if _, err := a.c.Audit.Append(ctx, tx, a.event(r, p, "fleet.update", "fleet", string(f.ID), f.ID,
				map[string]any{"name": map[string]any{"before": f.Name, "after": *in.Name}})); err != nil {
				return err
			}
			f.Name = *in.Name
		}
		out, err = fleetDetail(ctx, tx, f)
		return err
	})
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, 200, out)
}

// DELETE: soft delete; revokes the fleet's node tokens and fleet-scoped keys.
func (a *API) deleteFleet(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	err := a.c.DB.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		f, err := loadFleet(ctx, tx, p, r.PathValue("fleet"), rbac.WriteFleet)
		if err != nil {
			return err
		}
		org := string(tx.Org())
		if _, err := tx.Exec(ctx, `UPDATE fleets SET deleted_at = now() WHERE org_id = $1 AND id = $2`, org, string(f.ID)); err != nil {
			return err
		}
		toks, err := tx.Exec(ctx, `UPDATE node_tokens SET revoked_at = now() WHERE org_id = $1 AND fleet_id = $2 AND revoked_at IS NULL`, org, string(f.ID))
		if err != nil {
			return err
		}
		keys, err := tx.Exec(ctx, `UPDATE api_keys SET revoked_at = now() WHERE org_id = $1 AND fleet_id = $2 AND revoked_at IS NULL`, org, string(f.ID))
		if err != nil {
			return err
		}
		_, err = a.c.Audit.Append(ctx, tx, a.event(r, p, "fleet.delete", "fleet", string(f.ID), f.ID,
			map[string]any{"slug": f.Slug, "node_tokens_revoked": toks, "api_keys_revoked": keys}))
		return err
	})
	if err != nil {
		a.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- policy ------------------------------------------------------------------

func (a *API) getOrgPolicy(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	if all, ids := fleetScope(p, rbac.ReadFleet); !all && len(ids) == 0 {
		a.fail(w, r, forbidden())
		return
	}
	var def policy.Policy
	err := a.c.DB.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) (err error) {
		def, _, _, err = fleet.LoadPolicy(ctx, tx, "")
		return err
	})
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, 200, def)
}

// policyIn detects missing fields; all six are required on PUT.
type policyIn struct {
	Mode              *string `json:"mode"`
	WorktreeIdleHours *int    `json:"worktree_idle_hours"`
	TempIdleHours     *int    `json:"temp_idle_hours"`
	BranchIdleHours   *int    `json:"branch_idle_hours"`
	JunkIdleHours     *int    `json:"junk_idle_hours"`
	LotDays           *int    `json:"lot_days"`
}

func (a *API) putOrgPolicy(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	if !p.Can(rbac.WritePolicy, "") {
		a.fail(w, r, forbidden())
		return
	}
	var in policyIn
	if !decode(w, r, &in, true) {
		return
	}
	if in.Mode == nil || in.WorktreeIdleHours == nil || in.TempIdleHours == nil || in.BranchIdleHours == nil ||
		in.JunkIdleHours == nil || in.LotDays == nil {
		a.fail(w, r, invalid("all six policy fields are required"))
		return
	}
	if *in.Mode != policy.Observe && *in.Mode != policy.Tow {
		a.fail(w, r, invalid("mode must be observe or tow"))
		return
	}
	np := policy.Policy{Mode: *in.Mode, WorktreeIdleHours: *in.WorktreeIdleHours, TempIdleHours: *in.TempIdleHours,
		BranchIdleHours: *in.BranchIdleHours, JunkIdleHours: *in.JunkIdleHours, LotDays: *in.LotDays}.Clamp()
	err := a.c.DB.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		before, _, _, err := fleet.LoadPolicy(ctx, tx, "")
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE org_policies SET mode = $2, worktree_idle_hours = $3, temp_idle_hours = $4,
			branch_idle_hours = $5, junk_idle_hours = $6, lot_days = $7, updated_at = now(), updated_by = $8 WHERE org_id = $1`,
			string(tx.Org()), np.Mode, np.WorktreeIdleHours, np.TempIdleHours, np.BranchIdleHours, np.JunkIdleHours, np.LotDays,
			p.Kind+":"+p.ID); err != nil {
			return err
		}
		_, err = a.c.Audit.Append(ctx, tx, a.event(r, p, "policy.update", "org", string(tx.Org()), "",
			map[string]any{"scope": "org_default", "before": before, "after": np}))
		return err
	})
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, 200, np)
}

type fleetPolicyOut struct {
	OrgDefault   policy.Policy   `json:"org_default"`
	Override     policy.Override `json:"override"`
	Effective    policy.Policy   `json:"effective"`
	ForceObserve bool            `json:"force_observe"`
}

func fleetPolicy(ctx context.Context, tx store.Tx, f tenant.FleetID) (fleetPolicyOut, error) {
	def, o, force, err := fleet.LoadPolicy(ctx, tx, f)
	return fleetPolicyOut{OrgDefault: def, Override: o, Effective: policy.Effective(def, o, force), ForceObserve: force}, err
}

func (a *API) getFleetPolicy(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	var out fleetPolicyOut
	err := a.c.DB.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		f, err := loadFleet(ctx, tx, p, r.PathValue("fleet"), rbac.ReadFleet)
		if err != nil {
			return err
		}
		out, err = fleetPolicy(ctx, tx, f.ID)
		return err
	})
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, 200, out)
}

func validOverride(o policy.Override) error {
	if o.Mode != nil && *o.Mode != policy.Observe && *o.Mode != policy.Tow {
		return invalid("mode must be observe, tow or null")
	}
	for _, h := range []*int{o.WorktreeIdleHours, o.TempIdleHours, o.BranchIdleHours, o.JunkIdleHours} {
		if h != nil && (*h < policy.MinHours || *h > policy.MaxHours) {
			return invalid("idle hours must be 1-87600 or null")
		}
	}
	if o.LotDays != nil && (*o.LotDays < policy.MinLotDays || *o.LotDays > policy.MaxLotDays) {
		return invalid("lot_days must be 1-3650 or null")
	}
	return nil
}

func (a *API) putFleetPolicy(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	var o policy.Override
	if !decode(w, r, &o, true) {
		return
	}
	if err := validOverride(o); err != nil {
		a.fail(w, r, err)
		return
	}
	var out fleetPolicyOut
	err := a.c.DB.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		f, err := loadFleet(ctx, tx, p, r.PathValue("fleet"), rbac.WritePolicy)
		if err != nil {
			return err
		}
		before, err := fleetPolicy(ctx, tx, f.ID)
		if err != nil {
			return err
		}
		if err := fleet.SaveOverride(ctx, tx, f.ID, o, p.Kind+":"+p.ID); err != nil {
			return err
		}
		if out, err = fleetPolicy(ctx, tx, f.ID); err != nil {
			return err
		}
		_, err = a.c.Audit.Append(ctx, tx, a.event(r, p, "policy.update", "fleet", string(f.ID), f.ID,
			map[string]any{"scope": "fleet_override", "before": before.Override, "after": o, "effective": out.Effective}))
		return err
	})
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, 200, out)
}

func (a *API) deleteFleetPolicy(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	err := a.c.DB.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		f, err := loadFleet(ctx, tx, p, r.PathValue("fleet"), rbac.WritePolicy)
		if err != nil {
			return err
		}
		n, err := tx.Exec(ctx, `DELETE FROM fleet_policy_overrides WHERE org_id = $1 AND fleet_id = $2`, string(tx.Org()), string(f.ID))
		if err != nil || n == 0 {
			return err
		}
		_, err = a.c.Audit.Append(ctx, tx, a.event(r, p, "policy.update", "fleet", string(f.ID), f.ID,
			map[string]any{"scope": "fleet_override", "after": nil}))
		return err
	})
	if err != nil {
		a.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

var _ = json.Marshal
