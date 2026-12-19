package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Coding agents keep worktrees in their own folders, often outside the code roots:
//
//	Claude Code: <repo>/.claude/worktrees/<name>, ~/.claude-worktrees/<project>/<name>,
//	             ~/.claude/worktrees/<name>
//	Cursor:      ~/.cursor/worktrees/<repo>/<name>
//	Codex:       $CODEX_HOME/worktrees (default ~/.codex/worktrees)

// agentHomeDepth is how far below an agent home worktrees are looked for.
const agentHomeDepth = 3

func codexHome() string {
	if h := os.Getenv("CODEX_HOME"); h != "" {
		return h
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".codex")
}

func defaultAgentHomes() []string {
	home, _ := os.UserHomeDir()
	if home == "" {
		return nil
	}
	return []string{
		filepath.Join(home, ".claude", "worktrees"),
		filepath.Join(home, ".claude-worktrees"),
		filepath.Join(home, ".cursor", "worktrees"),
		filepath.Join(codexHome(), "worktrees"),
	}
}

// agentFor names the agent that likely made a worktree or branch, or "" if unknown.
func agentFor(path, branch string) string {
	p := filepath.ToSlash(path) + "/"
	switch {
	case strings.Contains(p, "/.claude/worktrees/"), strings.Contains(p, "/.claude-worktrees/"):
		return "claude-code"
	case strings.Contains(p, "/.cursor/worktrees/"):
		return "cursor"
	case strings.Contains(p, "/.codex/worktrees/"):
		return "codex"
	}
	if path != "" {
		if h := filepath.Join(codexHome(), "worktrees"); within(path, h) || within(canon(path), canon(h)) {
			return "codex"
		}
	}
	switch {
	case strings.HasPrefix(branch, "claude/"), strings.HasPrefix(branch, "worktree-agent-"):
		return "claude-code"
	case strings.HasPrefix(branch, "cursor/"):
		return "cursor"
	case strings.HasPrefix(branch, "codex/"):
		return "codex"
	}
	return ""
}

// tempAgent names the agent behind a temp folder from the default temp globs.
func tempAgent(p string) string {
	for _, part := range strings.Split(filepath.ToSlash(p), "/") {
		if ok, _ := filepath.Match("claude-[0-9]*", part); ok {
			return "claude-code"
		}
		if strings.HasPrefix(part, "codex-") {
			return "codex"
		}
	}
	return ""
}

// shortAgent is the agent name for narrow output.
func shortAgent(a string) string {
	if a == "claude-code" {
		return "claude"
	}
	return a
}

// canon resolves symlinks where possible, so paths found two ways compare equal.
func canon(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}

// scanAgentHome finds linked worktrees below an agent home and classifies each one
// through its owning repo. Main checkouts and the home itself are never items.
func (s *Scanner) scanAgentHome(home string) []Item {
	var items []Item
	for _, dir := range agentWorktreeDirs(home) {
		items = append(items, s.checkAgentWorktree(dir))
	}
	return items
}

// agentWorktreeDirs lists the folders below an agent home whose .git is a file.
func agentWorktreeDirs(home string) []string {
	home, err := filepath.Abs(home)
	if err != nil {
		return nil
	}
	home = canon(home)
	if i, err := os.Stat(home); err != nil || !i.IsDir() {
		return nil
	}
	var dirs []string
	filepath.WalkDir(home, func(p string, d fs.DirEntry, err error) error {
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
		if p != home {
			if i, err := os.Lstat(filepath.Join(p, ".git")); err == nil {
				if i.Mode().IsRegular() {
					dirs = append(dirs, p)
				}
				// A .git folder is a main checkout: never an item. Either way, stop here.
				return filepath.SkipDir
			}
		}
		rel, _ := filepath.Rel(home, p)
		if rel != "." && strings.Count(rel, "/")+1 >= agentHomeDepth {
			return filepath.SkipDir
		}
		return nil
	})
	return dirs
}

// otherClaimant returns a folder in an agent home, other than path, whose .git file
// points to the registration admin (a moved or copied worktree), or "".
func (s *Scanner) otherClaimant(admin, path string) string {
	if !s.cfg.ScanAgentHomes || admin == "" {
		return ""
	}
	admin, path = canon(admin), canon(path)
	for _, h := range s.cfg.AgentHomes {
		for _, dir := range agentWorktreeDirs(h) {
			gd, err := gitdirOf(dir)
			if err == nil && canon(gd) == admin && canon(dir) != path {
				return dir
			}
		}
	}
	return ""
}

// checkAgentWorktree classifies a folder whose .git is a file. Anything that is not a
// worktree registered in an existing regular repo is sent to review.
func (s *Scanner) checkAgentWorktree(dir string) Item {
	it := Item{Kind: "worktree", Path: dir, Agent: agentFor(dir, "")}
	review := func(reason string) Item {
		t := walk(dir)
		it.Bytes, it.Last = t.bytes, t.newest
		it.set("review", reason)
		return it
	}
	admin, err := gitdirOf(dir)
	if err != nil {
		return review(err.Error())
	}
	it.Admin = admin
	if _, err := os.Stat(admin); err != nil && !os.IsNotExist(err) {
		return review("cannot read " + admin + ": " + err.Error())
	} else if err != nil {
		return review("its .git file points to " + admin + ", which is missing; the repo may have been moved or deleted")
	}
	admin = canon(admin)
	common := filepath.Dir(filepath.Dir(admin))
	if filepath.Base(filepath.Dir(admin)) != "worktrees" || filepath.Base(common) != ".git" {
		return review("not a worktree of a regular checkout (" + admin + ")")
	}
	repo := filepath.Dir(common)
	it.Repo = repo
	wts, _ := listWorktrees(repo)
	for _, w := range wts {
		if canon(w.Admin) != admin {
			continue
		}
		if canon(w.Path) != canon(dir) {
			return review("the repo registers this worktree at " + w.Path + "; this folder may be a copy")
		}
		return s.checkWorktree(repo, w)
	}
	return review("the repo at " + repo + " has no complete registration for this worktree")
}

// gitdirOf reads the git folder named by a worktree's .git file ("gitdir: <path>"),
// resolving a relative path against the worktree folder.
func gitdirOf(dir string) (string, error) {
	b, err := os.ReadFile(filepath.Join(dir, ".git"))
	if err != nil {
		return "", fmt.Errorf("cannot read its .git file: %w", err)
	}
	gd, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir:")
	if !ok || strings.TrimSpace(gd) == "" {
		return "", errors.New("its .git file does not name a git folder")
	}
	admin := strings.TrimSpace(gd)
	if !filepath.IsAbs(admin) {
		admin = filepath.Join(dir, admin)
	}
	return filepath.Clean(admin), nil
}
