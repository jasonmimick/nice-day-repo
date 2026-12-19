// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/cloud"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity"
	"github.com/jasonmimick/nice-day-repo/cloud/internal/redact"
)

func TestSPA(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "assets"), 0o755)
	os.WriteFile(filepath.Join(dir, "index.html"), []byte("<!doctype html>index"), 0o644)
	os.WriteFile(filepath.Join(dir, "favicon.svg"), []byte("<svg/>"), 0o644)
	os.WriteFile(filepath.Join(dir, "assets", "app-abc.js"), []byte("js"), 0o644)
	os.WriteFile(filepath.Join(dir, ".env"), []byte("x"), 0o644)
	mux := http.NewServeMux()
	ok := func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "routed") }
	mux.HandleFunc("GET /api/v1/orgs/{org}/fleets", ok)
	mux.HandleFunc("POST /api/v1/orgs/{org}/fleets", ok)
	mux.HandleFunc("PUT /v1/policy", ok)
	mux.HandleFunc("/scim/v2/", ok)
	mux.HandleFunc("POST /setup", ok)
	mux.HandleFunc("GET /healthz", ok)
	mux.Handle("/", spa(dir, mux))
	h := securityHeaders(mux)
	// raw: spa alone, for paths ServeMux would first redirect to a clean form.
	raw := securityHeaders(spa(dir, mux))
	for _, c := range []struct {
		method, path string
		code         int
		body, cache  string
	}{
		{"GET", "/", 200, "index", "no-cache"},
		{"GET", "/setup", 200, "index", "no-cache"},
		{"GET", "/login", 200, "index", "no-cache"},
		{"GET", "/fleets/ci/nodes/x", 200, "index", "no-cache"},
		{"HEAD", "/fleets", 200, "", "no-cache"},
		{"GET", "/favicon.svg", 200, "<svg/>", "no-cache"},
		{"GET", "/assets/app-abc.js", 200, "js", "public, max-age=31536000, immutable"},
		{"GET", "/assets/app-old.js", 404, "", ""},
		{"GET", "/.env", 200, "index", "no-cache"},
		{"GET", "/../../etc/passwd", 200, "index", "no-cache"},
		{"GET", "/api/v1/nope", 404, "not_found", ""},
		{"GET", "/v1/nope", 404, "not_found", ""},
		{"GET", "/auth/nope", 404, "not_found", ""},
		{"GET", "/scim/v2", 404, "not_found", ""},
		{"POST", "/fleets", 405, "method not allowed", ""},
		// The catch-all never shadows a route, and a wrong method on one is
		// 405 (not 404, and never the console).
		{"GET", "/api/v1/orgs/o/fleets", 200, "routed", ""},
		{"DELETE", "/api/v1/orgs/o/fleets", 405, "method_not_allowed", ""},
		{"GET", "/v1/policy", 405, "method_not_allowed", ""},
		{"POST", "/scim/v2/Users", 200, "routed", ""},
		{"POST", "/api/v1/nope", 404, "not_found", ""},
		// A console path that is also a route: GET is the console, the
		// route's method is routed, any other method lists both.
		{"GET", "/setup", 200, "index", "no-cache"},
		{"POST", "/setup", 200, "routed", ""},
		{"PUT", "/setup", 405, "method not allowed", ""},
		{"POST", "/healthz", 405, "method not allowed", ""},
	} {
		req := httptest.NewRequest(c.method, "http://x"+c.path, nil)
		req.URL.Path = c.path
		rec := httptest.NewRecorder()
		if strings.Contains(c.path, "..") || c.path == "/scim/v2" {
			raw.ServeHTTP(rec, req)
		} else {
			h.ServeHTTP(rec, req)
		}
		if rec.Code != c.code || !strings.Contains(rec.Body.String(), c.body) || rec.Header().Get("Cache-Control") != c.cache {
			t.Errorf("%s %s: %d %q cache %q", c.method, c.path, rec.Code, rec.Body.String(), rec.Header().Get("Cache-Control"))
		}
		if rec.Code == 405 && strings.HasPrefix(c.path, "/api/") && rec.Header().Get("Allow") != "GET, HEAD, POST" {
			t.Errorf("%s %s: Allow %q", c.method, c.path, rec.Header().Get("Allow"))
		}
		if want := map[string]string{"/setup": "GET, HEAD, POST", "/healthz": "GET, HEAD", "/fleets": "GET, HEAD"}[c.path]; rec.Code == 405 && want != "" && rec.Header().Get("Allow") != want {
			t.Errorf("%s %s: Allow %q, want %q", c.method, c.path, rec.Header().Get("Allow"), want)
		}
		if rec.Header().Get("Content-Security-Policy") != consoleCSP || rec.Header().Get("Referrer-Policy") != "same-origin" ||
			rec.Header().Get("Strict-Transport-Security") != "max-age=63072000; includeSubDomains" ||
			rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: headers %v", c.path, rec.Header())
		}
	}
	if strings.Contains(consoleCSP, "unsafe-inline") {
		t.Fatal("CSP allows inline")
	}
}

func TestClientIP(t *testing.T) {
	var got string
	h := clientIP("X-Forwarded-For", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got = r.RemoteAddr }))
	for _, c := range []struct {
		vals []string
		want string
	}{
		{nil, "10.0.0.9:1234"},
		{[]string{"203.0.113.7"}, "203.0.113.7:0"},
		{[]string{"1.1.1.1, 203.0.113.7"}, "203.0.113.7:0"},        // left entries are client-supplied
		{[]string{"1.1.1.1", "198.51.100.2 , "}, "198.51.100.2:0"}, // last header, last non-empty hop
		{[]string{"203.0.113.7, evil"}, "10.0.0.9:1234"},           // malformed trusted hop: keep RemoteAddr
		{[]string{"2001:db8::1"}, "[2001:db8::1]:0"},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = "10.0.0.9:1234"
		for _, v := range c.vals {
			r.Header.Add("X-Forwarded-For", v)
		}
		h.ServeHTTP(httptest.NewRecorder(), r)
		if got != c.want {
			t.Errorf("%v: %s, want %s", c.vals, got, c.want)
		}
	}
	// Unset header name: X-Forwarded-For is not trusted.
	h = clientIP("", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got = r.RemoteAddr }))
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "10.0.0.9:1234"
	r.Header.Set("X-Forwarded-For", "1.2.3.4")
	h.ServeHTTP(httptest.NewRecorder(), r)
	if got != "10.0.0.9:1234" {
		t.Fatal(got)
	}
}

func TestAdminEmailOnly(t *testing.T) {
	var body string
	h := adminEmailOnly("Owner@Example.com", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body = string(b)
	}))
	post := func(b string) *httptest.ResponseRecorder {
		body = ""
		r := httptest.NewRequest("POST", "/setup", strings.NewReader(b))
		r.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}
	if rec := post(`{"org_name":"A","org_slug":"a"}`); rec.Code != 200 || !strings.Contains(body, `"admin_email":"Owner@Example.com"`) {
		t.Fatalf("fill: %d %s", rec.Code, body)
	}
	if rec := post(`{"org_name":"A","org_slug":"a","admin_email":"owner@example.com"}`); rec.Code != 200 || body == "" {
		t.Fatalf("same address, other case: %d", rec.Code)
	}
	if rec := post(`{"org_name":"A","org_slug":"a","admin_email":"intruder@example.com"}`); rec.Code != 422 || body != "" {
		t.Fatalf("other address: %d", rec.Code)
	}
}

func TestMailers(t *testing.T) {
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	f := filepath.Join(t.TempDir(), "mail", "outbox.txt")
	m, err := newMailer(ctx, config{MailFile: f}, cloud.Provider{}, log)
	if err != nil {
		t.Fatal(err)
	}
	link := "http://localhost:8080/auth/magic/secret-link"
	if err := m.Send(ctx, identity.Message{To: "a@example.com", Subject: "Sign in", Body: redact.Secret(link + "\n")}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(f)
	st, _ := os.Stat(f)
	if !strings.Contains(string(b), link) || !strings.Contains(string(b), "To: a@example.com") || st.Mode().Perm() != 0o600 {
		t.Fatalf("outbox %q mode %v", b, st.Mode())
	}
	if err := m.Send(ctx, identity.Message{To: "a@example.com", Subject: "x\r\nBcc: b@example.com", Body: "y"}); err == nil {
		t.Fatal("header injection accepted")
	}
	if _, err := newMailer(ctx, config{SMTPAddr: "nohost"}, cloud.Provider{}, log); err == nil {
		t.Fatal("bad SMTP addr accepted")
	}
	if _, err := newMailer(ctx, config{SMTPAddr: "smtp.example.com:587", SMTPFrom: "x"}, cloud.Provider{}, log); err == nil {
		t.Fatal("bad From accepted")
	}
	// No mailer: the api role warns; ingest (which sends no mail) stays quiet.
	var buf strings.Builder
	wlog := slog.New(slog.NewTextHandler(&buf, nil))
	if _, err := newMailer(ctx, config{}, cloud.Provider{}, wlog); err != nil || !strings.Contains(buf.String(), "no mailer configured") {
		t.Fatalf("api without a mailer: %v %q", err, buf.String())
	}
	buf.Reset()
	if _, err := newMailer(ctx, config{noMail: true}, cloud.Provider{}, wlog); err != nil || buf.Len() != 0 {
		t.Fatalf("ingest: %v %q", err, buf.String())
	}
}

func TestPublicURL(t *testing.T) {
	for in, ok := range map[string]bool{"https://app.example.com": true, "http://localhost:8080": true,
		"http://127.0.0.1:9": true, "http://app.example.com": false, "": false, "ftp://x": false} {
		_, _, err := publicURL(config{PublicURL: in})
		if (err == nil) != ok {
			t.Errorf("%q: %v", in, err)
		}
	}
}

// A server without STARTTLS gets no message (it would carry a live sign-in
// link in plaintext), unless it is on loopback.
func TestSMTPRequiresSTARTTLS(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	got := make(chan string, 4)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				br := bufio.NewReader(c)
				io.WriteString(c, "220 test ESMTP\r\n")
				for {
					line, err := br.ReadString('\n')
					if err != nil {
						return
					}
					cmd := strings.ToUpper(strings.TrimSpace(line))
					switch {
					case strings.HasPrefix(cmd, "EHLO"):
						io.WriteString(c, "250-test\r\n250 8BITMIME\r\n")
					case strings.HasPrefix(cmd, "DATA"):
						got <- "DATA"
						io.WriteString(c, "354 go\r\n")
					case cmd == ".":
						io.WriteString(c, "250 ok\r\n")
					case strings.HasPrefix(cmd, "QUIT"):
						io.WriteString(c, "221 bye\r\n")
						return
					case strings.HasPrefix(cmd, "MAIL"), strings.HasPrefix(cmd, "RCPT"):
						io.WriteString(c, "250 ok\r\n")
					}
				}
			}(c)
		}
	}()
	msg := identity.Message{To: "a@example.com", Subject: "Sign in", Body: "https://app.example.com/auth/magic/x\n"}
	remote := &smtpMailer{addr: l.Addr().String(), host: "mail.example.com", from: "n@example.com"}
	if err := remote.Send(context.Background(), msg); err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("plaintext to a remote host: %v", err)
	}
	select {
	case <-got:
		t.Fatal("message sent without TLS")
	default:
	}
	local := &smtpMailer{addr: l.Addr().String(), host: "127.0.0.1", from: "n@example.com"}
	if err := local.Send(context.Background(), msg); err != nil {
		t.Fatalf("loopback relay: %v", err)
	}
	if <-got != "DATA" {
		t.Fatal("loopback message not sent")
	}
}
