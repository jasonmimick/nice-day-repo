// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity/rbac"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity/session"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/store"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tenant"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tokens"
)

var errNoRow = errors.New("no row")

// Authenticate resolves a console API request: an API key in Authorization
// (ndk_ only; any other bearer token, including node and SCIM tokens, is
// refused), else the session cookie. A request with an Authorization header
// never falls back to the cookie.
func (s *Service) Authenticate(r *http.Request) (Principal, bool, error) {
	if h := r.Header.Get("Authorization"); h != "" {
		tok, ok := bearer(h)
		if !ok || !strings.HasPrefix(tok, string(tokens.APIKey)) {
			return Principal{}, false, nil
		}
		return s.authAPIKey(r.Context(), tok)
	}
	if c := session.FromRequest(r); c != "" {
		return s.authSession(r.Context(), c)
	}
	return Principal{}, false, nil
}

func bearer(h string) (string, bool) {
	const p = "Bearer "
	if len(h) <= len(p) || !strings.EqualFold(h[:len(p)], p) {
		return "", false
	}
	t := strings.TrimSpace(h[len(p):])
	return t, t != "" && len(t) < 512
}

// authSession: auth_session finds the live session and active membership;
// then, in the org's tenant, the idle timeout is enforced and touched in one
// UPDATE, and the label and fleet bindings are read.
func (s *Service) authSession(ctx context.Context, cookie string) (Principal, bool, error) {
	h := session.Hash(cookie)
	var org, user, role, csrf, via string
	var exp time.Time
	err := s.db.System(ctx, "auth_session", func(ctx context.Context, tx store.Tx) error {
		return tx.QueryRow(ctx, `SELECT org_id::text, user_id::text, role, csrf, via, expires_at FROM auth_session($1)`, h).
			Scan(&org, &user, &role, &csrf, &via, &exp)
	})
	if isNoRows(err) {
		return Principal{}, false, nil
	}
	if err != nil {
		return Principal{}, false, err
	}
	p := Principal{Kind: KindUser, ID: user, Org: tenant.OrgID(org), Role: orgRole(role), CSRF: csrf,
		FleetRoles: map[tenant.FleetID]rbac.Role{}}
	live := false
	err = s.db.InTenant(tenant.WithOrg(ctx, p.Org), func(ctx context.Context, tx store.Tx) error {
		n, err := tx.Exec(ctx, `UPDATE sessions SET last_seen_at = now()
			WHERE org_id = $1 AND sha256 = $2 AND revoked_at IS NULL AND expires_at > now()
			  AND last_seen_at > now() - make_interval(secs => $3)`, org, h, session.IdleTimeout.Seconds())
		if err != nil || n == 0 {
			return err
		}
		live = true
		if err := tx.QueryRow(ctx, `SELECT u.email, o.slug FROM memberships m
			JOIN users u ON u.id = m.user_id JOIN orgs o ON o.id = m.org_id
			WHERE m.org_id = $1 AND m.user_id = $2 AND m.active AND o.deleted_at IS NULL`, org, user).
			Scan(&p.Label, &p.OrgSlug); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT fleet_id::text, role FROM fleet_role_bindings b
			JOIN fleets f ON f.org_id = b.org_id AND f.id = b.fleet_id
			WHERE b.org_id = $1 AND b.user_id = $2 AND f.deleted_at IS NULL`, org, user)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var f, r string
			if err := rows.Scan(&f, &r); err != nil {
				return err
			}
			p.FleetRoles[tenant.FleetID(f)] = rbac.Role(r)
		}
		return rows.Err()
	})
	if isNoRows(err) || (err == nil && !live) {
		return Principal{}, false, nil
	}
	if err != nil {
		return Principal{}, false, err
	}
	return p, true, nil
}

// orgRole maps memberships.role to Principal.Role: member (fleet bindings
// only) is the empty org role.
func orgRole(r string) rbac.Role {
	if r == string(rbac.Member) {
		return ""
	}
	return rbac.Role(r)
}

// authAPIKey: auth_api_key finds the key by id; the hash is compared in
// constant time (also on a miss), then revocation and expiry are checked.
func (s *Service) authAPIKey(ctx context.Context, tok string) (Principal, bool, error) {
	id, ok := tokens.ID(tokens.APIKey, tok)
	if !ok {
		return Principal{}, false, nil
	}
	var org, fleet, role string
	var sum []byte
	var exp time.Time
	var revoked *time.Time
	err := s.db.System(ctx, "auth_api_key", func(ctx context.Context, tx store.Tx) error {
		return tx.QueryRow(ctx, `SELECT org_id::text, coalesce(fleet_id::text, ''), role, sha256, expires_at, revoked_at
			FROM auth_api_key($1)`, id).Scan(&org, &fleet, &role, &sum, &exp, &revoked)
	})
	if err != nil && !isNoRows(err) {
		return Principal{}, false, err
	}
	if !tokens.Equal(tok, sum) || revoked != nil || !exp.After(s.now()) {
		return Principal{}, false, nil
	}
	p := Principal{Kind: KindAPIKey, ID: id, Org: tenant.OrgID(org), Role: rbac.Role(role), KeyFleet: tenant.FleetID(fleet)}
	err = s.db.InTenant(tenant.WithOrg(ctx, p.Org), func(ctx context.Context, tx store.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE api_keys SET last_used_at = now() WHERE org_id = $1 AND id = $2
			AND (last_used_at IS NULL OR last_used_at < now() - interval '1 minute')`, org, id); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT k.name, o.slug FROM api_keys k JOIN orgs o ON o.id = k.org_id
			WHERE k.org_id = $1 AND k.id = $2 AND k.revoked_at IS NULL`, org, id).Scan(&p.Label, &p.OrgSlug)
	})
	if isNoRows(err) {
		return Principal{}, false, nil
	}
	if err != nil {
		return Principal{}, false, err
	}
	return p, true, nil
}

// authSCIM authenticates a SCIM request (nds_ tokens only).
func (s *Service) authSCIM(r *http.Request) (Principal, bool, error) {
	tok, ok := bearer(r.Header.Get("Authorization"))
	if !ok {
		return Principal{}, false, nil
	}
	id, ok := tokens.ID(tokens.SCIM, tok)
	if !ok {
		return Principal{}, false, nil
	}
	var org string
	var sum []byte
	var exp, revoked *time.Time
	err := s.db.System(r.Context(), "auth_scim_token", func(ctx context.Context, tx store.Tx) error {
		return tx.QueryRow(ctx, `SELECT org_id::text, sha256, expires_at, revoked_at FROM auth_scim_token($1)`, id).
			Scan(&org, &sum, &exp, &revoked)
	})
	if err != nil && !isNoRows(err) {
		return Principal{}, false, err
	}
	if !tokens.Equal(tok, sum) || revoked != nil || (exp != nil && !exp.After(s.now())) {
		return Principal{}, false, nil
	}
	return Principal{Kind: KindSCIM, ID: id, Label: "scim", Org: tenant.OrgID(org)}, true, nil
}

// isNoRows reports a no-rows scan error from any driver (pgx.ErrNoRows and
// database/sql.ErrNoRows both say "no rows in result set").
func isNoRows(err error) bool {
	return err != nil && (errors.Is(err, errNoRow) || errors.Is(err, store.ErrNoRows) || strings.Contains(err.Error(), "no rows in result set"))
}
