package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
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
	err := claimsCommand("claims", nil, "", 0, true)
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
