// SPDX-License-Identifier: Apache-2.0

package awsmarketplace

import (
	"context"
	"errors"
	"net/http"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/billing"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tenant"
)

// ErrNotImplemented: the provider is a stub until its keys and SDK land.
var ErrNotImplemented = errors.New("aws_marketplace: not implemented yet")

// Provider is a stub that satisfies billing.Provider and fails closed: it
// reports no usage and rejects every webhook (it cannot verify signatures yet).
type Provider struct{}

var _ billing.Provider = Provider{}

func (Provider) Name() string { return "aws_marketplace" }
func (Provider) EnsureCustomer(context.Context, tenant.OrgID, string) (string, error) {
	return "", ErrNotImplemented
}
func (Provider) ReportUsage(context.Context, billing.Usage) error { return ErrNotImplemented }
func (Provider) PortalURL(context.Context, tenant.OrgID, string) (string, error) {
	return "", ErrNotImplemented
}
func (Provider) HandleWebhook(w http.ResponseWriter, r *http.Request) {
	http.Error(w, "not implemented", http.StatusNotImplemented)
}
