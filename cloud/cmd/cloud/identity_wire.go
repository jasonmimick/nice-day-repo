// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/audit"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/cloud"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/store"
)

// wireIdentity builds builder D's identity service (docs/PLAN.md "D -> A").
func wireIdentity(ctx context.Context, c config, db store.DB, p cloud.Provider, a audit.Appender, log *slog.Logger) (identityService, identity.Authenticator, error) {
	if p.KMS == nil || p.Secrets == nil {
		return nil, nil, fmt.Errorf("NICEDAY_CLOUD=%s has no KMS or secret store", p.Name)
	}
	pub, insecure, err := publicURL(c)
	if err != nil {
		return nil, nil, err
	}
	m, err := newMailer(ctx, c, p, log)
	if err != nil {
		return nil, nil, err
	}
	svc, err := identity.New(identity.Config{
		PublicURL:               pub,
		IngestURL:               c.IngestURL,
		Hosted:                  c.hosted(),
		Region:                  c.region(),
		SetupTokenSecret:        c.SetupTokenSecret,
		InsecureCookies:         insecure,
		SSOAllowPrivateNetworks: c.SSOAllowPrivateNetworks,
		Mailer:                  m,
		Bootstrap:               bootstrap,
		Logger:                  log,
	}, db, p.KMS, p.Secrets, a)
	if err != nil {
		return nil, nil, err
	}
	return svc, apiKeysOnly{svc}, nil
}

// publicURL is NICEDAY_PUBLIC_URL; plain http is allowed only for a loopback
// host (compose, tests), which also drops the Secure cookie flag.
func publicURL(c config) (string, bool, error) {
	u, err := url.Parse(c.PublicURL)
	if err != nil || u.Host == "" {
		return "", false, errors.New("NICEDAY_PUBLIC_URL must be an absolute URL, e.g. https://app.example.com")
	}
	switch u.Scheme {
	case "https":
		return c.PublicURL, false, nil
	case "http":
		if loopback(u.Hostname()) {
			return c.PublicURL, true, nil
		}
	}
	return "", false, errors.New("NICEDAY_PUBLIC_URL must be https (http only for localhost)")
}

func loopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// bootstrap adapts store.Bootstrap to identity.Config.Bootstrap (D-7).
// store maps a unique violation to store.ErrConflict and keeps its SQLSTATE,
// which identity reads to answer 409 for a taken slug.
func bootstrap(ctx context.Context, tx store.Tx, in identity.OrgInput) error {
	if in.ID != "" && tx.Org() != in.ID {
		return errors.New("bootstrap: transaction is not in the new org's tenant")
	}
	return store.Bootstrap(ctx, tx, store.OrgInput{Slug: in.Slug, Name: in.Name, Region: in.Region, Plan: in.Plan})
}

// apiKeysOnly is the ingest authenticator for ndk_ keys (A-6): it never
// falls back to a session cookie, and identity.Service refuses every bearer
// token that is not an API key.
type apiKeysOnly struct{ svc *identity.Service }

func (k apiKeysOnly) Authenticate(r *http.Request) (identity.Principal, bool, error) {
	if r.Header.Get("Authorization") == "" {
		return identity.Principal{}, false, nil
	}
	p, ok, err := k.svc.Authenticate(r)
	if err != nil || !ok || p.Kind != identity.KindAPIKey {
		return identity.Principal{}, false, err
	}
	return p, true, nil
}
