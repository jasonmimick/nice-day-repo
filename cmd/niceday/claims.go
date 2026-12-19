package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// A Claim records that an agent is using a path, or has finished with it. Claims are
// small JSON files in ~/.niceday/claims, one per path, so reading and writing one
// needs no scan and fits in a hook's short time limit.
type Claim struct {
	Path    string    `json:"path"`
	By      string    `json:"by"`
	State   string    `json:"state"` // claimed, done
	Updated time.Time `json:"updated"`
	Expires time.Time `json:"expires"`
}

const (
	defaultClaimTTL = 24 * time.Hour
	maxClaimTTL     = 30 * 24 * time.Hour
	// A done record only lowers the idle time, so it can simply lapse after a while.
	doneHold = 7 * 24 * time.Hour
	// doneIdleHours is the idle time for items whose owner marked them done.
	doneIdleHours = 1
)

func (c Claim) status(now time.Time) string {
	if !now.Before(c.Expires) {
		return "expired"
	}
	return c.State
}

func claimsDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".niceday", "claims"), nil
}

// resolvePath makes p absolute and resolves symlinks in the longest part that exists,
// so a claim matches the paths the scanner reports (macOS /tmp is a symlink).
func resolvePath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	var rest []string
	for cur := abs; ; cur = filepath.Dir(cur) {
		if r, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(append([]string{r}, rest...)...), nil
		}
		if cur == filepath.Dir(cur) {
			return abs, nil
		}
		rest = append([]string{filepath.Base(cur)}, rest...)
	}
}

func claimFile(dir, path string) string {
	h := sha256.Sum256([]byte(path))
	return filepath.Join(dir, hex.EncodeToString(h[:16])+".json")
}

func readClaim(file string) (Claim, error) {
	var c Claim
	b, err := os.ReadFile(file)
	if err != nil {
		return c, err
	}
	return c, json.Unmarshal(b, &c)
}

// writeClaim replaces the claim file atomically: a reader sees the old or new claim,
// never half of one.
func writeClaim(c Claim) error {
	dir, err := claimsDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	tmp, err := os.CreateTemp(dir, ".claim-*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(b)
	err = errors.Join(err, tmp.Sync(), tmp.Close())
	if err == nil {
		err = os.Rename(tmp.Name(), claimFile(dir, c.Path))
	}
	if err != nil {
		os.Remove(tmp.Name())
	}
	return err
}

// claimPath records that by is using path until now+ttl. Claiming again renews.
func claimPath(path, by string, ttl time.Duration, now time.Time) (Claim, error) {
	by = strings.TrimSpace(by)
	switch {
	case by == "":
		return Claim{}, errors.New("--by is required: name the agent or session that uses the path")
	case ttl <= 0:
		return Claim{}, errors.New("--ttl must be positive")
	case ttl > maxClaimTTL:
		return Claim{}, fmt.Errorf("--ttl must be at most %v; use a %s file to keep something for good", maxClaimTTL, keepFile)
	}
	p, err := resolvePath(path)
	if err != nil {
		return Claim{}, err
	}
	c := Claim{Path: p, By: by, State: "claimed", Updated: now.UTC(), Expires: now.Add(ttl).UTC()}
	return c, writeClaim(c)
}

// markDone records that the owner of path has finished with it. It works with or
// without an earlier claim; by may be empty, and then the claim's owner is kept.
func markDone(path, by string, now time.Time) (Claim, error) {
	p, err := resolvePath(path)
	if err != nil {
		return Claim{}, err
	}
	c := Claim{Path: p, By: strings.TrimSpace(by)}
	if dir, err := claimsDir(); err == nil && c.By == "" {
		if old, err := readClaim(claimFile(dir, p)); err == nil {
			c.By = old.By
		}
	}
	c.State, c.Updated, c.Expires = "done", now.UTC(), now.Add(doneHold).UTC()
	return c, writeClaim(c)
}

// loadClaims reads every claim, including expired ones. A missing folder means none.
func loadClaims() ([]Claim, error) {
	dir, err := claimsDir()
	if err != nil {
		return nil, err
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil, err
	}
	var out []Claim
	for _, f := range files {
		// A file that cannot be read is skipped: claims only ever protect more.
		if c, err := readClaim(f); err == nil && c.Path != "" {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// activeClaims returns the claims that have not expired.
func activeClaims(now time.Time) []Claim {
	all, _ := loadClaims()
	var out []Claim
	for _, c := range all {
		if c.status(now) != "expired" {
			out = append(out, c)
		}
	}
	return out
}

// claimed reports a live claim that covers path: on path or a folder above it, or
// on something inside it (towing the folder would move the claimed part too).
func (s *Scanner) claimed(path string) (Claim, bool) {
	for _, c := range s.claims {
		if c.State == "claimed" && (within(path, c.Path) || within(c.Path, path)) {
			return c, true
		}
	}
	return Claim{}, false
}

// done reports whether the owner marked path, or a folder above it, as finished.
func (s *Scanner) done(path string) bool {
	for _, c := range s.claims {
		if c.State == "done" && within(path, c.Path) {
			return true
		}
	}
	return false
}

// idleHours is the idle time for path: h, or 1 hour if its owner marked it done.
func (s *Scanner) idleHours(path string, h int) int {
	if s.done(path) {
		return min(h, doneIdleHours)
	}
	return h
}

func claimReason(c Claim) string {
	return fmt.Sprintf("claimed by %s until %s", c.By, c.Expires.Local().Format("2006-01-02 15:04"))
}

func claimsCommand(cmd string, pos []string, by string, ttl time.Duration, asJSON bool) error {
	now := time.Now()
	switch cmd {
	case "claim", "done":
		if len(pos) != 1 {
			return fmt.Errorf("usage: niceday %s <path> --by <agent>", cmd)
		}
		var c Claim
		var err error
		if cmd == "claim" {
			c, err = claimPath(pos[0], by, ttl, now)
		} else {
			c, err = markDone(pos[0], by, now)
		}
		if err != nil {
			return err
		}
		if asJSON {
			return json.NewEncoder(os.Stdout).Encode(c)
		}
		if cmd == "claim" {
			fmt.Printf("claimed %s by %s until %s\n", c.Path, c.By, c.Expires.Local().Format("2006-01-02 15:04"))
		} else {
			fmt.Printf("done %s; it can be towed after 1 hour idle if it is clean\n", c.Path)
		}
		return nil
	}
	cs, err := loadClaims()
	if err != nil {
		return err
	}
	if asJSON {
		if cs == nil {
			cs = []Claim{}
		}
		e := json.NewEncoder(os.Stdout)
		e.SetIndent("", "  ")
		return e.Encode(cs)
	}
	for _, c := range cs {
		fmt.Printf("%-8s %-20s until %s  %s\n", c.status(now), c.By, c.Expires.Local().Format("2006-01-02 15:04"), c.Path)
	}
	fmt.Printf("%d claims.\n", len(cs))
	return nil
}
