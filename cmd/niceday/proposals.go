package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"
)

// A Proposal is the daemon asking a person to approve one tow. The daemon creates it
// from its own scan and keeps it in ~/.niceday/proposals.json. Only the random ID
// leaves the machine as a handle: an approval names an ID, never a path, and the
// daemon tows only the item it stored under that ID, only once, only before the
// proposal expires, and only if a fresh scan and the recheck still say tow.
type Proposal struct {
	ID      string    `json:"id"`
	Item    Item      `json:"item"` // local; the item this ID stands for
	Created time.Time `json:"created"`
	Expires time.Time `json:"expires"`
	// State: pending, towed, not-towed, denied, expired, withdrawn.
	State   string    `json:"state"`
	Decided time.Time `json:"decided,omitempty"`
	By      string    `json:"by,omitempty"`
	LotID   string    `json:"lot_id,omitempty"`
	Outcome string    `json:"outcome,omitempty"`
}

// ProposalView is what a node reports to the server and what ctl shows: enough for a
// person to decide, and an ID to answer with.
type ProposalView struct {
	ID       string    `json:"id"`
	Kind     string    `json:"kind"`
	Display  string    `json:"display"`
	Agent    string    `json:"agent,omitempty"`
	Bytes    int64     `json:"bytes"`
	LastUsed time.Time `json:"last_used"`
	Reason   string    `json:"reason"`
	Created  time.Time `json:"created"`
	Expires  time.Time `json:"expires"`
	State    string    `json:"state,omitempty"`
}

const (
	defaultProposalTTL = 24 * time.Hour
	minProposalTTL     = 10 * time.Minute
	maxProposalTTL     = 7 * 24 * time.Hour
	// Finished proposals are kept this long for ctl and the audit trail, then dropped.
	proposalHistory = 7 * 24 * time.Hour
	maxProposals    = 1000
	// maxReportedProposals bounds how many pending proposals a node sends the server.
	maxReportedProposals = 200
)

// proposalID is the only form of ID a daemon or server accepts: "p_" and 32 hex
// characters (128 random bits), so IDs cannot be guessed and cannot carry a path.
var proposalID = regexp.MustCompile(`^p_[0-9a-f]{32}$`)

func newProposalID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand does not fail on supported systems
	}
	return "p_" + hex.EncodeToString(b)
}

// itemKey identifies an item for matching a proposal to a fresh scan. It includes
// the commit, so an item that moved to another commit is a new proposal.
func itemKey(it Item) string {
	return it.Kind + "\x00" + it.Path + "\x00" + it.Repo + "\x00" + it.Admin + "\x00" + it.Branch + "\x00" + it.SHA
}

func (p Proposal) view() ProposalView {
	return ProposalView{ID: p.ID, Kind: p.Item.Kind, Display: label(p.Item), Agent: p.Item.Agent, Bytes: p.Item.Bytes,
		LastUsed: p.Item.Last, Reason: p.Item.Reason, Created: p.Created, Expires: p.Expires, State: p.State}
}

type proposalStore struct {
	path string
	list []Proposal
}

func loadProposals(path string) (*proposalStore, error) {
	ps := &proposalStore{path: path}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return ps, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &ps.list); err != nil {
		return nil, err
	}
	return ps, nil
}

func (ps *proposalStore) save() error {
	if err := os.MkdirAll(filepath.Dir(ps.path), 0o700); err != nil {
		return err
	}
	return writeAtomic(ps.path, ps.list)
}

func (ps *proposalStore) get(id string) *Proposal {
	if !proposalID.MatchString(id) {
		return nil
	}
	for i := range ps.list {
		if ps.list[i].ID == id {
			return &ps.list[i]
		}
	}
	return nil
}

// expire marks pending proposals past their time and drops old finished ones.
func (ps *proposalStore) expire(now time.Time) {
	keep := ps.list[:0]
	for _, p := range ps.list {
		if p.State == "pending" && !now.Before(p.Expires) {
			p.State, p.Decided, p.Outcome = "expired", now, "nobody decided in time"
		}
		if p.State != "pending" && now.Sub(p.Decided) > proposalHistory {
			continue
		}
		keep = append(keep, p)
	}
	ps.list = keep
}

// sync makes the pending proposals match the tow items of a fresh scan: a new
// proposal for each tow item that has none, and pending proposals whose item is no
// longer a tow candidate are withdrawn. A denied proposal suppresses a new one for
// the same item until it would have expired.
func (ps *proposalStore) sync(items []Item, now time.Time, ttl time.Duration) {
	want := map[string]Item{}
	for _, it := range items {
		if it.Verdict == "tow" {
			want[itemKey(it)] = it
		}
	}
	have := map[string]bool{}
	for i := range ps.list {
		p := &ps.list[i]
		k := itemKey(p.Item)
		switch {
		case p.State == "pending" && want[k].Verdict == "":
			p.State, p.Decided, p.Outcome = "withdrawn", now, "no longer a tow candidate"
		case p.State == "pending":
			// Keep the display fresh; the identity (the key) is unchanged.
			p.Item.Bytes, p.Item.Last, p.Item.Reason = want[k].Bytes, want[k].Last, want[k].Reason
			have[k] = true
		case p.State == "denied" && now.Before(p.Expires):
			have[k] = true
		}
	}
	var add []Item
	for k, it := range want {
		if !have[k] {
			add = append(add, it)
		}
	}
	sort.Slice(add, func(i, j int) bool { return add[i].Bytes > add[j].Bytes })
	for _, it := range add {
		if len(ps.list) >= maxProposals {
			break
		}
		ps.list = append(ps.list, Proposal{ID: newProposalID(), Item: it, Created: now, Expires: now.Add(ttl), State: "pending"})
	}
}

func (ps *proposalStore) pending() []Proposal {
	var out []Proposal
	for _, p := range ps.list {
		if p.State == "pending" {
			out = append(out, p)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Item.Bytes > out[j].Item.Bytes })
	return out
}
