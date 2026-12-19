package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// agentFixture points HOME and CODEX_HOME at temp folders and creates a second repo
// outside the scan roots, the usual home of a Cursor or Codex worktree.
type agentFixture struct {
	*fixture
	home, codex, other string
}

func setupAgents(t *testing.T) *agentFixture {
	f := setupRepo(t)
	a := &agentFixture{fixture: f, home: filepath.Join(f.root, "home"),
		codex: filepath.Join(f.root, "codexhome"), other: filepath.Join(f.root, "elsewhere", "other")}
	t.Setenv("HOME", a.home)
	t.Setenv("CODEX_HOME", a.codex)
	os.MkdirAll(a.home, 0o755)
	os.MkdirAll(a.other, 0o755)
	sh(t, a.other, "git", "init", "-q", "-b", "main")
	write(t, filepath.Join(a.other, ".gitignore"), "node_modules\n")
	sh(t, a.other, "git", "add", ".")
	sh(t, a.other, "git", "commit", "-qm", "init")
	f.cfg.AgentHomes = defaultAgentHomes()
	f.cfg.ScanAgentHomes = true
	return a
}

func (a *agentFixture) add(repo, branch, path string) string {
	sh(a.t, repo, "git", "worktree", "add", "-q", "-b", branch, path)
	return path
}

func (a *agentFixture) count(path string) int {
	n := 0
	for _, it := range a.scanner().Scan(a.cfg.Roots) {
		if canon(it.Path) == canon(path) {
			n++
		}
	}
	return n
}

func TestAgentHomesDefaults(t *testing.T) {
	a := setupAgents(t)
	want := []string{filepath.Join(a.home, ".claude", "worktrees"), filepath.Join(a.home, ".claude-worktrees"),
		filepath.Join(a.home, ".cursor", "worktrees"), filepath.Join(a.codex, "worktrees")}
	if !slices.Equal(a.cfg.AgentHomes, want) {
		t.Fatalf("got %v", a.cfg.AgentHomes)
	}
	if defaultConfig().ScanAgentHomes {
		t.Fatal("agent homes must not be scanned by default")
	}
}

func TestAgentFor(t *testing.T) {
	t.Setenv("CODEX_HOME", "/x/codex")
	cases := []struct{ path, branch, want string }{
		{"/r/app/.claude/worktrees/agent-a0123456789abcdef", "", "claude-code"},
		{"/h/.claude-worktrees/app/wf_1", "", "claude-code"},
		{"/h/.cursor/worktrees/app/x", "", "cursor"},
		{"/h/.codex/worktrees/1/app", "", "codex"},
		{"/x/codex/worktrees/1/app", "", "codex"},
		{"/w/x", "worktree-agent-a01", "claude-code"},
		{"/w/x", "claude/fix", "claude-code"},
		{"/w/x", "cursor/fix", "cursor"},
		{"/w/x", "codex/fix", "codex"},
		{"/w/x", "agent/fix", ""},
		{"/w/.cursor-notes/x", "main", ""},
	}
	for _, c := range cases {
		if got := agentFor(c.path, c.branch); got != c.want {
			t.Errorf("agentFor(%q, %q) = %q, want %q", c.path, c.branch, got, c.want)
		}
	}
}

func TestAgentWorktrees(t *testing.T) {
	a := setupAgents(t)
	claude := a.add(a.repo, "worktree-agent-a0123456789abcdef", filepath.Join(a.repo, ".claude", "worktrees", "agent-a0123456789abcdef"))
	cursor := a.add(a.other, "feature", filepath.Join(a.home, ".cursor", "worktrees", "other", "abc"))
	codex := a.add(a.other, "codex/task", filepath.Join(a.codex, "worktrees", "7f3a", "other"))
	dirty := a.add(a.other, "cursor/dirty", filepath.Join(a.home, ".cursor", "worktrees", "other", "dirty"))
	write(t, dirty+"/notes.txt", "unsaved work")
	// A plain clone in an agent home is a main checkout: never an item.
	clone := filepath.Join(a.codex, "worktrees", "clone")
	os.MkdirAll(clone, 0o755)
	sh(t, clone, "git", "init", "-q", "-b", "main")
	a.age()

	for _, c := range []struct{ path, agent, verdict string }{
		{claude, "claude-code", "tow"},
		{cursor, "cursor", "tow"},
		{codex, "codex", "tow"},
		{dirty, "cursor", "review"},
	} {
		it := a.expect("worktree", c.path, c.verdict)
		if it.Agent != c.agent {
			t.Errorf("%s: agent %q, want %q", c.path, it.Agent, c.agent)
		}
	}
	if it := a.find("worktree", cursor); it.Repo != a.other {
		t.Fatalf("repo %q, want %q", it.Repo, a.other)
	}
	for _, it := range a.scanner().Scan(a.cfg.Roots) {
		if canon(it.Path) == canon(clone) || slices.Contains(a.cfg.AgentHomes, it.Path) || it.Path == a.other {
			t.Fatalf("listed %s (%s)", it.Path, it.Verdict)
		}
	}

	// Without --agents, worktrees outside the roots are not found.
	a.cfg.ScanAgentHomes = false
	if a.count(cursor) != 0 || a.count(codex) != 0 {
		t.Fatal("agent homes scanned without --agents")
	}
	if a.count(claude) != 1 {
		t.Fatal("in-repo Claude worktree not found through the root")
	}
}

func TestAgentWorktreeOrphanedAndCopied(t *testing.T) {
	a := setupAgents(t)
	gone := filepath.Join(a.root, "gone")
	os.MkdirAll(gone, 0o755)
	sh(t, gone, "git", "init", "-q", "-b", "main")
	write(t, gone+"/f", "x")
	sh(t, gone, "git", "add", ".")
	sh(t, gone, "git", "commit", "-qm", "init")
	orphan := a.add(gone, "cursor/orphan", filepath.Join(a.home, ".cursor", "worktrees", "gone", "w"))
	os.RemoveAll(gone)

	orig := a.add(a.other, "claude/orig", filepath.Join(a.home, ".claude-worktrees", "other", "orig"))
	copied := filepath.Join(a.home, ".claude-worktrees", "other", "copy")
	sh(t, a.root, "cp", "-a", orig, copied)

	bad := filepath.Join(a.home, ".claude", "worktrees", "bad")
	write(t, bad+"/.git", "not a gitdir line\n")
	a.age()

	if it := a.expect("worktree", orphan, "review"); !strings.Contains(it.Reason, "missing") || it.Agent != "cursor" {
		t.Fatalf("orphan: %+v", it)
	}
	if it := a.expect("worktree", copied, "review"); !strings.Contains(it.Reason, "copy") {
		t.Fatalf("copy: %s", it.Reason)
	}
	// The original shares its git registration with the copy, so towing it would break
	// the copy.
	if it := a.expect("worktree", orig, "review"); !strings.Contains(it.Reason, copied) {
		t.Fatalf("orig: %s", it.Reason)
	}
	a.expect("worktree", bad, "review")

	// An orphan can never be towed, even if handed to Tow directly.
	it := a.find("worktree", orphan)
	it.Verdict = "tow"
	lot := Lot{a.cfg.Lot}
	os.MkdirAll(lot.dir, 0o700)
	if _, err := lot.Tow(a.scanner(), it); err == nil || !exists(orphan) {
		t.Fatal("towed an orphaned worktree")
	}
	// Nor can a copy, or the original it shares a registration with.
	for _, p := range []string{copied, orig} {
		it := a.find("worktree", p)
		it.Verdict = "tow"
		if _, err := lot.Tow(a.scanner(), it); err == nil || !exists(p) {
			t.Fatalf("towed %s", p)
		}
	}
	if !exists(orig + "/.git") {
		t.Fatal("registration moved")
	}
}

// A worktree moved by hand (without git worktree repair) leaves a ghost registration
// behind. Towing the ghost would cut the moved folder off from git.
func TestAgentWorktreeMoved(t *testing.T) {
	a := setupAgents(t)
	p := a.add(a.repo, "claude/moved", filepath.Join(a.home, ".claude-worktrees", "app", "before"))
	moved := filepath.Join(a.home, ".claude-worktrees", "app", "after")
	if err := os.Rename(p, moved); err != nil {
		t.Fatal(err)
	}
	a.age()
	if it := a.expect("ghost", p, "review"); !strings.Contains(it.Reason, moved) {
		t.Fatalf("ghost: %s", it.Reason)
	}
	a.expect("worktree", moved, "review")
}

// Relative gitdir paths (git worktree add --relative-paths) and CRLF line endings.
func TestAgentWorktreeRelativeGitdir(t *testing.T) {
	a := setupAgents(t)
	p := a.add(a.other, "cursor/rel", filepath.Join(a.home, ".cursor", "worktrees", "other", "rel"))
	admin := filepath.Join(a.other, ".git", "worktrees", "rel")
	toAdmin, _ := filepath.Rel(p, admin)
	toGit, _ := filepath.Rel(admin, filepath.Join(p, ".git"))
	write(t, p+"/.git", "gitdir: "+toAdmin+"\r\n")
	write(t, admin+"/gitdir", toGit+"\n")
	if s := sh(t, p, "git", "status", "--porcelain"); s != "" {
		t.Fatalf("fixture: %s", s)
	}
	a.age()
	if it := a.expect("worktree", p, "tow"); canon(it.Admin) != canon(admin) || it.Repo != a.other {
		t.Fatalf("%+v", it)
	}
	// A .git file that names nothing is not a worktree.
	write(t, p+"/.git", "gitdir: \n")
	a.age()
	a.expect("worktree", p, "review")
}

// Locked, pinned and in-use worktrees in agent homes are kept, as anywhere else.
func TestAgentWorktreeMustNotTow(t *testing.T) {
	a := setupAgents(t)
	base := filepath.Join(a.home, ".cursor", "worktrees", "other")
	locked := a.add(a.other, "cursor/locked", filepath.Join(base, "locked"))
	sh(t, a.other, "git", "worktree", "lock", locked)
	pinned := a.add(a.other, "cursor/pinned", filepath.Join(base, "pinned"))
	write(t, pinned+"/sub/"+keepFile, "")
	busy := a.add(a.other, "cursor/busy", filepath.Join(base, "busy"))
	cmd := exec.Command("sleep", "60")
	cmd.Dir = busy
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	a.age()
	a.expect("worktree", locked, "keep")
	a.expect("worktree", pinned, "keep")
	a.expect("worktree", busy, "keep")
}

// A registered folder whose .git points to another registration, or that was replaced
// by a clone, is not the worktree git knows about.
func TestWorktreeBacklink(t *testing.T) {
	f := setupRepo(t)
	x, y, z := f.worktree("x"), f.worktree("y"), f.worktree("z")
	b, err := os.ReadFile(y + "/.git")
	if err != nil {
		t.Fatal(err)
	}
	write(t, x+"/.git", string(b))
	os.RemoveAll(z)
	os.MkdirAll(z, 0o755)
	sh(t, z, "git", "init", "-q", "-b", "main")
	f.age()
	f.expect("worktree", x, "review")
	f.expect("worktree", z, "review")
	f.expect("worktree", y, "tow")
}

func TestInUseResolvesSymlinks(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	real := filepath.Join(root, "real")
	os.MkdirAll(real+"/sub", 0o755)
	link := filepath.Join(root, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	s := &Scanner{cwds: []string{real + "/sub"}}
	if !s.inUse(link) || !s.inUse(real) {
		t.Fatal("in-use folder reached through a symlink not detected")
	}
}

func TestAgentWorktreeDedupe(t *testing.T) {
	a := setupAgents(t)
	// The repo is under the roots and its worktree is in an agent home.
	p := a.add(a.repo, "claude/x", filepath.Join(a.home, ".claude-worktrees", "app", "wf_1"))
	// Reach the agent home through a symlink too.
	link := filepath.Join(a.root, "link")
	os.Symlink(filepath.Join(a.home, ".claude-worktrees"), link)
	a.cfg.AgentHomes = append(a.cfg.AgentHomes, link)
	a.age()
	if n := a.count(p); n != 1 {
		t.Fatalf("listed %d times", n)
	}
	a.expect("worktree", p, "tow")
}

func TestAgentWorktreeTowAndRelease(t *testing.T) {
	a := setupAgents(t)
	p := a.add(a.other, "cursor/feature", filepath.Join(a.home, ".cursor", "worktrees", "other", "feat"))
	write(t, p+"/node_modules/m", "x")
	a.age()
	it := a.expect("worktree", p, "tow")
	lot := Lot{a.cfg.Lot}
	os.MkdirAll(lot.dir, 0o700)
	e, err := lot.Tow(a.scanner(), it)
	if err != nil {
		t.Fatal(err)
	}
	if exists(p) || exists(it.Admin) || strings.Contains(sh(t, a.other, "git", "worktree", "list"), p) {
		t.Fatal("worktree still present after tow")
	}
	if e.Item.Agent != "cursor" || e.Item.Repo != a.other {
		t.Fatalf("entry: %+v", e.Item)
	}
	if _, err := lot.Release(e.ID); err != nil {
		t.Fatal(err)
	}
	if s := sh(t, p, "git", "status", "--porcelain"); s != "" {
		t.Fatalf("dirty after release: %s", s)
	}
	if b := sh(t, p, "git", "branch", "--show-current"); b != "cursor/feature" || !exists(p+"/node_modules/m") {
		t.Fatal("release did not restore the worktree")
	}
	if !strings.Contains(sh(t, a.other, "git", "worktree", "list"), p) {
		t.Fatal("not registered after release")
	}
}
