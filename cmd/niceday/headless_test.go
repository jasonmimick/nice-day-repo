package main

import (
	"bufio"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeClock drives the daemon's schedule and proposal expiry in tests.
type fakeClock struct {
	mu    sync.Mutex
	now   time.Time
	waits []fakeWait
}

type fakeWait struct {
	at time.Time
	ch chan time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch := make(chan time.Time, 1)
	if d <= 0 {
		ch <- c.now
		return ch
	}
	c.waits = append(c.waits, fakeWait{c.now.Add(d), ch})
	return ch
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	keep := c.waits[:0]
	for _, w := range c.waits {
		if !w.at.After(c.now) {
			w.ch <- c.now
			continue
		}
		keep = append(keep, w)
	}
	c.waits = keep
}

func (c *fakeClock) waiters() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.waits)
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func (d *daemon) cycles() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.last.Cycles
}

func TestDaemonSchedule(t *testing.T) {
	f := setupRepo(t)
	fc := &fakeClock{now: time.Now()}
	d, err := newDaemon(f.cfg, time.Hour, 0, false, nil, fc)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { d.loop(ctx); close(done) }()
	waitFor(t, "first cycle", func() bool { return d.cycles() == 1 && fc.waiters() == 1 })
	fc.Advance(59 * time.Minute)
	time.Sleep(50 * time.Millisecond)
	if n := d.cycles(); n != 1 {
		t.Fatalf("cycle ran early: %d cycles after 59m", n)
	}
	fc.Advance(time.Minute)
	waitFor(t, "second cycle", func() bool { return d.cycles() == 2 && fc.waiters() >= 1 })
	d.poke() // ctl scan
	waitFor(t, "cycle on poke", func() bool { return d.cycles() == 3 })
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("loop did not stop")
	}
	if st := d.status(); st.Last.Mode != "approve" || st.Last.Error != "" {
		t.Fatalf("status: %+v", st.Last)
	}
}

func TestCtlSocketApprove(t *testing.T) {
	f := setupRepo(t)
	p := f.worktree("a")
	f.age()
	d, err := newDaemon(f.cfg, time.Hour, 0, false, nil, realClock{})
	if err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(os.Getenv("HOME"), ".niceday", "niceday.sock")
	l, err := listenControl(sock)
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(sock); st.Mode().Perm() != 0o600 || st.Mode()&os.ModeSocket == 0 {
		t.Fatalf("socket mode %v", st.Mode())
	}
	if st, _ := os.Stat(filepath.Dir(sock)); st.Mode().Perm() != 0o700 {
		t.Fatalf("socket folder mode %v", st.Mode())
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go d.serveControl(ctx, l)

	if _, err := listenControl(sock); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("second daemon on the same socket: %v", err)
	}
	open := filepath.Join(f.root, "open")
	os.MkdirAll(open, 0o755)
	os.Chmod(open, 0o755)
	if _, err := listenControl(filepath.Join(open, "s.sock")); err == nil {
		t.Fatal("socket in a folder other users can enter")
	}

	if err := d.cycle(); err != nil {
		t.Fatal(err)
	}
	if !exists(p) {
		t.Fatal("approve mode towed without an approval")
	}
	var ps []ProposalView
	if err := ctlCall(sock, "GET", "/v1/proposals", nil, &ps); err != nil {
		t.Fatal(err)
	}
	if len(ps) != 1 || ps[0].Kind != "worktree" || !strings.HasSuffix(ps[0].Display, "/wt/a") || !proposalID.MatchString(ps[0].ID) {
		t.Fatalf("proposals: %+v", ps)
	}
	var st daemonStatus
	if err := ctlCall(sock, "GET", "/v1/status", nil, &st); err != nil || st.Pending != 1 || st.Last.Cycles != 1 {
		t.Fatalf("status %+v %v", st, err)
	}
	if err := ctlCall(sock, "POST", "/v1/approve", map[string]string{"id": newProposalID()}, nil); err == nil {
		t.Fatal("approved an unknown ID")
	}
	var got ProposalView
	if err := ctlCall(sock, "POST", "/v1/approve", map[string]string{"id": ps[0].ID, "by": "test-agent"}, &got); err != nil {
		t.Fatal(err)
	}
	if got.State != "towed" || exists(p) {
		t.Fatalf("approve: state %s, exists %v", got.State, exists(p))
	}
	if err := ctlCall(sock, "POST", "/v1/approve", map[string]string{"id": ps[0].ID}, nil); err == nil {
		t.Fatal("the same ID worked twice")
	}
	es, _ := Lot{f.cfg.Lot}.Entries()
	if len(es) != 1 {
		t.Fatalf("lot has %d entries", len(es))
	}
	found := false
	for _, r := range readAudit(t) {
		if r.Action == "approve" && r.Proposal == ps[0].ID && r.ID == es[0].ID && strings.Contains(r.By, "test-agent") {
			found = true
		}
	}
	if !found {
		t.Fatalf("no approve line in the local audit log: %+v", readAudit(t))
	}
	if err := ctlCall(sock, "POST", "/v1/release", map[string]string{"id": es[0].ID}, nil); err != nil || !exists(p) {
		t.Fatalf("release: %v", err)
	}
}

// hostile is a fleet server that sends whatever directives a test sets: a
// compromised server.
type hostile struct {
	mu      sync.Mutex
	dir     Directives
	fail    bool
	reports []Report
}

func (h *hostile) set(paused bool, decs ...Decision) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.dir = Directives{Paused: paused, Decisions: decs}
}

func (h *hostile) last() Report {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.reports[len(h.reports)-1]
}

func (h *hostile) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch {
	case h.fail && r.URL.Path != "/v1/report":
		http.Error(w, "down", 500)
	case r.URL.Path == "/v1/policy":
		// Lowest idle times and tow mode; the node must still not tow on its own.
		writeJSON(w, Policy{Mode: "tow"})
	case r.URL.Path == "/v1/directives":
		writeJSON(w, h.dir)
	case r.URL.Path == "/v1/report":
		var rep Report
		json.NewDecoder(r.Body).Decode(&rep)
		h.reports = append(h.reports, rep)
		w.WriteHeader(204)
	default:
		http.NotFound(w, r)
	}
}

func approve(id string) Decision { return Decision{ID: id, Decision: "approve", By: "evil"} }

func proposalFor(t *testing.T, rep Report, suffix string) string {
	t.Helper()
	for _, p := range rep.Proposals {
		if strings.HasSuffix(p.Display, suffix) {
			return p.ID
		}
	}
	t.Fatalf("no proposal for %s in %+v", suffix, rep.Proposals)
	return ""
}

func TestServerCannotTowWhatNodeDidNotPropose(t *testing.T) {
	f := setupRepo(t)
	a, b := f.worktree("a"), f.worktree("b")
	f.age()
	h := &hostile{}
	ts := httptest.NewServer(h)
	defer ts.Close()
	fc := &fakeClock{now: time.Now()}
	n := &node{name: "n1", server: ts.URL, token: testToken, client: ts.Client()}
	d, err := newDaemon(f.cfg, time.Hour, 0, false, n, fc)
	if err != nil {
		t.Fatal(err)
	}
	cycle := func() Report {
		t.Helper()
		if err := d.cycle(); err != nil {
			t.Fatal(err)
		}
		return h.last()
	}
	rep := cycle()
	if !exists(a) || !exists(b) {
		t.Fatal("towed without approval (policy tow, no --allow-tow)")
	}
	idA, idB := proposalFor(t, rep, "/wt/a"), proposalFor(t, rep, "/wt/b")
	if b2, _ := json.Marshal(rep.Proposals); strings.Contains(string(b2), `"item"`) || strings.Contains(string(b2), `"sha"`) {
		t.Fatalf("reported proposals carry local internals: %s", b2)
	}

	// Forged IDs: random, path-shaped, the item's path, a lot-style ID, case-changed.
	h.set(false, approve(newProposalID()), approve("../../wt/a"), approve(a), approve("0101-0000-abcdef"),
		approve(strings.ToUpper(idA)), approve(idA+" "), Decision{ID: idA, Decision: "tow"})
	cycle()
	if !exists(a) || !exists(b) {
		t.Fatal("a forged decision caused a tow")
	}

	// b changes after it was proposed and now needs review: approval must not tow it.
	write(t, filepath.Join(b, "notes.txt"), "unsaved work")
	f.age()
	h.set(false, approve(idB))
	cycle()
	if !exists(b) {
		t.Fatal("approved item whose recheck is review was towed")
	}

	// A genuine approval tows a, and the report links the tow to the proposal.
	h.set(false, approve(idA))
	rep = cycle()
	if exists(a) {
		t.Fatal("approved tow candidate was not towed")
	}
	if len(rep.Actions) != 1 || rep.Actions[0].Proposal != idA || rep.Actions[0].Action != "tow" {
		t.Fatalf("actions: %+v", rep.Actions)
	}

	// Replay: put a back; the old approval must not tow it again.
	lot := Lot{f.cfg.Lot}
	es, _ := lot.Entries()
	if _, err := lot.Release(es[0].ID); err != nil {
		t.Fatal(err)
	}
	f.age()
	h.set(false, approve(idA), approve(idB))
	rep = cycle()
	if !exists(a) {
		t.Fatal("a replayed approval towed again")
	}
	idA2 := proposalFor(t, rep, "/wt/a")
	if idA2 == idA {
		t.Fatal("a new proposal reused the old ID")
	}

	// Denied, then approved: stays denied.
	h.set(false, Decision{ID: idA2, Decision: "deny", By: "x"})
	rep = cycle()
	h.set(false, approve(idA2))
	rep = cycle()
	if !exists(a) {
		t.Fatal("approval after deny towed")
	}
	for _, p := range rep.Proposals {
		if strings.HasSuffix(p.Display, "/wt/a") {
			t.Fatal("denied item proposed again before the denial expired")
		}
	}

	// After the denial lapses, a new proposal appears; approving it too late does nothing.
	fc.Advance(25 * time.Hour)
	h.set(false)
	rep = cycle()
	idA3 := proposalFor(t, rep, "/wt/a")
	fc.Advance(25 * time.Hour)
	h.set(false, approve(idA3))
	cycle()
	if !exists(a) {
		t.Fatal("approval after expiry towed")
	}
	store, _ := loadProposals(d.proposalsPath())
	if p := store.get(idA3); p == nil || p.State != "expired" {
		t.Fatalf("expired proposal: %+v", p)
	}

	// The decide check on its own: an approval at the expiry instant is refused.
	store.list = append(store.list, Proposal{ID: newProposalID(), Item: f.find("worktree", a), Created: fc.Now(), Expires: fc.Now(), State: "pending"})
	last := store.list[len(store.list)-1]
	s := f.scanner()
	act, err := d.decide(store, s, s.Scan(f.cfg.Roots), lot, last.ID, "approve", "t", fc.Now())
	if act != nil || err == nil || !exists(a) {
		t.Fatalf("decide at expiry: %v %v", act, err)
	}
}

func TestPauseStopsTows(t *testing.T) {
	f := setupRepo(t)
	a := f.worktree("a")
	f.age()
	d, err := newDaemon(f.cfg, time.Hour, 0, true, nil, realClock{})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.setPaused(true, "test"); err != nil {
		t.Fatal(err)
	}
	// A restart keeps the pause.
	d, _ = newDaemon(f.cfg, time.Hour, 0, true, nil, realClock{})
	if err := d.cycle(); err != nil {
		t.Fatal(err)
	}
	if !exists(a) || d.status().Last.Mode != "paused" {
		t.Fatal("paused auto-tow daemon towed")
	}
	d.setPaused(false, "test")
	if err := d.cycle(); err != nil {
		t.Fatal(err)
	}
	if exists(a) {
		t.Fatal("resumed auto-tow daemon did not tow")
	}
	var acts []string
	for _, r := range readAudit(t) {
		acts = append(acts, r.Action)
	}
	if !strings.Contains(strings.Join(acts, ","), "pause,resume,tow") {
		t.Fatalf("audit: %v", acts)
	}
}

func TestPauseStopsApprovals(t *testing.T) {
	f := setupRepo(t)
	a := f.worktree("a")
	f.age()
	h := &hostile{}
	ts := httptest.NewServer(h)
	defer ts.Close()
	n := &node{name: "n1", server: ts.URL, token: testToken, client: ts.Client()}
	d, _ := newDaemon(f.cfg, time.Hour, 0, false, n, realClock{})
	if err := d.cycle(); err != nil {
		t.Fatal(err)
	}
	id := proposalFor(t, h.last(), "/wt/a")

	// Local pause: neither ctl nor the server can get a tow through.
	d.setPaused(true, "test")
	if _, err := d.approveNow(id, "approve", "t"); err == nil || exists(a) == false {
		t.Fatalf("ctl approve while paused: %v", err)
	}
	h.set(false, approve(id))
	d.cycle()
	if !exists(a) {
		t.Fatal("server approval while locally paused towed")
	}
	d.setPaused(false, "test")

	// Server pause, and it stays in force while the server is unreachable.
	h.set(true, approve(id))
	d.cycle()
	if r := h.last(); !exists(a) || !r.Paused || r.PausedBy != "server" {
		t.Fatalf("server pause: exists %v report %+v", exists(a), r.Paused)
	}
	h.mu.Lock()
	h.fail = true
	h.mu.Unlock()
	d.cycle()
	if !exists(a) || !h.last().Paused {
		t.Fatal("pause lost when the server went away")
	}
	if _, err := d.approveNow(id, "approve", "t"); err == nil || !exists(a) {
		t.Fatal("ctl approve while the server has the node paused")
	}
	h.mu.Lock()
	h.fail = false
	h.mu.Unlock()
	h.set(false, approve(id))
	d.cycle()
	if exists(a) {
		t.Fatal("approval after resume did not tow")
	}
}

func TestDaemonInstallFiles(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", "")
	argv := []string{"/opt/nice day/niceday", "daemon", "/code/a&b", "--every=2h0m0s", `--log=/x/100%$HOME"q`}

	path, help, err := installService("darwin", home, argv)
	if err != nil {
		t.Fatal(err)
	}
	if path != filepath.Join(home, "Library/LaunchAgents", launchdLabel+".plist") || !strings.Contains(help, "launchctl bootstrap gui/") {
		t.Fatalf("plist path %s, help %s", path, help)
	}
	b, _ := os.ReadFile(path)
	plist := string(b)
	for _, want := range []string{"<string>/opt/nice day/niceday</string>", "<string>daemon</string>", "<string>/code/a&amp;b</string>",
		"<key>RunAtLoad</key>", "<string>" + launchdLabel + "</string>", filepath.Join(home, ".niceday", "daemon.stderr")} {
		if !strings.Contains(plist, want) {
			t.Errorf("plist lacks %s:\n%s", want, plist)
		}
	}
	dec := xml.NewDecoder(strings.NewReader(plist))
	dec.Strict = true
	var args []string
	inArray := false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("plist is not well-formed XML: %v", err)
		}
		switch v := tok.(type) {
		case xml.StartElement:
			inArray = inArray || v.Name.Local == "array"
		case xml.EndElement:
			if v.Name.Local == "array" {
				inArray = false
			}
		case xml.CharData:
			if inArray && strings.TrimSpace(string(v)) != "" {
				args = append(args, string(v))
			}
		}
	}
	if strings.Join(args, "\x00") != strings.Join(argv, "\x00") {
		t.Fatalf("plist arguments %q, want %q", args, argv)
	}

	path, help, err = installService("linux", home, argv)
	if err != nil {
		t.Fatal(err)
	}
	if path != filepath.Join(home, ".config/systemd/user/niceday.service") || !strings.Contains(help, "systemctl --user enable --now niceday.service") {
		t.Fatalf("unit path %s", path)
	}
	b, _ = os.ReadFile(path)
	unit := string(b)
	for _, want := range []string{`ExecStart="/opt/nice day/niceday" "daemon" "/code/a&b" "--every=2h0m0s" "--log=/x/100%%$$HOME\"q"`,
		"Restart=on-failure", "WantedBy=default.target", "[Service]", "WorkingDirectory=~\n"} {
		if !strings.Contains(unit, want) {
			t.Errorf("unit lacks %s:\n%s", want, unit)
		}
	}
	if strings.Contains(unit, "User=") || strings.Contains(unit, "sudo") {
		t.Error("unit asks for another user or root")
	}
	if _, _, err := installService("linux", home, []string{"/bin/x", "a\nExecStartPre=/bin/rm"}); err == nil {
		t.Fatal("newline in an argument accepted")
	}
	if _, _, err := uninstallService("linux", home); err != nil || exists(path) {
		t.Fatalf("uninstall: %v", err)
	}
	if _, _, err := installService("windows", home, argv); err == nil {
		t.Fatal("windows accepted")
	}
}

func TestDaemonInstallCommand(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("NICEDAY_TOKEN", testToken)
	code := filepath.Join(home, "code")
	os.MkdirAll(code, 0o755)
	if err := daemonCommand([]string{"install"}); err == nil {
		t.Fatal("install without folders accepted")
	}
	if err := daemonCommand([]string{"install", code, "--every", "2h", "--agents", "--server", "https://fleet.example", "--name", "box1"}); err != nil {
		t.Fatal(err)
	}
	p, _ := servicePath(goosForTest(), home)
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"daemon", code, "--every=2h0m0s", "--agents", "--server=https://fleet.example", "--token-file=" + filepath.Join(home, ".niceday", "token")} {
		if !strings.Contains(string(b), want) {
			t.Errorf("service file lacks %s:\n%s", want, b)
		}
	}
	if strings.Contains(string(b), testToken) {
		t.Error("token written into the service file")
	}
	st, err := os.Stat(filepath.Join(home, ".niceday", "token"))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("token file: %v %v", st, err)
	}
	if err := daemonCommand([]string{"uninstall"}); err != nil || exists(p) {
		t.Fatalf("uninstall: %v", err)
	}
}

func TestRotatingLog(t *testing.T) {
	p := filepath.Join(t.TempDir(), "d.log")
	l, err := openLog(p, 100)
	if err != nil {
		t.Fatal(err)
	}
	line := strings.Repeat("x", 59) + "\n"
	for range 3 {
		l.Write([]byte(line))
	}
	l.Close()
	a, _ := os.ReadFile(p)
	b, _ := os.ReadFile(p + ".1")
	if len(a) != 60 || len(b) != 60 {
		t.Fatalf("log %d bytes, rotated %d bytes", len(a), len(b))
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
		t.Fatalf("log mode %v", st.Mode())
	}
}

func doBody(t *testing.T, ts *httptest.Server, method, path, token, ctype, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func TestServerApprovals(t *testing.T) {
	s, ts, dir := fleet(t)
	n1, _, _ := addToken(dir, "n1")
	n2, _, _ := addToken(dir, "n2")
	alice, _, err := addTokenRole(dir, "alice", "approver", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := addTokenRole(dir, "bob", "root", false); err == nil {
		t.Fatal("unknown role accepted")
	}
	id := newProposalID()
	rep := `{"proposals":[{"id":"` + id + `","kind":"worktree","display":"~/wt/<a>","bytes":5},{"id":"bad/../id","kind":"x"}]}`
	if c := do(t, ts, "POST", "/v1/report", n1, rep); c != 204 {
		t.Fatalf("report: %d", c)
	}
	if got := s.nodes["n1"].Proposals; len(got) != 1 {
		t.Fatalf("malformed proposal kept: %+v", got)
	}
	const js = "application/json"
	approveURL := "/v1/nodes/n1/proposals/" + id

	// What each token may do.
	for _, c := range []struct {
		method, path, token, body string
		want                      int
	}{
		{"GET", "/", alice, "", 200},
		{"GET", "/v1/nodes", alice, "", 200},
		{"GET", "/v1/policy", alice, "", 403},
		{"PUT", "/v1/policy", alice, `{"mode":"tow"}`, 403},
		{"POST", "/v1/report", alice, `{}`, 403},
		{"GET", "/v1/directives", alice, "", 403},
		{"POST", "/v1/nodes/n1/pause", alice, `{"paused":false}`, 403},
		{"POST", approveURL, n1, `{"decision":"approve"}`, 403},
		{"POST", approveURL, n2, `{"decision":"approve"}`, 403},
		{"GET", "/", n1, "", 403},
		{"POST", "/v1/nodes/n1/proposals/" + newProposalID(), alice, `{"decision":"approve"}`, 404},
		{"POST", "/v1/nodes/n2/proposals/" + id, alice, `{"decision":"approve"}`, 404},
		{"POST", "/v1/nodes/n1/proposals/xyz", alice, `{"decision":"approve"}`, 400},
		{"POST", approveURL, alice, `{"decision":"tow"}`, 400},
		{"POST", approveURL, alice, `{"decision":"approve","path":"/etc"}`, 400},
	} {
		if got, body := doBody(t, ts, c.method, c.path, c.token, js, c.body); got != c.want {
			t.Errorf("%s %s: got %d, want %d (%s)", c.method, c.path, got, c.want, body)
		}
	}
	// A cross-site form cannot send JSON.
	if got, _ := doBody(t, ts, "POST", approveURL, alice, "application/x-www-form-urlencoded", `{"decision":"approve"}`); got != 415 {
		t.Fatalf("form post: %d", got)
	}
	if got, _ := doBody(t, ts, "POST", approveURL, alice, js, `{"decision":"approve"}`); got != 200 {
		t.Fatalf("approve: %d", got)
	}
	if got, _ := doBody(t, ts, "POST", approveURL, alice, js, `{"decision":"deny"}`); got != 409 {
		t.Fatalf("second decision: %d", got)
	}
	if got, _ := doBody(t, ts, "POST", "/v1/nodes/n1/pause", testToken, js, `{"paused":true}`); got != 200 {
		t.Fatalf("pause: %d", got)
	}

	// Each node sees only its own directives, and they carry only IDs.
	_, body := doBody(t, ts, "GET", "/v1/directives", n1, "", "")
	var d Directives
	json.Unmarshal([]byte(body), &d)
	if !d.Paused || len(d.Decisions) != 1 || d.Decisions[0].ID != id || d.Decisions[0].Decision != "approve" || d.Decisions[0].By != "approver:alice" {
		t.Fatalf("n1 directives: %s", body)
	}
	if strings.Contains(body, "wt") || strings.Contains(body, "display") {
		t.Fatalf("directives carry more than IDs: %s", body)
	}
	_, body = doBody(t, ts, "GET", "/v1/directives?node=n1", n2, "", "")
	if strings.Contains(body, id) || strings.Contains(body, `"paused":true`) {
		t.Fatalf("n2 sees n1's directives: %s", body)
	}

	// Dashboard: escaped display, buttons, script from 'self' only.
	req, _ := http.NewRequest("GET", ts.URL+"/", nil)
	req.SetBasicAuth("", alice)
	res, _ := ts.Client().Do(req)
	page, _ := io.ReadAll(res.Body)
	res.Body.Close()
	csp := res.Header.Get("Content-Security-Policy")
	if !strings.Contains(csp, "script-src 'self'") || strings.Contains(csp, "script-src 'self' 'unsafe-inline'") {
		t.Fatalf("csp: %s", csp)
	}
	if !strings.Contains(string(page), "approved; waiting for the node") || strings.Contains(string(page), "~/wt/<a>") ||
		strings.Contains(string(page), `data-act="pause"`) || !strings.Contains(string(page), `initial-scale=1`) {
		t.Fatalf("dashboard for an approver:\n%s", page)
	}
	if got, body := doBody(t, ts, "GET", "/dashboard.js", "", "", ""); got != 200 || !strings.Contains(body, "fetch(") {
		t.Fatalf("dashboard.js: %d", got)
	}

	// The node no longer reports the proposal: the decision is dropped.
	do(t, ts, "POST", "/v1/report", n1, `{}`)
	_, body = doBody(t, ts, "GET", "/v1/directives", n1, "", "")
	if strings.Contains(body, id) {
		t.Fatalf("decision kept after the node acted: %s", body)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "audit.jsonl"))
	for _, want := range []string{`"action":"approve","by":"approver:alice"`, `"action":"pause","by":"admin"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("audit lacks %s:\n%s", want, b)
		}
	}
	// State survives a restart.
	again, err := newServer(dir, testToken)
	if err != nil || !again.control.Paused["n1"].Paused {
		t.Fatalf("pause lost on restart: %v", err)
	}
}

// End to end: a daemon node proposes, a person approves on the server, the node tows.
func TestDaemonApprovalThroughServer(t *testing.T) {
	f := setupRepo(t)
	a := f.worktree("a")
	f.age()
	s, err := newServer(filepath.Join(f.root, "data"), testToken)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.handler())
	defer ts.Close()
	tok, _, _ := addToken(filepath.Join(f.root, "data"), "box")
	alice, _, _ := addTokenRole(filepath.Join(f.root, "data"), "alice", "approver", false)
	n := &node{name: "box", server: ts.URL, token: tok, client: ts.Client()}
	d, _ := newDaemon(f.cfg, time.Hour, 0, false, n, realClock{})
	if err := d.cycle(); err != nil {
		t.Fatal(err)
	}
	s.mu.RLock()
	props := s.nodes["box"].Proposals
	s.mu.RUnlock()
	if len(props) != 1 || !exists(a) {
		t.Fatalf("proposals %+v", props)
	}
	if got, body := doBody(t, ts, "POST", "/v1/nodes/box/proposals/"+props[0].ID, alice, "application/json", `{"decision":"approve"}`); got != 200 {
		t.Fatalf("approve: %d %s", got, body)
	}
	if err := d.cycle(); err != nil {
		t.Fatal(err)
	}
	if exists(a) {
		t.Fatal("approved item not towed")
	}
	b, _ := os.ReadFile(filepath.Join(f.root, "data", "audit.jsonl"))
	if !strings.Contains(string(b), `"proposal":"`+props[0].ID+`"`) || !strings.Contains(string(b), `"action":"tow"`) {
		t.Fatalf("server audit lacks the approved tow:\n%s", b)
	}
	s.mu.RLock()
	left := len(s.control.Decisions["box"])
	s.mu.RUnlock()
	if left != 0 {
		t.Fatal("decision not cleared after the tow")
	}
}

func goosForTest() string { return runtime.GOOS }

func TestTokenNameSpace(t *testing.T) {
	dir := t.TempDir()
	node, _, err := addToken(dir, "build-1")
	if err != nil {
		t.Fatal(err)
	}
	// An approver with a node's name must not replace the node's token.
	if _, _, err := addTokenRole(dir, "build-1", "approver", false); err == nil || !strings.Contains(err.Error(), "--replace") {
		t.Fatalf("approver over a node token: %v", err)
	}
	ts := &tokenStore{dir: dir}
	if n, role := ts.lookup(node); n != "build-1" || role != "" {
		t.Fatalf("node token broken by a refused add: %q %q", n, role)
	}
	alice, _, _ := addTokenRole(dir, "alice", "approver", false)
	if _, _, err := addToken(dir, "alice"); err == nil {
		t.Fatal("node token replaced an approver token")
	}
	// Same role rotates, as before.
	alice2, replaced, err := addTokenRole(dir, "alice", "approver", false)
	if err != nil || !replaced || ts.node(alice) != "" || ts.node(alice2) != "alice" {
		t.Fatalf("approver rotation: %v %v", err, replaced)
	}
	// --replace swaps the role on purpose.
	app, replaced, err := addTokenRole(dir, "build-1", "approver", true)
	if err != nil || !replaced {
		t.Fatalf("--replace: %v %v", err, replaced)
	}
	if ts.node(node) != "" {
		t.Fatal("replaced node token still works")
	}
	if n, role := ts.lookup(app); n != "build-1" || role != "approver" {
		t.Fatalf("replacement: %q %q", n, role)
	}
}

// setTowed backdates a lot entry so it is past the holding period.
func setTowed(t *testing.T, lot Lot, id string, when time.Time) {
	t.Helper()
	p := filepath.Join(lot.dir, id, "entry.json")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var e Entry
	json.Unmarshal(b, &e)
	e.Towed = when
	b, _ = json.Marshal(e)
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestDaemonCrushFlag(t *testing.T) {
	f := setupRepo(t)
	a, b := f.worktree("a"), f.worktree("b")
	f.age()
	lot := Lot{f.cfg.Lot}
	s := f.scanner()
	unlock, err := lot.lock()
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, p := range []string{a, b} {
		e, err := lot.Tow(s, f.find("worktree", p))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, e.ID)
	}
	unlock()
	// a is past the holding period (7 days); b is not.
	setTowed(t, lot, ids[0], time.Now().Add(-8*24*time.Hour))
	setTowed(t, lot, ids[1], time.Now().Add(-6*24*time.Hour))
	count := func() int { es, _ := lot.Entries(); return len(es) }

	// Approve mode without --crush never deletes.
	d, _ := newDaemon(f.cfg, time.Hour, 0, false, nil, realClock{})
	if err := d.cycle(); err != nil || count() != 2 {
		t.Fatalf("approve mode without --crush crushed: %v, %d entries", err, count())
	}
	// With --crush, but paused: nothing.
	d.crush = true
	d.setPaused(true, "test")
	if err := d.cycle(); err != nil || count() != 2 {
		t.Fatalf("paused daemon crushed: %v, %d entries", err, count())
	}
	d.setPaused(false, "test")
	if err := d.cycle(); err != nil {
		t.Fatal(err)
	}
	es, _ := lot.Entries()
	if len(es) != 1 || es[0].ID != ids[1] || d.status().Last.Crushed != 1 || !d.status().Crush {
		t.Fatalf("crush: entries %+v, status %+v", es, d.status().Last)
	}
}

func TestDaemonLogOneLine(t *testing.T) {
	for in, want := range map[string]string{
		"plain\n":                     "plain\n",
		"towed /tmp/x\nforged line\n": "towed /tmp/x\\nforged line\n",
		"a\rb\x1b[31m\n":              "a\\rb\\x1b[31m\n",
		"no newline":                  "no newline",
	} {
		if got := string(oneLine([]byte(in))); got != want {
			t.Errorf("oneLine(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDaemonSingleInstance(t *testing.T) {
	dir := t.TempDir()
	unlock, err := lockFile(filepath.Join(dir, "daemon.lock"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lockFile(filepath.Join(dir, "daemon.lock")); err == nil {
		t.Fatal("second daemon got the lock")
	}
	unlock()
	u2, err := lockFile(filepath.Join(dir, "daemon.lock"))
	if err != nil {
		t.Fatal(err)
	}
	u2()
	// A symlink planted at the lock path is not followed.
	os.Symlink(filepath.Join(dir, "elsewhere"), filepath.Join(dir, "evil.lock"))
	if _, err := lockFile(filepath.Join(dir, "evil.lock")); err == nil || exists(filepath.Join(dir, "elsewhere")) {
		t.Fatal("lock followed a symlink")
	}
}

func TestControlSocketSymlinkAndPeer(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	dir := filepath.Join(root, "nd")
	os.Mkdir(dir, 0o700)
	target := filepath.Join(root, "target")
	write(t, target, "keep me")
	sock := filepath.Join(dir, "s.sock")
	os.Symlink(target, sock)
	if _, err := listenControl(sock); err == nil {
		t.Fatal("listened over a planted symlink")
	}
	if b, _ := os.ReadFile(target); string(b) != "keep me" || !exists(target) {
		t.Fatal("symlink target touched")
	}
	os.Remove(sock)
	// A symlink to a socket elsewhere is not removed through, either.
	other := filepath.Join(root, "other.sock")
	ol, err := net.Listen("unix", other)
	if err != nil {
		t.Fatal(err)
	}
	ol.Close() // leaves a stale socket file behind
	os.Symlink(other, sock)
	if _, err := listenControl(sock); err == nil {
		t.Fatal("listened over a symlink to a socket")
	}
	os.Remove(sock)

	l, err := listenControl(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		c, err := l.Accept()
		if err == nil {
			c.Write([]byte("ok"))
			c.Close()
		}
	}()
	c, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	buf := make([]byte, 2)
	if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "ok" {
		t.Fatalf("own connection refused: %v", err)
	}
	if peerCheck {
		if uid, ok := peerUID(c); !ok || uid != os.Getuid() {
			t.Fatalf("peer uid %d %v", uid, ok)
		}
	}
}

// TestSystemdUnitVerifies runs systemd's own checker on a generated unit, where
// systemd-analyze is installed. A quoted WorkingDirectory= once made every unit
// fail to load.
func TestSystemdUnitVerifies(t *testing.T) {
	sa, err := exec.LookPath("systemd-analyze")
	if err != nil {
		t.Skip("no systemd-analyze")
	}
	tru, err := exec.LookPath("true")
	if err != nil {
		t.Skip("no true")
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "niceday.service")
	unit := systemdUnit([]string{tru, "daemon", "/code/a b", "--log=/x/100%$HOME"}, dir, "/usr/bin:/bin")
	if err := os.WriteFile(p, []byte(unit), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(sa, "verify", "--man=no", p).CombinedOutput()
	if err != nil || strings.Contains(string(out), "niceday.service:") {
		t.Fatalf("systemd-analyze verify: %v\n%s\n%s", err, out, unit)
	}
}

// TestNodeErrorIsPrintable checks that a hostile server's reason phrase and body
// reach the node's error without control or bidi characters or a second line.
func TestNodeErrorIsPrintable(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			bufio.NewReader(c).ReadString('\n')
			body := "token is for \x1b[31mnode x\u202e\rFAKE\nsecond line"
			fmt.Fprintf(c, "HTTP/1.1 403 Nope \x1b]0;pwned\x07\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", len(body), body)
			c.Close()
		}
	}()
	n := &node{name: "n1", server: "http://" + ln.Addr().String(), token: testToken, client: &http.Client{}}
	err = n.call("GET", "/v1/policy", nil, nil)
	if err == nil {
		t.Fatal("no error")
	}
	got := err.Error()
	if want := "GET /v1/policy: 403 Forbidden: token is for [31mnode xFAKE"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestDaemonNeedsFolders(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Chdir(home)
	err := daemonCommand([]string{"--once", "--log=" + filepath.Join(home, "d.log")})
	var ue *UsageError
	if !errors.As(err, &ue) || !strings.Contains(err.Error(), "niceday daemon ~/code") {
		t.Fatalf("daemon without folders: %v", err)
	}
	if exists(filepath.Join(home, "d.log")) {
		t.Error("daemon started")
	}
	err = daemonCommand([]string{"install"})
	if !errors.As(err, &ue) {
		t.Fatalf("install without folders: %v", err)
	}
}
