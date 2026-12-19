// SPDX-License-Identifier: Apache-2.0

package tokens

import (
	"fmt"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	tok, id, h := New(Node)
	got, ok := ID(Node, tok.Reveal())
	if !ok || got != id {
		t.Fatalf("ID = %q, %v; want %q", got, ok, id)
	}
	if !Equal(tok.Reveal(), h[:]) {
		t.Fatal("Equal rejected its own token")
	}
	if fmt.Sprint(tok) != "[redacted]" {
		t.Fatal("token printed in clear")
	}
}

// Must-fail cases.
func TestRejects(t *testing.T) {
	tok, _, h := New(Node)
	key, _, _ := New(APIKey)
	for _, c := range []struct{ name, tok string }{
		{"empty", ""},
		{"api key where node token expected", key.Reveal()},
		{"no secret", "ndt_0123456789abcdef_"},
		{"short id", "ndt_0123_abc"},
		{"uppercase id", "ndt_0123456789ABCDEF_abc"},
		{"missing separator", "ndt_0123456789abcdefXabc"},
		{"admin-style token", "f00dfeedf00dfeedf00dfeedf00dfeedf00dfeedf00dfeed"},
	} {
		if _, ok := ID(Node, c.tok); ok {
			t.Errorf("%s: ID accepted %q", c.name, c.tok)
		}
	}
	if Equal(tok.Reveal()+"x", h[:]) {
		t.Error("Equal accepted a modified token")
	}
	if Equal(tok.Reveal(), nil) {
		t.Error("Equal accepted a missing record")
	}
}
