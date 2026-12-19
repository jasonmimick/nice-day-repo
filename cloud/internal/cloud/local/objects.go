// SPDX-License-Identifier: Apache-2.0

package local

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/cloud"
)

const retainSuffix = ".niceday-retain"

// ObjectStore keeps objects as files under a root directory.
type ObjectStore struct {
	root string
	now  func() time.Time
}

// NewObjectStore creates root if needed.
func NewObjectStore(root string) (*ObjectStore, error) {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, fmt.Errorf("local: object dir: %w", err)
	}
	return &ObjectStore{root: root, now: time.Now}, nil
}

func (s *ObjectStore) path(bucket, key string) (string, error) {
	if err := validName(bucket); err != nil {
		return "", err
	}
	if key == "" || strings.HasPrefix(key, "/") || strings.HasSuffix(key, "/") {
		return "", fmt.Errorf("%w: key %q", errBadName, key)
	}
	parts := strings.Split(key, "/")
	for _, p := range parts {
		if err := validName(p); err != nil {
			return "", err
		}
		if strings.HasSuffix(p, retainSuffix) {
			return "", fmt.Errorf("%w: key %q", errBadName, key)
		}
	}
	return filepath.Join(append([]string{s.root, bucket}, parts...)...), nil
}

// Put writes body to bucket/key atomically.
func (s *ObjectStore) Put(_ context.Context, bucket, key string, body io.Reader, o cloud.PutOptions) error {
	if o.AssumeRole != "" {
		return errors.New("local: AssumeRole is not supported by the local object store")
	}
	p, err := s.path(bucket, key)
	if err != nil {
		return err
	}
	if until, ok := s.retained(p); ok {
		return fmt.Errorf("local: %s/%s is retained until %s", bucket, key, until.Format(time.RFC3339))
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".put-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := io.Copy(tmp, body); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), p); err != nil {
		return err
	}
	if !o.RetainUntil.IsZero() {
		if err := os.WriteFile(p+retainSuffix, []byte(o.RetainUntil.UTC().Format(time.RFC3339Nano)), 0o400); err != nil {
			return err
		}
		return os.Chmod(p, 0o400)
	}
	return nil
}

func (s *ObjectStore) retained(p string) (time.Time, bool) {
	b, err := os.ReadFile(p + retainSuffix)
	if err != nil {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(b)))
	if err != nil {
		return time.Time{}, true // unreadable retention: keep the object
	}
	return t, s.now().Before(t)
}

// Get opens bucket/key. A missing object matches fs.ErrNotExist.
func (s *ObjectStore) Get(_ context.Context, bucket, key string) (io.ReadCloser, error) {
	p, err := s.path(bucket, key)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("local: %s/%s: %w", bucket, key, fs.ErrNotExist)
		}
		return nil, err
	}
	return f, nil
}

// List returns the sorted keys in bucket that start with prefix.
func (s *ObjectStore) List(_ context.Context, bucket, prefix string) ([]string, error) {
	if err := validName(bucket); err != nil {
		return nil, err
	}
	base := filepath.Join(s.root, bucket)
	keys := []string{}
	err := filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && p == base {
				return fs.SkipAll
			}
			return err
		}
		if d.IsDir() || strings.HasSuffix(p, retainSuffix) || strings.HasPrefix(d.Name(), ".put-") {
			return nil
		}
		rel, err := filepath.Rel(base, p)
		if err != nil {
			return err
		}
		k := filepath.ToSlash(rel)
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.Sort(keys)
	return keys, nil
}
