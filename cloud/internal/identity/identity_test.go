// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"testing"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity/rbac"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tenant"
)

func TestFleetScopedKeyMustFail(t *testing.T) {
	k := Principal{Kind: KindAPIKey, Role: rbac.Admin, KeyFleet: "fleet-a"}
	if k.Can(rbac.WritePolicy, "fleet-b") {
		t.Error("fleet-scoped key acted on another fleet")
	}
	if k.Can(rbac.ManageMembers, "") {
		t.Error("fleet-scoped key used an org-wide permission")
	}
	if !k.Can(rbac.WritePolicy, "fleet-a") {
		t.Error("fleet-scoped key denied in its own fleet")
	}
}

func TestFleetBinding(t *testing.T) {
	u := Principal{Kind: KindUser, FleetRoles: map[tenant.FleetID]rbac.Role{"ci": rbac.Admin}}
	if !u.Can(rbac.WritePolicy, "ci") || u.Can(rbac.WritePolicy, "laptops") || u.Can(rbac.ReadAudit, "") {
		t.Error("fleet binding leaked outside its fleet")
	}
}
