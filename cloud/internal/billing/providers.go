// SPDX-License-Identifier: Apache-2.0

package billing

import (
	"context"
	"errors"
	"net/http"
	"sync"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/tenant"
)

// ErrNotConfigured is returned by providers that have nothing to do.
var ErrNotConfigured = errors.New("billing: no billing provider configured")

// Noop is for self-managed installs and dev: no customers, no usage reports.
type Noop struct{}

func (Noop) Name() string { return "none" }
func (Noop) EnsureCustomer(context.Context, tenant.OrgID, string) (string, error) {
	return "", nil
}
func (Noop) ReportUsage(context.Context, Usage) error { return nil }
func (Noop) PortalURL(context.Context, tenant.OrgID, string) (string, error) {
	return "", ErrNotConfigured
}
func (Noop) HandleWebhook(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) }

// Fake records calls; for tests and local demos. It dedupes ReportUsage on the
// idempotency key, as real providers must.
type Fake struct {
	mu        sync.Mutex
	Customers map[tenant.OrgID]string
	Reports   []Usage
	seen      map[string]bool
	// WebhookSecret: HandleWebhook accepts a request only with this value in
	// X-Fake-Signature.
	WebhookSecret string
	Webhooks      int
}

func (f *Fake) Name() string { return "fake" }

func (f *Fake) EnsureCustomer(_ context.Context, org tenant.OrgID, _ string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Customers == nil {
		f.Customers = map[tenant.OrgID]string{}
	}
	if c, ok := f.Customers[org]; ok {
		return c, nil
	}
	f.Customers[org] = "cus_fake_" + string(org)[:8]
	return f.Customers[org], nil
}

func (f *Fake) ReportUsage(_ context.Context, u Usage) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.seen == nil {
		f.seen = map[string]bool{}
	}
	if f.seen[u.IdempotencyKey] {
		return nil
	}
	f.seen[u.IdempotencyKey] = true
	f.Reports = append(f.Reports, u)
	return nil
}

func (f *Fake) PortalURL(_ context.Context, org tenant.OrgID, returnURL string) (string, error) {
	return "https://billing.example.test/portal/" + string(org), nil
}

func (f *Fake) HandleWebhook(w http.ResponseWriter, r *http.Request) {
	if f.WebhookSecret == "" || r.Header.Get("X-Fake-Signature") != f.WebhookSecret {
		http.Error(w, "bad signature", http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	f.Webhooks++
	f.mu.Unlock()
	w.WriteHeader(http.StatusOK)
}

// Snapshot returns a copy of the recorded usage reports.
func (f *Fake) Snapshot() []Usage {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Usage(nil), f.Reports...)
}
