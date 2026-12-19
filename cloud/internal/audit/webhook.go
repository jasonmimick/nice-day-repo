// SPDX-License-Identifier: Apache-2.0

package audit

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/redact"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/tenant"
)

// ErrUnsafeURL is returned for webhook URLs that are not https or that resolve
// to loopback, private, link-local, metadata or other non-public addresses.
var ErrUnsafeURL = errors.New("audit: webhook URL must be https to a public address")

// publicAddr reports whether a is a routable public unicast address.
func publicAddr(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsValid() || a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() ||
		a.IsMulticast() || a.IsUnspecified() || a.IsInterfaceLocalMulticast() {
		return false
	}
	for _, p := range blocked {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

var blocked = func() []netip.Prefix {
	var ps []netip.Prefix
	for _, s := range []string{
		"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15", "198.51.100.0/24",
		"203.0.113.0/24", "240.0.0.0/4", "255.255.255.255/32", "169.254.0.0/16", // incl. 169.254.169.254
		"fd00:ec2::254/128", "64:ff9b::/96", "64:ff9b:1::/48", "2001:db8::/32", "fc00::/7",
		"100::/64", "2001::/32", "2002::/16", // discard-only; Teredo and 6to4 embed IPv4 addresses
	} {
		ps = append(ps, netip.MustParsePrefix(s))
	}
	return ps
}()

// CheckWebhookURL validates a sink URL at creation: https, a host name or
// public IP, no credentials in it, and every resolved address public.
func CheckWebhookURL(ctx context.Context, raw string) error {
	u, err := url.Parse(raw)
	// No credentials in the URL, query included: the URL is shown in sink
	// lists and written to the audit log; tokens go in the sink secret.
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" ||
		u.RawQuery != "" || u.ForceQuery {
		return ErrUnsafeURL
	}
	host := u.Hostname()
	if a, err := netip.ParseAddr(host); err == nil {
		if !publicAddr(a) {
			return ErrUnsafeURL
		}
		return nil
	}
	if strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".internal") {
		return ErrUnsafeURL
	}
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil || len(addrs) == 0 {
		return fmt.Errorf("%w: cannot resolve host", ErrUnsafeURL)
	}
	for _, a := range addrs {
		if !publicAddr(a) {
			return ErrUnsafeURL
		}
	}
	return nil
}

// SafeClient returns an HTTP client that re-checks every address it connects
// to (DNS rebinding safe), follows no redirects and times out. With
// allowPrivate (tests only) the address check is skipped.
func SafeClient(allowPrivate bool) *http.Client {
	d := &net.Dialer{Timeout: 10 * time.Second, Control: func(network, address string, _ syscall.RawConn) error {
		if allowPrivate {
			return nil
		}
		ap, err := netip.ParseAddrPort(address)
		if err != nil || !publicAddr(ap.Addr()) {
			return ErrUnsafeURL
		}
		return nil
	}}
	t := &http.Transport{DialContext: d.DialContext, TLSHandshakeTimeout: 10 * time.Second, Proxy: nil,
		MaxIdleConns: 10, IdleConnTimeout: 30 * time.Second}
	return &http.Client{Transport: t, Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// WireEvent is the JSON form of an event in exports and webhooks.
type WireEvent struct {
	Seq       int64          `json:"seq"`
	ID        string         `json:"id"`
	Org       string         `json:"org_id"`
	Time      time.Time      `json:"time"`
	Actor     WireActor      `json:"actor"`
	Action    string         `json:"action"`
	Target    WireTarget     `json:"target"`
	Fleet     string         `json:"fleet,omitempty"`
	Data      map[string]any `json:"data"`
	IP        string         `json:"ip,omitempty"`
	UserAgent string         `json:"user_agent,omitempty"`
	PrevHash  string         `json:"prev_hash"`
	Hash      string         `json:"hash"`
}

type WireActor struct {
	Type  string `json:"type"`
	ID    string `json:"id"`
	Label string `json:"label"`
}

type WireTarget struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

// Wire converts a stored event.
func Wire(org tenant.OrgID, s Stored) WireEvent {
	d := s.Data
	if d == nil {
		d = map[string]any{}
	}
	return WireEvent{Seq: s.Seq, ID: s.ID, Org: string(org), Time: s.Time.UTC(),
		Actor: WireActor{s.Actor.Type, s.Actor.ID, s.Actor.Label}, Action: s.Action,
		Target: WireTarget{s.TargetType, s.TargetID}, Fleet: string(s.Fleet), Data: d, IP: s.IP, UserAgent: s.UserAgent,
		PrevHash: hex.EncodeToString(s.PrevHash[:]), Hash: hex.EncodeToString(s.Hash[:])}
}

// Webhook is a SIEM sink: JSON lines POSTed in one batch, signed with
// X-Niceday-Signature: t=<unix>,v1=<hex HMAC-SHA256(secret, "<t>.<body>")>.
type Webhook struct {
	URL    string
	Format string // json (default), splunk_hec, datadog
	Secret redact.Secret
	Client *http.Client
	Now    func() time.Time
}

var _ Sink = (*Webhook)(nil)

// Sign returns the signature header value for body at t.
func Sign(secret redact.Secret, t time.Time, body []byte) string {
	ts := strconv.FormatInt(t.Unix(), 10)
	m := hmac.New(sha256.New, []byte(secret.Reveal()))
	m.Write([]byte(ts + "."))
	m.Write(body)
	return "t=" + ts + ",v1=" + hex.EncodeToString(m.Sum(nil))
}

// Deliver implements Sink.
func (wh *Webhook) Deliver(ctx context.Context, org tenant.OrgID, batch []Stored) error {
	var body bytes.Buffer
	for _, s := range batch {
		var v any = Wire(org, s)
		switch wh.Format {
		case "splunk_hec":
			v = map[string]any{"time": s.Time.Unix(), "source": "niceday", "sourcetype": "niceday:audit", "event": v}
		case "datadog":
			b, _ := json.Marshal(v)
			v = map[string]any{"ddsource": "niceday", "service": "niceday-cloud", "message": string(b)}
		}
		b, _ := json.Marshal(v)
		body.Write(b)
		body.WriteByte('\n')
	}
	req, err := http.NewRequestWithContext(ctx, "POST", wh.URL, bytes.NewReader(body.Bytes()))
	if err != nil {
		return ErrUnsafeURL
	}
	now := time.Now
	if wh.Now != nil {
		now = wh.Now
	}
	req.Header.Set("Content-Type", "application/x-ndjson")
	req.Header.Set("User-Agent", "niceday-cloud-webhook")
	if !wh.Secret.Empty() {
		req.Header.Set("X-Niceday-Signature", Sign(wh.Secret, now(), body.Bytes()))
		switch wh.Format {
		case "splunk_hec":
			req.Header.Set("Authorization", "Splunk "+wh.Secret.Reveal())
		case "datadog":
			req.Header.Set("DD-API-KEY", wh.Secret.Reveal())
		}
	}
	c := wh.Client
	if c == nil {
		c = SafeClient(false)
	}
	res, err := c.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			return fmt.Errorf("webhook: delivery failed: %v", ue.Err) // no URL (may carry tokens)
		}
		return errors.New("webhook: delivery failed")
	}
	res.Body.Close()
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("webhook: status %d", res.StatusCode)
	}
	return nil
}
