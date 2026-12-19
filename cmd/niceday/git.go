package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// git runs without optional locks (so scanning does not touch the index) and with
// fsmonitor and hooks disabled (so a repo's config cannot start programs through them).
func git(dir string, args ...string) (string, error) {
	full := append([]string{"--no-optional-locks", "-c", "core.fsmonitor=false",
		"-c", "core.hooksPath=/dev/null", "-C", dir}, args...)
	cmd := exec.Command("git", full...)
	for _, e := range os.Environ() {
		// Inherited GIT_DIR and friends would redirect us to another repo.
		if !strings.HasPrefix(e, "GIT_") {
			cmd.Env = append(cmd.Env, e)
		}
	}
	cmd.Env = append(cmd.Env, "LC_ALL=C")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}

type worktree struct {
	Path, Head, Branch string
	Admin              string // .git/worktrees/<name>
	Locked             bool
}

// listWorktrees returns linked worktrees only, never the main checkout.
func listWorktrees(repo string) ([]worktree, error) {
	admins, err := filepath.Glob(filepath.Join(escapeGlob(repo), ".git", "worktrees", "*"))
	if err != nil {
		return nil, err
	}
	var out []worktree
	for _, a := range admins {
		w := worktree{Admin: a}
		b, err := os.ReadFile(filepath.Join(a, "gitdir"))
		if err != nil {
			continue
		}
		p := strings.TrimSpace(string(b))
		if !filepath.IsAbs(p) {
			p = filepath.Join(a, p)
		}
		w.Path = filepath.Dir(filepath.Clean(p))
		h, err := os.ReadFile(filepath.Join(a, "HEAD"))
		if err != nil {
			continue
		}
		head := strings.TrimSpace(string(h))
		if ref, ok := strings.CutPrefix(head, "ref: "); ok {
			w.Branch = strings.TrimPrefix(ref, "refs/heads/")
			sha, _ := git(repo, "rev-parse", "--verify", "-q", ref)
			w.Head = strings.TrimSpace(sha)
		} else {
			w.Head = head
		}
		_, err = os.Stat(filepath.Join(a, "locked"))
		w.Locked = err == nil
		out = append(out, w)
	}
	return out, nil
}

func escapeGlob(p string) string {
	return strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`).Replace(p)
}

func defaultBranch(repo string) string {
	if s, err := git(repo, "symbolic-ref", "-q", "refs/remotes/origin/HEAD"); err == nil {
		ref := strings.TrimSpace(s)
		if _, err := git(repo, "rev-parse", "--verify", "-q", ref); err == nil {
			return ref
		}
	}
	for _, r := range []string{"refs/remotes/origin/main", "refs/remotes/origin/master", "refs/heads/main", "refs/heads/master"} {
		if _, err := git(repo, "rev-parse", "--verify", "-q", r); err == nil {
			return r
		}
	}
	return ""
}

// onSomeBranch reports whether a commit is reachable from any branch or remote branch.
func onSomeBranch(repo, sha string) bool {
	if sha == "" {
		return false
	}
	s, err := git(repo, "for-each-ref", "--count=1", "--contains", sha, "refs/heads", "refs/remotes")
	return err == nil && strings.TrimSpace(s) != ""
}
