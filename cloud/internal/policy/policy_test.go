// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"encoding/json"
	"reflect"
	"sort"
	"testing"
)

// The OSS node decodes exactly these keys. Adding a key here is a protocol change
// and must never carry paths or patterns (invariant I1).
var ossKeys = []string{"branch_idle_hours", "junk_idle_hours", "lot_days", "mode", "temp_idle_hours", "worktree_idle_hours"}

func keys(v any) []string {
	b, _ := json.Marshal(v)
	var m map[string]any
	json.Unmarshal(b, &m)
	var k []string
	for x := range m {
		k = append(k, x)
	}
	sort.Strings(k)
	return k
}

func TestPolicyWireFields(t *testing.T) {
	if got := keys(Default()); !reflect.DeepEqual(got, ossKeys) {
		t.Fatalf("Policy JSON keys = %v, want exactly %v", got, ossKeys)
	}
	if got := keys(Override{}); !reflect.DeepEqual(got, ossKeys) {
		t.Fatalf("Override JSON keys = %v, want exactly %v", got, ossKeys)
	}
}

func TestClampMatchesOSS(t *testing.T) {
	p := Policy{Mode: "TOW", WorktreeIdleHours: 0, TempIdleHours: -5, BranchIdleHours: 1 << 30, JunkIdleHours: 3, LotDays: 0}.Clamp()
	want := Policy{Mode: Observe, WorktreeIdleHours: 1, TempIdleHours: 1, BranchIdleHours: MaxHours, JunkIdleHours: 3, LotDays: 1}
	if p != want {
		t.Fatalf("got %+v, want %+v", p, want)
	}
}

func TestEffective(t *testing.T) {
	tow, h := Tow, 5
	p := Effective(Default(), Override{Mode: &tow, TempIdleHours: &h}, false)
	if p.Mode != Tow || p.TempIdleHours != 5 || p.WorktreeIdleHours != 72 {
		t.Fatalf("override not applied: %+v", p)
	}
	// Kill switch must win over a fleet override that says tow.
	if p := Effective(Default(), Override{Mode: &tow}, true); p.Mode != Observe {
		t.Fatalf("force_observe did not force observe: %+v", p)
	}
}
