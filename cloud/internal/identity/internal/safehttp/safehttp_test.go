// SPDX-License-Identifier: Apache-2.0

package safehttp

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestPublicMustFail(t *testing.T) {
	for _, s := range []string{"127.0.0.1", "10.1.2.3", "172.16.0.1", "192.168.1.1", "169.254.169.254",
		"100.64.0.1", "0.0.0.0", "::1", "fe80::1", "fc00::1", "::ffff:127.0.0.1", "fd00:ec2::254"} {
		if Public(netip.MustParseAddr(s)) {
			t.Errorf("%s treated as public", s)
		}
	}
	if !Public(netip.MustParseAddr("93.184.216.34")) {
		t.Error("public address refused")
	}
}

func TestClientRefusesLoopback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	_, err := New(false).Get(srv.URL)
	if err == nil || !errors.Is(err, ErrBlocked) {
		t.Fatalf("want ErrBlocked, got %v", err)
	}
	if _, err := New(true).Get(srv.URL); err != nil {
		t.Fatalf("allowPrivate: %v", err)
	}
}
