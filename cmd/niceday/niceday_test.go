package main

import (
	"encoding/json"
	"fmt"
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
func (f *fixture) age() {
	old := time.Now().Add(-1000 * time.Hour)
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

func TestDiskLimit(t *testing.T) {
	lot := Lot{t.TempDir()}
	add := func(id string, held time.Duration) {
		t.Helper()
		e := Entry{ID: id, Item: Item{Kind: "temp", Path: "/x/" + id}, Towed: time.Now().Add(-held)}
		b, _ := json.Marshal(e)
		write(t, filepath.Join(lot.dir, id, "entry.json"), string(b))
	}
	add("old", 72*time.Hour)
	add("older", 96*time.Hour)
	add("mid", 30*time.Hour)
	add("new", 2*time.Hour)
	real := diskUsed
	defer func() { diskUsed = real }()
	// Each deletion frees 10 points: 95, 85, 75.
	diskUsed = func(string) (int, error) {
		es, _ := lot.Entries()
		return 55 + 10*len(es), nil
	}
	var got []string
	if err := lot.CrushForSpace(80, func(e Entry) { got = append(got, e.ID) }); err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "older,old" {
		t.Fatalf("deleted %v, want the two oldest", got)
	}
	// Far over the limit, an item held under a day still stays.
	got = nil
	lot.CrushForSpace(1, func(e Entry) { got = append(got, e.ID) })
	if strings.Join(got, ",") != "mid" || !exists(filepath.Join(lot.dir, "new")) {
		t.Fatalf("deleted %v; the 2-hour-old item must stay", got)
	}
	if n, err := real(lot.dir); err != nil || n < 1 || n > 100 {
		t.Fatalf("real disk reading: %d, %v", n, err)
	}
	var c Config
	if c.setDiskLimit(100) == nil || c.setDiskLimit(-1) == nil || c.setDiskLimit(75) != nil || c.DiskLimit != 75 {
		t.Fatal("disk limit validation")
	}
}

func TestCrushCommandDiskLimit(t *testing.T) {
	lot := Lot{t.TempDir()}
	for id, held := range map[string]time.Duration{"a": 48 * time.Hour, "b": 2 * time.Hour} {
		e := Entry{ID: id, Item: Item{Kind: "temp", Path: "/x/" + id}, Towed: time.Now().Add(-held)}
		b, _ := json.Marshal(e)
		write(t, filepath.Join(lot.dir, id, "entry.json"), string(b))
	}
	real := diskUsed
	defer func() { diskUsed = real }()
	diskUsed = func(string) (int, error) { return 90, nil }
	cfg := Config{Policy: defaultPolicy(), DiskLimit: 80}
	if err := lotCommand("crush", lot, cfg, nil, false); err != nil || !exists(filepath.Join(lot.dir, "a")) {
		t.Fatal("without --yes nothing may be deleted", err)
	}
	if err := lotCommand("crush", lot, cfg, nil, true); err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(lot.dir, "a")) || !exists(filepath.Join(lot.dir, "b")) {
		t.Fatal("want the 2-day-old item deleted and the 2-hour-old item kept")
	}
}
