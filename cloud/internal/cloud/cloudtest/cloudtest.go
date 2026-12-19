// SPDX-License-Identifier: Apache-2.0

// Package cloudtest holds the conformance tests every cloud.Provider
// implementation must pass. Each provider package calls these from its own
// _test.go with real clients (integration) or with fakes of the provider API.
//
// Shared behaviour the control plane may rely on, whatever the provider:
//
//   - ObjectStore.Get and Secrets.Get return an error matching fs.ErrNotExist
//     (errors.Is) when the object or secret does not exist.
//   - ObjectStore.List returns full keys under prefix, sorted.
//   - KMS ciphertext is bound to aad: Decrypt with other aad fails, and the
//     plaintext never appears in the ciphertext.
//   - Queue delivers at least once; a message not acked is delivered again
//     after the visibility timeout; an acked message is not delivered again.
//
// Owner: builder B.
package cloudtest

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/cloud"
)

// ObjectStore checks Put, Get, List and the not-found error.
func ObjectStore(t *testing.T, s cloud.ObjectStore, bucket string) {
	t.Helper()
	ctx := context.Background()
	if err := s.Put(ctx, bucket, "org=1/date=2026-01-01/a.jsonl.gz", strings.NewReader("one"), cloud.PutOptions{ContentType: "application/gzip"}); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if err := s.Put(ctx, bucket, "org=1/date=2026-01-01/manifest.json", strings.NewReader("{}"), cloud.PutOptions{ContentType: "application/json"}); err != nil {
		t.Fatalf("Put manifest: %v", err)
	}
	if err := s.Put(ctx, bucket, "org=2/x", strings.NewReader("two"), cloud.PutOptions{}); err != nil {
		t.Fatalf("Put other org: %v", err)
	}
	rc, err := s.Get(ctx, bucket, "org=1/date=2026-01-01/a.jsonl.gz")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	b, _ := io.ReadAll(rc)
	rc.Close()
	if string(b) != "one" {
		t.Fatalf("Get = %q, want one", b)
	}
	keys, err := s.List(ctx, bucket, "org=1/")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	want := []string{"org=1/date=2026-01-01/a.jsonl.gz", "org=1/date=2026-01-01/manifest.json"}
	if !slices.Equal(keys, want) {
		t.Fatalf("List = %v, want %v", keys, want)
	}
	if _, err := s.Get(ctx, bucket, "org=1/missing"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Get missing: err = %v, want fs.ErrNotExist", err)
	}
	keys, err = s.List(ctx, bucket, "org=9/")
	if err != nil || len(keys) != 0 {
		t.Fatalf("List empty = %v, %v", keys, err)
	}
}

// Secrets checks Get of an existing and a missing secret. name must exist with
// value want.
func Secrets(t *testing.T, s cloud.Secrets, name string, want []byte) {
	t.Helper()
	ctx := context.Background()
	got, err := s.Get(ctx, name)
	if err != nil {
		t.Fatalf("Get %s: %v", name, err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("Get %s: wrong value", name)
	}
	_, err = s.Get(ctx, "niceday-conformance-missing")
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Get missing: err = %v, want fs.ErrNotExist", err)
	}
	if err != nil && strings.Contains(err.Error(), string(want)) {
		t.Fatal("error echoes a secret value")
	}
}

// KMS checks round trip, aad binding, tamper detection and that ciphertext is
// not deterministic.
func KMS(t *testing.T, k cloud.KMS) {
	t.Helper()
	ctx := context.Background()
	pt := []byte("client-secret-value-123")
	aad := []byte("sso_connections:org-a:conn-1")
	c1, err := k.Encrypt(ctx, pt, aad)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	c2, err := k.Encrypt(ctx, pt, aad)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	if bytes.Equal(c1, c2) {
		t.Fatal("ciphertext is deterministic")
	}
	if bytes.Contains(c1, pt) {
		t.Fatal("plaintext visible in ciphertext")
	}
	got, err := k.Decrypt(ctx, c1, aad)
	if err != nil || !bytes.Equal(got, pt) {
		t.Fatalf("Decrypt = %q, %v", got, err)
	}
	if _, err := k.Decrypt(ctx, c1, []byte("sso_connections:org-b:conn-1")); err == nil {
		t.Fatal("Decrypt with another tenant's aad succeeded")
	}
	bad := bytes.Clone(c1)
	bad[len(bad)-1] ^= 0x01
	if _, err := k.Decrypt(ctx, bad, aad); err == nil {
		t.Fatal("Decrypt of tampered ciphertext succeeded")
	}
	if _, err := k.Decrypt(ctx, []byte("not a ciphertext"), aad); err == nil {
		t.Fatal("Decrypt of garbage succeeded")
	}
}

// Queue checks send, receive, ack and redelivery. redeliver must make every
// unacked message visible again (advance a fake clock, or wait out a short
// visibility timeout).
func Queue(t *testing.T, q cloud.Queue, topic string, redeliver func()) {
	t.Helper()
	ctx := context.Background()
	for _, b := range []string{"a", "b"} {
		if err := q.Send(ctx, topic, []byte(b)); err != nil {
			t.Fatalf("Send: %v", err)
		}
	}
	got := receiveAll(t, q, topic, 2)
	bodies := []string{string(got[0].Body), string(got[1].Body)}
	slices.Sort(bodies)
	if !slices.Equal(bodies, []string{"a", "b"}) {
		t.Fatalf("Receive = %v", bodies)
	}
	var ackedID string
	for _, m := range got {
		if m.Receipt == "" || m.ID == "" {
			t.Fatalf("message missing id or receipt: %+v", m)
		}
		if string(m.Body) == "a" {
			if err := q.Ack(ctx, topic, m); err != nil {
				t.Fatalf("Ack: %v", err)
			}
			ackedID = m.ID
		}
	}
	redeliver()
	again := receiveAll(t, q, topic, 1)
	if string(again[0].Body) != "b" || again[0].ID == ackedID {
		t.Fatalf("redelivered %q, want b", again[0].Body)
	}
	if err := q.Ack(ctx, topic, again[0]); err != nil {
		t.Fatalf("Ack: %v", err)
	}
	redeliver()
	if ms, err := q.Receive(ctx, topic, 10); err != nil || len(ms) != 0 {
		t.Fatalf("after ack: %d messages, %v", len(ms), err)
	}
	if ms, err := q.Receive(ctx, topic+"-other", 10); err != nil || len(ms) != 0 {
		t.Fatalf("other topic: %d messages, %v", len(ms), err)
	}
}

func receiveAll(t *testing.T, q cloud.Queue, topic string, n int) []cloud.Message {
	t.Helper()
	var out []cloud.Message
	deadline := time.Now().Add(10 * time.Second)
	for len(out) < n && time.Now().Before(deadline) {
		ms, err := q.Receive(context.Background(), topic, n-len(out))
		if err != nil {
			t.Fatalf("Receive: %v", err)
		}
		out = append(out, ms...)
	}
	if len(out) != n {
		t.Fatalf("Receive: got %d messages, want %d", len(out), n)
	}
	return out
}
