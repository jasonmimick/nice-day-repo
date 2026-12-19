// SPDX-License-Identifier: Apache-2.0

package envelope

import (
	"bytes"
	"testing"
)

func TestRoundTripAndTamper(t *testing.T) {
	k, _ := NewKey()
	c, err := Seal(k, []byte("wrapped"), []byte("secret"), []byte("aad"))
	if err != nil {
		t.Fatal(err)
	}
	if w, _ := Wrapped(c); string(w) != "wrapped" {
		t.Fatalf("wrapped = %q", w)
	}
	p, err := Open(k, c, []byte("aad"))
	if err != nil || string(p) != "secret" {
		t.Fatalf("open = %q, %v", p, err)
	}
	if _, err := Open(k, c, []byte("other")); err == nil {
		t.Fatal("wrong aad accepted")
	}
	k2, _ := NewKey()
	if _, err := Open(k2, c, []byte("aad")); err == nil {
		t.Fatal("wrong key accepted")
	}
	bad := bytes.Clone(c)
	bad[len(bad)-1] ^= 1
	if _, err := Open(k, bad, []byte("aad")); err == nil {
		t.Fatal("tampered ciphertext accepted")
	}
	for _, b := range [][]byte{nil, {1}, {2, 0, 1, 0}, {1, 0, 9, 1}} {
		if _, err := Open(k, b, nil); err == nil {
			t.Fatalf("malformed %v accepted", b)
		}
	}
	if bytes.Contains(c, []byte("secret")) {
		t.Fatal("plaintext visible in ciphertext")
	}
}
