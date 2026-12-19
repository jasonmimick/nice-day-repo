package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fixture struct {
	t    *testing.T
	root string
	repo string
	cfg  Config
}

func sh(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command(args[0], args[1:]...)
	c.Dir = dir
	old := time.Now().Add(-1000 * time.Hour).Format(time.RFC3339)
	c.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com", "GIT_COMMITTER_DATE="+old)
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func setupRepo(t *testing.T) *fixture {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	f := &fixture{t: t, root: root, repo: filepath.Join(root, "src", "app")}
	// Claims live under HOME; never touch the real ~/.niceday.
	t.Setenv("HOME", filepath.Join(root, "home"))
	os.MkdirAll(f.repo, 0o755)
	sh(t, f.repo, "git", "init", "-q", "-b", "main")
	write(t, filepath.Join(f.repo, ".gitignore"), "node_modules\n.env\n")
	sh(t, f.repo, "git", "add", ".")
	sh(t, f.repo, "git", "commit", "-qm", "init")
	f.cfg = defaultConfig()
	f.cfg.Roots = []string{filepath.Join(root, "src")}
	f.cfg.Lot = filepath.Join(root, "lot")
	f.cfg.TempGlobs = []string{filepath.Join(root, "tmp", "claude-[0-9]*/*/*")}
	return f
}

func (f *fixture) worktree(name string) string {
	p := filepath.Join(f.root, "wt", name)
	sh(f.t, f.repo, "git", "worktree", "add", "-q", "-b", "agent/"+name, p)
	return p
}

// age makes everything look 1,000 hours old.
func (f *fixture) age() { f.ageBy(1000 * time.Hour) }

// ageBy makes everything look d old.
func (f *fixture) ageBy(d time.Duration) {
	old := time.Now().Add(-d)
	filepath.Walk(f.root, func(p string, i os.FileInfo, err error) error {
		if err == nil && i.Mode()&os.ModeSymlink == 0 {
			os.Chtimes(p, old, old)
		}
		return nil
	})
}

func (f *fixture) scanner() *Scanner { return newScanner(f.cfg) }

func (f *fixture) find(kind, path string) Item {
	f.t.Helper()
	for _, it := range f.scanner().Scan(f.cfg.Roots) {
		if it.Kind == kind && it.Path == path {
			return it
		}
	}
	f.t.Fatalf("no %s item for %s", kind, path)
	return Item{}
}

func (f *fixture) expect(kind, path, verdict string) Item {
	f.t.Helper()
	it := f.find(kind, path)
	if it.Verdict != verdict {
		f.t.Fatalf("%s %s: got %s (%s), want %s", kind, path, it.Verdict, it.Reason, verdict)
	}
	return it
}

func TestWorktreeVerdicts(t *testing.T) {
	cases := []struct {
		name, want string
		prep       func(f *fixture, p string)
	}{
		{"clean", "tow", func(f *fixture, p string) {}},
		{"build-output", "tow", func(f *fixture, p string) { write(t, p+"/node_modules/x/a.js", "x") }},
		{"committed", "tow", func(f *fixture, p string) {
			write(t, p+"/a", "x")
			sh(t, p, "git", "add", ".")
			sh(t, p, "git", "commit", "-qm", "a")
		}},
		{"untracked", "review", func(f *fixture, p string) { write(t, p+"/a", "x") }},
		{"modified", "review", func(f *fixture, p string) { write(t, p+"/.gitignore", "changed") }},
		{"env-file", "review", func(f *fixture, p string) { write(t, p+"/.env", "SECRET=1") }},
		{"detached", "review", func(f *fixture, p string) {
			sh(t, p, "git", "checkout", "-q", "--detach")
			write(t, p+"/a", "x")
			sh(t, p, "git", "add", ".")
			sh(t, p, "git", "commit", "-qm", "a")
		}},
		{"locked", "keep", func(f *fixture, p string) { sh(t, f.repo, "git", "worktree", "lock", p) }},
		{"pinned", "keep", func(f *fixture, p string) { write(t, p+"/"+keepFile, "") }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := setupRepo(t)
			p := f.worktree(c.name)
			c.prep(f, p)
			f.age()
			f.expect("worktree", p, c.want)
		})
	}
}

func TestRecentAndInUseAreKept(t *testing.T) {
	f := setupRepo(t)
	recent, used := f.worktree("recent"), f.worktree("used")
	f.age()
	write(t, recent+"/node_modules/new", "x")
	c := exec.Command("sleep", "30")
	c.Dir = used
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { c.Process.Kill(); c.Wait() }()
	f.expect("worktree", recent, "keep")
	if it := f.expect("worktree", used, "keep"); !strings.Contains(it.Reason, "running process") {
		t.Fatal(it.Reason)
	}
}

func TestWorktreeTowAndRelease(t *testing.T) {
	f := setupRepo(t)
	p := f.worktree("a")
	write(t, p+"/node_modules/m", "x")
	f.age()
	it := f.expect("worktree", p, "tow")
	lot := Lot{f.cfg.Lot}
	os.MkdirAll(lot.dir, 0o700)
	e, err := lot.Tow(f.scanner(), it)
	if err != nil {
		t.Fatal(err)
	}
	if exists(p) || strings.Contains(sh(t, f.repo, "git", "worktree", "list"), p) {
		t.Fatal("worktree still present after tow")
	}
	sh(t, f.repo, "git", "rev-parse", "agent/a") // branch survives
	// Even if the branch is deleted meanwhile, release restores a working checkout.
	sh(t, f.repo, "git", "branch", "-D", "agent/a")
	if _, err := lot.Release(e.ID); err != nil {
		t.Fatal(err)
	}
	if s := sh(t, p, "git", "status", "--porcelain"); s != "" {
		t.Fatalf("dirty after release: %s", s)
	}
	if b := sh(t, p, "git", "branch", "--show-current"); b != "agent/a" || !exists(p+"/node_modules/m") {
		t.Fatal("release did not restore the worktree")
	}
	if es, _ := lot.Entries(); len(es) != 0 {
		t.Fatal("lot not empty")
	}
}

func TestChangedSinceScanIsNotTowed(t *testing.T) {
	f := setupRepo(t)
	p := f.worktree("a")
	f.age()
	it := f.expect("worktree", p, "tow")
	write(t, p+"/new", "work")
	lot := Lot{f.cfg.Lot}
	os.MkdirAll(lot.dir, 0o700)
	if _, err := lot.Tow(f.scanner(), it); err == nil || !exists(p+"/new") {
		t.Fatal("towed a worktree that changed after the scan")
	}
}

func TestGhost(t *testing.T) {
	f := setupRepo(t)
	p := f.worktree("gone")
	os.RemoveAll(p)
	f.age()
	it := f.expect("ghost", p, "tow")
	lot := Lot{f.cfg.Lot}
	os.MkdirAll(lot.dir, 0o700)
	if _, err := lot.Tow(f.scanner(), it); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sh(t, f.repo, "git", "worktree", "list"), "gone") {
		t.Fatal("still registered")
	}
}

func TestBranches(t *testing.T) {
	f := setupRepo(t)
	sh(t, f.repo, "git", "branch", "agent/merged")
	sh(t, f.repo, "git", "branch", "my-own")
	sh(t, f.repo, "git", "checkout", "-qb", "agent/unmerged")
	write(t, f.repo+"/a", "x")
	sh(t, f.repo, "git", "add", ".")
	sh(t, f.repo, "git", "commit", "-qm", "a")
	sh(t, f.repo, "git", "checkout", "-q", "main")
	f.age()
	sh(t, f.repo, "git", "branch", "agent/new") // new branch, old commit
	it := f.expect("branch", "agent/merged", "tow")
	f.expect("branch", "agent/new", "keep")
	for _, i := range f.scanner().Scan(f.cfg.Roots) {
		if i.Branch == "my-own" || i.Branch == "agent/unmerged" || i.Branch == "main" {
			t.Fatalf("listed %s", i.Branch)
		}
	}
	lot := Lot{f.cfg.Lot}
	os.MkdirAll(lot.dir, 0o700)
	e, err := lot.Tow(f.scanner(), it)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lot.Release(e.ID); err != nil {
		t.Fatal(err)
	}
	if sh(t, f.repo, "git", "rev-parse", "agent/merged") != it.SHA {
		t.Fatal("branch not restored")
	}
}

func TestTempAndJunk(t *testing.T) {
	f := setupRepo(t)
	base := filepath.Join(f.root, "tmp", "claude-501", "proj")
	write(t, base+"/old/x", "x")
	write(t, base+"/fresh/x", "x")
	write(t, base+"/checkout/r/.git/HEAD", "x")
	write(t, f.repo+"/a.bak", "x")
	write(t, f.repo+"/notes.md", "x")
	f.age()
	write(t, base+"/fresh/y", "y")
	old := f.expect("temp", base+"/old", "tow")
	if old.Agent != "claude-code" {
		t.Fatalf("temp agent %q", old.Agent)
	}
	f.expect("temp", base+"/fresh", "keep")
	f.expect("temp", base+"/checkout", "review")
	f.expect("junk", f.repo+"/a.bak", "tow")
	lot := Lot{f.cfg.Lot}
	os.MkdirAll(lot.dir, 0o700)
	e, err := lot.Tow(f.scanner(), old)
	if err != nil {
		t.Fatal(err)
	}
	if es, _ := lot.Expired(1); len(es) != 0 {
		t.Fatal("expired too early")
	}
	if err := lot.Crush(e); err != nil || exists(filepath.Join(lot.dir, e.ID)) {
		t.Fatal("crush failed", err)
	}
}

const testToken = "test-token-0123456789"

func TestNodeTowsOnlyWithBothPermissions(t *testing.T) {
	f := setupRepo(t)
	p := f.worktree("a")
	f.age()
	s, err := newServer(filepath.Join(f.root, "data"), testToken)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.handler())
	defer ts.Close()
	n := &node{cfg: f.cfg, name: "n1", server: ts.URL, token: testToken, client: ts.Client()}
	step := func(mode string, allow, gone bool) {
		t.Helper()
		s.policy.Mode, n.allowTow = mode, allow
		if err := n.cycle(); err != nil {
			t.Fatal(err)
		}
		if exists(p) == gone {
			t.Fatalf("mode=%s allow=%v: gone=%v", mode, allow, !gone)
		}
	}
	step("observe", true, false)
	step("tow", false, false)
	step("tow", true, true)
	if b, _ := os.ReadFile(filepath.Join(f.root, "data", "audit.jsonl")); !strings.Contains(string(b), `"action":"tow"`) {
		t.Fatal("tow not in the audit log")
	}
	n.token = "wrong"
	if err := n.cycle(); err == nil {
		t.Fatal("wrong token accepted")
	}
}

func TestPolicyMinimums(t *testing.T) {
	p := Policy{Mode: "delete-everything"}.clamp()
	if p.Mode != "observe" || p.WorktreeIdleHours != 1 || p.TempIdleHours != 1 || p.LotDays != 1 {
		t.Fatalf("%+v", p)
	}
}

func TestThousandNodes(t *testing.T) {
	dir := t.TempDir()
	s, err := newServer(dir, testToken)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.handler())
	defer ts.Close()
	ts.Client().Transport.(*http.Transport).MaxConnsPerHost = 100
	var items []Item
	for i := range 50 {
		items = append(items, Item{Kind: "worktree", Path: fmt.Sprintf("/w/<b>%d", i), Bytes: 1e9, Verdict: "review", Reason: "r"})
	}
	start := time.Now()
	var wg sync.WaitGroup
	for i := range 1000 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			n := &node{server: ts.URL, token: testToken, client: ts.Client()}
			if err := n.call("POST", "/v1/report", Report{Node: fmt.Sprintf("n%d", i), Items: items, Totals: tally(items)}, nil); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	t.Logf("1,000 reports of 50 items in %v", time.Since(start))
	again, err := newServer(dir, testToken) // state survives a restart
	if err != nil || len(again.list()) != 1000 {
		t.Fatalf("after restart: %d nodes, %v", len(again.list()), err)
	}
	r := httptest.NewRequest("GET", "/", nil)
	r.SetBasicAuth("", testToken)
	w := httptest.NewRecorder()
	again.handler().ServeHTTP(w, r)
	if b := w.Body.String(); w.Code != 200 || !strings.Contains(b, "</html>") || strings.Contains(b, "/w/<b>") {
		t.Fatalf("dashboard: %d", w.Code)
	}
}

// fleet starts a server with the admin token and returns it with a client helper.
func fleet(t *testing.T) (*server, *httptest.Server, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := newServer(dir, testToken)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.handler())
	t.Cleanup(ts.Close)
	return s, ts, dir
}

func do(t *testing.T, ts *httptest.Server, method, path, token, body string) int {
	t.Helper()
	req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

func TestNodeTokens(t *testing.T) {
	s, ts, dir := fleet(t)
	tokA, _, err := addToken(dir, "a")
	if err != nil {
		t.Fatal(err)
	}
	tokB, _, _ := addToken(dir, "b")
	steps := []struct {
		name, method, path, token, body string
		want                            int
	}{
		{"node gets policy", "GET", "/v1/policy", tokA, "", 200},
		{"node cannot put policy", "PUT", "/v1/policy", tokA, `{"mode":"tow"}`, 403},
		{"node cannot list reports", "GET", "/v1/nodes", tokA, "", 403},
		{"node cannot see dashboard", "GET", "/", tokA, "", 403},
		{"node reports as itself", "POST", "/v1/report", tokA, `{"node":"a"}`, 204},
		{"name comes from the token", "POST", "/v1/report", tokB, `{}`, 204},
		{"node cannot report as another", "POST", "/v1/report", tokA, `{"node":"b"}`, 403},
		{"unknown node token", "POST", "/v1/report", tokA + "x", `{"node":"a"}`, 401},
		{"admin puts policy", "PUT", "/v1/policy", testToken, `{"mode":"observe"}`, 200},
		{"admin lists reports", "GET", "/v1/nodes", testToken, "", 200},
		{"admin dashboard", "GET", "/", testToken, "", 200},
		{"admin reports for any node", "POST", "/v1/report", testToken, `{"node":"legacy"}`, 204},
	}
	for _, st := range steps {
		if got := do(t, ts, st.method, st.path, st.token, st.body); got != st.want {
			t.Errorf("%s: got %d, want %d", st.name, got, st.want)
		}
	}
	s.mu.RLock()
	if s.policy.Mode != "observe" || s.nodes["a"].Auth != "node" || s.nodes["b"].Auth != "node" || s.nodes["legacy"].Auth != "shared" {
		t.Errorf("policy %q, nodes %+v", s.policy.Mode, s.nodes)
	}
	s.mu.RUnlock()

	if err := revokeToken(dir, "a"); err != nil {
		t.Fatal(err)
	}
	if got := do(t, ts, "GET", "/v1/policy", tokA, ""); got != 401 {
		t.Errorf("revoked token: got %d", got)
	}
	if got := do(t, ts, "GET", "/v1/policy", tokB, ""); got != 200 {
		t.Errorf("other token after revoke: got %d", got)
	}
	newB, replaced, _ := addToken(dir, "b") // rotation replaces the old token
	if !replaced || do(t, ts, "GET", "/v1/policy", tokB, "") != 401 || do(t, ts, "GET", "/v1/policy", newB, "") != 200 {
		t.Error("rotating b's token did not replace the old one")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "tokens.json")); strings.Contains(string(b), newB[len(tokenPrefix)+tokenIDLen+1:]) {
		t.Error("tokens.json holds a secret")
	}
	if _, _, err := addToken(dir, "admin"); err == nil {
		t.Error(`a node token named "admin" was created`)
	}
}

func TestAuditRecordsWhoActed(t *testing.T) {
	_, ts, dir := fleet(t)
	tok, _, _ := addToken(dir, "a")
	act := `{"actions":[{"action":"tow","id":"x","kind":"worktree","path":"/w"}]}`
	do(t, ts, "POST", "/v1/report", tok, act)
	do(t, ts, "POST", "/v1/report", testToken, `{"node":"old",`+act[1:])
	do(t, ts, "PUT", "/v1/policy", testToken, `{"lot_days":3}`)
	b, _ := os.ReadFile(filepath.Join(dir, "audit.jsonl"))
	for _, want := range []string{`"node":"a","by":"a"`, `"node":"old","by":"admin"`, `"action":"policy"`, `"action":"token-add"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("audit log lacks %s:\n%s", want, b)
		}
	}
}

func TestOversizedReportRejected(t *testing.T) {
	_, ts, _ := fleet(t)
	big := `{"node":"a","mode":"` + strings.Repeat("x", maxReportBytes) + `"}`
	if got := do(t, ts, "POST", "/v1/report", testToken, big); got != http.StatusRequestEntityTooLarge {
		t.Fatalf("got %d", got)
	}
}

func TestHTTPServerLimits(t *testing.T) {
	h := newHTTPServer(":0", http.NotFoundHandler())
	if h.ReadTimeout == 0 || h.WriteTimeout == 0 || h.IdleTimeout == 0 || h.ReadHeaderTimeout == 0 {
		t.Fatalf("%+v", h)
	}
	for addr, want := range map[string]bool{"127.0.0.1:1": true, "localhost:1": true, "[::1]:1": true, ":8484": false, "0.0.0.0:1": false, "10.0.0.1:1": false} {
		if loopback(addr) != want {
			t.Errorf("loopback(%q) != %v", addr, want)
		}
	}
}

func TestTLSRoundTrip(t *testing.T) {
	dir := t.TempDir()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "niceday test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
		KeyUsage:    x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	kb, _ := x509.MarshalECPrivateKey(key)
	certFile, keyFile := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600)
	os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}), 0o600)

	s, err := newServer(filepath.Join(dir, "data"), testToken)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	h := newHTTPServer(ln.Addr().String(), s.handler())
	go h.ServeTLS(ln, certFile, keyFile)
	defer h.Close()
	url := "https://" + ln.Addr().String()

	client, err := newClient(certFile)
	if err != nil {
		t.Fatal(err)
	}
	n := &node{server: url, token: testToken, client: client}
	var p Policy
	if err := n.call("GET", "/v1/policy", nil, &p); err != nil || p.Mode == "" {
		t.Fatalf("policy over TLS: %v %+v", err, p)
	}
	if err := n.call("POST", "/v1/report", Report{Node: "tls"}, nil); err != nil {
		t.Fatal(err)
	}
	plain, _ := newClient("")
	n.client = plain
	if err := n.call("GET", "/v1/policy", nil, &p); err == nil {
		t.Fatal("a client without the CA trusted the server")
	}
}

func TestAuthMustFail(t *testing.T) {
	s, ts, dir := fleet(t)
	tok, _, _ := addToken(dir, "a")
	for name, token := range map[string]string{
		"empty": "", "bare prefix": tokenPrefix, "malformed id": tokenPrefix + "zz_secret",
		"admin hash as token": fmt.Sprintf("%x", s.adminHash), "id only": tok[:len(tokenPrefix)+tokenIDLen+1],
	} {
		if got := do(t, ts, "GET", "/v1/policy", token, ""); got != 401 {
			t.Errorf("%s token: got %d", name, got)
		}
	}
	// The body cannot claim the "node" auth level for a shared-token report.
	do(t, ts, "POST", "/v1/report", testToken, `{"node":"x","auth":"node"}`)
	s.mu.RLock()
	if s.nodes["x"].Auth != "shared" {
		t.Errorf("auth taken from the body: %q", s.nodes["x"].Auth)
	}
	s.mu.RUnlock()
	// A corrupt tokens.json rejects every node token but leaves the admin token working.
	os.WriteFile(filepath.Join(dir, "tokens.json"), []byte("{not json"), 0o600)
	if got := do(t, ts, "GET", "/v1/policy", tok, ""); got != 401 {
		t.Errorf("node token with corrupt tokens.json: got %d", got)
	}
	if got := do(t, ts, "GET", "/v1/policy", testToken, ""); got != 200 {
		t.Errorf("admin token with corrupt tokens.json: got %d", got)
	}
}

// A rotation can leave tokens.json the same size, and coarse filesystems can leave
// its modification time unchanged. The old token must still stop working.
func TestRotationWithUnchangedMtime(t *testing.T) {
	dir := t.TempDir()
	ts := &tokenStore{dir: dir}
	for i := 0; i < 50; i++ {
		old, _, _ := addToken(dir, "n")
		if ts.node(old) != "n" {
			t.Fatal("fresh token rejected")
		}
		st, _ := os.Stat(tokensPath(dir))
		addToken(dir, "n")
		os.Chtimes(tokensPath(dir), st.ModTime(), st.ModTime())
		if ts.node(old) != "" {
			t.Fatalf("round %d: replaced token still accepted", i)
		}
	}
}

func TestReportCannotForgeAuditKinds(t *testing.T) {
	_, ts, dir := fleet(t)
	tok, _, _ := addToken(dir, "a")
	for _, kind := range []string{"policy", "token-revoke", ""} {
		body := `{"actions":[{"action":"` + kind + `","id":"x"}]}`
		if got := do(t, ts, "POST", "/v1/report", tok, body); got != 400 {
			t.Errorf("action %q: got %d", kind, got)
		}
	}
	b, _ := os.ReadFile(filepath.Join(dir, "audit.jsonl"))
	if strings.Contains(string(b), `"by":"a"`) {
		t.Errorf("forged lines reached the audit log:\n%s", b)
	}
}
