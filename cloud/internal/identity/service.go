// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/audit"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/cloud"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity/internal/safehttp"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity/oidc"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/redact"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/store"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tenant"
)

// OrgInput is what Bootstrap needs to create an org. It mirrors the planned
// store.OrgInput (docs/PLAN.md); cmd/cloud adapts store.Bootstrap to
// Config.Bootstrap.
type OrgInput struct {
	ID     tenant.OrgID
	Slug   string
	Name   string
	Region string // us, eu
	Plan   string // free, team, enterprise
}

// Message is one email. Body holds a sign-in link, so it is a Secret:
// mailers must not log it.
type Message struct {
	To      string
	Subject string
	Body    redact.Secret
}

// Mailer sends login and invitation emails (SMTP, SES, ...). Wired by cmd/cloud.
type Mailer interface {
	Send(ctx context.Context, m Message) error
}

// TXTResolver looks up DNS TXT records (net.Resolver satisfies it).
type TXTResolver interface {
	LookupTXT(ctx context.Context, name string) ([]string, error)
}

// Config configures the identity service. It holds names and URLs, never
// secret values.
type Config struct {
	// PublicURL is the console origin, e.g. https://app.us.niceday.cloud (no
	// trailing slash). Magic links, OIDC redirect URIs and SAML ACS URLs are
	// built from it.
	PublicURL string
	// IngestURL is shown in Org.ingest_url.
	IngestURL string
	// Hosted enables /auth/signup and disables /setup (self-managed is the
	// opposite).
	Hosted bool
	// Region is the cell's region for orgs created here (us, eu).
	Region string
	// SetupTokenSecret names the secret holding the first-run setup token.
	SetupTokenSecret string
	// InsecureCookies drops the Secure flag; only for plain-HTTP localhost.
	InsecureCookies bool
	// SSOAllowPrivateNetworks lets OIDC discovery and SAML metadata URLs
	// resolve to private addresses (self-managed installs with an internal
	// IdP). Hosted cells leave it off (SSRF).
	SSOAllowPrivateNetworks bool

	Mailer    Mailer
	Bootstrap func(ctx context.Context, tx store.Tx, in OrgInput) error
	Resolver  TXTResolver  // default net.DefaultResolver
	IdPClient *http.Client // default safehttp.New(SSOAllowPrivateNetworks); tests inject a TLS client
	Logger    *slog.Logger
}

// Service is the identity service: authentication middleware and the /auth,
// /setup, /scim/v2 and identity-owned /api/v1 routes.
type Service struct {
	cfg     Config
	db      store.DB
	kms     cloud.KMS
	secrets cloud.Secrets
	audit   audit.Appender
	rp      *oidc.RP
	idp     *http.Client
	log     *slog.Logger

	bg    sync.WaitGroup
	bgSem chan struct{}
}

// New builds the service. db, kms, secrets and aud must be non-nil.
func New(cfg Config, db store.DB, kms cloud.KMS, secrets cloud.Secrets, aud audit.Appender) (*Service, error) {
	if db == nil || kms == nil || secrets == nil || aud == nil {
		return nil, errors.New("identity: db, kms, secrets and audit are required")
	}
	if cfg.Bootstrap == nil || cfg.Mailer == nil {
		return nil, errors.New("identity: Config.Bootstrap and Config.Mailer are required")
	}
	cfg.PublicURL = strings.TrimRight(cfg.PublicURL, "/")
	if !strings.HasPrefix(cfg.PublicURL, "https://") && !(cfg.InsecureCookies && strings.HasPrefix(cfg.PublicURL, "http://")) {
		return nil, errors.New("identity: PublicURL must be https (http only with InsecureCookies for localhost)")
	}
	if cfg.Region == "" {
		cfg.Region = "us"
	}
	if cfg.Resolver == nil {
		cfg.Resolver = net.DefaultResolver
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	idp := cfg.IdPClient
	if idp == nil {
		idp = safehttp.New(cfg.SSOAllowPrivateNetworks)
	}
	return &Service{cfg: cfg, db: db, kms: kms, secrets: secrets, audit: aud,
		rp: oidc.New(idp), idp: idp, log: cfg.Logger, bgSem: make(chan struct{}, maxBackground)}, nil
}

// Middleware authenticates console API requests (session cookie or API key),
// enforces CSRF on cookie mutations, and answers 404 when the {org} path value
// is not the credential's org.
func (s *Service) Middleware() Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, ok, err := s.Authenticate(r)
			if err != nil {
				s.fail(w, r, err)
				return
			}
			if !ok {
				writeErr(w, http.StatusUnauthorized, "unauthorized", "")
				return
			}
			if p.Kind == KindUser && !csrfOK(r, p.CSRF) {
				writeErr(w, http.StatusForbidden, "csrf", "missing or wrong X-Niceday-CSRF header or non-JSON body")
				return
			}
			if org := r.PathValue("org"); org != "" && org != p.OrgSlug {
				writeErr(w, http.StatusNotFound, "not_found", "")
				return
			}
			next.ServeHTTP(w, r.WithContext(WithPrincipal(r.Context(), p)))
		})
	}
}

// Routes registers identity's routes. Patterns carry methods and never
// overlap builder A's /api/v1 patterns (see TestRoutesDoNotCollide).
func (s *Service) Routes(mux *http.ServeMux) {
	mw := s.Middleware()
	api := func(pattern string, h http.HandlerFunc) { mux.Handle(pattern, mw(h)) }

	mux.HandleFunc("POST /setup", s.handleSetup)
	mux.HandleFunc("POST /auth/login", s.handleLogin)
	mux.HandleFunc("POST /auth/signup", s.handleSignup)
	mux.HandleFunc("GET /auth/magic/{token}", s.handleMagicConfirm)
	mux.HandleFunc("POST /auth/magic/{token}", s.handleMagic)
	mux.HandleFunc("POST /auth/logout", s.handleLogout)
	mux.HandleFunc("GET /auth/oidc/{connection}/start", s.handleOIDCStart)
	mux.HandleFunc("GET /auth/oidc/{connection}/callback", s.handleOIDCCallback)
	mux.HandleFunc("GET /auth/saml/{connection}/metadata", s.handleSAMLMetadata)
	mux.HandleFunc("GET /auth/saml/{connection}/start", s.handleSAMLStart)
	mux.HandleFunc("POST /auth/saml/{connection}/acs", s.handleSAMLACS)

	mux.Handle("/scim/v2/", s.scimHandler())

	api("GET /api/v1/me", s.handleMe)
	api("GET /api/v1/orgs/{org}/members", s.handleMembersList)
	api("PATCH /api/v1/orgs/{org}/members/{user}", s.handleMemberPatch)
	api("DELETE /api/v1/orgs/{org}/members/{user}", s.handleMemberDelete)
	api("POST /api/v1/orgs/{org}/invitations", s.handleInvite)
	api("GET /api/v1/orgs/{org}/api-keys", s.handleKeysList)
	api("POST /api/v1/orgs/{org}/api-keys", s.handleKeyCreate)
	api("DELETE /api/v1/orgs/{org}/api-keys/{key}", s.handleKeyRevoke)
	api("GET /api/v1/orgs/{org}/sso", s.handleSSOGet)
	api("PUT /api/v1/orgs/{org}/sso", s.handleSSOPut)
	api("DELETE /api/v1/orgs/{org}/sso", s.handleSSODelete)
	api("POST /api/v1/orgs/{org}/domains", s.handleDomainAdd)
	api("POST /api/v1/orgs/{org}/domains/{domain}/verify", s.handleDomainVerify)
	api("POST /api/v1/orgs/{org}/scim-tokens", s.handleSCIMTokenCreate)
}

func (s *Service) secure() bool { return !s.cfg.InsecureCookies }

// fail logs an infrastructure error (never secrets: callers only pass errors
// built from SQL/driver/KMS failures) and answers 500.
func (s *Service) fail(w http.ResponseWriter, r *http.Request, err error) {
	s.log.ErrorContext(r.Context(), "identity error", "path", r.URL.Path, "err", err.Error())
	writeErr(w, http.StatusInternalServerError, "internal", "")
}

func (s *Service) now() time.Time { return time.Now() }

// maxBackground bounds concurrent background tasks (login and signup mail).
const maxBackground = 64

// background runs f after the response is decided, so that work which depends
// on whether a user exists (creating a link, talking to the mail server) does
// not show in response times. A full queue drops the task: the caller has
// already given the same answer either way. f must not log secrets; its error
// is logged by message only.
func (s *Service) background(ctx context.Context, task string, f func(ctx context.Context) error) {
	select {
	case s.bgSem <- struct{}{}:
	default:
		s.log.WarnContext(ctx, "identity background queue full; task dropped", "task", task)
		return
	}
	s.bg.Add(1)
	ctx = context.WithoutCancel(ctx)
	go func() {
		defer s.bg.Done()
		defer func() { <-s.bgSem }()
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		if err := f(ctx); err != nil {
			s.log.ErrorContext(ctx, "identity background task failed", "task", task, "err", err.Error())
		}
	}()
}

// Wait blocks until background tasks (login and signup mail) have finished.
// cmd/cloud calls it on graceful shutdown, after the HTTP server stops.
func (s *Service) Wait() { s.bg.Wait() }

// actor is the audit actor for a principal.
func actor(p Principal) audit.Actor {
	switch p.Kind {
	case KindAPIKey:
		return audit.Actor{Type: audit.ActorAPIKey, ID: p.ID, Label: p.Label}
	case KindSCIM:
		return audit.Actor{Type: audit.ActorSCIM, ID: p.ID, Label: "scim"}
	}
	return audit.Actor{Type: audit.ActorUser, ID: p.ID, Label: p.Label}
}

// event fills request fields of an audit event.
func event(r *http.Request, a audit.Actor, action, ttype, tid string, data map[string]any) audit.Event {
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		ip = ""
	}
	ua := r.UserAgent()
	if len(ua) > 256 {
		ua = ua[:256]
	}
	return audit.Event{Actor: a, Action: action, TargetType: ttype, TargetID: tid, Data: data, IP: ip, UserAgent: ua}
}
