package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Server side of remote control. The server stores, per node, a pause flag and
// approve/deny decisions keyed by proposal ID. A node fetches them with
// GET /v1/directives. Nothing in a directive names a path: a decision is an ID the
// node itself made up, and the node checks it against its own store.

//go:embed dashboard.js
var dashboardJS string

// Decision is a person's answer to one proposal. It is all a node receives.
type Decision struct {
	ID       string    `json:"id"`
	Decision string    `json:"decision"` // approve or deny
	By       string    `json:"by"`
	Time     time.Time `json:"time"`
}

type pauseFlag struct {
	Paused bool      `json:"paused"`
	By     string    `json:"by"`
	Time   time.Time `json:"time"`
}

// Directives is the reply to GET /v1/directives.
type Directives struct {
	Paused    bool       `json:"paused"`
	Decisions []Decision `json:"decisions"`
}

type controlState struct {
	Paused    map[string]pauseFlag           `json:"paused"`
	Decisions map[string]map[string]Decision `json:"decisions"` // node -> proposal ID -> decision
}

func (s *server) loadControl() error {
	s.control = controlState{Paused: map[string]pauseFlag{}, Decisions: map[string]map[string]Decision{}}
	b, err := os.ReadFile(filepath.Join(s.dir, "control.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, &s.control); err != nil {
		return err
	}
	if s.control.Paused == nil {
		s.control.Paused = map[string]pauseFlag{}
	}
	if s.control.Decisions == nil {
		s.control.Decisions = map[string]map[string]Decision{}
	}
	return nil
}

// saveControl writes control.json. The caller holds s.mu.
func (s *server) saveControl() error {
	return writeAtomic(filepath.Join(s.dir, "control.json"), s.control)
}

// cleanProposals drops malformed proposals from a report and bounds their number.
func cleanProposals(in []ProposalView) []ProposalView {
	var out []ProposalView
	seen := map[string]bool{}
	for _, p := range in {
		if !proposalID.MatchString(p.ID) || seen[p.ID] || len(out) >= maxReportedProposals {
			continue
		}
		seen[p.ID] = true
		p.State = ""
		out = append(out, p)
	}
	return out
}

// pruneDecisions forgets decisions for proposals the node no longer reports as
// pending: the node has acted on them, or they expired. The caller holds s.mu.
func (s *server) pruneDecisions(rep Report) {
	ds := s.control.Decisions[rep.Node]
	if len(ds) == 0 {
		return
	}
	live := map[string]bool{}
	for _, p := range rep.Proposals {
		live[p.ID] = true
	}
	changed := false
	for id := range ds {
		if !live[id] {
			delete(ds, id)
			changed = true
		}
	}
	if len(ds) == 0 {
		delete(s.control.Decisions, rep.Node)
	}
	if changed {
		s.saveControl()
	}
}

// nodeFor returns the node a directives request is for: the token's node, or the
// ?node= parameter for the admin token.
func nodeFor(r *http.Request, c caller) string {
	if c.admin {
		return r.URL.Query().Get("node")
	}
	return c.node
}

func (s *server) getDirectives(w http.ResponseWriter, r *http.Request, c caller) {
	n := nodeFor(r, c)
	if !nodeName.MatchString(n) {
		http.Error(w, "bad node name", http.StatusBadRequest)
		return
	}
	s.mu.RLock()
	d := Directives{Paused: s.control.Paused[n].Paused, Decisions: []Decision{}}
	for _, x := range s.control.Decisions[n] {
		d.Decisions = append(d.Decisions, x)
	}
	s.mu.RUnlock()
	sort.Slice(d.Decisions, func(i, j int) bool { return d.Decisions[i].ID < d.Decisions[j].ID })
	writeJSON(w, d)
}

func jsonBody(w http.ResponseWriter, r *http.Request, v any) bool {
	// Requiring JSON stops a cross-site form from acting with saved basic auth.
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		http.Error(w, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
		return false
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return false
	}
	return true
}

// postDecision records an approve or deny for a proposal the node has reported as
// pending. The node still decides for itself whether to act (see daemon.go).
func (s *server) postDecision(w http.ResponseWriter, r *http.Request, c caller) {
	n, id := r.PathValue("node"), r.PathValue("id")
	var body struct {
		Decision string `json:"decision"`
	}
	if !jsonBody(w, r, &body) {
		return
	}
	if body.Decision != "approve" && body.Decision != "deny" {
		http.Error(w, `decision must be "approve" or "deny"`, http.StatusBadRequest)
		return
	}
	if !nodeName.MatchString(n) || !proposalID.MatchString(id) {
		http.Error(w, "bad node or proposal id", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var prop *ProposalView
	for i, p := range s.nodes[n].Proposals {
		if p.ID == id {
			prop = &s.nodes[n].Proposals[i]
		}
	}
	if prop == nil {
		http.Error(w, "no such pending proposal on that node", http.StatusNotFound)
		return
	}
	if _, done := s.control.Decisions[n][id]; done {
		http.Error(w, "already decided", http.StatusConflict)
		return
	}
	if s.control.Decisions[n] == nil {
		s.control.Decisions[n] = map[string]Decision{}
	}
	d := Decision{ID: id, Decision: body.Decision, By: c.by(), Time: time.Now().UTC()}
	s.control.Decisions[n][id] = d
	if err := s.saveControl(); err != nil {
		delete(s.control.Decisions[n], id)
		http.Error(w, "could not save", http.StatusInternalServerError)
		return
	}
	s.writeAudit(map[string]any{"time": d.Time, "by": d.By, "action": d.Decision, "node": n, "proposal": id,
		"kind": prop.Kind, "display": prop.Display, "bytes": prop.Bytes})
	writeJSON(w, d)
}

func (s *server) postPause(w http.ResponseWriter, r *http.Request, c caller) {
	n := r.PathValue("node")
	var body struct {
		Paused *bool `json:"paused"`
	}
	if !jsonBody(w, r, &body) {
		return
	}
	if body.Paused == nil || !nodeName.MatchString(n) {
		http.Error(w, `give {"paused": true|false} and a valid node`, http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.control.Paused[n]
	f := pauseFlag{Paused: *body.Paused, By: c.by(), Time: time.Now().UTC()}
	if f.Paused {
		s.control.Paused[n] = f
	} else {
		delete(s.control.Paused, n)
	}
	if err := s.saveControl(); err != nil {
		if old.Paused {
			s.control.Paused[n] = old
		} else {
			delete(s.control.Paused, n)
		}
		http.Error(w, "could not save", http.StatusInternalServerError)
		return
	}
	action := "resume"
	if f.Paused {
		action = "pause"
	}
	s.writeAudit(map[string]any{"time": f.Time, "by": f.By, "action": action, "node": n})
	writeJSON(w, f)
}

type proposalRow struct {
	Node string
	ProposalView
	Decision string // approve or deny if decided and not yet acted on
}

// proposalRows lists reported proposals for the dashboard. The caller holds s.mu.
func (s *server) proposalRows(nodes []Report) []proposalRow {
	var out []proposalRow
	for _, n := range nodes {
		for _, p := range n.Proposals {
			out = append(out, proposalRow{Node: n.Node, ProposalView: p, Decision: s.control.Decisions[n.Node][p.ID].Decision})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Bytes > out[j].Bytes })
	return out
}
