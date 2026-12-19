package main

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const keepFile = ".niceday-keep"

type Item struct {
	Kind    string    `json:"kind"` // worktree, ghost, branch, temp, junk
	Path    string    `json:"path"` // branch name for kind "branch"
	Repo    string    `json:"repo,omitempty"`
	Branch  string    `json:"branch,omitempty"`
	SHA     string    `json:"sha,omitempty"`
	Admin   string    `json:"admin,omitempty"`
	Agent   string    `json:"agent,omitempty"` // claude-code, cursor, codex; empty if unknown
	Bytes   int64     `json:"bytes"`
	Last    time.Time `json:"last_used"`
	Verdict string    `json:"verdict"` // tow, review, keep
	Reason  string    `json:"reason"`
}

type Scanner struct {
	cfg  Config
	now  time.Time
	cwds []string
	// live is false when running processes could not be listed; then nothing is towed.
	live bool
	// claims are the unexpired claims, read when the scan starts and again at recheck.
	claims []Claim
	// claimsErr is set when the claims could not be read; then nothing is towed.
	claimsErr error
	// roots are the folders given to Scan; ghosts are towed only if no folder under
	// them points to the ghost's registration.
	roots []string
	// gitfiles caches, per searched folder, the .git files found under it. It is
	// cleared at recheck so the search is fresh right before a move.
	gitfiles map[string]*gitfileIndex
}

func newScanner(cfg Config) *Scanner {
	s := &Scanner{cfg: cfg, now: time.Now()}
	s.cwds, s.live = liveCwds()
	s.claims, s.claimsErr = activeClaims(s.now)
	return s
}

// liveCwds lists working directories of running processes visible to this user.
func liveCwds() ([]string, bool) {
	var out []string
	if runtime.GOOS == "linux" {
		links, _ := filepath.Glob("/proc/[0-9]*/cwd")
		for _, l := range links {
			if p, err := os.Readlink(l); err == nil {
				out = append(out, p)
			}
		}
		return out, len(out) > 0
	}
	// lsof exits non-zero when any process is unreadable, so judge by the output.
	b, _ := exec.Command("lsof", "-w", "-u", strconv.Itoa(os.Getuid()), "-a", "-d", "cwd", "-Fn").Output()
	for _, line := range strings.Split(string(b), "\n") {
		if p, ok := strings.CutPrefix(line, "n"); ok {
			out = append(out, p)
		}
	}
	return out, len(out) > 0
}

func within(child, parent string) bool {
	r, err := filepath.Rel(parent, child)
	return err == nil && r != ".." && !strings.HasPrefix(r, "../")
}

// inUse compares against the resolved path too: process working directories are
// reported resolved (macOS /tmp is /private/tmp), but items may be found by another name.
func (s *Scanner) inUse(path string) bool {
	real := canon(path)
	for _, c := range s.cwds {
		if within(c, path) || within(c, real) {
			return true
		}
	}
	return false
}

type treeInfo struct {
	bytes               int64
	newest              time.Time
	git, socket, pinned bool
	err                 error
}

func walk(root string) treeInfo {
	var t treeInfo
	t.err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		i, err := d.Info()
		if err != nil {
			return err
		}
		if i.Mode().IsRegular() {
			t.bytes += i.Size()
		}
		if i.ModTime().After(t.newest) {
			t.newest = i.ModTime()
		}
		switch {
		case d.Name() == ".git":
			t.git = true
		case d.Name() == keepFile:
			t.pinned = true
		case i.Mode()&fs.ModeSocket != 0:
			t.socket = true
		}
		return nil
	})
	return t
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

func mtime(p string) time.Time {
	if i, err := os.Stat(p); err == nil {
		return i.ModTime()
	}
	return time.Time{}
}

func (it *Item) set(v, r string) { it.Verdict, it.Reason = v, r }

func (s *Scanner) idle(it *Item, h int) bool {
	if s.now.Sub(it.Last) < hours(h) {
		it.set("keep", "used recently")
		return false
	}
	return true
}

func (s *Scanner) Scan(roots []string) []Item {
	var items []Item
	seen := map[string]bool{}
	s.roots = roots
	for _, r := range roots {
		for _, repo := range findRepos(r, s.cfg.MaxDepth) {
			if !seen[repo] {
				seen[repo] = true
				items = append(items, s.scanRepo(repo)...)
			}
		}
	}
	if s.cfg.ScanAgentHomes {
		// A worktree found through a root and through an agent home is listed once.
		have := map[string]bool{}
		for _, it := range items {
			if it.Kind == "worktree" || it.Kind == "ghost" {
				have[canon(it.Path)] = true
			}
		}
		for _, h := range s.cfg.AgentHomes {
			for _, it := range s.scanAgentHome(h) {
				if k := canon(it.Path); !have[k] {
					have[k] = true
					items = append(items, it)
				}
			}
		}
		for i := range items {
			s.sharedRegistration(&items[i])
		}
	}
	for _, g := range s.cfg.TempGlobs {
		paths, _ := filepath.Glob(g)
		for _, p := range paths {
			if !seen[p] {
				seen[p] = true
				items = append(items, s.checkTemp(p))
			}
		}
	}
	return items
}

func findRepos(root string, depth int) []string {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil
	}
	if r, err := filepath.EvalSymlinks(root); err == nil {
		root = r
	}
	var out []string
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.IsDir() {
			return nil
		}
		if d.Name() == "node_modules" || d.Name() == ".git" {
			return filepath.SkipDir
		}
		if i, err := os.Lstat(filepath.Join(p, ".git")); err == nil && i.IsDir() {
			out = append(out, p)
		}
		rel, _ := filepath.Rel(root, p)
		if rel != "." && strings.Count(rel, "/")+1 >= depth {
			return filepath.SkipDir
		}
		return nil
	})
	return out
}

func (s *Scanner) scanRepo(repo string) []Item {
	var items []Item
	wts, _ := listWorktrees(repo)
	for _, w := range wts {
		items = append(items, s.checkWorktree(repo, w))
	}
	items = append(items, s.branches(repo)...)
	return append(items, s.junk(repo)...)
}

func (s *Scanner) checkWorktree(repo string, w worktree) Item {
	it := Item{Kind: "worktree", Path: w.Path, Repo: repo, Branch: w.Branch, SHA: w.Head, Admin: w.Admin,
		Agent: agentFor(w.Path, w.Branch)}
	for _, f := range []string{"HEAD", "index", "logs/HEAD"} {
		it.Last = later(it.Last, mtime(filepath.Join(w.Admin, f)))
	}
	_, err := os.Lstat(filepath.Join(w.Path, ".git"))
	if err != nil && !os.IsNotExist(err) {
		it.set("review", "cannot read the folder: "+err.Error())
		return it
	}
	if err != nil {
		it.Kind = "ghost"
	}
	if w.Locked {
		it.set("keep", "locked with git worktree lock")
		return it
	}
	if c, ok := s.claimed(w.Path); ok {
		it.set("keep", claimReason(c))
		return it
	}
	if it.Kind == "worktree" {
		// The folder must point back to this registration; otherwise git status would
		// describe another worktree, or the folder is a clone that replaced it.
		gd, err := gitdirOf(w.Path)
		if err != nil {
			it.set("review", "not a linked worktree: "+err.Error())
			return it
		}
		if canon(gd) != canon(w.Admin) {
			it.set("review", "its .git file points to "+gd+", not to this registration")
			return it
		}
	}
	if it.Kind == "ghost" {
		switch {
		case !s.idle(&it, s.idleHours(&it, s.cfg.Policy.WorktreeIdleHours)):
		case !onSomeBranch(repo, w.Head):
			it.set("review", "folder is gone and its commits are on no branch")
		default:
			if doubt := s.ghostDoubt(repo, w); doubt != "" {
				it.set("review", doubt)
			} else {
				it.set("tow", "folder is gone; only the git registration is left")
			}
		}
		return it
	}

	t := walk(w.Path)
	it.Bytes, it.Last = t.bytes, later(it.Last, t.newest)
	switch {
	case t.err != nil:
		it.set("review", "cannot read all files: "+t.err.Error())
		return it
	case t.pinned:
		it.set("keep", "has a "+keepFile+" file")
		return it
	case s.inUse(w.Path):
		it.set("keep", "a running process is using it")
		return it
	case !s.idle(&it, s.idleHours(&it, s.cfg.Policy.WorktreeIdleHours)):
		return it
	}
	for _, f := range []string{"rebase-merge", "rebase-apply", "MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "BISECT_LOG"} {
		if _, err := os.Stat(filepath.Join(w.Admin, f)); err == nil {
			it.set("review", "a rebase, merge or bisect is in progress")
			return it
		}
	}
	// git status does not look at files marked assume-unchanged or skip-worktree, so
	// edits to them would be invisible below.
	if n, first, err := hiddenChanges(w.Path); err != nil {
		it.set("review", err.Error())
		return it
	} else if n > 0 {
		it.set("review", fmt.Sprintf("has files git is told to ignore changes in (%d, such as %s; assume-unchanged or skip-worktree)", n, first))
		return it
	}
	st, err := git(w.Path, "status", "--porcelain", "-z", "--ignored", "--untracked-files=normal")
	if err != nil {
		it.set("review", err.Error())
		return it
	}
	dirty := 0
	var precious []string
	for _, line := range strings.Split(st, "\x00") {
		if line == "" {
			continue
		}
		if p, ok := strings.CutPrefix(line, "!! "); ok {
			if !s.regenerable(p) {
				precious = append(precious, p)
			}
		} else {
			dirty++
		}
	}
	switch {
	case dirty > 0:
		if dirty == 1 {
			it.set("review", "1 uncommitted change")
		} else {
			it.set("review", fmt.Sprintf("%d uncommitted changes", dirty))
		}
	case !onSomeBranch(repo, w.Head):
		it.set("review", "commits are on no branch")
	case len(precious) > 0:
		it.set("review", fmt.Sprintf("%d ignored files that may not be rebuildable, such as %s", len(precious), precious[0]))
	case w.Branch != "":
		it.set("tow", "idle and clean; branch "+w.Branch+" stays in the repo")
	default:
		it.set("tow", "idle and clean; its commit is on another branch")
	}
	return it
}

func (s *Scanner) regenerable(path string) bool {
	for _, part := range strings.Split(strings.Trim(path, "/"), "/") {
		if matchAny(s.cfg.Regenerable, part) {
			return true
		}
	}
	return false
}

func (s *Scanner) branches(repo string) []Item {
	def := defaultBranch(repo)
	if def == "" {
		return nil
	}
	out, err := git(repo, "for-each-ref", "--merged", def,
		"--format=%(refname)%09%(objectname)%09%(committerdate:unix)%09%(worktreepath)", "refs/heads")
	if err != nil {
		return nil
	}
	var items []Item
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 4 || f[3] != "" || f[0] == def {
			continue
		}
		name := strings.TrimPrefix(f[0], "refs/heads/")
		if !matchBranch(s.cfg.BranchPatterns, name) {
			continue
		}
		sec, _ := strconv.ParseInt(f[2], 10, 64)
		it := Item{Kind: "branch", Path: name, Repo: repo, Branch: name, SHA: f[1], Last: time.Unix(sec, 0),
			Agent: agentFor("", name)}
		// A new branch on an old commit is not idle, so check when the ref itself changed.
		it.Last = later(it.Last, mtime(filepath.Join(repo, ".git", "logs", f[0])))
		it.Last = later(it.Last, mtime(filepath.Join(repo, ".git", f[0])))
		if s.idle(&it, s.cfg.Policy.BranchIdleHours) {
			it.set("tow", "merged into "+strings.TrimPrefix(strings.TrimPrefix(def, "refs/remotes/"), "refs/heads/"))
		}
		items = append(items, it)
	}
	return items
}

// matchBranch treats a trailing * as "anything", including further slashes.
func matchBranch(patterns []string, name string) bool {
	for _, p := range patterns {
		if pre, ok := strings.CutSuffix(p, "*"); ok && strings.HasPrefix(name, pre) {
			return true
		}
	}
	return matchAny(patterns, name)
}

func (s *Scanner) junk(repo string) []Item {
	out, err := git(repo, "ls-files", "-z", "--others", "--exclude-standard")
	if err != nil {
		return nil
	}
	var items []Item
	for _, f := range strings.Split(out, "\x00") {
		if f == "" || !matchAny(s.cfg.JunkPatterns, filepath.Base(f)) {
			continue
		}
		p := filepath.Join(repo, f)
		i, err := os.Lstat(p)
		if err != nil || !i.Mode().IsRegular() {
			continue
		}
		it := Item{Kind: "junk", Path: p, Repo: repo, Bytes: i.Size(), Last: i.ModTime()}
		pinned, err := pinnedUpTo(filepath.Dir(p), repo)
		switch c, ok := s.claimed(p); {
		case ok:
			it.set("keep", claimReason(c))
		case err != nil:
			it.set("review", "cannot check for a "+keepFile+" file: "+err.Error())
		case pinned != "":
			it.set("keep", "a "+keepFile+" file in "+pinned+" covers it")
		case s.inUse(filepath.Dir(p)):
			it.set("keep", "a running process is using its folder")
		case s.idle(&it, s.idleHours(&it, s.cfg.Policy.JunkIdleHours)):
			it.set("tow", "untracked scratch file")
		}
		items = append(items, it)
	}
	return items
}

// pinnedUpTo returns the first folder from dir up to and including repo that holds a
// .niceday-keep file, or "". A folder that cannot be checked is an error.
func pinnedUpTo(dir, repo string) (string, error) {
	for d := dir; ; d = filepath.Dir(d) {
		if !within(d, repo) {
			return "", nil
		}
		_, err := os.Lstat(filepath.Join(d, keepFile))
		if err == nil {
			return d, nil
		}
		if !os.IsNotExist(err) {
			return "", err
		}
		if d == repo || d == filepath.Dir(d) {
			return "", nil
		}
	}
}

// ghostDoubt returns why a ghost (a registration whose folder is gone) must not be
// towed, or "" if towing it is safe. Towing a ghost moves only its registration; that
// is safe only when no folder still uses the registration:
//   - the folder the registration names must be missing, not just its .git file;
//   - the registration's gitdir file must still name that folder;
//   - git worktree prune --dry-run must agree the gitdir points to a missing location;
//   - no folder under the scan roots, the repo, or the agent homes (when scanned) may
//     have a .git file pointing to the registration (a worktree moved by hand).
func (s *Scanner) ghostDoubt(repo string, w worktree) string {
	if _, err := os.Lstat(w.Path); err == nil {
		return "its .git file is gone but the folder " + w.Path + " is still there"
	} else if !os.IsNotExist(err) {
		return "cannot check the folder: " + err.Error()
	}
	b, err := os.ReadFile(filepath.Join(w.Admin, "gitdir"))
	if err != nil {
		return "cannot read the registration: " + err.Error()
	}
	gd := strings.TrimSpace(string(b))
	if !filepath.IsAbs(gd) {
		gd = filepath.Join(w.Admin, gd)
	}
	if filepath.Clean(gd) != filepath.Join(w.Path, ".git") {
		return "the registration changed since it was read"
	}
	if ok, err := prunable(repo, w.Admin); err != nil {
		return "cannot ask git whether the registration is stale: " + err.Error()
	} else if !ok {
		return "git does not report the registration as pointing to a missing folder"
	}
	if dir, err := s.movedCopy(repo, w.Admin); err != nil {
		return "cannot search for a moved copy of the folder: " + err.Error()
	} else if dir != "" {
		return "the folder " + dir + " still uses this registration (moved without git worktree repair)"
	}
	return ""
}

// gitfileIndex maps a resolved git folder to the folders whose .git file points to it.
// byLostName holds folders whose .git file names a missing ".../worktrees/<name>"
// folder, keyed by name: a worktree moved with a relative gitdir no longer resolves to
// its registration, but git worktree repair could still reconnect it.
type gitfileIndex struct {
	byAdmin    map[string][]string
	byLostName map[string][]string
	err        error
}

// movedCopy returns a folder whose .git file points to admin, searched for under the
// scan roots, the repo and, when scanned, the agent homes; or an error if some part of
// those folders could not be searched.
func (s *Scanner) movedCopy(repo, admin string) (string, error) {
	dirs := append(append([]string{}, s.roots...), s.cfg.Roots...)
	dirs = append(dirs, repo)
	if s.cfg.ScanAgentHomes {
		dirs = append(dirs, s.cfg.AgentHomes...)
	}
	key := canon(admin)
	var resolved []string
	for _, d := range dirs {
		d, err := filepath.Abs(d)
		if err != nil {
			return "", err
		}
		resolved = append(resolved, canon(d))
	}
	for i, d := range resolved {
		// A folder inside another searched folder (the repo inside a scan root) is
		// already covered by that walk: both paths are resolved, so the outer walk
		// reaches it without following a symlink.
		covered := false
		for j, o := range resolved {
			if j != i && within(d, o) && (d != o || j < i) {
				covered = true
				break
			}
		}
		if covered {
			continue
		}
		ix := s.gitfilesUnder(d)
		if ix.err != nil {
			return "", ix.err
		}
		if found := ix.byAdmin[key]; len(found) > 0 {
			return found[0], nil
		}
		if found := ix.byLostName[filepath.Base(admin)]; len(found) > 0 {
			return found[0], nil
		}
	}
	return "", nil
}

// gitfilesUnder walks root (not following symlinks, skipping only the inside of .git
// folders) and indexes every .git file by the git folder it names.
func (s *Scanner) gitfilesUnder(root string) *gitfileIndex {
	if ix, ok := s.gitfiles[root]; ok {
		return ix
	}
	ix := &gitfileIndex{byAdmin: map[string][]string{}, byLostName: map[string][]string{}}
	if s.gitfiles == nil {
		s.gitfiles = map[string]*gitfileIndex{}
	}
	s.gitfiles[root] = ix
	if _, err := os.Lstat(root); os.IsNotExist(err) {
		return ix
	}
	fail := func(err error) {
		if ix.err == nil {
			ix.err = err
		}
	}
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			// A folder that cannot be read might hold the moved worktree.
			fail(err)
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() != ".git" {
			return nil
		}
		if d.IsDir() {
			return filepath.SkipDir
		}
		b, err := readGitfile(p)
		switch {
		case os.IsNotExist(err):
			// A dangling symlink: names no registration.
			return nil
		case err != nil:
			fail(err)
			return nil
		case b == nil:
			// A symlink to a git folder, a FIFO or a device: names no registration.
			return nil
		}
		gd, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir:")
		if !ok || strings.TrimSpace(gd) == "" {
			return nil
		}
		admin := strings.TrimSpace(gd)
		dir := filepath.Dir(p)
		if !filepath.IsAbs(admin) {
			admin = filepath.Join(dir, admin)
		}
		admin = filepath.Clean(admin)
		if _, err := os.Lstat(admin); err != nil && filepath.Base(filepath.Dir(admin)) == "worktrees" {
			n := filepath.Base(admin)
			ix.byLostName[n] = append(ix.byLostName[n], dir)
		}
		k := canon(admin)
		ix.byAdmin[k] = append(ix.byAdmin[k], dir)
		return nil
	})
	return ix
}

// maxGitfile is far larger than any real .git file ("gitdir: <path>").
const maxGitfile = 64 << 10

// readGitfile reads a .git file, following a symlink. It returns nil, nil for anything
// that is not a regular file once resolved (a git folder, a FIFO, a device), so the
// walk never blocks on a FIFO or reads /dev/zero forever.
func readGitfile(p string) ([]byte, error) {
	i, err := os.Stat(p)
	if err != nil {
		return nil, err
	}
	if !i.Mode().IsRegular() {
		return nil, nil
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxGitfile))
	if b == nil {
		b = []byte{}
	}
	return b, err
}

func (s *Scanner) checkTemp(p string) Item {
	it := Item{Kind: "temp", Path: p, Agent: tempAgent(p)}
	i, err := os.Lstat(p)
	if err != nil {
		it.set("keep", "already gone")
		return it
	}
	it.Last = i.ModTime()
	if i.Mode()&fs.ModeSymlink != 0 {
		it.set("keep", "is a symlink")
		return it
	}
	if st, ok := i.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != os.Getuid() {
		it.set("keep", "owned by another user")
		return it
	}
	if c, ok := s.claimed(p); ok {
		it.set("keep", claimReason(c))
		return it
	}
	t := walk(p)
	it.Bytes, it.Last = t.bytes, later(it.Last, t.newest)
	switch {
	case t.err != nil:
		it.set("review", "cannot read all files: "+t.err.Error())
	case t.pinned:
		it.set("keep", "has a "+keepFile+" file")
	case s.inUse(p):
		it.set("keep", "a running process is using it")
	case !s.idle(&it, s.idleHours(&it, s.cfg.Policy.TempIdleHours)):
	case t.git:
		it.set("review", "contains a git checkout")
	case t.socket:
		it.set("review", "contains a socket")
	default:
		it.set("tow", "idle agent temp files")
	}
	return it
}

// sharedRegistration sends a worktree or ghost to review when a folder in an agent home points to
// its registration from another path (a moved or copied worktree): towing the
// registration would cut that folder off from git.
func (s *Scanner) sharedRegistration(it *Item) {
	if it.Verdict != "tow" || (it.Kind != "worktree" && it.Kind != "ghost") {
		return
	}
	if p := s.otherClaimant(it.Admin, it.Path); p != "" {
		it.set("review", "the folder "+p+" also uses this worktree's git registration")
	}
}

// recheck classifies one item again, immediately before it is moved.
func (s *Scanner) recheck(it Item) Item {
	if it.Repo == "" && it.Kind != "temp" {
		it.set("keep", "changed since the scan")
		return it
	}
	// An agent may have claimed the item since the scan.
	s.claims, s.claimsErr = activeClaims(s.now)
	// A worktree may have been moved since the scan.
	s.gitfiles = nil
	switch it.Kind {
	case "temp":
		return s.checkTemp(it.Path)
	case "worktree", "ghost":
		wts, _ := listWorktrees(it.Repo)
		for _, w := range wts {
			if w.Admin == it.Admin && w.Path == it.Path {
				it = s.checkWorktree(it.Repo, w)
				s.sharedRegistration(&it)
				return it
			}
		}
	case "branch":
		for _, b := range s.branches(it.Repo) {
			if b.Path == it.Path {
				return b
			}
		}
	case "junk":
		for _, j := range s.junk(it.Repo) {
			if j.Path == it.Path {
				return j
			}
		}
	}
	it.set("keep", "changed since the scan")
	return it
}
