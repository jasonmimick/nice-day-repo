// SPDX-License-Identifier: Apache-2.0

// Package policy is the fleet policy: the OSS niceday Policy, an org default, a
// per-fleet override, and the clamp the OSS applies.
//
// Frozen contract. Owner: builder A.
//
// Invariant I1: Policy has exactly the six fields of the OSS Policy
// (cmd/niceday/policy.go). There must never be a field for roots, globs, branch
// patterns, junk patterns, regenerable lists or agent homes: the server must not
// be able to send paths or patterns to a node. TestPolicyWireFields enforces it.
package policy

// Modes.
const (
	Observe = "observe"
	Tow     = "tow"
)

// Limits, identical to the OSS clamp().
const (
	MinHours   = 1
	MaxHours   = 24 * 3650
	MinLotDays = 1
	MaxLotDays = 3650
)

// Policy is what GET /v1/policy returns to a node. JSON names match the OSS.
type Policy struct {
	Mode              string `json:"mode"`
	WorktreeIdleHours int    `json:"worktree_idle_hours"`
	TempIdleHours     int    `json:"temp_idle_hours"`
	BranchIdleHours   int    `json:"branch_idle_hours"`
	JunkIdleHours     int    `json:"junk_idle_hours"`
	LotDays           int    `json:"lot_days"`
}

// Override is a fleet's partial policy. A nil field inherits the org default.
type Override struct {
	Mode              *string `json:"mode"`
	WorktreeIdleHours *int    `json:"worktree_idle_hours"`
	TempIdleHours     *int    `json:"temp_idle_hours"`
	BranchIdleHours   *int    `json:"branch_idle_hours"`
	JunkIdleHours     *int    `json:"junk_idle_hours"`
	LotDays           *int    `json:"lot_days"`
}

// Default is the OSS defaultPolicy(); a new org starts here.
func Default() Policy {
	return Policy{Mode: Observe, WorktreeIdleHours: 72, TempIdleHours: 24,
		BranchIdleHours: 168, JunkIdleHours: 72, LotDays: 7}
}

// Clamp applies the same bounds as the OSS. Any mode other than "tow" is observe.
func (p Policy) Clamp() Policy {
	if p.Mode != Tow {
		p.Mode = Observe
	}
	for _, h := range []*int{&p.WorktreeIdleHours, &p.TempIdleHours, &p.BranchIdleHours, &p.JunkIdleHours} {
		*h = min(max(*h, MinHours), MaxHours)
	}
	p.LotDays = min(max(p.LotDays, MinLotDays), MaxLotDays)
	return p
}

// Effective merges the org default with a fleet override and clamps the result.
// forceObserve is the org kill switch: it can only lower the mode, never raise it.
func Effective(orgDefault Policy, o Override, forceObserve bool) Policy {
	p := orgDefault
	set := func(dst *int, src *int) {
		if src != nil {
			*dst = *src
		}
	}
	if o.Mode != nil {
		p.Mode = *o.Mode
	}
	set(&p.WorktreeIdleHours, o.WorktreeIdleHours)
	set(&p.TempIdleHours, o.TempIdleHours)
	set(&p.BranchIdleHours, o.BranchIdleHours)
	set(&p.JunkIdleHours, o.JunkIdleHours)
	set(&p.LotDays, o.LotDays)
	if forceObserve {
		p.Mode = Observe
	}
	return p.Clamp()
}
