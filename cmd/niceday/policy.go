package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Policy is the part of the configuration a fleet server may set.
type Policy struct {
	Mode              string `json:"mode"` // "observe" or "tow"
	WorktreeIdleHours int    `json:"worktree_idle_hours"`
	TempIdleHours     int    `json:"temp_idle_hours"`
	BranchIdleHours   int    `json:"branch_idle_hours"`
	JunkIdleHours     int    `json:"junk_idle_hours"`
	LotDays           int    `json:"lot_days"`
}

// Config is local to the host. The server never sends roots or patterns.
type Config struct {
	Policy         Policy   `json:"policy"`
	Roots          []string `json:"roots"`
	MaxDepth       int      `json:"max_depth"`
	TempGlobs      []string `json:"temp_globs"`
	BranchPatterns []string `json:"branch_patterns"`
	JunkPatterns   []string `json:"junk_patterns"`
	Regenerable    []string `json:"regenerable"`
	Lot            string   `json:"lot"`
	// DiskLimit is a percentage; 0 turns it off. See Lot.CrushForSpace.
	DiskLimit int `json:"disk_limit_percent"`
}

func (c *Config) setDiskLimit(flag int) error {
	if flag != 0 {
		c.DiskLimit = flag
	}
	if c.DiskLimit < 0 || c.DiskLimit > 99 {
		return fmt.Errorf("disk limit must be between 1 and 99 percent")
	}
	return nil
}

func defaultPolicy() Policy {
	return Policy{Mode: "observe", WorktreeIdleHours: 72, TempIdleHours: 24,
		BranchIdleHours: 168, JunkIdleHours: 72, LotDays: 7}
}

func defaultConfig() Config {
	home, _ := os.UserHomeDir()
	c := Config{
		Policy:   defaultPolicy(),
		MaxDepth: 4,
		BranchPatterns: []string{"agent/*", "agent-*", "claude/*", "codex/*", "cursor/*",
			"copilot/*", "fleet/*", "worktree-*"},
		JunkPatterns: []string{"*.orig", "*.rej", "*.bak", "*.tmp", "nohup.out", "scratch_*", "scratch-*"},
		Regenerable: []string{"node_modules", "target", "dist", "build", "out", ".next", ".turbo",
			".expo", ".venv", "venv", "__pycache__", ".pytest_cache", ".mypy_cache", ".ruff_cache",
			"Pods", "DerivedData", ".gradle", "coverage", ".DS_Store", "*.pyc", "*.tsbuildinfo",
			"next-env.d.ts"},
		Lot: filepath.Join(home, ".niceday", "lot"),
	}
	seen := map[string]bool{}
	for _, t := range []string{"/tmp", os.TempDir()} {
		if r, err := filepath.EvalSymlinks(t); err == nil {
			t = r
		}
		if seen[t] {
			continue
		}
		seen[t] = true
		// Claude Code uses claude-<uid>/<project>/<session>; one session is one item.
		c.TempGlobs = append(c.TempGlobs, filepath.Join(t, "claude-[0-9]*/*/*"),
			filepath.Join(t, "codex-*"), filepath.Join(t, "aider-*"))
	}
	return c
}

func loadConfig(path string) (Config, error) {
	c := defaultConfig()
	explicit := path != ""
	if !explicit {
		home, _ := os.UserHomeDir()
		path = filepath.Join(home, ".niceday", "config.json")
	}
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) && !explicit {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	err = json.Unmarshal(b, &c)
	c.Policy = c.Policy.clamp()
	return c, err
}

// clamp enforces the safety minimums, whatever the source of the policy.
func (p Policy) clamp() Policy {
	if p.Mode != "tow" {
		p.Mode = "observe"
	}
	for _, h := range []*int{&p.WorktreeIdleHours, &p.TempIdleHours, &p.BranchIdleHours, &p.JunkIdleHours} {
		*h = min(max(*h, 1), 24*3650)
	}
	p.LotDays = min(max(p.LotDays, 1), 3650)
	return p
}

func hours(h int) time.Duration { return time.Duration(h) * time.Hour }

func matchAny(patterns []string, name string) bool {
	for _, p := range patterns {
		if ok, _ := filepath.Match(p, name); ok {
			return true
		}
	}
	return false
}
