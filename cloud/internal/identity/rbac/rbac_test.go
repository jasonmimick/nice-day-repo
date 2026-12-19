// SPDX-License-Identifier: Apache-2.0

package rbac

import "testing"

func TestMustFail(t *testing.T) {
	deny := []struct {
		r Role
		p Permission
	}{
		{Viewer, WritePolicy}, {Viewer, ReadAudit}, {Viewer, EnrollNode},
		{Auditor, WritePolicy}, {Auditor, WriteSinks}, {Auditor, ManageNode},
		{Admin, ManageSSO}, {Admin, ManageBilling}, {Admin, ManageOrg},
		{Enroller, ReadFleet}, {Enroller, ManageNode}, {Enroller, WritePolicy},
		{Member, ReadFleet}, {Member, ReadAudit},
		{"", ReadFleet}, {"root", ReadFleet},
	}
	for _, c := range deny {
		if Allowed(c.r, c.p) {
			t.Errorf("%s must not have %s", c.r, c.p)
		}
	}
	if CanGrant(Admin, Owner) || CanGrant(Viewer, Viewer) || CanGrant(Auditor, Viewer) {
		t.Error("CanGrant allowed an escalation")
	}
	if KeyRole(Owner) {
		t.Error("API keys must never be owners")
	}
}

func TestAllow(t *testing.T) {
	if !Allowed(Owner, ManageSSO) || !Allowed(Admin, WritePolicy) || !Allowed(Auditor, ReadAudit) || !Allowed(Enroller, EnrollNode) {
		t.Error("expected grant missing")
	}
	if !CanGrant(Admin, Admin) || !CanGrant(Owner, Owner) {
		t.Error("expected CanGrant")
	}
}

// TestTableMatchesArchitecture pins the full grid of docs/ARCHITECTURE.md
// (RBAC); a change here is a product decision.
func TestTableMatchesArchitecture(t *testing.T) {
	all := []Permission{ReadFleet, WriteFleet, WritePolicy, EnrollNode, ManageNode, ReadAudit, ReadSinks,
		WriteSinks, ManageMembers, ManageKeys, ManageSSO, ManageBilling, ManageOrg}
	want := map[Role][]Permission{
		Owner:    all,
		Admin:    {ReadFleet, WriteFleet, WritePolicy, EnrollNode, ManageNode, ReadAudit, ReadSinks, WriteSinks, ManageMembers, ManageKeys},
		Viewer:   {ReadFleet},
		Auditor:  {ReadFleet, ReadAudit, ReadSinks},
		Enroller: {EnrollNode},
		Member:   {},
	}
	for r, ps := range want {
		has := map[Permission]bool{}
		for _, p := range ps {
			has[p] = true
		}
		for _, p := range all {
			if Allowed(r, p) != has[p] {
				t.Errorf("%s/%s: got %v", r, p, Allowed(r, p))
			}
		}
	}
	for _, r := range []Role{Admin, Viewer, Auditor, Enroller} {
		if !KeyRole(r) {
			t.Errorf("%s should be a key role", r)
		}
	}
	if KeyRole(Member) || CanGrant(Enroller, Enroller) || CanGrant(Admin, "root") {
		t.Error("grant rules too loose")
	}
}
