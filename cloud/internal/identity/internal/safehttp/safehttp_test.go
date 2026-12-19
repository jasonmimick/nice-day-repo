// SPDX-License-Identifier: Apache-2.0

package safehttp

import (
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestPublicMustFail(t *testing.T) {
	for _, s := range []string{"127.0.0.1", "10.1.2.3", "172.16.0.1", "192.168.1.1", "169.254.169.254",
		"100.64.0.1", "0.0.0.0", "::1", "fe80::1", "fc00::1", "::ffff:127.0.0.1", "fd00:ec2::254",
		"2002:7f00:1::1", "2001:0:4136:e378:8000:63bf:3fff:fdd2", "::127.0.0.1", "64:ff9b:1::a00:1"} {
		if Public(netip.MustParseAddr(s)) {
			t.Errorf("%s treated as public", s)
		}
	}
	if !Public(netip.MustParseAddr("93.184.216.34")) {
		t.Error("public address refused")
	}
}

// trusting makes c trust srv's test certificate.
func trusting(c *http.Client, srv *httptest.Server) *http.Client {
	c.Transport.(guard).rt.(*http.Transport).TLSClientConfig = srv.Client().Transport.(*http.Transport).TLSClientConfig
	return c
}

func TestClientRefusesLoopback(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	_, err := trusting(New(false), srv).Get(srv.URL)
	if err == nil || !errors.Is(err, ErrBlocked) {
		t.Fatalf("want ErrBlocked, got %v", err)
	}
	if _, err := trusting(New(true), srv).Get(srv.URL); err != nil {
		t.Fatalf("allowPrivate: %v", err)
	}
}

// TestDialCheckUsesResolvedAddress: a public-looking name that resolves to
// loopback (as with DNS rebinding) is refused at dial time, on the address
// actually dialed.
func TestDialCheckUsesResolvedAddress(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	_, err := trusting(New(false), srv).Get("https://localhost:" + port + "/")
	if !errors.Is(err, ErrBlocked) {
		t.Fatalf("want ErrBlocked, got %v", err)
	}
}

func TestHTTPSOnlyEvenWhenPrivateAllowed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	for _, allow := range []bool{false, true} {
		if _, err := New(allow).Get(srv.URL); !errors.Is(err, ErrNotHTTPS) {
			t.Fatalf("allowPrivate=%v: want ErrNotHTTPS, got %v", allow, err)
		}
	}
}

func TestBodyCap(t *testing.T) {
	big := make([]byte, MaxBody+10)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/small" {
			w.Write(big[:MaxBody])
			return
		}
		w.Write(big)
	}))
	defer srv.Close()
	c := trusting(New(true), srv)
	res, err := c.Get(srv.URL + "/big")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadAll(res.Body); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("want ErrTooLarge, got %v", err)
	}
	res.Body.Close()
	res, err = c.Get(srv.URL + "/small")
	if err != nil {
		t.Fatal(err)
	}
	if b, err := io.ReadAll(res.Body); err != nil || len(b) != MaxBody {
		t.Fatalf("small: %d %v", len(b), err)
	}
	res.Body.Close()
}
