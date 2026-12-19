package main

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// forceTow hands an item to Tow as if the scan had said tow, and fails the test if it
// is towed or if path is gone afterwards.
func (f *fixture) forceTow(it Item, path string) {
	f.t.Helper()
	it.Verdict = "tow"
	lot := Lot{f.cfg.Lot}
	os.MkdirAll(lot.dir, 0o700)
	if _, err := lot.Tow(f.scanner(), it); err == nil {
		f.t.Fatalf("towed %s %s", it.Kind, it.Path)
	}
	if !exists(path) {
		f.t.Fatalf("%s is gone", path)
	}
}

// Files marked assume-unchanged or skip-worktree hide their edits from git status.
func TestHiddenChangesMustNotTow(t *testing.T) {
	for _, flag := range []string{"--assume-unchanged", "--skip-worktree"} {
		t.Run(flag, func(t *testing.T) {
			f := setupRepo(t)
			p := f.worktree("hidden")
			sh(t, p, "git", "update-index", flag, ".gitignore")
			write(t, p+"/.gitignore", "local edit that git status does not show\n")
			if s := sh(t, p, "git", "status", "--porcelain"); s != "" {
				t.Fatalf("fixture: status shows %q", s)
			}
			f.age()
			it := f.expect("worktree", p, "review")
			if !strings.Contains(it.Reason, "told to ignore changes") || !strings.Contains(it.Reason, ".gitignore") {
				t.Fatal(it.Reason)
			}
			f.forceTow(it, p+"/.gitignore")
		})
	}
	// Marked but unedited is still review: niceday cannot see whether it was edited.
	f := setupRepo(t)
	p := f.worktree("marked")
	sh(t, p, "git", "update-index", "--skip-worktree", ".gitignore")
	sh(t, p, "git", "update-index", "--assume-unchanged", ".gitignore")
	f.age()
	f.expect("worktree", p, "review")
}

// A worktree moved by hand without git worktree repair leaves a ghost registration.
// Towing the ghost would cut the moved folder off from git.
func TestGhostMovedUnderRootsMustNotTow(t *testing.T) {
	f := setupRepo(t)
	shallow, deep := f.worktree("shallow"), f.worktree("deep")
	toShallow := filepath.Join(f.root, "src", "moved")
	// Deeper than max_depth: the search for moved folders has no depth limit.
	toDeep := filepath.Join(f.root, "src", "a", "b", "c", "d", "e", "f", "moved")
	os.MkdirAll(filepath.Dir(toDeep), 0o755)
	for _, m := range [][2]string{{shallow, toShallow}, {deep, toDeep}} {
		if err := os.Rename(m[0], m[1]); err != nil {
			t.Fatal(err)
		}
	}
	f.age()
	for _, m := range [][2]string{{shallow, toShallow}, {deep, toDeep}} {
		it := f.expect("ghost", m[0], "review")
		if !strings.Contains(it.Reason, m[1]) {
			t.Fatal(it.Reason)
		}
		f.forceTow(it, it.Admin)
	}
}

// The search is done again right before the move, so a folder moved in after the scan
// still stops the tow, even with the scanner that did the scan.
func TestGhostMovedAfterScanMustNotTow(t *testing.T) {
	f := setupRepo(t)
	p := f.worktree("later")
	stash := filepath.Join(f.root, "stash")
	if err := os.Rename(p, stash); err != nil {
		t.Fatal(err)
	}
	f.age()
	s := f.scanner()
	var it Item
	for _, i := range s.Scan(f.cfg.Roots) {
		if i.Kind == "ghost" && i.Path == p {
			it = i
		}
	}
	if it.Verdict != "tow" {
		t.Fatalf("fixture: %+v", it)
	}
	back := filepath.Join(f.root, "src", "back")
	if err := os.Rename(stash, back); err != nil {
		t.Fatal(err)
	}
	lot := Lot{f.cfg.Lot}
	os.MkdirAll(lot.dir, 0o700)
	if _, err := lot.Tow(s, it); err == nil || !strings.Contains(err.Error(), back) || !exists(it.Admin) {
		t.Fatalf("towed a ghost whose folder was moved under the roots: %v", err)
	}
}

// A registered folder that still exists without its .git file is not a ghost to tow.
func TestGhostFolderStillThereMustNotTow(t *testing.T) {
	f := setupRepo(t)
	p := f.worktree("nogit")
	write(t, p+"/work.txt", "unsaved")
	os.Remove(p + "/.git")
	f.age()
	it := f.expect("ghost", p, "review")
	if !strings.Contains(it.Reason, "still there") {
		t.Fatal(it.Reason)
	}
	f.forceTow(it, it.Admin)
}

// A folder under the roots that cannot be read might hold the moved worktree.
func TestGhostUnsearchableRootMustNotTow(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read every folder")
	}
	f := setupRepo(t)
	p := f.worktree("hid")
	locked := filepath.Join(f.root, "src", "locked")
	os.MkdirAll(locked, 0o755)
	if err := os.Rename(p, filepath.Join(locked, "hid")); err != nil {
		t.Fatal(err)
	}
	f.age()
	os.Chmod(locked, 0)
	t.Cleanup(func() { os.Chmod(locked, 0o755) })
	it := f.expect("ghost", p, "review")
	if !strings.Contains(it.Reason, "cannot search") {
		t.Fatal(it.Reason)
	}
}

func TestPrunable(t *testing.T) {
	f := setupRepo(t)
	live, gone := f.worktree("live"), f.worktree("gone")
	os.RemoveAll(gone)
	for _, c := range []struct {
		path string
		want bool
	}{{live, false}, {gone, true}} {
		admin := filepath.Join(f.repo, ".git", "worktrees", filepath.Base(c.path))
		if ok, err := prunable(f.repo, admin); err != nil || ok != c.want {
			t.Fatalf("%s: %v %v", c.path, ok, err)
		}
	}
}

// Scratch files honor .niceday-keep (in their folder, a folder above, or the repo
// root) and running processes in their folder, like other items.
func TestJunkMustNotTow(t *testing.T) {
	f := setupRepo(t)
	pinnedDir := f.repo + "/pinned/deeper"
	write(t, f.repo+"/pinned/"+keepFile, "")
	write(t, pinnedDir+"/a.bak", "x")
	write(t, f.repo+"/busy/b.bak", "x")
	write(t, f.repo+"/free/c.bak", "x")
	write(t, f.repo+"/other/"+keepFile, "")
	f.age()
	cmd := exec.Command("sleep", "60")
	cmd.Dir = f.repo + "/busy"
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })

	if it := f.expect("junk", pinnedDir+"/a.bak", "keep"); !strings.Contains(it.Reason, keepFile) {
		t.Fatal(it.Reason)
	}
	if it := f.expect("junk", f.repo+"/busy/b.bak", "keep"); !strings.Contains(it.Reason, "running process") {
		t.Fatal(it.Reason)
	}
	// A keep file in a sibling folder does not cover it.
	f.expect("junk", f.repo+"/free/c.bak", "tow")
	f.forceTow(f.find("junk", pinnedDir+"/a.bak"), pinnedDir+"/a.bak")
	f.forceTow(f.find("junk", f.repo+"/busy/b.bak"), f.repo+"/busy/b.bak")

	// A keep file at the repo root covers every scratch file.
	write(t, f.repo+"/"+keepFile, "")
	f.age()
	f.expect("junk", f.repo+"/free/c.bak", "keep")
}

func readAudit(t *testing.T) []auditRecord {
	t.Helper()
	p, _ := auditPath()
	fh, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()
	var out []auditRecord
	sc := bufio.NewScanner(fh)
	for sc.Scan() {
		var r auditRecord
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			t.Fatalf("bad line %q: %v", sc.Text(), err)
		}
		out = append(out, r)
	}
	return out
}

func TestLocalAudit(t *testing.T) {
	f := setupRepo(t)
	home := os.Getenv("HOME")
	f.cfg.Lot = filepath.Join(home, ".niceday", "lot")
	p := f.worktree("a")
	write(t, f.repo+"/x.bak", "x")
	f.age()
	lot := Lot{f.cfg.Lot}
	os.MkdirAll(lot.dir, 0o700)
	e, err := lot.Tow(f.scanner(), f.expect("worktree", p, "tow"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lot.Release(e.ID); err != nil {
		t.Fatal(err)
	}
	j, err := lot.Tow(f.scanner(), f.expect("junk", f.repo+"/x.bak", "tow"))
	if err != nil {
		t.Fatal(err)
	}
	// The audit log sits beside the lot and must not show up as an entry.
	if es, err := lot.Entries(); err != nil || len(es) != 1 || es[0].ID != j.ID {
		t.Fatalf("lot entries: %v %v", es, err)
	}
	if err := lot.Crush(j); err != nil {
		t.Fatal(err)
	}
	rs := readAudit(t)
	want := []struct{ action, kind, path, id string }{
		{"tow", "worktree", p, e.ID}, {"release", "worktree", p, e.ID},
		{"tow", "junk", f.repo + "/x.bak", j.ID}, {"crush", "junk", f.repo + "/x.bak", j.ID},
	}
	if len(rs) != len(want) {
		t.Fatalf("got %d lines: %+v", len(rs), rs)
	}
	for i, w := range want {
		r := rs[i]
		if r.Action != w.action || r.Kind != w.kind || r.Path != w.path || r.ID != w.id || r.Time.IsZero() || r.Reason == "" {
			t.Fatalf("line %d: %+v, want %+v", i, r, w)
		}
	}
	if i, err := os.Stat(filepath.Join(home, ".niceday", "audit.jsonl")); err != nil || i.Mode().Perm() != 0o600 {
		t.Fatalf("audit file: %v %v", i, err)
	}
}

// A tow never fails because the audit log cannot be written; it warns on stderr.
func TestLocalAuditFailureDoesNotFailTow(t *testing.T) {
	f := setupRepo(t)
	p := f.worktree("a")
	f.age()
	ap, _ := auditPath()
	os.MkdirAll(ap, 0o700) // a folder where the file should be
	r, w, _ := os.Pipe()
	old := os.Stderr
	os.Stderr = w
	lot := Lot{f.cfg.Lot}
	os.MkdirAll(lot.dir, 0o700)
	_, err := lot.Tow(f.scanner(), f.expect("worktree", p, "tow"))
	os.Stderr = old
	w.Close()
	msg, _ := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	if exists(p) {
		t.Fatal("not towed")
	}
	if !strings.Contains(string(msg), "could not write the audit log") {
		t.Fatalf("stderr: %q", msg)
	}
}

// A worktree with a relative gitdir that was moved no longer resolves to its
// registration, but git worktree repair could reconnect it; its ghost is not towed.
func TestGhostMovedRelativeGitdirMustNotTow(t *testing.T) {
	f := setupRepo(t)
	p := f.worktree("rel")
	admin := filepath.Join(f.repo, ".git", "worktrees", "rel")
	toAdmin, _ := filepath.Rel(p, admin)
	write(t, p+"/.git", "gitdir: "+toAdmin+"\n")
	moved := filepath.Join(f.root, "src", "x", "y", "rel")
	os.MkdirAll(filepath.Dir(moved), 0o755)
	if err := os.Rename(p, moved); err != nil {
		t.Fatal(err)
	}
	f.age()
	if it := f.expect("ghost", p, "review"); !strings.Contains(it.Reason, moved) {
		t.Fatal(it.Reason)
	}
}

// fakeGit puts a git wrapper first on PATH. For git worktree prune it prints a
// translated report unless the locale is forced to C, or prints nothing when
// NICEDAY_TEST_PRUNE_SILENT is set; everything else goes to the real git.
func fakeGit(t *testing.T) {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	write(t, filepath.Join(bin, "git"), `#!/bin/sh
case " $* " in *" worktree prune "*)
	if [ -n "$NICEDAY_TEST_PRUNE_SILENT" ]; then exit 0; fi
	if [ "$LC_ALL" != C ] || [ -n "$LANGUAGE" ]; then
		echo "Entferne worktrees/x: gitdir-Datei zeigt auf nicht existierenden Ort" >&2
		exit 0
	fi;;
esac
exec "`+real+`" "$@"
`)
	os.Chmod(filepath.Join(bin, "git"), 0o755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// Ghost towing parses git's English report, so a translated git must not change it.
func TestGhostLocalizedGit(t *testing.T) {
	f := setupRepo(t)
	p := f.worktree("gone")
	os.RemoveAll(p)
	f.age()
	fakeGit(t)
	t.Setenv("LANG", "de_DE.UTF-8")
	t.Setenv("LC_ALL", "de_DE.UTF-8")
	t.Setenv("LC_MESSAGES", "de_DE.UTF-8")
	t.Setenv("LANGUAGE", "de")
	f.expect("ghost", p, "tow")
}

// If git does not confirm the registration is stale, the ghost is not towed.
func TestGhostGitDisagreesMustNotTow(t *testing.T) {
	f := setupRepo(t)
	p := f.worktree("gone")
	os.RemoveAll(p)
	f.age()
	fakeGit(t)
	t.Setenv("NICEDAY_TEST_PRUNE_SILENT", "1")
	it := f.expect("ghost", p, "review")
	if !strings.Contains(it.Reason, "git does not report") {
		t.Fatal(it.Reason)
	}
	f.forceTow(it, it.Admin)
}

// A .git that is a FIFO, or a symlink to a device, must not hang or exhaust the
// search for moved worktrees; it names no registration.
func TestGhostSearchSkipsSpecialGitfiles(t *testing.T) {
	f := setupRepo(t)
	p := f.worktree("gone")
	os.RemoveAll(p)
	fifo := filepath.Join(f.root, "src", "fifo")
	dev := filepath.Join(f.root, "src", "dev")
	os.MkdirAll(fifo, 0o755)
	os.MkdirAll(dev, 0o755)
	if err := syscall.Mkfifo(filepath.Join(fifo, ".git"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/dev/zero", filepath.Join(dev, ".git")); err != nil {
		t.Fatal(err)
	}
	f.age()
	done := make(chan []Item, 1)
	go func() { done <- f.scanner().Scan(f.cfg.Roots) }()
	select {
	case items := <-done:
		for _, it := range items {
			if it.Kind == "ghost" && it.Path == p && it.Verdict != "tow" {
				t.Fatalf("%+v", it)
			}
		}
	case <-time.After(60 * time.Second):
		t.Fatal("the search for moved worktrees hung on a special .git file")
	}
}

// The repo lies inside the scan root, so one walk of the root covers both.
func TestGhostSearchWalksNestedFoldersOnce(t *testing.T) {
	f := setupRepo(t)
	p := f.worktree("gone")
	os.RemoveAll(p)
	f.age()
	s := f.scanner()
	s.Scan(f.cfg.Roots)
	if _, ok := s.gitfiles[canon(f.cfg.Roots[0])]; !ok || len(s.gitfiles) != 1 {
		var keys []string
		for k := range s.gitfiles {
			keys = append(keys, k)
		}
		t.Fatalf("walked %v", keys)
	}
}
