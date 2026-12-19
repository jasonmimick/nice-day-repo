package main

import (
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
	files, _ := os.ReadDir(filepath.Join(f.root, "home", ".niceday", "claims"))
	if len(files) != 1 || !strings.HasSuffix(files[0].Name(), ".json") {
		t.Fatalf("want one claim file, got %v", files)
	}
}
