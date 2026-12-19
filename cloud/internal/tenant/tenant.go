// SPDX-License-Identifier: Apache-2.0

// Package tenant holds the identifiers that scope every query, and carries the
// current org through a context.
//
// Frozen contract (see docs/PLAN.md). Owner: builder A. Changes need review by all.
//
// Rule: code never takes an org id from a request body or URL. The identity
// middleware puts the authenticated org in the context with WithOrg; store code
// reads it with Org and refuses to run a tenant query without it.
package tenant

import (
	"context"
	"errors"
)

// OrgID, FleetID and NodeID are UUIDs in canonical text form.
type (
	OrgID   string
	FleetID string
	NodeID  string
)

// ErrNoTenant is returned when a tenant query runs without an org in the context.
var ErrNoTenant = errors.New("tenant: no org in context")

type orgKey struct{}

// WithOrg returns a context scoped to org. Only the identity middleware and
// trusted system jobs (which iterate orgs explicitly) call it.
func WithOrg(ctx context.Context, org OrgID) context.Context {
	return context.WithValue(ctx, orgKey{}, org)
}

// Org returns the org in ctx, or ErrNoTenant.
func Org(ctx context.Context) (OrgID, error) {
	o, ok := ctx.Value(orgKey{}).(OrgID)
	if !ok || o == "" {
		return "", ErrNoTenant
	}
	return o, nil
}
