package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

// Entry is one impounded item: <lot>/<id>/entry.json plus the moved files.
type Entry struct {
	ID    string    `json:"id"`
	Item  Item      `json:"item"`
	Towed time.Time `json:"towed"`
}

type Lot struct{ dir string }

func (l Lot) lock() (func(), error) {
	if err := os.MkdirAll(l.dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(l.dir, ".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("another niceday process is using the lot")
	}
	return func() { f.Close() }, nil
}

func (l Lot) Entries() ([]Entry, error) {
	ds, err := os.ReadDir(l.dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Entry
	for _, d := range ds {
		b, err := os.ReadFile(filepath.Join(l.dir, d.Name(), "entry.json"))
		if err != nil {
			continue
		}
		var e Entry
		if json.Unmarshal(b, &e) == nil && e.ID == d.Name() {
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Towed.Before(out[j].Towed) })
	return out, nil
}

// Tow moves an item into the lot. The caller holds the lock.
func (l Lot) Tow(s *Scanner, it Item) (Entry, error) {
	if !s.live {
		return Entry{}, errors.New("cannot list running processes, so nothing can be towed safely")
	}
	it = s.recheck(it)
	if s.claimsErr != nil {
		return Entry{}, fmt.Errorf("claims are unknown, so nothing can be towed safely: %w", s.claimsErr)
	}
	if it.Verdict != "tow" {
		return Entry{}, fmt.Errorf("skipped: %s", it.Reason)
	}
	var r [3]byte
	rand.Read(r[:])
	e := Entry{ID: time.Now().UTC().Format("0102-1504") + "-" + hex.EncodeToString(r[:]), Item: it, Towed: time.Now().UTC()}
	dir := filepath.Join(l.dir, e.ID)
	if err := os.Mkdir(dir, 0o700); err != nil {
		return e, err
	}
	// The record is written first, so an interrupted tow can still be released.
	b, _ := json.MarshalIndent(e, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, "entry.json"), b, 0o600); err != nil {
		return e, err
	}
	payload, admin := filepath.Join(dir, "payload"), filepath.Join(dir, "admin")
	var err error
	switch it.Kind {
	case "branch":
		// Passing the old value makes git refuse if the branch has moved.
		_, err = git(it.Repo, "update-ref", "-d", "refs/heads/"+it.Branch, it.SHA)
	case "ghost":
		err = move(it.Admin, admin)
	case "worktree":
		if err = move(it.Path, payload); err == nil {
			if err = move(it.Admin, admin); err != nil {
				err = errors.Join(err, move(payload, it.Path))
			}
		}
	default:
		err = move(it.Path, payload)
	}
	if err != nil && !exists(payload) && !exists(admin) {
		os.RemoveAll(dir)
	}
	switch {
	case err == nil:
		audit("tow", e, it.Reason)
	case exists(dir):
		// Something may have moved before the error; the entry stays releasable.
		audit("tow", e, "incomplete: "+err.Error())
	}
	return e, err
}

// Release puts an item back where it was.
func (l Lot) Release(id string) (Entry, error) {
	es, err := l.Entries()
	if err != nil {
		return Entry{}, err
	}
	for _, e := range es {
		if e.ID == id {
			err := l.release(e)
			if err == nil {
				audit("release", e, "put back; it was towed because: "+e.Item.Reason)
			}
			return e, err
		}
	}
	return Entry{}, fmt.Errorf("no item %q in the lot", id)
}

func (l Lot) release(e Entry) error {
	it, dir := e.Item, filepath.Join(l.dir, e.ID)
	payload, admin := filepath.Join(dir, "payload"), filepath.Join(dir, "admin")
	if exists(payload) && exists(it.Path) {
		return fmt.Errorf("%s exists; move it first", it.Path)
	}
	if exists(admin) && exists(it.Admin) {
		return fmt.Errorf("%s exists; another worktree uses that name", it.Admin)
	}
	// The branch may have been towed separately; HEAD needs it to exist.
	if it.Branch != "" && it.SHA != "" {
		ref := "refs/heads/" + it.Branch
		if _, err := git(it.Repo, "rev-parse", "--verify", "-q", ref); err != nil {
			if _, err := git(it.Repo, "update-ref", ref, it.SHA, ""); err != nil {
				return err
			}
		} else if it.Kind == "branch" {
			return fmt.Errorf("branch %s exists", it.Branch)
		}
	}
	for _, m := range [][2]string{{admin, it.Admin}, {payload, it.Path}} {
		if exists(m[0]) {
			if err := os.MkdirAll(filepath.Dir(m[1]), 0o755); err != nil {
				return err
			}
			if err := move(m[0], m[1]); err != nil {
				return err
			}
		}
	}
	return os.RemoveAll(dir)
}

// Crush permanently deletes one entry.
func (l Lot) Crush(e Entry) error {
	dir := filepath.Join(l.dir, e.ID)
	// Read-only folders, such as Go's module cache, block deletion.
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if d != nil && d.IsDir() {
			os.Chmod(p, 0o700)
		}
		return nil
	})
	err := os.RemoveAll(dir)
	if err == nil {
		audit("crush", e, fmt.Sprintf("held since %s", e.Towed.Format(time.RFC3339)))
	} else if !exists(filepath.Join(dir, "entry.json")) {
		// Part of the entry is gone already, so record it.
		audit("crush", e, "incomplete: "+err.Error())
	}
	return err
}

// auditRecord is one line of the local audit log, ~/.niceday/audit.jsonl.
type auditRecord struct {
	Time   time.Time `json:"time"`
	Action string    `json:"action"` // tow, release, crush, approve, deny, pause, resume
	Kind   string    `json:"kind"`
	Path   string    `json:"path"` // branch name for kind "branch"
	Repo   string    `json:"repo,omitempty"`
	ID     string    `json:"lot_id"`
	Reason string    `json:"reason"`
	// Proposal and By are set for approve, deny, pause and resume by the daemon.
	Proposal string `json:"proposal,omitempty"`
	By       string `json:"by,omitempty"`
}

func auditPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".niceday", "audit.jsonl"), nil
}

// audit appends one line to the local audit log with a single O_APPEND write, so
// concurrent writers never interleave within a line. A failure never fails the
// action; it prints a warning on stderr.
func audit(action string, e Entry, reason string) {
	if err := writeAudit(auditRecord{Time: time.Now().UTC(), Action: action, Kind: e.Item.Kind,
		Path: e.Item.Path, Repo: e.Item.Repo, ID: e.ID, Reason: reason}); err != nil {
		fmt.Fprintf(os.Stderr, "niceday: warning: could not write the audit log: %v\n", err)
	}
}

func writeAudit(r auditRecord) error {
	p, err := auditPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(append(b, '\n'))
	return errors.Join(werr, f.Close())
}

func (l Lot) Expired(days int) ([]Entry, error) {
	es, err := l.Entries()
	var out []Entry
	for _, e := range es {
		if time.Since(e.Towed) >= time.Duration(days)*24*time.Hour {
			out = append(out, e)
		}
	}
	return out, err
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

// move renames, or copies and then deletes when the lot is on another filesystem.
func move(from, to string) error {
	err := os.Rename(from, to)
	if !errors.Is(err, syscall.EXDEV) {
		return err
	}
	if out, err := exec.Command("cp", "-a", from, to).CombinedOutput(); err != nil {
		os.RemoveAll(to)
		return fmt.Errorf("copy: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return os.RemoveAll(from)
}
