// SPDX-License-Identifier: Apache-2.0

// Package identity authenticates console, API-key and SCIM requests and puts a
// Principal and the tenant in the request context. Owner: builder D.
// The types and interfaces in this file are a frozen contract used by builder A.
//
// Subpackages: rbac (role table), session (cookie sessions, CSRF), oidc, saml,
// scim. Node tokens are not handled here; internal/fleet authenticates them.
//
// Rules:
//   - The org comes only from the credential (T2). Middleware calls
//     tenant.WithOrg with the principal's org.
//   - Lookups before the tenant is known use only the SECURITY DEFINER functions
//     (auth_session, auth_api_key, auth_scim_token, sso_for_domain, ...).
//   - Every failure path has a must-fail test; failures never say whether the
//     user, org or key exists.
package identity

import (
	"context"
	"net/http"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity/rbac"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tenant"
)

// Kinds of principal.
const (
	KindUser   = "user"
	KindAPIKey = "api_key"
	KindSCIM   = "scim"
)

// Principal is an authenticated caller within one org.
type Principal struct {
	Kind    string // KindUser, KindAPIKey, KindSCIM
	ID      string // user UUID, key id, or SCIM token id
	Label   string // email or key name, for audit
	Org     tenant.OrgID
	OrgSlug string
	Role    rbac.Role // org-wide role; empty if the user has only fleet bindings
	// FleetRoles are Enterprise fleet-scoped bindings for users.
	FleetRoles map[tenant.FleetID]rbac.Role
	// KeyFleet limits an API key to one fleet; empty means the whole org.
	KeyFleet tenant.FleetID
	// CSRF is the session's CSRF value (users only).
	CSRF string
}

// Can reports whether p may do perm, on fleet if non-empty. Org-wide permissions
// (members, SSO, billing, audit) pass an empty fleet.
func (p Principal) Can(perm rbac.Permission, fleet tenant.FleetID) bool {
	if p.KeyFleet != "" && fleet != p.KeyFleet {
		return false // a fleet-scoped key can do nothing outside its fleet, nor org-wide
	}
	if rbac.Allowed(p.Role, perm) {
		return true
	}
	if fleet != "" {
		if r, ok := p.FleetRoles[fleet]; ok {
			return rbac.Allowed(r, perm)
		}
	}
	return false
}

type principalKey struct{}

// WithPrincipal stores p and its org in ctx. Only the middleware calls it.
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return tenant.WithOrg(context.WithValue(ctx, principalKey{}, p), p.Org)
}

// From returns the principal in ctx.
func From(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(Principal)
	return p, ok
}

// Authenticator resolves a request to a principal. It returns ok=false for a
// missing, malformed, unknown, expired or revoked credential (the caller sends
// 401), and an error only for infrastructure failures (500).
type Authenticator interface {
	Authenticate(r *http.Request) (p Principal, ok bool, err error)
}

// Middleware wraps console API routes: authenticate, enforce CSRF on cookie
// mutations, reject a {org} path value that differs from the principal's
// (404), then call next with WithPrincipal.
type Middleware func(next http.Handler) http.Handler
