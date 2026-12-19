package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestClaimKeepsTowableWorktree(t *testing.T) {
	f := setupRepo(t)
	p := f.worktree("a")
	f.age()
	it := f.expect("worktree", p, "tow")
	if _, err := claimPath(p, "agent-7", 0, time.Now()); err == nil {
		t.Fatal("accepted a zero ttl")
	}
	if _, err := claimPath(p, "", time.Hour, time.Now()); err == nil {
		t.Fatal("accepted a claim without an owner")
	}
	if _, err := claimPath(p, "agent-7", time.Hour, time.Now()); err != nil {
		t.Fatal(err)
	}
	if k := f.expect("worktree", p, "keep"); !strings.Contains(k.Reason, "agent-7") {
		t.Fatalf("reason does not name the agent: %s", k.Reason)
	}
	// The item was scanned as towable before the claim; the recheck must see the claim.
	lot := Lot{f.cfg.Lot}
	os.MkdirAll(lot.dir, 0o700)
	if _, err := lot.Tow(f.scanner(), it); err == nil || !exists(p) {
		t.Fatal("towed a claimed worktree")
	}
}

func TestClaimExpiryAndRenewal(t *testing.T) {
	f := setupRepo(t)
	p := f.worktree("a")
	f.age()
	// Claimed 25 hours ago for 24 hours: expired, so it is ignored.
	if _, err := claimPath(p, "agent-1", 24*time.Hour, time.Now().Add(-25*time.Hour)); err != nil {
		t.Fatal(err)
	}
	f.expect("worktree", p, "tow")
	// Claimed 23 hours ago for 24 hours: still live.
	if _, err := claimPath(p, "agent-1", 24*time.Hour, time.Now().Add(-23*time.Hour)); err != nil {
		t.Fatal(err)
	}
	f.expect("worktree", p, "keep")
	// Renewal replaces the claim; there is still one claim for the path.
	c, err := claimPath(p, "agent-2", 24*time.Hour, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	cs, _ := loadClaims()
	if len(cs) != 1 || cs[0].By != "agent-2" || !cs[0].Expires.Equal(c.Expires) || time.Until(c.Expires) < 23*time.Hour {
		t.Fatalf("renewal: %+v", cs)
	}
	if k := f.expect("worktree", p, "keep"); !strings.Contains(k.Reason, "agent-2") {
		t.Fatal(k.Reason)
	}
}

func TestDoneShortensIdleOnly(t *testing.T) {
	f := setupRepo(t)
	clean, dirty := f.worktree("clean"), f.worktree("dirty")
	write(t, dirty+"/work.go", "package x")
	f.ageBy(2 * time.Hour)
	// Two hours idle is recent under the default 72 hours.
	f.expect("worktree", clean, "keep")
	f.expect("worktree", dirty, "keep")
	if _, err := claimPath(clean, "agent-1", time.Hour, time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{clean, dirty} {
		if _, err := markDone(p, "", time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	cs, _ := loadClaims()
	if len(cs) != 2 || cs[0].By != "agent-1" || cs[0].State != "done" {
		t.Fatalf("done did not replace the claim: %+v", cs)
	}
	f.expect("worktree", clean, "tow")
	f.expect("worktree", dirty, "review") // done never skips a safety check

	// Done but used in the last hour: still kept.
	fresh := f.worktree("fresh")
	if _, err := markDone(fresh, "agent-1", time.Now()); err != nil {
		t.Fatal(err)
	}
	f.expect("worktree", fresh, "keep")
	// Claiming again after done makes it claimed again.
	if _, err := claimPath(clean, "agent-1", time.Hour, time.Now()); err != nil {
		t.Fatal(err)
	}
	f.expect("worktree", clean, "keep")
}

func TestClaimCoversChildrenAndParents(t *testing.T) {
	f := setupRepo(t)
	a, b := f.worktree("a"), f.worktree("b")
	base := filepath.Join(f.root, "tmp", "claude-501", "proj")
	write(t, base+"/s1/x", "x")
	f.age()
	// A claim on the folder above the worktrees covers both.
	if _, err := claimPath(filepath.Join(f.root, "wt"), "agent-1", time.Hour, time.Now()); err != nil {
		t.Fatal(err)
	}
	f.expect("worktree", a, "keep")
	f.expect("worktree", b, "keep")
	f.expect("temp", base+"/s1", "tow")
	// A claim on something inside an item keeps the item, since towing would move it.
	if _, err := claimPath(base+"/s1/x", "agent-2", time.Hour, time.Now()); err != nil {
		t.Fatal(err)
	}
	f.expect("temp", base+"/s1", "keep")
	// A claim on a path that does not exist yet resolves through symlinked parents.
	link := filepath.Join(f.root, "link")
	if err := os.Symlink(filepath.Join(f.root, "wt"), link); err != nil {
		t.Fatal(err)
	}
	c, err := claimPath(filepath.Join(link, "later"), "agent-3", time.Hour, time.Now())
	if err != nil || c.Path != filepath.Join(f.root, "wt", "later") {
		t.Fatalf("%+v %v", c, err)
	}
}

func TestClaimFilesAreAtomicAndLocal(t *testing.T) {
	f := setupRepo(t)
	p := f.worktree("a")
	for range 3 {
		if _, err := claimPath(p, "agent-1", time.Hour, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	var files []string
	ds, _ := os.ReadDir(filepath.Join(f.root, "home", ".niceday", "claims"))
	for _, d := range ds {
		if d.Name() != ".lock" {
			files = append(files, d.Name())
		}
	}
	if len(files) != 1 || !strings.HasSuffix(files[0], ".json") {
		t.Fatalf("want one claim file, got %v", files)
	}
}

func TestDoneIgnoredAfterNewActivity(t *testing.T) {
	f := setupRepo(t)
	p := f.worktree("a")
	f.ageBy(3 * time.Hour)
	// Marked done 2 hours ago, untouched since: the 1 hour idle time applies.
	if _, err := markDone(p, "agent-1", time.Now().Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	f.expect("worktree", p, "tow")
	// Someone went back to work 90 minutes ago, after the done: the record no longer
	// applies, and the usual idle time keeps the worktree.
	recent := time.Now().Add(-90 * time.Minute)
	write(t, p+"/README", "edited again")
	sh(t, p, "git", "add", "-A")
	sh(t, p, "git", "commit", "-qm", "more work")
	filepath.Walk(p, func(q string, _ os.FileInfo, _ error) error { return os.Chtimes(q, recent, recent) })
	admin := f.find("worktree", p).Admin
	filepath.Walk(admin, func(q string, _ os.FileInfo, _ error) error { return os.Chtimes(q, recent, recent) })
	it := f.expect("worktree", p, "keep")
	lot := Lot{f.cfg.Lot}
	os.MkdirAll(lot.dir, 0o700)
	if _, err := lot.Tow(f.scanner(), it); err == nil || !exists(p) {
		t.Fatal("towed a worktree used after its done record")
	}
}

func TestExpiredClaimsArePruned(t *testing.T) {
	f := setupRepo(t)
	a, b, c := f.worktree("a"), f.worktree("b"), f.worktree("c")
	dir := filepath.Join(f.root, "home", ".niceday", "claims")
	count := func() int {
		files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
		return len(files)
	}
	if _, err := claimPath(a, "agent-1", time.Hour, time.Now().Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := markDone(b, "agent-1", time.Now().Add(-8*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	// Writing a record prunes the expired ones, including the ones just written.
	if n := count(); n != 0 {
		t.Fatalf("%d expired records left after writing", n)
	}
	if _, err := claimPath(c, "agent-1", time.Hour, time.Now()); err != nil {
		t.Fatal(err)
	}
	// An expired record written by an older version, and a temp file from a crash.
	old := Claim{Path: a, By: "x", State: "claimed", Updated: time.Now().Add(-3 * time.Hour), Expires: time.Now().Add(-time.Hour)}
	bs, _ := json.Marshal(old)
	os.WriteFile(claimFile(dir, a), bs, 0o600)
	os.WriteFile(filepath.Join(dir, ".claim-123"), []byte("{"), 0o600)
	stdout := os.Stdout
	os.Stdout, _ = os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	err := claimsCommand("claims", nil, "", 0, true, false, false)
	os.Stdout.Close()
	os.Stdout = stdout
	if err != nil {
		t.Fatal(err)
	}
	cs, err := loadClaims()
	if err != nil || len(cs) != 1 || cs[0].Path != c || exists(filepath.Join(dir, ".claim-123")) {
		t.Fatalf("listing did not prune: %+v %v", cs, err)
	}
	// The live claim still protects its worktree.
	f.age()
	f.expect("worktree", c, "keep")
}

func TestUnreadableClaimsStopTows(t *testing.T) {
	f := setupRepo(t)
	p := f.worktree("a")
	f.age()
	it := f.expect("worktree", p, "tow")
	lot := Lot{f.cfg.Lot}
	os.MkdirAll(lot.dir, 0o700)
	dir := filepath.Join(f.root, "home", ".niceday", "claims")

	// A claim file that cannot be parsed may be the one protecting the item.
	os.MkdirAll(dir, 0o700)
	bad := filepath.Join(dir, "0123.json")
	os.WriteFile(bad, []byte("{not json"), 0o600)
	if _, err := lot.Tow(f.scanner(), it); err == nil || !strings.Contains(err.Error(), "claims are unknown") || !exists(p) {
		t.Fatalf("towed with an unreadable claim: %v", err)
	}
	// Pruning leaves the bad file visible rather than hiding the problem.
	if pruneClaims(time.Now()); !exists(bad) {
		t.Fatal("pruned an unreadable claim file")
	}

	// A claims folder that cannot be listed (here a file in its place).
	os.RemoveAll(dir)
	os.WriteFile(dir, []byte("x"), 0o600)
	if _, err := lot.Tow(f.scanner(), it); err == nil || !exists(p) {
		t.Fatal("towed with an unreadable claims folder")
	}
	// A done record is not applied either when the claims are unknown.
	s := f.scanner()
	if s.claimsErr == nil || s.idleHours(&Item{Path: p}, 72) != 72 {
		t.Fatal("claims error not recorded, or done applied")
	}
}

func TestClaimMatchesSymlinkedAndCaseFoldedPaths(t *testing.T) {
	f := setupRepo(t)
	p := f.worktree("a")
	f.age()
	s := f.scanner()
	link := filepath.Join(f.root, "link")
	if err := os.Symlink(filepath.Join(f.root, "wt"), link); err != nil {
		t.Fatal(err)
	}
	s.claims = []Claim{{Path: p, By: "agent-1", State: "claimed", Expires: time.Now().Add(time.Hour)}}
	// Git may report a worktree through a symlink; the resolved claim still covers it.
	if _, ok := s.claimed(filepath.Join(link, "a")); !ok {
		t.Fatal("claim missed through a symlinked path")
	}
	// On a case-insensitive filesystem a claim in other capitals is the same path.
	defer func(v bool) { foldCase = v }(foldCase)
	foldCase = true
	s.claims[0].Path = strings.ToUpper(p)
	if _, ok := s.claimed(p); !ok {
		t.Fatal("claim missed with case folding")
	}
	foldCase = false
	if _, ok := s.claimed(p); ok {
		t.Fatal("case folded without foldCase")
	}
}

func isHeld(err error, by string) bool {
	var h *HeldError
	return errors.As(err, &h) && h.By == by
}

func TestClaimIfFree(t *testing.T) {
	f := setupRepo(t)
	p := f.worktree("a")
	now := time.Now()
	// Free path: claimed.
	if _, err := claimPathIf(p, "a1", time.Hour, now, true); err != nil {
		t.Fatal(err)
	}
	// Same owner: renewed.
	c, err := claimPathIf(p, "a1", 2*time.Hour, now, true)
	if err != nil || time.Until(c.Expires) < 90*time.Minute {
		t.Fatalf("renewal by the owner: %v %+v", err, c)
	}
	// Another owner: refused, and the claim is unchanged.
	if _, err := claimPathIf(p, "a2", time.Hour, now, true); !isHeld(err, "a1") || !strings.Contains(err.Error(), "held by a1") {
		t.Fatalf("took over a live claim: %v", err)
	}
	if cs, _ := loadClaims(); len(cs) != 1 || cs[0].By != "a1" || !cs[0].Expires.Equal(c.Expires) {
		t.Fatalf("refused claim changed the record: %+v", cs)
	}
	// Without --if-free a claim still replaces (backward compatible).
	if _, err := claimPath(p, "a2", time.Hour, now); err != nil {
		t.Fatal(err)
	}
	// A done record is free.
	if _, err := markDone(p, "a2", now); err != nil {
		t.Fatal(err)
	}
	if _, err := claimPathIf(p, "a3", time.Hour, now, true); err != nil {
		t.Fatalf("done record blocked a claim: %v", err)
	}
	// An expired claim is free.
	if _, err := claimPath(p, "a4", time.Hour, now.Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := claimPathIf(p, "a5", time.Hour, now, true); err != nil {
		t.Fatalf("expired claim blocked a claim: %v", err)
	}
	// An unreadable record is unknown: refused, but not as held.
	dir, _ := claimsDir()
	r, _ := resolvePath(p)
	os.WriteFile(claimFile(dir, r), []byte("{garbage"), 0o600)
	var h *HeldError
	if _, err := claimPathIf(p, "a6", time.Hour, now, true); err == nil || errors.As(err, &h) {
		t.Fatalf("claimed over an unreadable record: %v", err)
	}
	if b, _ := os.ReadFile(claimFile(dir, r)); string(b) != "{garbage" {
		t.Fatalf("refusal rewrote the unreadable record: %q", b)
	}
}

// A record that parses but has no path, or names another path, was not written for
// this path: its owner is unknown, so conditional claim and done refuse it as an
// error (exit 1, not "held"), change nothing, and are never fooled into "free".
func TestConditionalClaimsRefuseForeignRecords(t *testing.T) {
	f := setupRepo(t)
	p := f.worktree("a")
	now := time.Now()
	if _, err := claimPath(p, "a1", time.Hour, now); err != nil {
		t.Fatal(err)
	}
	dir, _ := claimsDir()
	r, _ := resolvePath(p)
	file := claimFile(dir, r)
	future := now.Add(time.Hour).UTC().Format(time.RFC3339)
	for _, rec := range []string{
		`{}`,
		`{"path":"","by":"a1","state":"claimed","expires":"` + future + `"}`,
		`{"path":"/elsewhere","by":"a1","state":"claimed","expires":"` + future + `"}`,
	} {
		os.WriteFile(file, []byte(rec), 0o600)
		var h *HeldError
		if _, err := claimPathIf(p, "a2", time.Hour, now, true); err == nil || errors.As(err, &h) {
			t.Fatalf("%s: claim --if-free: %v", rec, err)
		}
		if _, err := markDoneIf(p, "a1", now, true); err == nil || errors.As(err, &h) {
			t.Fatalf("%s: done --if-owner: %v", rec, err)
		}
		if b, _ := os.ReadFile(file); string(b) != rec {
			t.Fatalf("%s: refusal rewrote the record: %q", rec, b)
		}
	}
	// The plain forms still replace it (backward compatible).
	if c, err := claimPath(p, "a2", time.Hour, now); err != nil || c.Path != r {
		t.Fatalf("plain claim: %v %+v", err, c)
	}
}

// The claims lock is never taken through a symlink or on a non-regular file.
func TestClaimsLockRefusesSymlinkAndFIFO(t *testing.T) {
	f := setupRepo(t)
	p := f.worktree("a")
	dir, _ := claimsDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(dir, ".lock")
	target := filepath.Join(t.TempDir(), "target")
	if err := os.Symlink(target, lock); err != nil {
		t.Fatal(err)
	}
	if _, err := claimPathIf(p, "a1", time.Hour, time.Now(), true); err == nil {
		t.Fatal("claimed through a symlinked lock")
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatalf("lock symlink target was created: %v", err)
	}
	os.Remove(lock)
	if err := syscall.Mkfifo(lock, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := claimPathIf(p, "a1", time.Hour, time.Now(), true); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("claimed with a FIFO as the lock")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a FIFO lock hung the claim")
	}
	if cs, err := loadClaims(); err != nil || len(cs) != 0 {
		t.Fatalf("claims written without the lock: %+v %v", cs, err)
	}
}

func TestDoneIfOwner(t *testing.T) {
	f := setupRepo(t)
	p := f.worktree("a")
	now := time.Now()
	// No claim at all: refused.
	if _, err := markDoneIf(p, "a1", now, true); !isHeld(err, "") {
		t.Fatalf("marked done without a claim: %v", err)
	}
	if _, err := markDoneIf(p, "", now, true); err == nil {
		t.Fatal("accepted --if-owner without --by")
	}
	if _, err := claimPath(p, "a1", time.Hour, now); err != nil {
		t.Fatal(err)
	}
	// Another owner: refused, claim unchanged.
	if _, err := markDoneIf(p, "a2", now, true); !isHeld(err, "a1") {
		t.Fatalf("marked another owner's claim done: %v", err)
	}
	if cs, _ := loadClaims(); len(cs) != 1 || cs[0].State != "claimed" || cs[0].By != "a1" {
		t.Fatalf("refused done changed the record: %+v", cs)
	}
	// The owner: done.
	c, err := markDoneIf(p, "a1", now, true)
	if err != nil || c.State != "done" || c.By != "a1" {
		t.Fatalf("owner's done: %v %+v", err, c)
	}
	// Already done: no live claim, refused.
	if _, err := markDoneIf(p, "a1", now, true); !isHeld(err, "") {
		t.Fatalf("done twice: %v", err)
	}
	// An expired claim by the same owner is not live.
	if _, err := claimPath(p, "a1", time.Hour, now.Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := markDoneIf(p, "a1", now, true); !isHeld(err, "") {
		t.Fatalf("marked an expired claim done: %v", err)
	}
	// Without --if-owner, done still works on anything (backward compatible).
	if _, err := markDone(p, "", now); err != nil {
		t.Fatal(err)
	}
}

// Many owners race claim --if-free on one free path: exactly one wins, and the record
// names the winner.
func TestClaimIfFreeRace(t *testing.T) {
	f := setupRepo(t)
	p := f.worktree("a")
	for round := 0; round < 5; round++ {
		markDone(p, "reset", time.Now())
		const n = 16
		var wg sync.WaitGroup
		errs := make([]error, n)
		start := make(chan struct{})
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				_, errs[i] = claimPathIf(p, fmt.Sprintf("agent-%d", i), time.Hour, time.Now(), true)
			}(i)
		}
		close(start)
		wg.Wait()
		winner := -1
		for i, err := range errs {
			switch {
			case err == nil:
				if winner >= 0 {
					t.Fatalf("round %d: agent-%d and agent-%d both won", round, winner, i)
				}
				winner = i
			default:
				var h *HeldError
				if !errors.As(err, &h) {
					t.Fatalf("round %d: agent-%d: %v", round, i, err)
				}
			}
		}
		if winner < 0 {
			t.Fatalf("round %d: nobody won", round)
		}
		for i, err := range errs {
			if err != nil && !isHeld(err, fmt.Sprintf("agent-%d", winner)) {
				t.Fatalf("round %d: agent-%d saw %v, winner agent-%d", round, i, err, winner)
			}
		}
		if cs, _ := loadClaims(); len(cs) != 1 || cs[0].By != fmt.Sprintf("agent-%d", winner) || cs[0].State != "claimed" {
			t.Fatalf("round %d: record %+v, winner agent-%d", round, cs, winner)
		}
	}
}

// The owner's done --if-owner races other owners taking the path over. Every takeover
// either comes before done (done must then refuse) or after it (and replaces the done
// record), so the final record is always a takeover's live claim. A done that
// replaced a takeover, as a read-then-write check can, would leave a done record.
func TestDoneIfOwnerNeverClobbers(t *testing.T) {
	f := setupRepo(t)
	p := f.worktree("a")
	for round := 0; round < 20; round++ {
		if _, err := claimPath(p, "owner", time.Hour, time.Now()); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		start := make(chan struct{})
		var doneErr error
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, doneErr = markDoneIf(p, "owner", time.Now(), true)
		}()
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				claimPath(p, fmt.Sprintf("other-%d", i), time.Hour, time.Now())
			}(i)
		}
		close(start)
		wg.Wait()
		cs, _ := loadClaims()
		if len(cs) != 1 || cs[0].State != "claimed" || !strings.HasPrefix(cs[0].By, "other-") {
			t.Fatalf("round %d: done clobbered a takeover: %+v (done: %v)", round, cs, doneErr)
		}
		var h *HeldError
		if doneErr != nil && !errors.As(doneErr, &h) {
			t.Fatalf("round %d: %v", round, doneErr)
		}
	}
}

// TestClaimCLIExitCodes runs main in a child process: a refused conditional claim or
// done exits 3 with "held by" on stderr, other errors exit 1.
func TestClaimCLIExitCodes(t *testing.T) {
	if args := os.Getenv("NICEDAY_TEST_MAIN_ARGS"); args != "" {
		os.Args = append([]string{"niceday"}, strings.Split(args, "\x1f")...)
		main()
		os.Exit(0)
	}
	f := setupRepo(t)
	p := f.worktree("a")
	run := func(args ...string) (int, string) {
		t.Helper()
		cmd := exec.Command(os.Args[0], "-test.run=^TestClaimCLIExitCodes$")
		cmd.Env = append(os.Environ(), "NICEDAY_TEST_MAIN_ARGS="+strings.Join(args, "\x1f"))
		var stderr strings.Builder
		cmd.Stderr = &stderr
		err := cmd.Run()
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode(), stderr.String()
		}
		if err != nil {
			t.Fatal(err)
		}
		return 0, stderr.String()
	}
	for _, c := range []struct {
		args []string
		code int
		msg  string
	}{
		{[]string{"claim", p, "--by", "a1", "--if-free"}, 0, ""},
		{[]string{"claim", p, "--by", "a1", "--if-free", "--ttl", "2h"}, 0, ""},
		{[]string{"claim", p, "--by", "a2", "--if-free"}, 3, "held by a1"},
		{[]string{"done", p, "--by", "a2", "--if-owner"}, 3, "held by a1"},
		{[]string{"done", p, "--if-owner"}, 1, "--by is required"},
		{[]string{"claim", p, "--by", "a2", "--if-free", "--ttl", "0s"}, 1, "positive"},
		{[]string{"done", p, "--by", "a1", "--if-owner"}, 0, ""},
		{[]string{"done", p, "--by", "a1", "--if-owner"}, 3, "no live claim by a1"},
		{[]string{"claim", p, "--by", "a2", "--if-free"}, 0, ""},
		{[]string{"claim", p, "--by", "a3"}, 0, ""}, // plain claim still replaces
	} {
		code, stderr := run(c.args...)
		if code != c.code || !strings.Contains(stderr, c.msg) {
			t.Fatalf("%v: exit %d, stderr %q; want exit %d with %q", c.args, code, stderr, c.code, c.msg)
		}
	}
	if cs, _ := loadClaims(); len(cs) != 1 || cs[0].By != "a3" {
		t.Fatalf("claims: %+v", cs)
	}
}
