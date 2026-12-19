// SPDX-License-Identifier: Apache-2.0

package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/audit"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity/rbac"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/policy"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/ratelimit"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tenant"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tokens"
)

// AdminStore is what the API-key routes on the ingest host need beyond Store.
type AdminStore interface {
	PatchFleetPolicy(ctx context.Context, fleet tenant.FleetID, p PolicyPatch, actor audit.Actor, ip, ua string) (policy.Policy, error)
	LatestReports(ctx context.Context, fleet tenant.FleetID) ([]Report, error)
}

// NodeName is the OSS node-name rule.
var NodeName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// Handler serves the ingest host.
type Handler struct {
	Store Store
	Admin AdminStore // nil: PUT /v1/policy and GET /v1/nodes answer 401 to keys
	// Keys authenticates ndk_ API keys (identity, builder D). Nil: keys get 401.
	Keys identity.Authenticator
	// NodeLimit limits node requests per token id; KeyLimit per API key id.
	NodeLimit, KeyLimit ratelimit.Limiter
	Log                 *slog.Logger
	Now                 func() time.Time
}

func (h *Handler) log() *slog.Logger {
	if h.Log != nil {
		return h.Log
	}
	return slog.Default()
}

func (h *Handler) now() time.Time {
	if h.Now != nil {
		return h.Now().UTC()
	}
	return time.Now().UTC()
}

// Routes registers the ingest routes. The ingest host serves nothing else.
func (h *Handler) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/policy", h.getPolicy)
	mux.HandleFunc("PUT /v1/policy", h.putPolicy)
	mux.HandleFunc("POST /v1/report", h.postReport)
	mux.HandleFunc("GET /v1/nodes", h.getNodes)
}

// Ingest errors are JSON; OSS nodes ignore the body.
func fail(w http.ResponseWriter, code int, kind, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	b, _ := json.Marshal(map[string]string{"error": kind, "message": msg})
	w.Write(append(b, '\n'))
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}

func bearer(r *http.Request) string {
	a := r.Header.Get("Authorization")
	if len(a) > 7 && strings.EqualFold(a[:7], "bearer ") {
		return strings.TrimSpace(a[7:])
	}
	return ""
}

type caller struct {
	node *NodeIdentity        // node token
	key  *identity.Principal  // API key
}

// authenticate resolves the bearer: ndt_ through the node-token lookup, ndk_
// through identity. Anything else (admin tokens, sessions, SCIM) is 401 here.
func (h *Handler) authenticate(w http.ResponseWriter, r *http.Request) (caller, bool) {
	tok := bearer(r)
	switch {
	case strings.HasPrefix(tok, string(tokens.Node)):
		ni, ok, err := h.Store.AuthenticateNode(r.Context(), tok)
		if err != nil {
			h.log().Error("ingest: node auth", "err", err)
			fail(w, http.StatusInternalServerError, "internal", "internal error")
			return caller{}, false
		}
		if !ok {
			fail(w, http.StatusUnauthorized, "unauthorized", "invalid token")
			return caller{}, false
		}
		return caller{node: &ni}, true
	case strings.HasPrefix(tok, string(tokens.APIKey)) && h.Keys != nil:
		p, ok, err := h.Keys.Authenticate(r)
		if err != nil {
			h.log().Error("ingest: key auth", "err", err)
			fail(w, http.StatusInternalServerError, "internal", "internal error")
			return caller{}, false
		}
		if !ok || p.Kind != identity.KindAPIKey || p.Org == "" {
			fail(w, http.StatusUnauthorized, "unauthorized", "invalid token")
			return caller{}, false
		}
		if h.KeyLimit != nil {
			if ok, retry := h.KeyLimit.Allow("key:" + p.ID); !ok {
				ratelimit.Deny(w, retry)
				return caller{}, false
			}
		}
		return caller{key: &p}, true
	}
	fail(w, http.StatusUnauthorized, "unauthorized", "invalid token")
	return caller{}, false
}

// keyFleet checks that an API key is scoped to exactly one fleet and holds perm
// there. An org-wide key names no fleet, so it gets 403 (openapi.yaml).
func keyFleet(w http.ResponseWriter, p *identity.Principal, perm rbac.Permission) (tenant.FleetID, bool) {
	if p.KeyFleet == "" || !p.Can(perm, p.KeyFleet) {
		fail(w, http.StatusForbidden, "forbidden", "needs an API key scoped to one fleet with a sufficient role")
		return "", false
	}
	return p.KeyFleet, true
}

func (h *Handler) limitNode(w http.ResponseWriter, what string, ni *NodeIdentity) bool {
	if h.NodeLimit == nil {
		return true
	}
	if ok, retry := h.NodeLimit.Allow(what + ":" + string(ni.Node)); !ok {
		ratelimit.Deny(w, retry)
		return false
	}
	return true
}

func (h *Handler) getPolicy(w http.ResponseWriter, r *http.Request) {
	c, ok := h.authenticate(w, r)
	if !ok {
		return
	}
	var org tenant.OrgID
	var fleet tenant.FleetID
	if c.node != nil {
		if !h.limitNode(w, "policy", c.node) {
			return
		}
		org, fleet = c.node.Org, c.node.Fleet
	} else {
		if fleet, ok = keyFleet(w, c.key, rbac.ReadFleet); !ok {
			return
		}
		org = c.key.Org
	}
	p, err := h.Store.EffectivePolicy(tenant.WithOrg(r.Context(), org), fleet)
	if err != nil {
		h.log().Error("ingest: policy", "err", err)
		fail(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	// Exactly the six OSS fields (invariant I1): policy.Policy has nothing else.
	writeJSON(w, p)
}

func (h *Handler) putPolicy(w http.ResponseWriter, r *http.Request) {
	c, ok := h.authenticate(w, r)
	if !ok {
		return
	}
	if c.node != nil {
		fail(w, http.StatusForbidden, "forbidden", "node tokens cannot change policy")
		return
	}
	fleet, ok := keyFleet(w, c.key, rbac.WritePolicy)
	if !ok {
		return
	}
	if h.Admin == nil {
		fail(w, http.StatusNotImplemented, "not_implemented", "not available")
		return
	}
	// JSON only, as the OSS server: a cross-site form cannot post JSON.
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		fail(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json")
		return
	}
	var p PolicyPatch
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16))
	d.DisallowUnknownFields()
	if err := d.Decode(&p); err != nil {
		fail(w, http.StatusBadRequest, "invalid", "body must be a JSON policy with only the six policy fields")
		return
	}
	actor := audit.Actor{Type: audit.ActorAPIKey, ID: c.key.ID, Label: c.key.Label}
	eff, err := h.Admin.PatchFleetPolicy(tenant.WithOrg(r.Context(), c.key.Org), fleet, p, actor, clientIP(r), r.UserAgent())
	if err != nil {
		h.log().Error("ingest: put policy", "err", err)
		fail(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	writeJSON(w, eff)
}

func (h *Handler) getNodes(w http.ResponseWriter, r *http.Request) {
	c, ok := h.authenticate(w, r)
	if !ok {
		return
	}
	if c.node != nil {
		fail(w, http.StatusForbidden, "forbidden", "node tokens cannot list nodes")
		return
	}
	fleet, ok := keyFleet(w, c.key, rbac.ReadFleet)
	if !ok {
		return
	}
	if h.Admin == nil {
		fail(w, http.StatusNotImplemented, "not_implemented", "not available")
		return
	}
	reps, err := h.Admin.LatestReports(tenant.WithOrg(r.Context(), c.key.Org), fleet)
	if err != nil {
		h.log().Error("ingest: nodes", "err", err)
		fail(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	writeJSON(w, reps)
}

func (h *Handler) postReport(w http.ResponseWriter, r *http.Request) {
	c, ok := h.authenticate(w, r)
	if !ok {
		return
	}
	if c.node == nil {
		fail(w, http.StatusForbidden, "forbidden", "only node tokens can report")
		return
	}
	ni := c.node
	if !h.limitNode(w, "report", ni) {
		return
	}
	// No Content-Type check: the OSS node sends none.
	var rep Report
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, MaxReportBytes)).Decode(&rep); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			fail(w, http.StatusRequestEntityTooLarge, "too_large", "report too large")
			return
		}
		fail(w, http.StatusBadRequest, "invalid", "report is not valid JSON")
		return
	}
	// The node name comes from the token; the body may only repeat it.
	if rep.Node != "" && rep.Node != ni.Name {
		fail(w, http.StatusForbidden, "forbidden", "token is for another node")
		return
	}
	for _, a := range rep.Actions {
		if a.Action != "tow" && a.Action != "crush" {
			fail(w, http.StatusBadRequest, "invalid", "actions may only be tow or crush")
			return
		}
		if a.ID == "" || len(a.ID) > 256 || a.Time.IsZero() {
			fail(w, http.StatusBadRequest, "invalid", "action needs id and time")
			return
		}
	}
	if len(rep.Actions) > 10000 {
		fail(w, http.StatusBadRequest, "invalid", "too many actions")
		return
	}
	rep.Node, rep.Auth, rep.Time = ni.Name, "node", h.now().Truncate(time.Microsecond)
	if rep.Mode != policy.Tow {
		rep.Mode = policy.Observe // nodes clamp the same way
	}
	if len(rep.Items) > MaxItems {
		rep.Items = rep.Items[:MaxItems]
	}
	if err := h.Store.SaveReport(r.Context(), *ni, rep); err != nil {
		h.log().Error("ingest: save report", "err", err, "node", string(ni.Node))
		fail(w, http.StatusInternalServerError, "internal", "could not save")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// clientIP is the remote address (the load balancer sets RemoteAddr via its
// own proxy protocol handling; X-Forwarded-For is not trusted here).
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return ""
	}
	return host
}
