// SPDX-License-Identifier: Apache-2.0

// Package safehttp is the HTTP client identity uses to reach customer IdPs
// (OIDC discovery and JWKS, SAML metadata URLs). Those URLs come from org
// owners, so the client is an SSRF boundary: https only, no redirects to
// http, and, unless private networks are allowed (self-managed installs whose
// IdP is internal), no loopback, private, link-local, CGNAT or metadata
// addresses, checked on the resolved IP at dial time so DNS rebinding cannot
// slip past.
package safehttp

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"syscall"
	"time"
)

// ErrBlocked is returned when a URL resolves to an address the client refuses.
var ErrBlocked = errors.New("safehttp: destination address not allowed")

// New returns a client with a 10 s timeout. allowPrivate lifts the address
// filter (never the https rule).
func New(allowPrivate bool) *http.Client {
	d := &net.Dialer{Timeout: 5 * time.Second}
	if !allowPrivate {
		d.Control = func(network, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil || !Public(ap.Addr()) {
				return fmt.Errorf("%w: %s", ErrBlocked, address)
			}
			return nil
		}
	}
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           d.DialContext,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
		MaxIdleConns:          10,
		IdleConnTimeout:       30 * time.Second,
	}
	if !allowPrivate {
		// A proxy would hide the destination address from the dial check.
		tr.Proxy = nil
	}
	return &http.Client{
		Timeout:   10 * time.Second,
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("safehttp: too many redirects")
			}
			if req.URL.Scheme != "https" {
				return errors.New("safehttp: redirect to non-https URL")
			}
			return nil
		},
	}
}

// Public reports whether a is a globally routable unicast address.
func Public(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsValid() || a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() ||
		a.IsLinkLocalMulticast() || a.IsMulticast() || a.IsUnspecified() || a.IsInterfaceLocalMulticast() {
		return false
	}
	for _, p := range blocked {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

var blocked = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"), // CGNAT
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"), // NAT64 can reach IPv4 internals
	netip.MustParsePrefix("fd00:ec2::254/128"),
}

// HTTPSOnly reports whether rawURL is an https URL, the only scheme accepted
// for IdP endpoints.
func HTTPSOnly(u string) bool { return len(u) > 8 && u[:8] == "https://" }
