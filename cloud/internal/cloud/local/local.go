// SPDX-License-Identifier: Apache-2.0

package local

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/cloud"
)

// Config locates local state. Zero fields take defaults from the environment.
type Config struct {
	Dir        string // NICEDAY_LOCAL_DIR, default /var/lib/niceday
	SecretsDir string // NICEDAY_SECRETS_DIR, default /run/secrets
	KeyFile    string // NICEDAY_KMS_KEY, default <Dir>/kms.key
}

// New builds the local provider from the environment.
func New(ctx context.Context) (cloud.Provider, error) {
	return NewWithConfig(ctx, Config{
		Dir:        os.Getenv("NICEDAY_LOCAL_DIR"),
		SecretsDir: os.Getenv("NICEDAY_SECRETS_DIR"),
		KeyFile:    os.Getenv("NICEDAY_KMS_KEY"),
	})
}

// NewWithConfig builds the local provider from c.
func NewWithConfig(_ context.Context, c Config) (cloud.Provider, error) {
	if c.Dir == "" {
		c.Dir = "/var/lib/niceday"
	}
	if c.SecretsDir == "" {
		c.SecretsDir = "/run/secrets"
	}
	if c.KeyFile == "" {
		c.KeyFile = filepath.Join(c.Dir, "kms.key")
	}
	objects, err := NewObjectStore(filepath.Join(c.Dir, "objects"))
	if err != nil {
		return cloud.Provider{}, err
	}
	kms, err := NewKMSFromFile(c.KeyFile)
	if err != nil {
		return cloud.Provider{}, err
	}
	return cloud.Provider{
		Name:    "local",
		Objects: objects,
		Secrets: NewSecrets(c.SecretsDir),
		KMS:     kms,
		Queue:   NewQueue(0),
	}, nil
}

var errBadName = errors.New("local: invalid name")

// validName allows the characters used in bucket, key segment and secret names
// and rejects anything that could escape the directory.
func validName(s string) error {
	if s == "" || s == "." || s == ".." || len(s) > 255 {
		return fmt.Errorf("%w: %q", errBadName, s)
	}
	for _, r := range s {
		ok := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' ||
			r == '-' || r == '_' || r == '.' || r == '=' || r == '+' || r == '@'
		if !ok {
			return fmt.Errorf("%w: %q", errBadName, s)
		}
	}
	return nil
}
