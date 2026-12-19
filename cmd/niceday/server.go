package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	_ "embed"
	"encoding/json"
	"errors"
	"html/template"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed dashboard.html
var dashboardHTML string

var dashboard = template.Must(template.New("d").Funcs(template.FuncMap{
	"size": size, "ago": ago,
}).Parse(dashboardHTML))

var nodeName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

const nodeTTL = 7 * 24 * time.Hour

type server struct {
	mu        sync.RWMutex
	dir       string
	adminHash [32]byte
	tokens    *tokenStore
	policy    Policy
	nodes     map[string]Report
	audit     *os.File
	control   controlState // pause flags and approve/deny decisions per node
}

func newServer(dir, token string) (*server, error) {
	s := &server{dir: dir, adminHash: sha256.Sum256([]byte(token)), tokens: &tokenStore{dir: dir}, policy: defaultPolicy(), nodes: map[string]Report{}}
	if err := os.MkdirAll(filepath.Join(dir, "nodes"), 0o700); err != nil {
		return nil, err
	}
	if b, err := os.ReadFile(filepath.Join(dir, "policy.json")); err == nil {
		if err := json.Unmarshal(b, &s.policy); err != nil {
			return nil, err
		}
		s.policy = s.policy.clamp()
	}
	files, _ := filepath.Glob(filepath.Join(escapeGlob(dir), "nodes", "*.json"))
	for _, f := range files {
		var r Report
		if b, err := os.ReadFile(f); err == nil && json.Unmarshal(b, &r) == nil {
			s.nodes[r.Node] = r
		}
	}
	if err := s.loadControl(); err != nil {
		return nil, err
	}
	var err error
	s.audit, err = os.OpenFile(filepath.Join(dir, "audit.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	return s, err
}

func writeAtomic(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path+".new", b, 0o600); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}

// maxReportBytes bounds a report body. A full report (maxItems items) is well under it.
const maxReportBytes = 4 << 20

// caller is who a request authenticated as: the admin token, one node's token, or
// an approver's token.
type caller struct {
	admin    bool
	approver bool   // a person's token: read and approve or deny only
	node     string // the token's name, for node and approver tokens
}

// by is the name recorded in the audit log.
func (c caller) by() string {
	if c.admin {
		return "admin"
	}
	if c.approver {
		return "approver:" + c.node
	}
	return c.node
}

// identify checks a bearer token, or basic auth with the token as password for
// browsers. It returns false if the token is neither the admin token nor a live
// node token.
func (s *server) identify(r *http.Request) (caller, bool) {
	got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		_, got, _ = r.BasicAuth()
	}
	sum := sha256.Sum256([]byte(got))
	if subtle.ConstantTimeCompare(sum[:], s.adminHash[:]) == 1 {
		return caller{admin: true}, true
	}
	if n, role := s.tokens.lookup(got); n != "" {
		return caller{node: n, approver: role == "approver"}, true
	}
	return caller{}, false
}

// auth wraps h. Node tokens are let through only when nodeOK is set; everything
// else needs the admin token. Approver tokens never pass: they use authApprover.
func (s *server) auth(nodeOK bool, h func(http.ResponseWriter, *http.Request, caller)) http.HandlerFunc {
	return s.authAs(func(c caller) bool { return c.admin || nodeOK && !c.approver }, h)
}

// authApprover lets through the admin token and approver tokens.
func (s *server) authApprover(h func(http.ResponseWriter, *http.Request, caller)) http.HandlerFunc {
	return s.authAs(func(c caller) bool { return c.admin || c.approver }, h)
}

func (s *server) authAs(allow func(caller) bool, h func(http.ResponseWriter, *http.Request, caller)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, ok := s.identify(r)
		if !ok {
			w.Header().Set("WWW-Authenticate", `Basic realm="Nice Day Repo"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if !allow(c) {
			http.Error(w, "forbidden: this token cannot do that", http.StatusForbidden)
			return
		}
		h(w, r, c)
	}
}

func (s *server) handler() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok\n")) })
	m.HandleFunc("GET /v1/policy", s.auth(true, func(w http.ResponseWriter, r *http.Request, _ caller) {
		s.mu.RLock()
		p := s.policy
		s.mu.RUnlock()
		writeJSON(w, p)
	}))
	m.HandleFunc("PUT /v1/policy", s.auth(false, s.putPolicy))
	m.HandleFunc("POST /v1/report", s.auth(true, s.postReport))
	m.HandleFunc("GET /v1/nodes", s.authApprover(func(w http.ResponseWriter, r *http.Request, _ caller) { writeJSON(w, s.list()) }))
	m.HandleFunc("GET /v1/directives", s.auth(true, s.getDirectives))
	m.HandleFunc("POST /v1/nodes/{node}/proposals/{id}", s.authApprover(s.postDecision))
	m.HandleFunc("POST /v1/nodes/{node}/pause", s.auth(false, s.postPause))
	m.HandleFunc("GET /dashboard.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Write([]byte(dashboardJS))
	})
	m.HandleFunc("GET /{$}", s.authApprover(s.index))
	return m
}

// newHTTPServer sets the limits that keep slow or large clients from holding the
// server's connections or memory.
func newHTTPServer(addr string, h http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
		TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS12},
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func (s *server) putPolicy(w http.ResponseWriter, r *http.Request, c caller) {
	// Requiring JSON stops a cross-site form from changing policy with saved basic auth.
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		http.Error(w, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.policy // fields left out keep their current value
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16))
	d.DisallowUnknownFields()
	if err := d.Decode(&p); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	p = p.clamp()
	if err := writeAtomic(filepath.Join(s.dir, "policy.json"), p); err != nil {
		http.Error(w, "could not save", http.StatusInternalServerError)
		return
	}
	s.policy = p
	s.writeAudit(map[string]any{"time": time.Now().UTC(), "by": c.by(), "action": "policy", "policy": p})
	writeJSON(w, p)
}

func (s *server) postReport(w http.ResponseWriter, r *http.Request, c caller) {
	var rep Report
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxReportBytes)).Decode(&rep); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			http.Error(w, "report too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	rep.Auth = "shared"
	if !c.admin {
		// A node token names its node. The body cannot report for anyone else.
		if rep.Node != "" && rep.Node != c.node {
			http.Error(w, "forbidden: token is for node "+c.node, http.StatusForbidden)
			return
		}
		rep.Node, rep.Auth = c.node, "node"
	}
	if !nodeName.MatchString(rep.Node) {
		http.Error(w, "bad node name", http.StatusBadRequest)
		return
	}
	rep.Time = time.Now().UTC()
	if len(rep.Items) > maxItems {
		rep.Items = rep.Items[:maxItems]
	}
	rep.Proposals = cleanProposals(rep.Proposals)
	var lines []byte
	for _, a := range rep.Actions {
		// Nodes only tow and crush. Any other kind would let report input pose as a
		// server-written audit line such as a policy or token change.
		if a.Action != "tow" && a.Action != "crush" {
			http.Error(w, "bad action "+strconv.Quote(a.Action), http.StatusBadRequest)
			return
		}
		b, _ := json.Marshal(struct {
			Node string `json:"node"`
			By   string `json:"by"`
			Action
		}{rep.Node, c.by(), a})
		lines = append(append(lines, b...), '\n')
	}
	rep.Actions = nil
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(lines) > 0 {
		if _, err := s.audit.Write(lines); err != nil {
			http.Error(w, "could not save", http.StatusInternalServerError)
			return
		}
	}
	if err := writeAtomic(filepath.Join(s.dir, "nodes", rep.Node+".json"), rep); err != nil {
		http.Error(w, "could not save", http.StatusInternalServerError)
		return
	}
	s.nodes[rep.Node] = rep
	s.pruneDecisions(rep)
	w.WriteHeader(http.StatusNoContent)
}

// writeAudit appends one line. The caller holds s.mu.
func (s *server) writeAudit(v any) {
	b, _ := json.Marshal(v)
	s.audit.Write(append(b, '\n'))
}

// list returns current nodes, dropping any that have not reported for nodeTTL.
func (s *server) list() []Report {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Report, 0, len(s.nodes))
	for k, n := range s.nodes {
		if time.Since(n.Time) > nodeTTL {
			delete(s.nodes, k)
			os.Remove(filepath.Join(s.dir, "nodes", k+".json"))
			continue
		}
		out = append(out, n)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i].Totals["tow"].Bytes, out[j].Totals["tow"].Bytes
		return a > b || a == b && out[i].Node < out[j].Node
	})
	return out
}

func (s *server) index(w http.ResponseWriter, r *http.Request, c caller) {
	type row struct {
		Node string
		Item
	}
	nodes := s.list()
	sum := map[string]Tally{}
	var review []row
	for _, n := range nodes {
		for k, t := range n.Totals {
			v := sum[k]
			v.Count += t.Count
			v.Bytes += t.Bytes
			sum[k] = v
		}
		for _, it := range n.Items {
			if it.Verdict == "review" {
				review = append(review, row{n.Node, it})
			}
		}
	}
	sort.SliceStable(review, func(i, j int) bool { return review[i].Bytes > review[j].Bytes })
	s.mu.RLock()
	p := s.policy
	props := s.proposalRows(nodes)
	paused := map[string]bool{}
	for k, v := range s.control.Paused {
		paused[k] = v.Paused
	}
	s.mu.RUnlock()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// Scripts come only from /dashboard.js; it sends decisions as JSON, which a
	// cross-site form cannot do.
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'self'; connect-src 'self'; form-action 'none'; frame-ancestors 'none'")
	dashboard.Execute(w, map[string]any{"Nodes": nodes[:min(len(nodes), 100)], "Total": len(nodes),
		"Sum": sum, "Review": review[:min(len(review), 100)], "ReviewTotal": len(review), "Policy": p,
		"Proposals": props[:min(len(props), 200)], "ProposalTotal": len(props), "Paused": paused,
		"CanApprove": c.admin || c.approver, "CanControl": c.admin, "Who": c.by()})
}
