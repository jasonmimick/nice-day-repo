// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/billing"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity/rbac"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/store"
)

type usageOut struct {
	Period      string `json:"period"`
	ActiveNodes int    `json:"active_nodes"`
}

func (a *API) getBilling(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	if !p.Can(rbac.ManageBilling, "") {
		a.fail(w, r, forbidden())
		return
	}
	out := struct {
		Plan          string     `json:"plan"`
		Provider      string     `json:"provider"`
		Status        string     `json:"status,omitempty"`
		NodeLimit     *int       `json:"node_limit"`
		CurrentPeriod any        `json:"current_period"`
		History       []usageOut `json:"history"`
	}{Provider: "none", History: []usageOut{}}
	err := a.c.DB.InTenant(r.Context(), func(ctx context.Context, tx store.Tx) error {
		org := string(tx.Org())
		if err := tx.QueryRow(ctx, `SELECT plan FROM orgs WHERE id = $1`, org).Scan(&out.Plan); err != nil {
			return err
		}
		if out.Plan == "free" {
			n := FreeNodeLimit
			out.NodeLimit = &n
		}
		err := tx.QueryRow(ctx, `SELECT provider, status FROM billing_accounts WHERE org_id = $1`, org).Scan(&out.Provider, &out.Status)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		period := billing.MonthStart(a.now())
		n, err := billing.ActiveNodes(ctx, tx, period)
		if err != nil {
			return err
		}
		out.CurrentPeriod = map[string]any{"start": period.Format("2006-01-02"), "active_nodes": n}
		rows, err := tx.Query(ctx, `SELECT period, active_nodes FROM usage_periods WHERE org_id = $1 ORDER BY period DESC LIMIT 24`, org)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var t time.Time
			var u usageOut
			if err := rows.Scan(&t, &u.ActiveNodes); err != nil {
				return err
			}
			u.Period = t.Format("2006-01-02")
			out.History = append(out.History, u)
		}
		return rows.Err()
	})
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, 200, out)
}

func (a *API) billingPortal(w http.ResponseWriter, r *http.Request, p identity.Principal) {
	if !p.Can(rbac.ManageBilling, "") {
		a.fail(w, r, forbidden())
		return
	}
	u, err := a.c.Billing.PortalURL(r.Context(), p.Org, "")
	if err != nil {
		a.fail(w, r, &httpErr{http.StatusConflict, "conflict", "no billing portal for this org"})
		return
	}
	writeJSON(w, 200, map[string]string{"url": u})
}

// webhook routes a provider webhook to the configured provider, which verifies
// its signature. Another provider's path is 404.
func (a *API) webhook(name string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a.c.Billing.Name() != name {
			writeErr(w, r, http.StatusNotFound, "not_found", "not found")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		a.c.Billing.HandleWebhook(w, r.WithContext(context.WithoutCancel(r.Context())))
	}
}
