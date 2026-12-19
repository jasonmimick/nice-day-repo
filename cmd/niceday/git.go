package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// gitCmd builds a git command that runs without optional locks (so scanning does not
// touch the index) and with fsmonitor and hooks disabled (so a repo's config cannot
// start programs through them).
func gitCmd(dir string, args ...string) *exec.Cmd {
	full := append([]string{"--no-optional-locks", "-c", "core.fsmonitor=false",
		"-c", "core.hooksPath=/dev/null", "-C", dir}, args...)
	cmd := exec.Command("git", full...)
	for _, e := range os.Environ() {
		// Inherited GIT_DIR and friends would redirect us to another repo.
		if !strings.HasPrefix(e, "GIT_") {
			cmd.Env = append(cmd.Env, e)
		}
	}
	// Output is parsed (git worktree prune -v, porcelain), so it must not be
	// translated: LC_ALL=C wins over LANG and LC_*, and LANGUAGE is cleared too.
	cmd.Env = append(cmd.Env, "LC_ALL=C", "LANGUAGE=")
	return cmd
}

// git runs a git command and returns its standard output.
func git(dir string, args ...string) (string, error) {
	cmd := gitCmd(dir, args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}

// gitReport runs a git command and returns its standard output and standard error
// together, for commands (such as git worktree prune -v) that write their report to
// standard error in some git versions and could move it.
func gitReport(dir string, args ...string) (string, error) {
	cmd := gitCmd(dir, args...)
	var out strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(out.String()))
	}
	return out.String(), nil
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

// hiddenChanges counts index entries in a worktree that git is told not to check for
// changes: assume-unchanged (a lowercase tag in git ls-files -v) or skip-worktree
// ("S", or "s" with both). git status does not report edits to these files.
func hiddenChanges(dir string) (int, string, error) {
	out, err := git(dir, "ls-files", "-v", "-z")
	if err != nil {
		return 0, "", err
	}
	n, first := 0, ""
	for _, rec := range strings.Split(out, "\x00") {
		if len(rec) < 2 {
			continue
		}
		if c := rec[0]; c == 'S' || (c >= 'a' && c <= 'z') {
			if n == 0 {
				first = strings.TrimPrefix(rec[1:], " ")
			}
			n++
		}
	}
	return n, first, nil
}

// prunable reports whether git itself would prune the registration admin
// (.git/worktrees/<name>) because its gitdir file points to a missing location, as
// shown by git worktree prune --dry-run -v. Nothing is pruned.
func prunable(repo, admin string) (bool, error) {
	out, err := gitReport(repo, "worktree", "prune", "--dry-run", "-v")
	if err != nil {
		return false, err
	}
	want := "Removing worktrees/" + filepath.Base(admin) + ": gitdir file points to non-existent location"
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == want {
			return true, nil
		}
	}
	return false, nil
}
