// SPDX-License-Identifier: Apache-2.0

package pgtest

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity/rbac"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/store"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tenant"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tokens"
)

// Org creates an org and returns its id.
func Org(t testing.TB, db store.DB, slug, plan string) tenant.OrgID {
	t.Helper()
	id := store.NewOrgID()
	err := db.InTenant(tenant.WithOrg(context.Background(), id), func(ctx context.Context, tx store.Tx) error {
		return store.Bootstrap(ctx, tx, store.OrgInput{Slug: slug, Name: slug, Region: "us", Plan: plan})
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func in(t testing.TB, db store.DB, org tenant.OrgID, fn func(ctx context.Context, tx store.Tx) error) {
	t.Helper()
	if err := db.InTenant(tenant.WithOrg(context.Background(), org), fn); err != nil {
		t.Fatal(err)
	}
}

// Fleet creates a fleet.
func Fleet(t testing.TB, db store.DB, org tenant.OrgID, slug string) tenant.FleetID {
	t.Helper()
	var id string
	in(t, db, org, func(ctx context.Context, tx store.Tx) error {
		return tx.QueryRow(ctx, `INSERT INTO fleets (org_id, slug, name) VALUES ($1, $2, $2) RETURNING id::text`, string(org), slug).Scan(&id)
	})
	return tenant.FleetID(id)
}

// Node creates a node with a token and returns the node id and the token.
func Node(t testing.TB, db store.DB, org tenant.OrgID, fleet tenant.FleetID, name string) (tenant.NodeID, string) {
	t.Helper()
	var id string
	tok, tid, hash := tokens.New(tokens.Node)
	in(t, db, org, func(ctx context.Context, tx store.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO nodes (org_id, fleet_id, name, created_by) VALUES ($1, $2, $3, 'test') RETURNING id::text`,
			string(org), string(fleet), name).Scan(&id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO node_tokens (id, org_id, fleet_id, node_id, sha256, created_by) VALUES ($1, $2, $3, $4, $5, 'test')`,
			tid, string(org), string(fleet), id, hash[:])
		return err
	})
	return tenant.NodeID(id), tok.Reveal()
}

// APIKey inserts an API key (normally builder D's job) and returns the secret.
// fleet may be empty (org-wide). expires may be in the past.
func APIKey(t testing.TB, db store.DB, org tenant.OrgID, fleet tenant.FleetID, role rbac.Role, expires time.Time) string {
	t.Helper()
	tok, id, hash := tokens.New(tokens.APIKey)
	in(t, db, org, func(ctx context.Context, tx store.Tx) error {
		var f any
		if fleet != "" {
			f = string(fleet)
		}
		_, err := tx.Exec(ctx, `INSERT INTO api_keys (id, org_id, fleet_id, name, role, sha256, created_by, expires_at)
			VALUES ($1, $2, $3, 'test key', $4, $5, 'test', $6)`, id, string(org), f, string(role), hash[:], expires)
		return err
	})
	return tok.Reveal()
}

// RevokeKey revokes an API key by its secret.
func RevokeKey(t testing.TB, db store.DB, org tenant.OrgID, key string) {
	t.Helper()
	id, _ := tokens.ID(tokens.APIKey, key)
	in(t, db, org, func(ctx context.Context, tx store.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE api_keys SET revoked_at = now() WHERE org_id = $1 AND id = $2`, string(org), id)
		return err
	})
}

// KeyAuth is a test stand-in for builder D's authenticator: ndk_ API keys only,
// via auth_api_key, with the same must-fail rules (unknown, bad secret,
// expired, revoked -> not ok).
type KeyAuth struct{ DB store.DB }

func (k KeyAuth) Authenticate(r *http.Request) (identity.Principal, bool, error) {
	a := r.Header.Get("Authorization")
	if !strings.HasPrefix(a, "Bearer ") {
		return identity.Principal{}, false, nil
	}
	tok := strings.TrimPrefix(a, "Bearer ")
	id, ok := tokens.ID(tokens.APIKey, tok)
	if !ok {
		return identity.Principal{}, false, nil
	}
	var p identity.Principal
	var hash []byte
	var expires time.Time
	var revoked *time.Time
	var fleet *string
	var role string
	err := k.DB.System(r.Context(), "auth_api_key", func(ctx context.Context, tx store.Tx) error {
		var org string
		err := tx.QueryRow(ctx, `SELECT k.org_id::text, k.fleet_id::text, k.role, k.sha256, k.expires_at, k.revoked_at
			FROM auth_api_key($1) k`, id).Scan(&org, &fleet, &role, &hash, &expires, &revoked)
		p.Org = tenant.OrgID(org)
		return err
	})
	if errors.Is(err, store.ErrNotFound) {
		tokens.Equal(tok, nil)
		return identity.Principal{}, false, nil
	}
	if err != nil {
		return identity.Principal{}, false, err
	}
	if !tokens.Equal(tok, hash) || revoked != nil || !time.Now().Before(expires) {
		return identity.Principal{}, false, nil
	}
	// The slug: a real implementation reads it in the tenant.
	err = k.DB.InTenant(tenant.WithOrg(r.Context(), p.Org), func(ctx context.Context, tx store.Tx) error {
		return tx.QueryRow(ctx, `SELECT slug FROM orgs WHERE id = $1`, string(p.Org)).Scan(&p.OrgSlug)
	})
	if err != nil {
		return identity.Principal{}, false, err
	}
	p.Kind, p.ID, p.Label, p.Role = identity.KindAPIKey, id, "test key", rbac.Role(role)
	if fleet != nil {
		p.KeyFleet = tenant.FleetID(*fleet)
	}
	return p, true, nil
}

// Middleware is a test stand-in for builder D's middleware: authenticate (401),
// reject an {org} that is not the principal's (404), then WithPrincipal.
func Middleware(a identity.Authenticator) identity.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, ok, err := a.Authenticate(r)
			if err != nil {
				http.Error(w, `{"error":"internal"}`, 500)
				return
			}
			if !ok {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(401)
				w.Write([]byte(`{"error":"unauthorized"}`))
				return
			}
			if o := r.PathValue("org"); o != "" && o != p.OrgSlug {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(404)
				w.Write([]byte(`{"error":"not_found"}`))
				return
			}
			next.ServeHTTP(w, r.WithContext(identity.WithPrincipal(r.Context(), p)))
		})
	}
}
