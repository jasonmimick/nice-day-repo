// SPDX-License-Identifier: Apache-2.0

// Package api implements the console API under /api/v1 as specified in
// api/openapi.yaml. Owner: builder A.
//
// Every handler:
//  1. gets the identity.Principal from the request context (set by D's middleware),
//  2. checks that the {org} path value equals the principal's org slug, else 404,
//  3. calls principal.Can(permission, fleet) before touching data; list endpoints
//     for a user with only fleet bindings (role member) return just those fleets,
//  4. runs all queries through store.DB.InTenant,
//  5. writes an audit.Event for every change, in the same transaction.
//
// Every handler has must-fail tests: no credential (401), another org's
// credential (404), revoked and expired credential (401), lower role (403),
// node token on an admin route (401).
package api
