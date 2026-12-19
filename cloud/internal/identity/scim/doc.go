// SPDX-License-Identifier: Apache-2.0

// Package scim serves SCIM 2.0 /scim/v2/Users and /Groups for one org per
// bearer token (nds_). stdlib only. Owner: builder D.
//
// Deactivation (active=false, DELETE) removes the membership and revokes the
// user's sessions in the same transaction. Group membership maps to roles via
// scim_group_roles; the highest mapped role wins. SCIM-managed members cannot be
// edited in the console (409). Every change writes an audit event with actor scim.
//
// Must-fail tests: token of another org, revoked token, filter injection, user
// from another org by id (404), attempt to grant owner via group mapping.
package scim
