// SPDX-License-Identifier: Apache-2.0
// UI-side mirror of the RBAC table in docs/ARCHITECTURE.md. It only hides buttons;
// the server decides every request (rbac.Allowed).
import type { Schemas } from '../api'

type Role = Schemas['Role']
export type Permission =
  | 'fleets.edit'
  | 'policy.edit'
  | 'nodes.manage'
  | 'audit.view'
  | 'sinks.edit'
  | 'members.manage'
  | 'keys.manage'
  | 'sso.manage'
  | 'billing.view'

const TABLE: Record<Permission, Role[]> = {
  'fleets.edit': ['owner', 'admin'],
  'policy.edit': ['owner', 'admin'],
  'nodes.manage': ['owner', 'admin'],
  'audit.view': ['owner', 'admin', 'auditor'],
  'sinks.edit': ['owner', 'admin'],
  'members.manage': ['owner', 'admin'],
  'keys.manage': ['owner', 'admin'],
  'sso.manage': ['owner'],
  'billing.view': ['owner'],
}

export function can(role: Role | undefined, p: Permission): boolean {
  return role !== undefined && TABLE[p].includes(role)
}
