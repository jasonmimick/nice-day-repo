// SPDX-License-Identifier: Apache-2.0

// Package billing meters active nodes and reports usage to a provider.
// Owner: builder A.
//
// An active node is a node with at least one accepted report in the calendar
// month (UTC), counted from node_activity. Keys are read from cloud.Secrets by
// name at runtime; none are in code or config. Self-managed installs use the
// noop provider.
package billing

import (
	"context"
	"net/http"
	"time"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/tenant"
)

// Usage is one org's count for one period.
type Usage struct {
	Org         tenant.OrgID
	PeriodStart time.Time // first day of the month, UTC
	ActiveNodes int
	// IdempotencyKey is org:period:version; providers must dedupe on it.
	IdempotencyKey string
}

// Provider is implemented by stripe, awsmarketplace, invoice and noop.
type Provider interface {
	Name() string
	EnsureCustomer(ctx context.Context, org tenant.OrgID, email string) (customerRef string, err error)
	ReportUsage(ctx context.Context, u Usage) error
	PortalURL(ctx context.Context, org tenant.OrgID, returnURL string) (string, error)
	// HandleWebhook verifies the provider's signature before acting.
	HandleWebhook(w http.ResponseWriter, r *http.Request)
}
