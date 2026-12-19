// SPDX-License-Identifier: Apache-2.0

// Package envelope is the ciphertext format shared by every cloud.KMS
// implementation: a fresh 256-bit data key per value, AES-256-GCM over the
// plaintext with the caller's aad, and the data key wrapped by the cell key
// (AWS KMS, Cloud KMS, Key Vault, or a local key file).
//
//	byte 0      version (1)
//	bytes 1-2   big-endian length n of the wrapped data key
//	n bytes     wrapped data key (opaque, provider-specific)
//	12 bytes    GCM nonce
//	rest        AES-256-GCM ciphertext and tag
package envelope

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
)

const version = 1

// KeySize is the data key length in bytes.
const KeySize = 32

// ErrFormat is returned for ciphertext that is not in this format.
var ErrFormat = errors.New("envelope: malformed ciphertext")

// NewKey returns a random data key.
func NewKey() ([]byte, error) {
	k := make([]byte, KeySize)
	if _, err := rand.Read(k); err != nil {
		return nil, err
	}
	return k, nil
}

// boundAAD prefixes the caller's aad so a value sealed here cannot be confused
// with any other GCM use of the same key.
func boundAAD(aad []byte) []byte {
	return append([]byte("niceday-envelope-v1\x00"), aad...)
}

// Seal encrypts plaintext under dataKey with aad and frames it with wrapped.
func Seal(dataKey, wrapped, plaintext, aad []byte) ([]byte, error) {
	if len(dataKey) != KeySize {
		return nil, fmt.Errorf("envelope: data key must be %d bytes", KeySize)
	}
	if len(wrapped) == 0 || len(wrapped) > 0xffff {
		return nil, errors.New("envelope: wrapped key length out of range")
	}
	g, err := gcm(dataKey)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, g.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	out := make([]byte, 0, 3+len(wrapped)+len(nonce)+len(plaintext)+g.Overhead())
	out = append(out, version)
	out = binary.BigEndian.AppendUint16(out, uint16(len(wrapped)))
	out = append(out, wrapped...)
	out = append(out, nonce...)
	return g.Seal(out, nonce, plaintext, boundAAD(aad)), nil
}

// Wrapped returns the wrapped data key framed in ciphertext.
func Wrapped(ciphertext []byte) ([]byte, error) {
	w, _, err := split(ciphertext)
	return w, err
}

// Open decrypts ciphertext with the unwrapped dataKey and aad.
func Open(dataKey, ciphertext, aad []byte) ([]byte, error) {
	_, body, err := split(ciphertext)
	if err != nil {
		return nil, err
	}
	g, err := gcm(dataKey)
	if err != nil {
		return nil, err
	}
	if len(body) < g.NonceSize()+g.Overhead() {
		return nil, ErrFormat
	}
	pt, err := g.Open(nil, body[:g.NonceSize()], body[g.NonceSize():], boundAAD(aad))
	if err != nil {
		return nil, errors.New("envelope: decryption failed (wrong key or aad)")
	}
	return pt, nil
}

func split(c []byte) (wrapped, body []byte, err error) {
	if len(c) < 3 || c[0] != version {
		return nil, nil, ErrFormat
	}
	n := int(binary.BigEndian.Uint16(c[1:3]))
	if n == 0 || len(c) < 3+n {
		return nil, nil, ErrFormat
	}
	return c[3 : 3+n], c[3+n:], nil
}

func gcm(key []byte) (cipher.AEAD, error) {
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

// Zero overwrites b. Best effort: Go may have copied the key elsewhere.
func Zero(b []byte) {
	for i := range b {
		b[i] = 0
	}
}
