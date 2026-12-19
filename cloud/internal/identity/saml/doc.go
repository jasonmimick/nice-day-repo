// SPDX-License-Identifier: Apache-2.0

// Package saml is the SAML 2.0 service provider (github.com/crewjam/saml; D-10):
// per-connection SP metadata, ACS with signed assertion or response required,
// audience and recipient checks, NotOnOrAfter, and assertion ID replay cache.
// Owner: builder D.
//
// Must-fail tests: unsigned assertion, signature by another IdP cert, XML
// signature wrapping, wrong audience, expired, replayed assertion ID, IdP-initiated
// login when disabled. Fuzz the ACS handler.
package saml
