// SPDX-License-Identifier: Apache-2.0

package local

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/cloud"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/cloud/cloudtest"
)

func TestConformance(t *testing.T) {
	dir := t.TempDir()
	secrets := filepath.Join(dir, "secrets")
	os.MkdirAll(secrets, 0o700)
	os.WriteFile(filepath.Join(secrets, "niceday-db-api"), []byte("postgres://x\n"), 0o600)
	p, err := NewWithConfig(context.Background(), Config{Dir: dir, SecretsDir: secrets})
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "local" {
		t.Fatalf("name = %q", p.Name)
	}
	t.Run("objects", func(t *testing.T) { cloudtest.ObjectStore(t, p.Objects, "audit") })
	t.Run("secrets", func(t *testing.T) { cloudtest.Secrets(t, p.Secrets, "niceday-db-api", []byte("postgres://x")) })
	t.Run("kms", func(t *testing.T) { cloudtest.KMS(t, p.KMS) })
	t.Run("queue", func(t *testing.T) {
		q := NewQueue(time.Minute)
		now := time.Now()
		q.now = func() time.Time { return now }
		cloudtest.Queue(t, q, "audit-export", func() { now = now.Add(2 * time.Minute) })
	})
}

func TestSecretsFromEnv(t *testing.T) {
	t.Setenv("NICEDAY_SECRET_SETUP_TOKEN", "tok")
	s := NewSecrets(t.TempDir())
	b, err := s.Get(context.Background(), "setup-token")
	if err != nil || string(b) != "tok" {
		t.Fatalf("Get = %q, %v", b, err)
	}
	if _, err := s.Get(context.Background(), "../etc/passwd"); err == nil {
		t.Fatal("path traversal accepted")
	}
}

func TestObjectKeysCannotEscape(t *testing.T) {
	s, _ := NewObjectStore(t.TempDir())
	ctx := context.Background()
	for _, k := range []string{"../x", "a/../../x", "/abs", "a//b", "a/", "", "a\\b", "x" + retainSuffix} {
		if err := s.Put(ctx, "b", k, strings.NewReader("x"), cloud.PutOptions{}); err == nil {
			t.Errorf("key %q accepted", k)
		}
	}
	for _, b := range []string{"..", "a/b", ""} {
		if err := s.Put(ctx, b, "k", strings.NewReader("x"), cloud.PutOptions{}); err == nil {
			t.Errorf("bucket %q accepted", b)
		}
	}
	if err := s.Put(ctx, "b", "k", strings.NewReader("x"), cloud.PutOptions{AssumeRole: "r"}); err == nil {
		t.Error("AssumeRole accepted")
	}
}

func TestRetention(t *testing.T) {
	s, _ := NewObjectStore(t.TempDir())
	now := time.Now()
	s.now = func() time.Time { return now }
	ctx := context.Background()
	if err := s.Put(ctx, "b", "k", strings.NewReader("v1"), cloud.PutOptions{RetainUntil: now.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(ctx, "b", "k", strings.NewReader("v2"), cloud.PutOptions{}); err == nil {
		t.Fatal("overwrite of retained object accepted")
	}
	keys, _ := s.List(ctx, "b", "")
	if len(keys) != 1 || keys[0] != "k" {
		t.Fatalf("List = %v (retention sidecar leaked)", keys)
	}
}

func TestKMSKeyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "k", "kms.key")
	k1, err := NewKMSFromFile(path)
	if err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(path)
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("key mode = %v", fi.Mode())
	}
	c, _ := k1.Encrypt(context.Background(), []byte("x"), []byte("a"))
	k2, err := NewKMSFromFile(path) // same key reloaded
	if err != nil {
		t.Fatal(err)
	}
	if p, err := k2.Decrypt(context.Background(), c, []byte("a")); err != nil || string(p) != "x" {
		t.Fatalf("reloaded key: %q, %v", p, err)
	}
	other, _ := NewKMSFromFile(filepath.Join(t.TempDir(), "other.key"))
	if _, err := other.Decrypt(context.Background(), c, []byte("a")); err == nil {
		t.Fatal("other key decrypted")
	}
	os.Chmod(path, 0o644)
	if _, err := NewKMSFromFile(path); err == nil {
		t.Fatal("world-readable key accepted")
	}
}

func TestQueueStaleReceipt(t *testing.T) {
	q := NewQueue(time.Minute)
	now := time.Now()
	q.now = func() time.Time { return now }
	ctx := context.Background()
	q.Send(ctx, "t", []byte("x"))
	m1, _ := q.Receive(ctx, "t", 1)
	now = now.Add(2 * time.Minute)
	m2, _ := q.Receive(ctx, "t", 1)
	if err := q.Ack(ctx, "t", m1[0]); err == nil {
		t.Fatal("stale receipt acked")
	}
	if err := q.Ack(ctx, "t", m2[0]); err != nil {
		t.Fatal(err)
	}
}
