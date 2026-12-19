// SPDX-License-Identifier: Apache-2.0

// Package oidc is the OpenID Connect relying party for customer IdPs and our
// own Google/GitHub login: authorization code flow with PKCE, state and nonce,
// ID token verification by issuer discovery and JWKS (github.com/coreos/go-oidc/v3,
// golang.org/x/oauth2; D-10). Client secrets are KMS-encrypted (cloud.KMS, aad
// "sso_connections:<id>"). Owner: builder D.
//
// Must-fail tests: wrong issuer, wrong audience, expired token, bad signature,
// replayed state, missing nonce, email not verified, email domain not verified
// for the org, connection disabled.
package oidc
