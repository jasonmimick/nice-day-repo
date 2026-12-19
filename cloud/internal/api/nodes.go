// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/fleet"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity/rbac"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/policy"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/store"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tenant"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tokens"
)

// StaleAfter is twice the default 15-minute node interval.
const StaleAfter = 30 * time.Minute

// FreeNodeLimit is the Free plan's node cap, enforced at enrollment only.
const FreeNodeLimit = 10

type nodeOut struct {
	ID             string           `json:"id"`
	Name           string           `json:"name"`
	Fleet          string           `json:"fleet"`
	Status         string           `json:"status"`
	PolicyMode     string           `json:"policy_mode"`
	ReportedMode   string           `json:"reported_mode,omitempty"`
	Towing         bool             `json:"towing"`
	LastReportAt   *time.Time       `json:"last_report_at,omitempty"`
	Totals         map[string]tally `json:"totals,omitempty"`
	TokenExpiresAt *time.Time       `json:"token_expires_at,omitempty"`
	CreatedAt      time.Time        `json:"created_at"`
}

type nodeWithToken struct {
	nodeOut
	Token     string `json:"token"`
	ServerURL string `json:"server_url"`
	Command   string `json:"command"`
}

// nodeSelect computes status in SQL so it can be filtered and paginated.
// $1 org, $2 fleet, $3 stale cutoff.
const nodeSelect = `SELECT * FROM (
  SELECT n.id::text AS id, n.name, n.created_at, n.last_report_at, n.last_mode, r.totals,
    (SELECT max(t.expires_at) FROM node_tokens t WHERE t.org_id = n.org_id AND t.node_id = n.id AND t.revoked_at IS NULL
       AND (t.valid_until IS NULL OR t.valid_until > now()) AND (t.expires_at IS NULL OR t.expires_at > now())) AS token_expires,
    CASE
      WHEN NOT EXISTS (SELECT 1 FROM node_tokens t WHERE t.org_id = n.org_id AND t.node_id = n.id AND t.revoked_at IS NULL
             AND (t.valid_until IS NULL OR t.valid_until > now())) THEN 'revoked'
      WHEN NOT EXISTS (SELECT 1 FROM node_tokens t WHERE t.org_id = n.org_id AND t.node_id = n.id AND t.revoked_at IS NULL
             AND (t.valid_until IS NULL OR t.valid_until > now()) AND (t.expires_at IS NULL OR t.expires_at > now())) THEN 'token_expired'
      WHEN n.last_report_at IS NULL THEN 'never_reported'
      WHEN n.last_report_at < $3 THEN 'stale'
      ELSE 'active'
    END AS status
  FROM nodes n LEFT JOIN node_latest_reports r ON r.org_id = n.org_id AND r.node_id = n.id
  WHERE n.org_id = $1 AND n.fleet_id = $2 AND n.deleted_at IS NULL
) s`

func scanNode(rows interface{ Scan(...any) error }, fleetSlug, policyMode string) (nodeOut, error) {
	var n nodeOut
	var last, exp *time.Time
	var mode *string
	var totals []byte
	if err := rows.Scan(&n.ID, &n.Name, &n.CreatedAt, &last, &mode, &totals, &exp, &n.Status); err != nil {
		return n, err
	}
	n.Fleet, n.PolicyMode = fleetSlug, policyMode
	n.CreatedAt = n.CreatedAt.UTC()
	n.LastReportAt, n.TokenExpiresAt = ptrTime(last), ptrTime(exp)
	if mode != nil {
		n.ReportedMode = *mode
	}
	// Report it as it is: towing only when both the policy and the node say tow.
	n.Towing = policyMode == policy.Tow && n.ReportedMode == policy.Tow
	if len(totals) > 0 {
		json.Unmarshal(totals, &n.Totals)
	}
	return n, nil
}

func effectiveMode(ctx context.Context, tx store.Tx, f tenant.FleetID) (string, error) {
	def, o, force, err := fleet.LoadPolicy(ctx, tx, f)
	return policy.Effective(def, o, force).Mode, err
}

func (a *API) listNodes(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	status := r.URL.Query().Get("status")
	switch status {
	case "", "active", "stale", "never_reported", "revoked", "token_expired":
	default:
		a.fail(w, r, invalid("bad status"))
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
		Items      []nodeOut `json:"items"`
		NextCursor string    `json:"next_cursor,omitempty"`
	}{Items: []nodeOut{}}
	err = a.c.DB.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		f, err := loadFleet(ctx, tx, p, r.PathValue("fleet"), rbac.ReadFleet)
		if err != nil {
			return err
		}
		mode, err := effectiveMode(ctx, tx, f.ID)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, nodeSelect+` WHERE ($4 = '' OR status = $4) AND name > $5 ORDER BY name LIMIT $6`,
			string(tx.Org()), string(f.ID), a.now().Add(-StaleAfter), status, after, limit+1)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			n, err := scanNode(rows, f.Slug, mode)
			if err != nil {
				return err
			}
			out.Items = append(out.Items, n)
		}
		if len(out.Items) > limit {
			out.Items = out.Items[:limit]
			out.NextCursor = encCursor(out.Items[limit-1].Name)
		}
		return rows.Err()
	})
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, 200, out)
}

func loadNode(ctx context.Context, tx store.Tx, f fleetRow, name string, now time.Time) (nodeOut, error) {
	mode, err := effectiveMode(ctx, tx, f.ID)
	if err != nil {
		return nodeOut{}, err
	}
	row := tx.QueryRow(ctx, nodeSelect+` WHERE name = $4`, string(tx.Org()), string(f.ID), now.Add(-StaleAfter), name)
	n, err := scanNode(row, f.Slug, mode)
	if errors.Is(err, store.ErrNotFound) {
		return n, notFound()
	}
	return n, err
}

func (a *API) getNode(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	var n nodeOut
	err := a.c.DB.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		f, err := loadFleet(ctx, tx, p, r.PathValue("fleet"), rbac.ReadFleet)
		if err != nil {
			return err
		}
		n, err = loadNode(ctx, tx, f, r.PathValue("node"), a.now())
		return err
	})
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, 200, n)
}

func (a *API) command(name string) string {
	return fmt.Sprintf("niceday node --server %s --name %s --allow-tow ~/code   # with NICEDAY_TOKEN set to the token above", a.c.IngestURL, name)
}

// newToken inserts a node token and returns the secret (shown once).
func newToken(ctx context.Context, tx store.Tx, f tenant.FleetID, node string, expires *time.Time, by string) (string, error) {
	tok, id, hash := tokens.New(tokens.Node)
	_, err := tx.Exec(ctx, `INSERT INTO node_tokens (id, org_id, fleet_id, node_id, sha256, created_by, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`, id, string(tx.Org()), string(f), node, hash[:], by, expires)
	return tok.Reveal(), err
}

func (a *API) enrollNode(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	var in struct {
		Name             string `json:"name"`
		ExpiresInSeconds *int   `json:"expires_in_seconds"`
	}
	if !decode(w, r, &in, true) {
		return
	}
	if !fleet.NodeName.MatchString(in.Name) || in.Name == "admin" {
		a.fail(w, r, invalid("name must match ^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$ and not be admin"))
		return
	}
	enroller := p.Kind == identity.KindAPIKey && p.Role == rbac.Enroller
	if enroller && in.ExpiresInSeconds == nil {
		a.fail(w, r, invalid("expires_in_seconds is required for enroller keys (max 604800)"))
		return
	}
	var expires *time.Time
	if in.ExpiresInSeconds != nil {
		max := 31536000
		if enroller {
			max = 604800
		}
		if *in.ExpiresInSeconds < 3600 || *in.ExpiresInSeconds > max {
			a.fail(w, r, invalid(fmt.Sprintf("expires_in_seconds must be 3600-%d", max)))
			return
		}
		t := a.now().Add(time.Duration(*in.ExpiresInSeconds) * time.Second)
		expires = &t
	}
	var out nodeWithToken
	err := a.c.DB.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		f, err := loadFleet(ctx, tx, p, r.PathValue("fleet"), rbac.EnrollNode)
		if err != nil {
			return err
		}
		org := string(tx.Org())
		// Lock the org row so concurrent enrollments cannot pass the plan cap.
		var plan string
		if err := tx.QueryRow(ctx, `SELECT plan FROM orgs WHERE id = $1 FOR UPDATE`, org).Scan(&plan); err != nil {
			return err
		}
		if plan == "free" {
			var n int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM nodes WHERE org_id = $1 AND deleted_at IS NULL`, org).Scan(&n); err != nil {
				return err
			}
			if n >= FreeNodeLimit {
				return &httpErr{http.StatusPaymentRequired, "plan_limit", fmt.Sprintf("the Free plan has up to %d nodes", FreeNodeLimit)}
			}
		}
		by := p.Kind + ":" + p.ID
		var id string
		if err := tx.QueryRow(ctx, `INSERT INTO nodes (org_id, fleet_id, name, created_by) VALUES ($1, $2, $3, $4) RETURNING id::text`,
			org, string(f.ID), in.Name, by).Scan(&id); err != nil {
			return err
		}
		tok, err := newToken(ctx, tx, f.ID, id, expires, by)
		if err != nil {
			return err
		}
		data := map[string]any{"name": in.Name}
		if expires != nil {
			data["expires_at"] = expires.Format(time.RFC3339)
		}
		if _, err := a.c.Audit.Append(ctx, tx, a.event(r, p, "node.enroll", "node", id, f.ID, data)); err != nil {
			return err
		}
		n, err := loadNode(ctx, tx, f, in.Name, a.now())
		out = nodeWithToken{nodeOut: n, Token: tok, ServerURL: a.c.IngestURL, Command: a.command(in.Name)}
		return err
	})
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, 201, out)
}

func (a *API) rotateNode(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	var in struct {
		GraceSeconds     int  `json:"grace_seconds"`
		ExpiresInSeconds *int `json:"expires_in_seconds"`
	}
	if !decode(w, r, &in, false) {
		return
	}
	if in.GraceSeconds < 0 || in.GraceSeconds > 86400 {
		a.fail(w, r, invalid("grace_seconds must be 0-86400"))
		return
	}
	var expires *time.Time
	if in.ExpiresInSeconds != nil {
		if *in.ExpiresInSeconds < 3600 || *in.ExpiresInSeconds > 31536000 {
			a.fail(w, r, invalid("expires_in_seconds must be 3600-31536000"))
			return
		}
		t := a.now().Add(time.Duration(*in.ExpiresInSeconds) * time.Second)
		expires = &t
	}
	var out nodeWithToken
	err := a.c.DB.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		f, err := loadFleet(ctx, tx, p, r.PathValue("fleet"), rbac.ManageNode)
		if err != nil {
			return err
		}
		n, err := loadNode(ctx, tx, f, r.PathValue("node"), a.now())
		if err != nil {
			return err
		}
		org := string(tx.Org())
		if in.GraceSeconds == 0 {
			_, err = tx.Exec(ctx, `UPDATE node_tokens SET revoked_at = now() WHERE org_id = $1 AND node_id = $2 AND revoked_at IS NULL`, org, n.ID)
		} else {
			_, err = tx.Exec(ctx, `UPDATE node_tokens SET valid_until = least(coalesce(valid_until, 'infinity'), $3)
				WHERE org_id = $1 AND node_id = $2 AND revoked_at IS NULL`, org, n.ID, a.now().Add(time.Duration(in.GraceSeconds)*time.Second))
		}
		if err != nil {
			return err
		}
		tok, err := newToken(ctx, tx, f.ID, n.ID, expires, p.Kind+":"+p.ID)
		if err != nil {
			return err
		}
		if _, err := a.c.Audit.Append(ctx, tx, a.event(r, p, "node.rotate", "node", n.ID, f.ID,
			map[string]any{"name": n.Name, "grace_seconds": in.GraceSeconds})); err != nil {
			return err
		}
		n, err = loadNode(ctx, tx, f, n.Name, a.now())
		out = nodeWithToken{nodeOut: n, Token: tok, ServerURL: a.c.IngestURL, Command: a.command(n.Name)}
		return err
	})
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, 200, out)
}

func (a *API) revokeNode(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	a.endNode(w, r, p, false)
}

func (a *API) deleteNode(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	a.endNode(w, r, p, true)
}

func (a *API) endNode(w http.ResponseWriter, r *http.Request, p identity.Principal, del bool) {
	err := a.c.DB.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		f, err := loadFleet(ctx, tx, p, r.PathValue("fleet"), rbac.ManageNode)
		if err != nil {
			return err
		}
		n, err := loadNode(ctx, tx, f, r.PathValue("node"), a.now())
		if err != nil {
			return err
		}
		org := string(tx.Org())
		k, err := tx.Exec(ctx, `UPDATE node_tokens SET revoked_at = now() WHERE org_id = $1 AND node_id = $2 AND revoked_at IS NULL`, org, n.ID)
		if err != nil {
			return err
		}
		action := "node.revoke"
		if del {
			action = "node.delete"
			if _, err := tx.Exec(ctx, `UPDATE nodes SET deleted_at = now() WHERE org_id = $1 AND id = $2`, org, n.ID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM review_items WHERE org_id = $1 AND node_id = $2`, org, n.ID); err != nil {
				return err
			}
		}
		_, err = a.c.Audit.Append(ctx, tx, a.event(r, p, action, "node", n.ID, f.ID, map[string]any{"name": n.Name, "tokens_revoked": k}))
		return err
	})
	if err != nil {
		a.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// GET .../report: the latest report as stored (after path_mode redaction).
func (a *API) getReport(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	var rep fleet.Report
	var items json.RawMessage
	err := a.c.DB.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		f, err := loadFleet(ctx, tx, p, r.PathValue("fleet"), rbac.ReadFleet)
		if err != nil {
			return err
		}
		var totals []byte
		err = tx.QueryRow(ctx, `SELECT n.name, r.mode, r.received_at, r.auth, r.totals, r.items
			FROM node_latest_reports r JOIN nodes n ON n.org_id = r.org_id AND n.id = r.node_id
			WHERE r.org_id = $1 AND n.fleet_id = $2 AND n.name = $3 AND n.deleted_at IS NULL`,
			string(tx.Org()), string(f.ID), r.PathValue("node")).Scan(&rep.Node, &rep.Mode, &rep.Time, &rep.Auth, &totals, &items)
		if err != nil {
			return err
		}
		rep.Time = rep.Time.UTC()
		return json.Unmarshal(totals, &rep.Totals)
	})
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, 200, struct {
		Node   string                 `json:"node"`
		Mode   string                 `json:"mode"`
		Time   time.Time              `json:"time"`
		Totals map[string]fleet.Tally `json:"totals"`
		Items  json.RawMessage        `json:"items"`
		Auth   string                 `json:"auth"`
	}{rep.Node, rep.Mode, rep.Time, rep.Totals, items, rep.Auth})
}
