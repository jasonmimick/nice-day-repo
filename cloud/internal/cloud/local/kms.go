// SPDX-License-Identifier: Apache-2.0

package local

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/cloud/internal/envelope"
)

// KMS wraps data keys with a local 256-bit key.
type KMS struct{ wrap cipher.AEAD }

// NewKMS uses key (32 bytes) as the cell key.
func NewKMS(key []byte) (*KMS, error) {
	if len(key) != 32 {
		return nil, errors.New("local: KMS key must be 32 bytes")
	}
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	g, err := cipher.NewGCM(b)
	if err != nil {
		return nil, err
	}
	return &KMS{wrap: g}, nil
}

// NewKMSFromFile reads the key from path, creating it (mode 0600) if missing.
func NewKMSFromFile(path string) (*KMS, error) {
	key, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		key = make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, err
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, err
		}
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) {
			return NewKMSFromFile(path) // another process created it first
		}
		if err != nil {
			return nil, fmt.Errorf("local: create KMS key: %w", err)
		}
		if _, err := f.Write(key); err != nil {
			f.Close()
			return nil, err
		}
		if err := f.Close(); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, fmt.Errorf("local: read KMS key: %w", err)
	}
	if fi, err := os.Stat(path); err == nil && fi.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("local: KMS key %s must not be readable by group or others (chmod 600)", path)
	}
	return NewKMS(key)
}

var wrapAAD = []byte("niceday-local-wrap-v1")

// Encrypt seals plaintext bound to aad.
func (k *KMS) Encrypt(_ context.Context, plaintext, aad []byte) ([]byte, error) {
	dk, err := envelope.NewKey()
	if err != nil {
		return nil, err
	}
	defer envelope.Zero(dk)
	nonce := make([]byte, k.wrap.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	wrapped := k.wrap.Seal(nonce, nonce, dk, wrapAAD)
	return envelope.Seal(dk, wrapped, plaintext, aad)
}

// Decrypt opens ciphertext made by Encrypt with the same aad.
func (k *KMS) Decrypt(_ context.Context, ciphertext, aad []byte) ([]byte, error) {
	w, err := envelope.Wrapped(ciphertext)
	if err != nil {
		return nil, err
	}
	ns := k.wrap.NonceSize()
	if len(w) < ns {
		return nil, envelope.ErrFormat
	}
	dk, err := k.wrap.Open(nil, w[:ns], w[ns:], wrapAAD)
	if err != nil {
		return nil, errors.New("local: unwrap data key failed (wrong cell key?)")
	}
	defer envelope.Zero(dk)
	return envelope.Open(dk, ciphertext, aad)
}
