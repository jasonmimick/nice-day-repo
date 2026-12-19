// SPDX-License-Identifier: Apache-2.0

package session

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSecretsAreWellFormedAndUnique(t *testing.T) {
	a, b := NewSecret(), NewSecret()
	if !WellFormed(a.Reveal()) || a == b {
		t.Fatal("bad secret")
	}
	for _, s := range []string{"", "short", strings.Repeat("a", 42) + "!", strings.Repeat("a", 44)} {
		if WellFormed(s) {
			t.Errorf("WellFormed(%q)", s)
		}
	}
}

func TestCookieFlags(t *testing.T) {
	c := Cookie(NewSecret(), time.Now().Add(time.Hour), true)
	if !c.HttpOnly || !c.Secure || c.SameSite != 2 /* Lax */ || c.Path != "/" || c.Name != CookieName {
		t.Fatalf("cookie flags: %+v", c)
	}
}

func TestCSRFMustFail(t *testing.T) {
	const want = "csrf-value"
	cases := []struct {
		name, ct, hdr string
		ok            bool
	}{
		{"missing header", "application/json", "", false},
		{"wrong header", "application/json", "other", false},
		{"form encoded", "application/x-www-form-urlencoded", want, false},
		{"text plain", "text/plain", want, false},
		{"no content type", "", want, false},
		{"ok", "application/json; charset=utf-8", want, true},
	}
	for _, c := range cases {
		r := httptest.NewRequest("POST", "/api/v1/x", nil)
		if c.ct != "" {
			r.Header.Set("Content-Type", c.ct)
		}
		if c.hdr != "" {
			r.Header.Set(CSRFHeader, c.hdr)
		}
		if got := CheckCSRF(r, want); got != c.ok {
			t.Errorf("%s: got %v", c.name, got)
		}
	}
	if !CheckCSRF(httptest.NewRequest("GET", "/", nil), want) {
		t.Error("GET needs no CSRF")
	}
	r := httptest.NewRequest("DELETE", "/", nil)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set(CSRFHeader, "x")
	if CheckCSRF(r, "") {
		t.Error("empty session CSRF must never match")
	}
}
