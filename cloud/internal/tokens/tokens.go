// SPDX-License-Identifier: Apache-2.0

// Package tokens generates, parses and checks bearer tokens of the form
// <prefix><16 hex id>_<base64url 32 random bytes>, the format of OSS node tokens.
//
// Frozen contract. Owner: builder A (node tokens); builder D uses it for API keys
// and SCIM tokens.
//
// Only Hash(token) is stored. The id selects the record; Equal compares hashes in
// constant time. Secrets are 32 random bytes, so SHA-256 is enough (D-06).
package tokens

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"strings"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/redact"
)

// Prefix says what a token is for. A token is only accepted where its prefix is.
type Prefix string

const (
	Node   Prefix = "ndt_" // OSS node token; one node
	APIKey Prefix = "ndk_" // org API key
	SCIM   Prefix = "nds_" // SCIM bearer token
)

const (
	idLen     = 16 // hex characters
	secretLen = 32 // random bytes
)

// New returns a token, its id, and the hash to store.
func New(p Prefix) (tok redact.Secret, id string, hash [32]byte) {
	idb, sec := make([]byte, idLen/2), make([]byte, secretLen)
	rand.Read(idb) // crypto/rand.Read never fails (Go 1.24)
	rand.Read(sec)
	id = hex.EncodeToString(idb)
	s := string(p) + id + "_" + base64.RawURLEncoding.EncodeToString(sec)
	return redact.Secret(s), id, Hash(s)
}

// ID returns the id of a well-formed token with prefix p, or false.
// It does not check the secret.
func ID(p Prefix, tok string) (string, bool) {
	rest, ok := strings.CutPrefix(tok, string(p))
	if !ok || len(rest) < idLen+2 || rest[idLen] != '_' {
		return "", false
	}
	id := rest[:idLen]
	for i := 0; i < idLen; i++ {
		c := id[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return "", false
		}
	}
	return id, true
}

// Hash is the stored form of a token.
func Hash(tok string) [32]byte { return sha256.Sum256([]byte(tok)) }

// Equal reports whether tok hashes to want, in constant time. Pass a zero want
// when the record was not found, so a miss costs the same as a hit.
func Equal(tok string, want []byte) bool {
	got := Hash(tok)
	if len(want) != sha256.Size {
		want = make([]byte, sha256.Size)
		subtle.ConstantTimeCompare(got[:], want)
		return false
	}
	return subtle.ConstantTimeCompare(got[:], want) == 1
}
