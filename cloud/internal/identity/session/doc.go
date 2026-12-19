// SPDX-License-Identifier: Apache-2.0

// Package session issues and checks console sessions: 32 random bytes in an
// HttpOnly, Secure, SameSite=Lax cookie "nd_session"; only the SHA-256 is stored.
// 12 h idle, 7 d absolute. Mutations need Content-Type application/json and
// X-Niceday-CSRF equal to the session CSRF value. Magic links are single-use,
// 15 minutes, hashed. Owner: builder D.
//
// Must-fail tests: expired, revoked, idle-expired, cookie from another org used
// on its URL (404), missing or wrong CSRF header, form-encoded mutation, reused
// magic link, session of a deactivated member.
package session
