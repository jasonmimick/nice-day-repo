// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/cloud"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/cloud/aws"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/cloud/azure"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/cloud/gcp"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/cloud/local"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/redact"
)

// config is the container contract (docs/CLOUD.md). Values name resources;
// secrets are read through cloud.Secrets. Provider-specific variables
// (NICEDAY_KMS_KEY, NICEDAY_QUEUE_PREFIX, NICEDAY_GCP_PROJECT,
// NICEDAY_AZURE_*, NICEDAY_LOCAL_DIR, NICEDAY_SECRETS_DIR) are read by the
// provider packages in internal/cloud.
type config struct {
	Cloud, Cell, Addr            string
	DBSecret                     string // this role's Postgres URL
	APIDBSecret, WorkerDBSecret  string // migrate: logins to create; all: the worker login
	RetentionDBSecret            string
	KMSKey, AuditBucket          string
	PublicURL, IngestURL, WebDir string
	PathKeySecret                string // cell secret for hashed path_mode (A-2)
	SetupTokenSecret             string // self-managed first-run token
	AdminEmail                   string // self-managed: the only address /setup accepts
	ClientIPHeader               string // header whose right-most hop is the client address
	BillingProvider              string // none (default), fake, stripe, aws_marketplace
	TLSCert, TLSKey              string
	SSOAllowPrivateNetworks      bool
	// Mail (identity sign-in links; see mail.go).
	SMTPAddr, SMTPFrom, SMTPUser, SMTPPasswordSecret string
	MailFile                                         string
	AuditArchiveDays                                 int
	// noMail: the ingest role, whose identity only checks API keys and sends
	// no mail, so it needs no mailer and should not warn about one.
	noMail bool
}

func loadConfig(getenv func(string) string) config {
	c := config{
		Cloud: getenv("NICEDAY_CLOUD"), Cell: getenv("NICEDAY_CELL"), Addr: getenv("NICEDAY_ADDR"),
		DBSecret: getenv("NICEDAY_DB_SECRET"), APIDBSecret: getenv("NICEDAY_API_DB_SECRET"),
		WorkerDBSecret: getenv("NICEDAY_WORKER_DB_SECRET"), RetentionDBSecret: getenv("NICEDAY_RETENTION_DB_SECRET"),
		KMSKey: getenv("NICEDAY_KMS_KEY"), AuditBucket: getenv("NICEDAY_AUDIT_BUCKET"),
		PublicURL: getenv("NICEDAY_PUBLIC_URL"), IngestURL: getenv("NICEDAY_INGEST_URL"), WebDir: getenv("NICEDAY_WEB_DIR"),
		PathKeySecret: getenv("NICEDAY_PATH_KEY_SECRET"), BillingProvider: getenv("NICEDAY_BILLING"),
		SetupTokenSecret: getenv("NICEDAY_SETUP_TOKEN_SECRET"), AdminEmail: getenv("NICEDAY_ADMIN_EMAIL"),
		ClientIPHeader: getenv("NICEDAY_CLIENT_IP_HEADER"),
		TLSCert:        getenv("NICEDAY_TLS_CERT"), TLSKey: getenv("NICEDAY_TLS_KEY"),
		SSOAllowPrivateNetworks: getenv("NICEDAY_SSO_ALLOW_PRIVATE_NETWORKS") == "true",
		SMTPAddr:                getenv("NICEDAY_SMTP_ADDR"), SMTPFrom: getenv("NICEDAY_SMTP_FROM"),
		SMTPUser: getenv("NICEDAY_SMTP_USER"), SMTPPasswordSecret: getenv("NICEDAY_SMTP_PASSWORD_SECRET"),
		MailFile: getenv("NICEDAY_MAIL_FILE"),
	}
	if c.Cloud == "" {
		c.Cloud = "local"
	}
	if c.Addr == "" {
		c.Addr = ":8080"
	}
	if c.PublicURL == "" {
		port := "8080"
		if _, p, err := net.SplitHostPort(c.Addr); err == nil && p != "" {
			port = p
		}
		c.PublicURL = "http://localhost:" + port
	}
	if c.IngestURL == "" {
		c.IngestURL = c.PublicURL
	}
	c.AuditArchiveDays = 365
	return c
}

// hosted: the SaaS cells (us, eu) take signups; self-managed (self, or unset)
// uses the first-run /setup instead.
func (c config) hosted() bool { return c.Cell == "us" || c.Cell == "eu" }

// region of orgs created on this cell.
func (c config) region() string {
	if c.Cell == "eu" {
		return "eu"
	}
	return "us"
}

// providers maps NICEDAY_CLOUD to builder B's constructors. Each reads its
// own environment variables (see the package docs).
var providers = map[string]func(ctx context.Context) (cloud.Provider, error){
	"local": local.New,
	"aws":   aws.New,
	"gcp":   gcp.New,
	"azure": azure.New,
}

func provider(ctx context.Context, c config) (cloud.Provider, error) {
	f, ok := providers[c.Cloud]
	if !ok {
		return cloud.Provider{}, fmt.Errorf("NICEDAY_CLOUD=%q is not available in this build", c.Cloud)
	}
	p, err := f(ctx)
	if err != nil {
		return cloud.Provider{}, fmt.Errorf("NICEDAY_CLOUD=%s: %w", c.Cloud, err)
	}
	return p, nil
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
