package main

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const maxItems = 500

type Action struct {
	Time   time.Time `json:"time"`
	Action string    `json:"action"` // tow or crush
	ID     string    `json:"id"`
	Kind   string    `json:"kind"`
	Path   string    `json:"path"`
	Repo   string    `json:"repo,omitempty"`
	Bytes  int64     `json:"bytes"`
	// Proposal is set when the tow was approved: the approved proposal's ID.
	Proposal string `json:"proposal,omitempty"`
}

type Tally struct {
	Count int   `json:"count"`
	Bytes int64 `json:"bytes"`
}

type Report struct {
	Node    string           `json:"node"`
	Mode    string           `json:"mode"`
	Time    time.Time        `json:"time"`
	Totals  map[string]Tally `json:"totals"` // by verdict, plus "lot"
	Items   []Item           `json:"items"`  // tow and review only, at most maxItems
	Actions []Action         `json:"actions,omitempty"`
	Auth    string           `json:"auth,omitempty"` // set by the server: "node" or "shared" token
	// Daemon nodes only: proposals waiting for approval, and whether the node is
	// paused (observing only) and why.
	Proposals []ProposalView `json:"proposals,omitempty"`
	Paused    bool           `json:"paused,omitempty"`
	PausedBy  string         `json:"paused_by,omitempty"` // "local", "server" or both
	Daemon    bool           `json:"daemon,omitempty"`
}

type node struct {
	cfg      Config
	name     string
	server   string
	token    string
	allowTow bool
	client   *http.Client
	pending  []Action
}

// newClient returns the node's HTTP client. With caFile set, the client trusts only
// the CAs in that PEM file, for servers with a certificate from a private CA.
func newClient(caFile string) (*http.Client, error) {
	c := &http.Client{Timeout: 30 * time.Second}
	if caFile == "" {
		return c, nil
	}
	b, err := os.ReadFile(caFile)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(b) {
		return nil, fmt.Errorf("%s: no PEM certificates found", caFile)
	}
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	c.Transport = t
	return c, nil
}

func act(kind string, e Entry) Action {
	return Action{Time: time.Now().UTC(), Action: kind, ID: e.ID, Kind: e.Item.Kind, Path: e.Item.Path, Repo: e.Item.Repo, Bytes: e.Item.Bytes}
}

// printable drops control characters, format characters (such as bidi overrides)
// and invalid UTF-8 from s, so server text can't move the terminal or forge a log line.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) || r == utf8.RuneError {
			return -1
		}
		return r
	}, s)
}

func (n *node) call(method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, strings.TrimRight(n.server, "/")+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+n.token)
	res, err := n.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		// The server's short reason (such as "token is for node x"), printable only.
		b, _ := io.ReadAll(io.LimitReader(res.Body, 200))
		msg := printable(strings.SplitN(string(b), "\n", 2)[0])
		// res.Status carries the server's reason phrase verbatim; rebuild it.
		status := fmt.Sprintf("%d %s", res.StatusCode, http.StatusText(res.StatusCode))
		if msg != "" {
			return fmt.Errorf("%s %s: %s: %s", method, path, status, msg)
		}
		return fmt.Errorf("%s %s: %s", method, path, status)
	}
	if out != nil {
		return json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(out)
	}
	return nil
}

// cycle runs one pass: fetch policy, scan, tow if permitted, report.
func (n *node) cycle() error {
	cfg := n.cfg
	p := cfg.Policy
	if err := n.call("GET", "/v1/policy", nil, &p); err != nil {
		log.Printf("policy unavailable, observing only: %v", err)
		p = cfg.Policy
		p.Mode = "observe"
	}
	if !n.allowTow {
		p.Mode = "observe"
	}
	cfg.Policy = p.clamp()

	s, lot := newScanner(cfg), Lot{cfg.Lot}
	items := s.Scan(cfg.Roots)
	if cfg.Policy.Mode == "tow" {
		unlock, err := lot.lock()
		if err != nil {
			return err
		}
		left := items[:0]
		for _, it := range items {
			if it.Verdict == "tow" {
				e, err := lot.Tow(s, it)
				if err == nil {
					n.pending = append(n.pending, act("tow", e))
					continue
				}
				log.Printf("%s: %v", it.Path, err)
			}
			left = append(left, it)
		}
		items = left
		expired, _ := lot.Expired(cfg.Policy.LotDays)
		for _, e := range expired {
			if err := lot.Crush(e); err != nil {
				log.Printf("crush %s: %v", e.ID, err)
				continue
			}
			n.pending = append(n.pending, act("crush", e))
		}
		unlock()
	}

	r := Report{Node: n.name, Mode: cfg.Policy.Mode, Time: time.Now().UTC(), Totals: tally(items), Actions: n.pending}
	es, _ := lot.Entries()
	var inLot Tally
	for _, e := range es {
		inLot.Count++
		inLot.Bytes += e.Item.Bytes
	}
	r.Totals["lot"] = inLot
	for _, it := range items {
		if it.Verdict != "keep" && len(r.Items) < maxItems {
			r.Items = append(r.Items, it)
		}
	}
	if err := n.call("POST", "/v1/report", r, nil); err != nil {
		return err // actions stay pending and go out with the next report
	}
	n.pending = nil
	return nil
}

func tally(items []Item) map[string]Tally {
	t := map[string]Tally{}
	for _, it := range items {
		v := t[it.Verdict]
		v.Count++
		v.Bytes += it.Bytes
		t[it.Verdict] = v
	}
	return t
}

func (n *node) run(every time.Duration) {
	time.Sleep(rand.N(every/10 + 1))
	for {
		if err := n.cycle(); err != nil {
			log.Print(err)
		}
		time.Sleep(every + rand.N(every/10+1))
	}
}
