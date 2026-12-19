// SPDX-License-Identifier: Apache-2.0

package local

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Secrets reads secrets from files in a directory, then from the environment.
type Secrets struct {
	dir    string
	getenv func(string) (string, bool)
}

// NewSecrets reads from dir (for example /run/secrets).
func NewSecrets(dir string) *Secrets { return &Secrets{dir: dir, getenv: os.LookupEnv} }

// EnvName is the environment variable consulted for a secret name.
func EnvName(name string) string {
	var b strings.Builder
	b.WriteString("NICEDAY_SECRET_")
	for _, r := range strings.ToUpper(name) {
		if r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

// Get returns the secret, with one trailing newline removed. A missing secret
// matches fs.ErrNotExist. Errors never contain the value.
func (s *Secrets) Get(_ context.Context, name string) ([]byte, error) {
	if err := validName(name); err != nil {
		return nil, err
	}
	if s.dir != "" {
		b, err := os.ReadFile(filepath.Join(s.dir, name))
		if err == nil {
			return bytes.TrimSuffix(bytes.TrimSuffix(b, []byte("\n")), []byte("\r")), nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("local: read secret %s: %w", name, err)
		}
	}
	if v, ok := s.getenv(EnvName(name)); ok {
		return []byte(v), nil
	}
	return nil, fmt.Errorf("local: secret %s: %w", name, fs.ErrNotExist)
}
