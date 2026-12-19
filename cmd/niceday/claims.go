package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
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

// lockClaims serialises writers and pruning, so pruning can never remove a claim that
// was renewed between reading it and deleting it. Readers do not lock: they see a file
// either before or after a rename, and a pruned file was already expired.
func lockClaims(dir string) (func(), error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	// O_NOFOLLOW: a symlink planted at .lock must not make niceday create or lock a
	// file elsewhere. O_NONBLOCK: a FIFO there must not hang the open; it is then
	// refused as not a regular file.
	name := filepath.Join(dir, ".lock")
	f, err := os.OpenFile(name, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, fmt.Errorf("cannot open the claims lock: %w", err)
	}
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		f.Close()
		return nil, fmt.Errorf("cannot use the claims lock %s: not a regular file", name)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}

// HeldError is returned by a conditional claim or done (--if-free, --if-owner) when
// the path's live claim belongs to someone else, or, for done, when the caller holds
// no live claim on it. Nothing was written. The CLI exits with status 3 for it.
type HeldError struct {
	Path string
	By   string // owner of the live claim; empty if there is none
	Want string // the caller
}

func (e *HeldError) Error() string {
	if e.By == "" {
		return fmt.Sprintf("%s: no live claim by %s", e.Path, e.Want)
	}
	return fmt.Sprintf("%s: held by %s", e.Path, e.By)
}

// heldExit is the CLI exit status for a HeldError.
const heldExit = 3

// liveOwner returns the owner of old if it is a live claim (not done, not expired).
func liveOwner(old *Claim, now time.Time) (string, bool) {
	if old == nil || old.status(now) != "claimed" {
		return "", false
	}
	return old.By, true
}

// updateClaim writes the claim that build returns for path, under the claims lock.
// build sees the current record on path (nil if there is none) and the error from
// reading it (nil, or an error other than "does not exist"), so a check and the write
// that depends on it cannot be split by another writer. The file is replaced
// atomically: a reader sees the old or new claim, never half of one. Expired records
// are then pruned.
func updateClaim(path string, build func(old *Claim, readErr error) (Claim, error)) (Claim, error) {
	dir, err := claimsDir()
	if err != nil {
		return Claim{}, err
	}
	unlock, err := lockClaims(dir)
	if err != nil {
		return Claim{}, err
	}
	defer unlock()
	defer pruneLocked(dir, time.Now())
	file := claimFile(dir, path)
	var old *Claim
	cur, readErr := readClaim(file)
	switch {
	case readErr == nil && cur.Path != path:
		// A record without its path, or for another path, is not one this
		// function wrote for path: its owner is unknown.
		readErr = fmt.Errorf("%s records path %q", file, cur.Path)
	case readErr == nil:
		old = &cur
	case os.IsNotExist(readErr):
		readErr = nil
	}
	c, err := build(old, readErr)
	if err != nil {
		return Claim{}, err
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	tmp, err := os.CreateTemp(dir, ".claim-*")
	if err != nil {
		return Claim{}, err
	}
	_, err = tmp.Write(b)
	err = errors.Join(err, tmp.Sync(), tmp.Close())
	if err == nil {
		err = os.Rename(tmp.Name(), file)
	}
	if err != nil {
		os.Remove(tmp.Name())
		return Claim{}, err
	}
	return c, nil
}

// claimPath records that by is using path until now+ttl. Claiming again renews, and
// replaces a claim by anyone else.
func claimPath(path, by string, ttl time.Duration, now time.Time) (Claim, error) {
	return claimPathIf(path, by, ttl, now, false)
}

// claimPathIf is claimPath; with ifFree it claims only if path has no live claim by
// another owner (an expired claim, a done record or a claim by the same owner are
// fine), and otherwise returns a *HeldError. The check and the write happen under
// the claims lock, so a claim made in between can never be overwritten.
func claimPathIf(path, by string, ttl time.Duration, now time.Time, ifFree bool) (Claim, error) {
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
	return updateClaim(p, func(old *Claim, readErr error) (Claim, error) {
		if ifFree {
			if readErr != nil {
				return Claim{}, fmt.Errorf("cannot read the claim on %s: %w", p, readErr)
			}
			if owner, live := liveOwner(old, now); live && owner != by {
				return Claim{}, &HeldError{Path: p, By: owner, Want: by}
			}
		}
		return Claim{Path: p, By: by, State: "claimed", Updated: now.UTC(), Expires: now.Add(ttl).UTC()}, nil
	})
}

// markDone records that the owner of path has finished with it. It works with or
// without an earlier claim; by may be empty, and then the claim's owner is kept.
func markDone(path, by string, now time.Time) (Claim, error) {
	return markDoneIf(path, by, now, false)
}

// markDoneIf is markDone; with ifOwner it marks path done only if by holds the live
// claim on it, and otherwise returns a *HeldError. The check and the write happen
// under the claims lock, so a claim by another owner is never replaced.
func markDoneIf(path, by string, now time.Time, ifOwner bool) (Claim, error) {
	by = strings.TrimSpace(by)
	if ifOwner && by == "" {
		return Claim{}, errors.New("--by is required with --if-owner")
	}
	p, err := resolvePath(path)
	if err != nil {
		return Claim{}, err
	}
	return updateClaim(p, func(old *Claim, readErr error) (Claim, error) {
		c := Claim{Path: p, By: by}
		if ifOwner {
			if readErr != nil {
				return Claim{}, fmt.Errorf("cannot read the claim on %s: %w", p, readErr)
			}
			if owner, live := liveOwner(old, now); !live || owner != by {
				return Claim{}, &HeldError{Path: p, By: owner, Want: by}
			}
		}
		if c.By == "" && old != nil {
			c.By = old.By
		}
		c.State, c.Updated, c.Expires = "done", now.UTC(), now.Add(doneHold).UTC()
		return c, nil
	})
}

// loadClaims reads every claim, including expired ones. A missing folder means none.
// Any other error means the claims are unknown, and the caller must not tow: an
// unreadable claim may be the one that protects an item.
func loadClaims() ([]Claim, error) {
	dir, err := claimsDir()
	if err != nil {
		return nil, fmt.Errorf("cannot find the claims folder: %w", err)
	}
	ds, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cannot read claims: %w", err)
	}
	var out []Claim
	for _, d := range ds {
		if !strings.HasSuffix(d.Name(), ".json") {
			continue
		}
		c, err := readClaim(filepath.Join(dir, d.Name()))
		if os.IsNotExist(err) {
			continue // pruned while listing; it had expired
		}
		if err == nil && c.Path == "" {
			err = errors.New("no path")
		}
		if err != nil {
			return nil, fmt.Errorf("cannot read claim %s: %w", filepath.Join(dir, d.Name()), err)
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// activeClaims returns the claims that have not expired. On error the claims are
// unknown; the scanner then tows nothing.
func activeClaims(now time.Time) ([]Claim, error) {
	all, err := loadClaims()
	if err != nil {
		return nil, err
	}
	var out []Claim
	for _, c := range all {
		if c.status(now) != "expired" {
			out = append(out, c)
		}
	}
	return out, nil
}

// pruneLocked removes expired records and temp files left by an interrupted write.
// The caller holds the claims lock, so no writer is active.
func pruneLocked(dir string, now time.Time) {
	ds, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, d := range ds {
		p := filepath.Join(dir, d.Name())
		switch {
		case strings.HasPrefix(d.Name(), ".claim-"):
			os.Remove(p)
		case strings.HasSuffix(d.Name(), ".json"):
			// Unreadable files are left alone: they must stay visible as errors.
			if c, err := readClaim(p); err == nil && c.Path != "" && c.status(now) == "expired" {
				os.Remove(p)
			}
		}
	}
}

// pruneClaims removes expired claim and done records.
func pruneClaims(now time.Time) error {
	dir, err := claimsDir()
	if err != nil {
		return err
	}
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return nil
	}
	unlock, err := lockClaims(dir)
	if err != nil {
		return err
	}
	defer unlock()
	pruneLocked(dir, now)
	return nil
}

// foldCase makes claim matching ignore case, as the default macOS filesystem does,
// so a claim spelled with other capitals still protects the item.
var foldCase = runtime.GOOS == "darwin"

// claimCovers reports whether child is parent or inside it, for protecting matches.
func claimCovers(child, parent string) bool {
	if foldCase {
		child, parent = strings.ToLower(child), strings.ToLower(parent)
	}
	return within(child, parent)
}

// claimed reports a live claim that covers path: on path or a folder above it, or
// on something inside it (towing the folder would move the claimed part too).
func (s *Scanner) claimed(path string) (Claim, bool) {
	for _, p := range claimForms(path) {
		for _, c := range s.claims {
			if c.State == "claimed" && (claimCovers(p, c.Path) || claimCovers(c.Path, p)) {
				return c, true
			}
		}
	}
	return Claim{}, false
}

// claimForms is path as given and resolved; claims are stored resolved, while git
// may report a worktree through a symlink.
func claimForms(path string) []string {
	if r, err := resolvePath(path); err == nil && r != path {
		return []string{path, r}
	}
	return []string{path}
}

// done reports whether the owner marked path, or a folder above it, as finished
// after the item was last used. Use after the done time means someone went back to
// work, so the record no longer applies.
func (s *Scanner) done(path string, last time.Time) bool {
	r, err := resolvePath(path)
	if err != nil {
		return false
	}
	for _, c := range s.claims {
		if c.State == "done" && within(r, c.Path) && !last.After(c.Updated) {
			return true
		}
	}
	return false
}

// idleHours is the idle time for an item: h, or 1 hour if its owner marked it done
// and it has not been used since. It only ever lowers the idle time.
func (s *Scanner) idleHours(it *Item, h int) int {
	if s.claimsErr == nil && s.done(it.Path, it.Last) {
		return min(h, doneIdleHours)
	}
	return h
}

func claimReason(c Claim) string {
	return fmt.Sprintf("claimed by %s until %s", c.By, c.Expires.Local().Format("2006-01-02 15:04"))
}

// claimsCommand runs claim, done and claims. ifFree (claim) and ifOwner (done) make
// the write conditional; a refusal is a *HeldError, which main turns into exit 3.
func claimsCommand(cmd string, pos []string, by string, ttl time.Duration, asJSON, ifFree, ifOwner bool) error {
	now := time.Now()
	switch cmd {
	case "claim", "done":
		if len(pos) != 1 {
			return fmt.Errorf("usage: niceday %s <path> --by <agent>", cmd)
		}
		var c Claim
		var err error
		if cmd == "claim" {
			c, err = claimPathIf(pos[0], by, ttl, now, ifFree)
		} else {
			c, err = markDoneIf(pos[0], by, now, ifOwner)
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
	if err := pruneClaims(now); err != nil {
		return err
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
