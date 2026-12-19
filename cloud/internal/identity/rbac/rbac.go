// SPDX-License-Identifier: Apache-2.0

// Package rbac is the single role -> permission table (docs/ARCHITECTURE.md,
// RBAC). Frozen contract. Owner: builder D. A change here is a product decision:
// update the table in ARCHITECTURE.md in the same PR.
package rbac

// Role is an org role, or an API-key-only role (Enroller).
type Role string

const (
	Owner    Role = "owner"
	Admin    Role = "admin"
	Viewer   Role = "viewer"
	Auditor  Role = "auditor"
	Member   Role = "member"   // no org-wide permissions; access comes from fleet bindings
	Enroller Role = "enroller" // API keys only, fleet-scoped
)

// Permission is one action class.
type Permission string

const (
	ReadFleet     Permission = "fleet.read"   // fleets, nodes, reports, metrics, review items
	WriteFleet    Permission = "fleet.write"  // create, edit, delete fleets
	WritePolicy   Permission = "policy.write" // org default and fleet override, kill switch
	EnrollNode    Permission = "node.enroll"  // create nodes and tokens
	ManageNode    Permission = "node.manage"  // rotate, revoke, delete nodes
	ReadAudit     Permission = "audit.read"   // audit log, verify
	ReadSinks     Permission = "sinks.read"
	WriteSinks    Permission = "sinks.write"
	ManageMembers Permission = "members.write"
	ManageKeys    Permission = "keys.write"
	ManageSSO     Permission = "sso.write" // SSO, domains, SCIM tokens, sso_enforced
	ManageBilling Permission = "billing.write"
	ManageOrg     Permission = "org.admin" // delete org, transfer ownership, retention
)

var table = map[Role]map[Permission]bool{
	Owner: set(ReadFleet, WriteFleet, WritePolicy, EnrollNode, ManageNode, ReadAudit,
		ReadSinks, WriteSinks, ManageMembers, ManageKeys, ManageSSO, ManageBilling, ManageOrg),
	Admin: set(ReadFleet, WriteFleet, WritePolicy, EnrollNode, ManageNode, ReadAudit,
		ReadSinks, WriteSinks, ManageMembers, ManageKeys),
	Viewer:   set(ReadFleet),
	Auditor:  set(ReadFleet, ReadAudit, ReadSinks),
	Enroller: set(EnrollNode),
	Member:   set(),
}

func set(ps ...Permission) map[Permission]bool {
	m := make(map[Permission]bool, len(ps))
	for _, p := range ps {
		m[p] = true
	}
	return m
}

// Allowed reports whether role grants perm. Unknown roles grant nothing.
func Allowed(r Role, p Permission) bool { return table[r][p] }

// rank orders roles for "may not grant above your own role" checks.
var rank = map[Role]int{Enroller: 1, Member: 1, Viewer: 2, Auditor: 2, Admin: 3, Owner: 4}

// CanGrant reports whether a holder of r may assign role target to a member or
// key. Admins cannot create owners; nobody grants above their own rank; API keys
// can never be owners (checked by the caller with KeyRole).
func CanGrant(r, target Role) bool {
	if r == Admin && target == Owner {
		return false
	}
	return rank[r] > 0 && rank[target] > 0 && rank[target] <= rank[r] && Allowed(r, ManageMembers)
}

// KeyRole reports whether r may be held by an API key.
func KeyRole(r Role) bool { return r == Admin || r == Viewer || r == Auditor || r == Enroller }
