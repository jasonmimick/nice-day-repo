package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"math/rand/v2"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
)

// The daemon runs scans on a schedule without a person at the keyboard. What it may
// do on its own:
//
//   - With --auto-tow (local only) or, in fleet mode, a server policy of tow plus
//     --allow-tow: tow items whose verdict is tow and crush lot entries past the
//     holding period, exactly as `niceday node` does.
//   - With --crush: also crush lot entries past the holding period in approve mode.
//     Without it, an approve-mode daemon never deletes anything.
//   - Otherwise: create proposals for tow candidates and wait. A proposal is towed
//     only when someone approves its ID (`niceday ctl approve`, or the dashboard in
//     fleet mode), and only after a fresh scan and the recheck still say tow.
//
// Paused (locally with `ctl pause`, or by the server) means observe only: scan,
// propose and report, but tow and crush nothing.

// clock lets tests drive the schedule.
type clock interface {
	Now() time.Time
	After(time.Duration) <-chan time.Time
}

type realClock struct{}

func (realClock) Now() time.Time                         { return time.Now() }
func (realClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// daemonState is kept in ~/.niceday/daemon.json so a pause survives a restart.
type daemonState struct {
	Paused       bool      `json:"paused"` // paused locally (ctl pause)
	PausedAt     time.Time `json:"paused_at,omitempty"`
	RemotePaused bool      `json:"remote_paused"` // last pause flag seen from the server
}

type cycleSummary struct {
	Cycles   int              `json:"cycles"`
	Started  time.Time        `json:"started,omitempty"`
	Finished time.Time        `json:"finished,omitempty"`
	Mode     string           `json:"mode,omitempty"` // auto-tow, approve, paused
	Totals   map[string]Tally `json:"totals,omitempty"`
	Towed    int              `json:"towed"`
	Crushed  int              `json:"crushed"`
	Error    string           `json:"error,omitempty"`
}

type daemonStatus struct {
	Version   string       `json:"version"`
	Since     time.Time    `json:"since"`
	Folders   []string     `json:"folders"`
	Every     string       `json:"every"`
	AutoTow   bool         `json:"auto_tow"`
	Crush     bool         `json:"crush"` // crushes past the holding period in approve mode
	Server    string       `json:"server,omitempty"`
	Paused    bool         `json:"paused"`
	PausedBy  string       `json:"paused_by,omitempty"`
	Pending   int          `json:"pending_proposals"`
	Last      cycleSummary `json:"last"`
	NextCycle time.Time    `json:"next_cycle,omitempty"`
}

type daemon struct {
	cfg     Config
	every   time.Duration
	ttl     time.Duration // how long a proposal can be approved
	autoTow bool          // local only; in fleet mode the server's policy decides
	crush   bool          // approve mode: crush lot entries past the holding period
	fleet   *node         // nil when there is no server
	clock   clock
	home    string // ~/.niceday

	run sync.Mutex // serializes cycles and control actions; guards policy and fleet.pending
	// policy is the policy of the last cycle (the server's, in fleet mode), used by
	// ctl approve so it judges items with the same idle times as the cycle did.
	policy Policy

	mu    sync.Mutex // guards st, last, next
	st    daemonState
	last  cycleSummary
	next  time.Time
	since time.Time
	wake  chan struct{}
}

func newDaemon(cfg Config, every, ttl time.Duration, autoTow bool, fleet *node, c clock) (*daemon, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	if ttl == 0 {
		ttl = defaultProposalTTL
	}
	d := &daemon{cfg: cfg, every: every, ttl: min(max(ttl, minProposalTTL), maxProposalTTL), autoTow: autoTow && fleet == nil,
		fleet: fleet, clock: c, home: filepath.Join(home, ".niceday"), policy: cfg.Policy, since: c.Now(), wake: make(chan struct{}, 1)}
	if err := os.MkdirAll(d.home, 0o700); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(d.statePath())
	if err == nil {
		err = json.Unmarshal(b, &d.st)
	} else if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	if err != nil {
		// An unreadable state file might hide a pause, so start paused.
		log.Printf("daemon state %s: %v; starting paused", d.statePath(), err)
		d.st.Paused = true
	}
	return d, nil
}

func (d *daemon) statePath() string     { return filepath.Join(d.home, "daemon.json") }
func (d *daemon) proposalsPath() string { return filepath.Join(d.home, "proposals.json") }

// saveState writes daemon.json. The caller holds d.mu.
func (d *daemon) saveState() error { return writeAtomic(d.statePath(), d.st) }

// paused reports whether tows are stopped, and by whom.
func (d *daemon) paused() (bool, string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var by []string
	if d.st.Paused {
		by = append(by, "local")
	}
	if d.st.RemotePaused {
		by = append(by, "server")
	}
	return len(by) > 0, strings.Join(by, "+")
}

func (d *daemon) setPaused(p bool, by string) error {
	d.mu.Lock()
	d.st.Paused = p
	d.st.PausedAt = d.clock.Now().UTC()
	err := d.saveState()
	d.mu.Unlock()
	action := "resume"
	if p {
		action = "pause"
	}
	if aerr := writeAudit(auditRecord{Time: time.Now().UTC(), Action: action, By: by}); aerr != nil {
		log.Printf("warning: could not write the audit log: %v", aerr)
	}
	log.Printf("%s by %q", action, by)
	return err
}

// loop runs a cycle, then waits for the interval (or a wake-up), until ctx ends.
func (d *daemon) loop(ctx context.Context) {
	for {
		if err := d.cycle(); err != nil {
			log.Printf("cycle: %v", err)
		}
		wait := d.every
		if d.fleet != nil {
			// Fleet nodes spread out so they do not all report at once.
			wait += rand.N(d.every/10 + 1)
		}
		d.mu.Lock()
		d.next = d.clock.Now().Add(wait)
		d.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-d.clock.After(wait):
		case <-d.wake:
		}
	}
}

// poke starts a cycle now, if the loop is waiting.
func (d *daemon) poke() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

// cycle runs one pass: (fleet) fetch policy and directives, scan, act on decisions,
// auto-tow if allowed, refresh proposals, (fleet) report.
func (d *daemon) cycle() (err error) {
	d.run.Lock()
	defer d.run.Unlock()
	now := d.clock.Now()
	sum := cycleSummary{Started: now.UTC()}
	defer func() {
		d.mu.Lock()
		sum.Cycles = d.last.Cycles + 1
		sum.Finished = d.clock.Now().UTC()
		if err != nil {
			sum.Error = err.Error()
		}
		d.last = sum
		d.mu.Unlock()
		if err == nil {
			t, r := sum.Totals["tow"], sum.Totals["review"]
			log.Printf("scan (%s): %d to tow (%s), %d to review, %d towed, %d crushed",
				sum.Mode, t.Count, size(t.Bytes), r.Count, sum.Towed, sum.Crushed)
		}
	}()

	cfg := d.cfg
	auto := d.autoTow
	var dir Directives
	if d.fleet != nil {
		p := cfg.Policy
		if err := d.fleet.call("GET", "/v1/policy", nil, &p); err != nil {
			log.Printf("policy unavailable, observing only: %v", err)
			p = cfg.Policy
			p.Mode = "observe"
		}
		if !d.fleet.allowTow {
			p.Mode = "observe"
		}
		cfg.Policy = p.clamp()
		auto = cfg.Policy.Mode == "tow"
		if err := d.fleet.call("GET", "/v1/directives?node="+url.QueryEscape(d.fleet.name), nil, &dir); err != nil {
			// The last pause flag seen stays in force; no decisions this cycle.
			log.Printf("directives unavailable: %v", err)
			dir = Directives{}
		} else {
			d.mu.Lock()
			if d.st.RemotePaused != dir.Paused {
				d.st.RemotePaused = dir.Paused
				d.saveState()
				log.Printf("server set paused=%v", dir.Paused)
			}
			d.mu.Unlock()
		}
	}
	d.policy = cfg.Policy
	paused, pausedBy := d.paused()
	switch {
	case paused:
		sum.Mode = "paused"
	case auto:
		sum.Mode = "auto-tow"
	default:
		sum.Mode = "approve"
	}

	s := newScanner(cfg)
	items := s.Scan(cfg.Roots)
	store, err := loadProposals(d.proposalsPath())
	if err != nil {
		// Without the store no ID can be checked, so nothing is towed.
		return fmt.Errorf("proposals: %w", err)
	}
	store.expire(now)

	var actions []Action
	crush := auto || d.crush
	if !paused && (auto || crush || len(dir.Decisions) > 0) {
		lot := Lot{cfg.Lot}
		unlock, lerr := lot.lock()
		if lerr != nil {
			log.Printf("lot: %v; nothing towed this cycle", lerr)
		} else {
			for _, dec := range dir.Decisions {
				by := "server:" + trunc(dec.By, 100)
				a, err := d.decide(store, s, items, lot, dec.ID, dec.Decision, by, now)
				if err != nil {
					log.Printf("decision %q from %q: %v", trunc(dec.ID, 40), by, err)
				}
				if a != nil {
					actions = append(actions, *a)
					sum.Towed++
				}
			}
			if auto {
				for i, it := range items {
					if it.Verdict != "tow" {
						continue
					}
					e, err := lot.Tow(s, it)
					if err != nil {
						log.Printf("%s: %v", label(it), err)
						continue
					}
					items[i].Verdict = "towed"
					actions = append(actions, act("tow", e))
					sum.Towed++
					log.Printf("towed %s as %s", label(it), e.ID)
				}
			}
			if crush {
				// Only entries past the holding period (at least 1 day; clamp).
				expired, _ := lot.Expired(cfg.Policy.LotDays)
				for _, e := range expired {
					if err := lot.Crush(e); err != nil {
						log.Printf("crush %s: %v", e.ID, err)
						continue
					}
					actions = append(actions, act("crush", e))
					sum.Crushed++
					log.Printf("crushed %s (%s)", e.ID, label(e.Item))
				}
			}
			unlock()
		}
	}
	left := items[:0]
	for _, it := range items {
		if it.Verdict != "towed" {
			left = append(left, it)
		}
	}
	items = left
	sum.Totals = tally(items)
	if auto {
		store.sync(nil, now, d.ttl) // nothing to approve when the daemon tows by itself
	} else {
		store.sync(items, now, d.ttl)
	}
	if err := store.save(); err != nil {
		return fmt.Errorf("saving proposals: %w", err)
	}

	if d.fleet == nil {
		return nil
	}
	d.fleet.pending = append(d.fleet.pending, actions...)
	r := Report{Node: d.fleet.name, Mode: cfg.Policy.Mode, Time: now.UTC(), Totals: tally(items), Actions: d.fleet.pending,
		Paused: paused, PausedBy: pausedBy, Daemon: true}
	es, _ := Lot{cfg.Lot}.Entries()
	var inLot Tally
	for _, e := range es {
		inLot.Count++
		inLot.Bytes += e.Item.Bytes
	}
	r.Totals["lot"] = inLot
	for _, it := range items {
		if it.Verdict != "keep" && len(r.Items) < maxItems {
			r.Items = append(r.Items, it)
		}
	}
	for _, p := range store.pending() {
		if len(r.Proposals) >= maxReportedProposals {
			break
		}
		v := p.view()
		v.State = ""
		r.Proposals = append(r.Proposals, v)
	}
	if err := d.fleet.call("POST", "/v1/report", r, nil); err != nil {
		return err // actions stay pending and go out with the next report
	}
	d.fleet.pending = nil
	return nil
}

// decide applies one approve or deny to a proposal this daemon made. It is the only
// way an approval turns into a tow. The caller holds d.run and the lot lock, and
// passes a fresh scan (s, items) of the daemon's own folders.
//
// An approval tows only if all hold: the ID names a proposal in the local store;
// it is still pending (so each ID works once); it has not expired by the local
// clock; the fresh scan has the same item (same kind, path, repo, registration,
// branch and commit) with verdict tow; and Lot.Tow's recheck agrees. The server's
// message carries nothing else that is used.
func (d *daemon) decide(store *proposalStore, s *Scanner, items []Item, lot Lot, id, decision, by string, now time.Time) (*Action, error) {
	p := store.get(id)
	if p == nil {
		return nil, errors.New("no such proposal on this machine; ignored")
	}
	if p.State != "pending" {
		return nil, fmt.Errorf("proposal is %s; ignored", p.State)
	}
	if decision != "approve" && decision != "deny" {
		return nil, fmt.Errorf("unknown decision %q; ignored", trunc(decision, 20))
	}
	rec := auditRecord{Time: time.Now().UTC(), Action: decision, Kind: p.Item.Kind, Path: p.Item.Path,
		Repo: p.Item.Repo, Proposal: p.ID, By: by}
	defer func() {
		if err := writeAudit(rec); err != nil {
			log.Printf("warning: could not write the audit log: %v", err)
		}
	}()
	p.Decided, p.By = now.UTC(), by
	if !now.Before(p.Expires) {
		p.State, p.Outcome = "expired", "decision arrived after the proposal expired"
		rec.Reason = "not towed: " + p.Outcome
		return nil, errors.New(p.Outcome)
	}
	if decision == "deny" {
		p.State, p.Outcome = "denied", "denied"
		rec.Reason = "denied"
		log.Printf("denied %s (%s) by %q", label(p.Item), p.ID, by)
		return nil, nil
	}
	var fresh *Item
	for i := range items {
		if itemKey(items[i]) == itemKey(p.Item) {
			fresh = &items[i]
			break
		}
	}
	switch {
	case fresh == nil:
		p.State, p.Outcome = "not-towed", "not found by a fresh scan"
	case fresh.Verdict != "tow":
		p.State, p.Outcome = "not-towed", "verdict is now "+fresh.Verdict+": "+fresh.Reason
	default:
		e, err := lot.Tow(s, *fresh)
		if err != nil {
			p.State, p.Outcome = "not-towed", err.Error()
			break
		}
		fresh.Verdict = "towed"
		p.State, p.LotID, p.Outcome = "towed", e.ID, "towed; undo with niceday release "+e.ID
		rec.ID, rec.Reason = e.ID, "towed on approval: "+e.Item.Reason
		log.Printf("towed %s as %s, approved by %q (%s)", label(e.Item), e.ID, by, p.ID)
		a := act("tow", e)
		a.Proposal = p.ID
		return &a, nil
	}
	rec.Reason = "not towed: " + p.Outcome
	log.Printf("approval of %s (%s) by %q: %s", label(p.Item), p.ID, by, rec.Reason)
	return nil, nil
}

// approveNow handles a local approve or deny (ctl). It scans again before acting.
func (d *daemon) approveNow(id, decision, by string) (Proposal, error) {
	d.run.Lock()
	defer d.run.Unlock()
	now := d.clock.Now()
	store, err := loadProposals(d.proposalsPath())
	if err != nil {
		return Proposal{}, err
	}
	store.expire(now)
	p := store.get(id)
	if p == nil {
		return Proposal{}, fmt.Errorf("no proposal %q; run niceday ctl proposals", trunc(id, 40))
	}
	if p.State != "pending" {
		store.save()
		return *p, fmt.Errorf("proposal %s is %s", id, p.State)
	}
	var a *Action
	if decision == "deny" {
		a, err = d.decide(store, nil, nil, Lot{d.cfg.Lot}, id, decision, by, now)
	} else {
		if paused, by := d.paused(); paused {
			return *p, fmt.Errorf("paused (%s); resume first", by)
		}
		cfg := d.cfg
		cfg.Policy = d.policy
		s := newScanner(cfg)
		items := s.Scan(cfg.Roots)
		lot := Lot{cfg.Lot}
		unlock, lerr := lot.lock()
		if lerr != nil {
			return *p, lerr
		}
		a, err = d.decide(store, s, items, lot, id, decision, by, now)
		unlock()
	}
	if a != nil && d.fleet != nil {
		d.fleet.pending = append(d.fleet.pending, *a)
	}
	if serr := store.save(); serr != nil && err == nil {
		err = serr
	}
	return *store.get(id), err
}

func (d *daemon) release(id string) (Entry, error) {
	d.run.Lock()
	defer d.run.Unlock()
	lot := Lot{d.cfg.Lot}
	unlock, err := lot.lock()
	if err != nil {
		return Entry{}, err
	}
	defer unlock()
	return lot.Release(id)
}

func (d *daemon) proposals(all bool) ([]ProposalView, error) {
	store, err := loadProposals(d.proposalsPath())
	if err != nil {
		return nil, err
	}
	store.expire(d.clock.Now())
	out := []ProposalView{}
	list := store.pending()
	if all {
		list = store.list
	}
	for _, p := range list {
		out = append(out, p.view())
	}
	return out, nil
}

func (d *daemon) status() daemonStatus {
	paused, by := d.paused()
	n := 0
	if ps, err := d.proposals(false); err == nil {
		n = len(ps)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	st := daemonStatus{Version: version, Since: d.since.UTC(), Folders: d.cfg.Roots, Every: d.every.String(),
		AutoTow: d.autoTow, Crush: d.crush, Paused: paused, PausedBy: by, Pending: n, Last: d.last, NextCycle: d.next.UTC()}
	if d.fleet != nil {
		st.Server = d.fleet.server
		st.AutoTow = d.last.Mode == "auto-tow"
	}
	return st
}

func trunc(s string, n int) string {
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}

// rotatingLog is the daemon's log file. When it passes max bytes it is renamed to
// <path>.1 (replacing the previous one) and a new file is started.
type rotatingLog struct {
	mu   sync.Mutex
	path string
	max  int64
	f    *os.File
	size int64
}

func openLog(path string, max int64) (*rotatingLog, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	l := &rotatingLog{path: path, max: max}
	return l, l.open()
}

func (l *rotatingLog) open() error {
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	l.f, l.size = f, st.Size()
	return nil
}

// oneLine escapes control characters in one log line, keeping its final newline, so
// a file name or a server-sent string can't start a forged line in the log.
func oneLine(b []byte) []byte {
	body, nl := b, false
	if len(body) > 0 && body[len(body)-1] == '\n' {
		body, nl = body[:len(body)-1], true
	}
	clean := true
	for _, c := range body {
		if c < 0x20 && c != '\t' || c == 0x7f {
			clean = false
			break
		}
	}
	if clean {
		return b
	}
	out := make([]byte, 0, len(b)+8)
	for _, c := range body {
		switch {
		case c == '\n':
			out = append(out, '\\', 'n')
		case c == '\r':
			out = append(out, '\\', 'r')
		case c < 0x20 && c != '\t' || c == 0x7f:
			out = append(out, fmt.Sprintf("\\x%02x", c)...)
		default:
			out = append(out, c)
		}
	}
	if nl {
		out = append(out, '\n')
	}
	return out
}

// lineSafe writes each log line through oneLine. The log package makes one Write
// per line.
type lineSafe struct{ w io.Writer }

func (l lineSafe) Write(b []byte) (int, error) {
	if _, err := l.w.Write(oneLine(b)); err != nil {
		return 0, err
	}
	return len(b), nil
}

func (l *rotatingLog) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.size > 0 && l.size+int64(len(b)) > l.max {
		l.f.Close()
		os.Rename(l.path, l.path+".1")
		if err := l.open(); err != nil {
			return 0, err
		}
	}
	n, err := l.f.Write(b)
	l.size += int64(n)
	return n, err
}

func (l *rotatingLog) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.f.Close()
}

// lockFile takes an exclusive flock on path for as long as the process holds it.
func lockFile(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("another niceday daemon is running for this user (%s is locked)", path)
	}
	return func() { f.Close() }, nil
}

// writePrivate writes b to path as a new 0600 file renamed into place.
func writePrivate(path string, b []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// readToken returns the fleet token from file (which must be private) or from
// NICEDAY_TOKEN.
func readToken(file string) (string, error) {
	if file == "" {
		return token()
	}
	st, err := os.Stat(file)
	if err != nil {
		return "", err
	}
	if st.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("%s is readable by other users; run chmod 600 %s", file, file)
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	t := strings.TrimSpace(string(b))
	if len(t) < 16 {
		return "", fmt.Errorf("%s: the token must be at least 16 characters", file)
	}
	return t, nil
}

func daemonCommand(args []string) error {
	sub := ""
	if len(args) > 0 && (args[0] == "install" || args[0] == "uninstall") {
		sub, args = args[0], args[1:]
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if sub == "uninstall" {
		if len(args) > 0 {
			return fmt.Errorf("usage: niceday daemon uninstall (it takes no options)")
		}
		path, help, err := uninstallService(runtime.GOOS, home)
		fmt.Println(help)
		if err != nil {
			return err
		}
		fmt.Println("removed", path)
		return nil
	}
	f := newFlags("daemon")
	conf := f.String("config", "", "config file (default ~/.niceday/config.json)")
	agents := f.Bool("agents", false, "also look for worktrees in agent homes")
	every := f.Duration("every", time.Hour, "time between scans")
	ttl := f.Duration("proposal-ttl", defaultProposalTTL, "how long a tow proposal can be approved (10m to 168h)")
	autoTow := f.Bool("auto-tow", false, "tow tow-verdict items and crush expired lot entries without asking (not with --server)")
	crushFlag := f.Bool("crush", false, "in approve mode, also crush lot entries past the holding period (never while paused)")
	server := f.String("server", "", "fleet server URL (optional)")
	host, _ := os.Hostname()
	name := f.String("name", host, "node name, with --server")
	allow := f.Bool("allow-tow", false, "with --server: let the server's policy turn on automatic towing here")
	ca := f.String("ca-cert", "", "with --server: trust only the CA certificates in this PEM file")
	tokenFile := f.String("token-file", "", "with --server: read the token from this file (mode 600) instead of NICEDAY_TOKEN")
	sock := f.String("socket", defaultSocket(), "control socket for niceday ctl")
	logPath := f.String("log", filepath.Join(home, ".niceday", "daemon.log"), "log file; rotated at 10 MB")
	once := f.Bool("once", false, "run one cycle and exit (no control socket)")
	pos := parse(f, args)

	if *every < time.Minute {
		return fmt.Errorf("--every must be at least 1m")
	}
	if *autoTow && *server != "" {
		return fmt.Errorf("--auto-tow is for a daemon without a server; with --server, use the server's policy and --allow-tow")
	}
	if *server == "" && (*allow || *ca != "" || *tokenFile != "") {
		return fmt.Errorf("--allow-tow, --ca-cert and --token-file need --server")
	}
	if *server != "" && !nodeName.MatchString(*name) {
		return fmt.Errorf("invalid node name %q; set --name", *name)
	}
	cfg, err := setup(conf, pos)
	if err != nil {
		return err
	}
	if len(pos) == 0 && len(cfg.Roots) == 1 && cfg.Roots[0] == "." {
		// A daemon must not quietly watch whatever folder it was started in.
		fmt.Fprintf(f.Output(), "usage: niceday %s\n", synopsis["daemon"])
		ex := "niceday daemon ~/code"
		if sub == "install" {
			ex = "niceday daemon install ~/code"
		}
		return &UsageError{"name the folders to watch, such as: " + ex}
	}
	for i, r := range cfg.Roots {
		if cfg.Roots[i], err = filepath.Abs(r); err != nil {
			return err
		}
	}
	if *agents {
		cfg.ScanAgentHomes = true
	}

	if sub == "install" {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		if r, err := filepath.EvalSymlinks(exe); err == nil {
			exe = r
		}
		argv := append([]string{exe, "daemon"}, cfg.Roots...)
		pathFlags := map[string]bool{"config": true, "ca-cert": true, "token-file": true, "socket": true, "log": true}
		f.Visit(func(fl *flag.Flag) {
			v := fl.Value.String()
			if b, ok := fl.Value.(interface{ IsBoolFlag() bool }); ok && b.IsBoolFlag() {
				if v == "true" {
					argv = append(argv, "--"+fl.Name)
				}
				return
			}
			if pathFlags[fl.Name] && v != "" {
				if a, err := filepath.Abs(v); err == nil {
					v = a
				}
			}
			argv = append(argv, "--"+fl.Name+"="+v)
		})
		if *server != "" && *tokenFile == "" {
			// The service cannot see this shell's NICEDAY_TOKEN, so keep it in a
			// private file rather than in the service file.
			t, err := token()
			if err != nil {
				return err
			}
			tf := filepath.Join(home, ".niceday", "token")
			if err := os.MkdirAll(filepath.Dir(tf), 0o700); err != nil {
				return err
			}
			// A new private file renamed into place: an existing file that was
			// readable by others never holds the token, even for a moment.
			if err := writePrivate(tf, []byte(t+"\n")); err != nil {
				return err
			}
			argv = append(argv, "--token-file="+tf)
			fmt.Println("wrote the token to", tf, "(mode 600)")
		}
		path, help, err := installService(runtime.GOOS, home, argv)
		if err != nil {
			return err
		}
		fmt.Println("wrote", path)
		fmt.Println(help)
		return nil
	}

	lw, err := openLog(*logPath, 10<<20)
	if err != nil {
		return err
	}
	defer lw.Close()
	if st, err := os.Stderr.Stat(); err == nil && st.Mode()&os.ModeCharDevice != 0 {
		log.SetOutput(lineSafe{io.MultiWriter(os.Stderr, lw)})
	} else {
		log.SetOutput(lineSafe{lw})
	}

	var fleet *node
	if *server != "" {
		tok, err := readToken(*tokenFile)
		if err != nil {
			return err
		}
		if u, err := url.Parse(*server); err == nil && u.Scheme == "http" && !loopback(u.Host) {
			log.Printf("WARNING: %s is plain HTTP; the token is sent unencrypted", *server)
		}
		client, err := newClient(*ca)
		if err != nil {
			return err
		}
		fleet = &node{cfg: cfg, name: *name, server: *server, token: tok, allowTow: *allow, client: client}
	}
	d, err := newDaemon(cfg, *every, *ttl, *autoTow, fleet, realClock{})
	if err != nil {
		return err
	}
	d.crush = *crushFlag
	// One daemon per HOME, whatever --socket says: two would share proposals.json.
	unlock, err := lockFile(filepath.Join(d.home, "daemon.lock"))
	if err != nil {
		return err
	}
	defer unlock()
	if *once {
		return d.cycle()
	}
	if *sock == defaultSocket() {
		// niceday creates ~/.niceday as 0700; tighten it if someone opened it up.
		os.MkdirAll(filepath.Dir(*sock), 0o700)
		os.Chmod(filepath.Dir(*sock), 0o700)
	}
	l, err := listenControl(*sock)
	if err != nil {
		return err
	}
	defer os.Remove(*sock)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		if err := d.serveControl(ctx, l); err != nil {
			log.Printf("control socket: %v", err)
		}
	}()
	log.Printf("niceday daemon %s: folders %s, every %s, control socket %s", version, strings.Join(cfg.Roots, ", "), *every, *sock)
	d.loop(ctx)
	log.Printf("stopped")
	return nil
}
