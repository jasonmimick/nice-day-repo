// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/cloud"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/redact"
)

// config is the container contract (docs/CLOUD.md). Values name resources;
// secrets are read through cloud.Secrets.
type config struct {
	Cloud, Cell, Addr            string
	DBSecret                     string // this role's Postgres URL
	APIDBSecret, WorkerDBSecret  string // migrate: logins to create; all: the worker login
	RetentionDBSecret            string
	KMSKey, AuditBucket          string
	PublicURL, IngestURL, WebDir string
	PathKeySecret                string // cell secret for hashed path_mode (see CONTRACT-ISSUES.md)
	BillingProvider              string // none (default), fake, stripe, aws_marketplace
	TLSCert, TLSKey              string
	AuditArchiveDays             int
	allowPlainDB                 bool
}

func loadConfig(getenv func(string) string) config {
	c := config{
		Cloud: getenv("NICEDAY_CLOUD"), Cell: getenv("NICEDAY_CELL"), Addr: getenv("NICEDAY_ADDR"),
		DBSecret: getenv("NICEDAY_DB_SECRET"), APIDBSecret: getenv("NICEDAY_API_DB_SECRET"),
		WorkerDBSecret: getenv("NICEDAY_WORKER_DB_SECRET"), RetentionDBSecret: getenv("NICEDAY_RETENTION_DB_SECRET"),
		KMSKey: getenv("NICEDAY_KMS_KEY"), AuditBucket: getenv("NICEDAY_AUDIT_BUCKET"),
		PublicURL: getenv("NICEDAY_PUBLIC_URL"), IngestURL: getenv("NICEDAY_INGEST_URL"), WebDir: getenv("NICEDAY_WEB_DIR"),
		PathKeySecret: getenv("NICEDAY_PATH_KEY_SECRET"), BillingProvider: getenv("NICEDAY_BILLING"),
		TLSCert: getenv("NICEDAY_TLS_CERT"), TLSKey: getenv("NICEDAY_TLS_KEY"),
	}
	if c.Cloud == "" {
		c.Cloud = "local"
	}
	if c.Addr == "" {
		c.Addr = ":8080"
	}
	if c.IngestURL == "" {
		c.IngestURL = c.PublicURL
	}
	c.AuditArchiveDays = 365
	return c
}

// providers maps NICEDAY_CLOUD to a constructor. Builder B's packages
// (internal/cloud/{aws,gcp,azure,local}) register here once they land; until
// then only the env provider below exists. See docs/CONTRACT-ISSUES.md.
var providers = map[string]func(ctx context.Context) (cloud.Provider, error){
	"local": envProvider,
}

func provider(ctx context.Context, c config) (cloud.Provider, error) {
	f, ok := providers[c.Cloud]
	if !ok {
		return cloud.Provider{}, fmt.Errorf("NICEDAY_CLOUD=%q is not available in this build", c.Cloud)
	}
	return f(ctx)
}

// envProvider is a stand-in "local" provider: secrets come from environment
// variables named NICEDAY_SECRET_<NAME> (name upper-cased, other characters
// as _), or from a file when the name is file:/path. No KMS, object store or
// queue. For compose and tests only.
func envProvider(context.Context) (cloud.Provider, error) {
	return cloud.Provider{Name: "local", Secrets: envSecrets{}}, nil
}

type envSecrets struct{}

func (envSecrets) Get(_ context.Context, name string) ([]byte, error) {
	if p, ok := strings.CutPrefix(name, "file:"); ok {
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, fmt.Errorf("secret file %s: %w", p, errors.Unwrap(err))
		}
		return []byte(strings.TrimSpace(string(b))), nil
	}
	var b strings.Builder
	b.WriteString("NICEDAY_SECRET_")
	for _, r := range strings.ToUpper(name) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	v := os.Getenv(b.String())
	if v == "" {
		return nil, fmt.Errorf("secret %q not found (set %s)", name, b.String())
	}
	return []byte(v), nil
}

func secret(ctx context.Context, p cloud.Provider, name, what string) (redact.Secret, error) {
	if name == "" {
		return "", fmt.Errorf("%s is not set", what)
	}
	if p.Secrets == nil {
		return "", errors.New("the cloud provider has no secret store")
	}
	b, err := p.Secrets.Get(ctx, name)
	if err != nil {
		return "", fmt.Errorf("%s: cannot read secret %q", what, name)
	}
	return redact.Secret(strings.TrimSpace(string(b))), nil
}
