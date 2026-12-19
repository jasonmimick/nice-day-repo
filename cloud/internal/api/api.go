// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/audit"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/billing"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/cloud"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity/rbac"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/metrics"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/ratelimit"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/store"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tenant"
)

// Config wires the console API.
type Config struct {
	DB      store.DB
	Audit   *audit.PG // Appender, Verifier and List
	Metrics metrics.Reader
	Billing billing.Provider // nil: billing.Noop
	KMS     cloud.KMS        // encrypts webhook secrets; nil refuses webhook sinks with a secret
	// KeyLimit limits API-key callers per key id (10/s, burst 50).
	KeyLimit ratelimit.Limiter
	// IngestURL is shown in the enroll command and the org (NICEDAY_INGEST_URL).
	IngestURL string
	// WebhookCheck validates a SIEM webhook URL at creation; nil means
	// audit.CheckWebhookURL (https, no private or metadata addresses).
	WebhookCheck func(ctx context.Context, rawURL string) error
	// PathKey says whether ingest has a path key (NICEDAY_PATH_KEY_SECRET);
	// without one, path_mode hashed or none is refused (422).
	PathKey bool
	// Tester delivers a test event for POST .../audit-sinks/{sink}/test.
	Tester SinkTester
	Log    *slog.Logger
	Now    func() time.Time
}

// API is the console API for builder A's routes.
type API struct{ c Config }

// New returns the API.
func New(c Config) *API {
	if c.Billing == nil {
		c.Billing = billing.Noop{}
	}
	if c.Log == nil {
		c.Log = slog.Default()
	}
	if c.WebhookCheck == nil {
		c.WebhookCheck = audit.CheckWebhookURL
	}
	return &API{c: c}
}

func (a *API) now() time.Time {
	if a.c.Now != nil {
		return a.c.Now().UTC()
	}
	return time.Now().UTC()
}

type handler func(w http.ResponseWriter, r *http.Request, p identity.Principal)

// Routes registers A's console routes, each behind mw (identity's middleware:
// authentication, CSRF, {org} check). Unauthenticated billing webhooks are
// registered without mw; they verify the provider's signature.
func (a *API) Routes(mux *http.ServeMux, mw identity.Middleware) {
	h := func(pattern string, fn handler) { mux.Handle(pattern, mw(a.wrap(fn))) }
	org := "/api/v1/orgs/{org}"
	h("GET "+org, a.getOrg)
	h("PATCH "+org, a.patchOrg)
	h("GET "+org+"/fleets", a.listFleets)
	h("POST "+org+"/fleets", a.createFleet)
	h("GET "+org+"/fleets/{fleet}", a.getFleet)
	h("PATCH "+org+"/fleets/{fleet}", a.patchFleet)
	h("DELETE "+org+"/fleets/{fleet}", a.deleteFleet)
	h("GET "+org+"/policy", a.getOrgPolicy)
	h("PUT "+org+"/policy", a.putOrgPolicy)
	h("GET "+org+"/fleets/{fleet}/policy", a.getFleetPolicy)
	h("PUT "+org+"/fleets/{fleet}/policy", a.putFleetPolicy)
	h("DELETE "+org+"/fleets/{fleet}/policy", a.deleteFleetPolicy)
	h("GET "+org+"/fleets/{fleet}/nodes", a.listNodes)
	h("POST "+org+"/fleets/{fleet}/nodes", a.enrollNode)
	h("GET "+org+"/fleets/{fleet}/nodes/{node}", a.getNode)
	h("DELETE "+org+"/fleets/{fleet}/nodes/{node}", a.deleteNode)
	h("POST "+org+"/fleets/{fleet}/nodes/{node}/rotate", a.rotateNode)
	h("POST "+org+"/fleets/{fleet}/nodes/{node}/revoke", a.revokeNode)
	h("GET "+org+"/fleets/{fleet}/nodes/{node}/report", a.getReport)
	h("GET "+org+"/review-items", a.reviewItems)
	h("GET "+org+"/metrics", a.getMetrics)
	h("GET "+org+"/audit", a.listAudit)
	h("GET "+org+"/audit/verify", a.verifyAudit)
	h("GET "+org+"/audit-sinks", a.listSinks)
	h("POST "+org+"/audit-sinks", a.createSink)
	h("DELETE "+org+"/audit-sinks/{sink}", a.deleteSink)
	h("POST "+org+"/audit-sinks/{sink}/test", a.testSink)
	h("GET "+org+"/billing", a.getBilling)
	h("POST "+org+"/billing/portal", a.billingPortal)
	mux.HandleFunc("POST /webhooks/stripe", a.webhook("stripe"))
	mux.HandleFunc("POST /webhooks/aws-marketplace", a.webhook("aws_marketplace"))
	mux.HandleFunc("POST /marketplace/aws", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, r, http.StatusNotImplemented, "not_implemented", "AWS Marketplace fulfillment is not available yet")
	})
}

// wrap enforces, again, what the middleware should already have: a principal,
// and an {org} equal to its org (404 otherwise, so slugs cannot be probed).
func (a *API) wrap(fn handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := identity.From(r.Context())
		if !ok || p.Org == "" {
			writeErr(w, r, http.StatusUnauthorized, "unauthorized", "authentication required")
			return
		}
		if org, err := tenant.Org(r.Context()); err != nil || org != p.Org {
			writeErr(w, r, http.StatusUnauthorized, "unauthorized", "authentication required")
			return
		}
		if r.PathValue("org") != p.OrgSlug || p.OrgSlug == "" {
			writeErr(w, r, http.StatusNotFound, "not_found", "not found")
			return
		}
		if p.Kind == identity.KindSCIM {
			writeErr(w, r, http.StatusUnauthorized, "unauthorized", "SCIM tokens are for /scim/v2 only")
			return
		}
		if p.Kind == identity.KindAPIKey && a.c.KeyLimit != nil {
			if ok, retry := a.c.KeyLimit.Allow("key:" + p.ID); !ok {
				ratelimit.Deny(w, retry)
				return
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		fn(w, r, p)
	})
}

// --- errors and JSON -------------------------------------------------------

type ctxKey struct{}

var reqIDOK = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// RequestID sets X-Request-Id on every response (and keeps a client's value if
// it is 1-64 of [A-Za-z0-9._-]).
func RequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Request-Id")
		if !reqIDOK.MatchString(id) {
			b := make([]byte, 12)
			rand.Read(b)
			id = hex.EncodeToString(b)
		}
		w.Header().Set("X-Request-Id", id)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, id)))
	})
}

func requestID(r *http.Request) string {
	s, _ := r.Context().Value(ctxKey{}).(string)
	return s
}

// apiError is the Error schema.
type apiError struct {
	Error     string `json:"error"`
	Message   string `json:"message,omitempty"`
	RequestID string `json:"request_id,omitempty"`
}

func writeErr(w http.ResponseWriter, r *http.Request, code int, kind, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(apiError{kind, msg, requestID(r)})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

var errStatus = errors.New("status written")

// internal logs err and writes 500 without detail.
func (a *API) internal(w http.ResponseWriter, r *http.Request, err error) {
	a.c.Log.Error("api", "err", err, "path", r.URL.Path, "request_id", requestID(r))
	writeErr(w, r, http.StatusInternalServerError, "internal", "internal error")
}

// fail maps store errors and writes the response.
func (a *API) fail(w http.ResponseWriter, r *http.Request, err error) {
	var he *httpErr
	switch {
	case errors.As(err, &he):
		writeErr(w, r, he.code, he.kind, he.msg)
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, r, http.StatusNotFound, "not_found", "not found")
	case errors.Is(err, store.ErrConflict):
		writeErr(w, r, http.StatusConflict, "conflict", "already exists")
	case errors.Is(err, store.ErrInvalid):
		writeErr(w, r, http.StatusUnprocessableEntity, "invalid", "invalid input")
	default:
		a.internal(w, r, err)
	}
}

type httpErr struct {
	code      int
	kind, msg string
}

func (e *httpErr) Error() string { return e.msg }

func forbidden() error {
	return &httpErr{http.StatusForbidden, "forbidden", "your role does not allow this"}
}
func notFound() error { return &httpErr{http.StatusNotFound, "not_found", "not found"} }
func invalid(msg string) error {
	return &httpErr{http.StatusUnprocessableEntity, "invalid", msg}
}

// decode reads a JSON body (64 KiB, unknown fields rejected). It writes the
// error response itself and returns false on failure.
func decode(w http.ResponseWriter, r *http.Request, v any, required bool) bool {
	if r.ContentLength == 0 && !required {
		return true
	}
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		if r.ContentLength == 0 && r.Body == http.NoBody && !required {
			return true
		}
		writeErr(w, r, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json")
		return false
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		if errors.Is(err, io.EOF) && !required {
			return true
		}
		writeErr(w, r, http.StatusBadRequest, "invalid", "invalid JSON body")
		return false
	}
	return true
}

// --- permissions -------------------------------------------------------------

// actor is the audit actor for a principal.
func actor(p identity.Principal) audit.Actor {
	t := audit.ActorUser
	switch p.Kind {
	case identity.KindAPIKey:
		t = audit.ActorAPIKey
	case identity.KindSCIM:
		t = audit.ActorSCIM
	}
	return audit.Actor{Type: t, ID: p.ID, Label: p.Label}
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return ""
	}
	return host
}

func (a *API) event(r *http.Request, p identity.Principal, action, ttype, tid string, fleet tenant.FleetID, data map[string]any) audit.Event {
	return audit.Event{Actor: actor(p), Action: action, TargetType: ttype, TargetID: tid, Fleet: fleet,
		Data: data, IP: clientIP(r), UserAgent: r.UserAgent()}
}

// fleetScope says which fleets p may use perm on: all of them, or a list.
func fleetScope(p identity.Principal, perm rbac.Permission) (all bool, ids []tenant.FleetID) {
	if p.KeyFleet != "" {
		if p.Can(perm, p.KeyFleet) {
			return false, []tenant.FleetID{p.KeyFleet}
		}
		return false, nil
	}
	if p.Can(perm, "") {
		return true, nil
	}
	for f, role := range p.FleetRoles {
		if rbac.Allowed(role, perm) {
			ids = append(ids, f)
		}
	}
	return false, ids
}

func fleetIDs(ids []tenant.FleetID) []string {
	out := make([]string, len(ids))
	for i, f := range ids {
		out[i] = string(f)
	}
	return out
}

// fleetRow is a live fleet.
type fleetRow struct {
	ID        tenant.FleetID
	Slug      string
	Name      string
	CreatedAt time.Time
}

// loadFleet resolves {fleet} in tx. A missing, deleted or other-tenant fleet is
// 404, and so is one the principal may not even read (no existence leak).
func loadFleet(ctx context.Context, tx store.Tx, p identity.Principal, slug string, perm rbac.Permission) (fleetRow, error) {
	var f fleetRow
	var id string
	err := tx.QueryRow(ctx, `SELECT id::text, slug, name, created_at FROM fleets WHERE org_id = $1 AND slug = $2 AND deleted_at IS NULL`,
		string(tx.Org()), slug).Scan(&id, &f.Slug, &f.Name, &f.CreatedAt)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return f, notFound()
		}
		return f, err
	}
	f.ID = tenant.FleetID(id)
	// A key scoped to this fleet knows it exists (403, not 404).
	if !p.Can(rbac.ReadFleet, f.ID) && !p.Can(perm, f.ID) && p.KeyFleet != f.ID {
		return f, notFound()
	}
	if !p.Can(perm, f.ID) {
		return f, forbidden()
	}
	return f, nil
}

// --- pagination --------------------------------------------------------------

func limitOf(r *http.Request) (int, error) {
	s := r.URL.Query().Get("limit")
	if s == "" {
		return 50, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > 200 {
		return 0, invalid("limit must be 1-200")
	}
	return n, nil
}

func encCursor(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }

func decCursor(r *http.Request) (string, error) {
	c := r.URL.Query().Get("cursor")
	if c == "" {
		return "", nil
	}
	b, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil || len(b) > 256 {
		return "", invalid("bad cursor")
	}
	return string(b), nil
}

func ptrTime(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}
