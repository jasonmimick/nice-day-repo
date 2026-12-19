// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"io"
	"mime"
	"net"
	"net/http"
	"net/mail"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// consoleCSP is the console's policy (docs/CONTRACT-ISSUES.md C-1): the build
// has no inline script or style.
const consoleCSP = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; " +
	"font-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

// securityHeaders are for the app host (console and API). Handlers that serve
// their own page (identity's magic-link confirm page) may tighten the CSP.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", consoleCSP)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Strict-Transport-Security", "max-age=63072000; includeSubDomains")
		h.Set("X-Frame-Options", "DENY")
		next.ServeHTTP(w, r)
	})
}

// notConsole are the path prefixes the console never serves (C-1 rule 1).
var notConsole = []string{"/api/", "/auth/", "/scim/", "/webhooks/", "/marketplace/", "/v1/"}

// spa serves the console build in dir (C-1): files as they are, index.html for
// any other path (client routes such as /login and GET /setup), 404 for a
// missing /assets/* file and for API prefixes nobody routed.
//
// spa is mounted on "/" for every method, so ServeMux sends it requests whose
// path matches a route but whose method does not (it answers 405 itself only
// when no pattern matches at all). mux, when set, is probed for that case so
// API prefixes still answer 405 with an Allow header, as without --web-dir.
func spa(dir string, mux *http.ServeMux) http.Handler {
	index := filepath.Join(dir, "index.html")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := path.Clean("/" + r.URL.Path)
		for _, pre := range notConsole {
			if strings.HasPrefix(p+"/", pre) {
				w.Header().Set("Content-Type", "application/json")
				if allow := allowedMethods(mux, r); len(allow) > 0 {
					w.Header().Set("Allow", strings.Join(allow, ", "))
					w.WriteHeader(http.StatusMethodNotAllowed)
					io.WriteString(w, `{"error":"method_not_allowed"}`+"\n")
					return
				}
				w.WriteHeader(http.StatusNotFound)
				io.WriteString(w, `{"error":"not_found"}`+"\n")
				return
			}
		}
		if p == "/healthz" {
			if allow := allowedMethods(mux, r); len(allow) > 0 {
				w.Header().Set("Allow", strings.Join(allow, ", "))
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			// The console answers GET and HEAD; a route such as POST /setup
			// may accept more on the same path.
			allow := []string{http.MethodGet, http.MethodHead}
			for _, m := range allowedMethods(mux, r) {
				if m != http.MethodGet && m != http.MethodHead {
					allow = append(allow, m)
				}
			}
			w.Header().Set("Allow", strings.Join(allow, ", "))
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		hidden := strings.Contains(p, "/.")
		f := filepath.Join(dir, filepath.FromSlash(p))
		if st, err := os.Stat(f); err == nil && !st.IsDir() && !hidden && p != "/index.html" {
			if strings.HasPrefix(p, "/assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				w.Header().Set("Cache-Control", "no-cache")
			}
			http.ServeFile(w, r, f)
			return
		}
		if strings.HasPrefix(p, "/assets/") {
			http.NotFound(w, r)
			return
		}
		b, err := os.ReadFile(index)
		if err != nil {
			http.Error(w, "console not built", http.StatusNotFound)
			return
		}
		h := w.Header()
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			w.Write(b)
		}
	})
}

// allowedMethods lists the methods some route other than the catch-all "/"
// accepts for r's path.
func allowedMethods(mux *http.ServeMux, r *http.Request) []string {
	if mux == nil {
		return nil
	}
	if _, pat := mux.Handler(r); pat != "/" {
		return nil // not a method mismatch (e.g. ServeMux's trailing-slash redirect)
	}
	var out []string
	for _, m := range []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		if m == r.Method {
			continue
		}
		r2 := r.Clone(r.Context())
		r2.Method = m
		if _, pat := mux.Handler(r2); pat != "" && pat != "/" {
			out = append(out, m)
		}
	}
	return out
}

// clientIP replaces RemoteAddr with the right-most address in header (the hop
// the platform's load balancer appended; anything left of it is
// client-supplied and spoofable). Without the header, RemoteAddr stays.
// NICEDAY_CLIENT_IP_HEADER names it: X-Forwarded-For behind an ALB, Cloud Run
// or Container Apps; X-Niceday-Viewer-Ip behind the CloudFront function.
func clientIP(header string, next http.Handler) http.Handler {
	if header == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ip := rightmostIP(r.Header.Values(header)); ip != "" {
			r2 := *r
			r2.RemoteAddr = net.JoinHostPort(ip, "0")
			r = &r2
		}
		next.ServeHTTP(w, r)
	})
}

func rightmostIP(vals []string) string {
	for i := len(vals) - 1; i >= 0; i-- {
		parts := strings.Split(vals[i], ",")
		for j := len(parts) - 1; j >= 0; j-- {
			s := strings.TrimSpace(parts[j])
			if s == "" {
				continue
			}
			if ip := net.ParseIP(s); ip != nil {
				return ip.String()
			}
			return "" // the trusted hop is malformed: do not look further left
		}
	}
	return ""
}

// adminEmailOnly makes POST /setup create the owner the install was deployed
// for (NICEDAY_ADMIN_EMAIL, CLOUD.md "First-run setup"): an empty admin_email
// is filled in, a different one is refused. Bodies that are not JSON go
// through untouched (identity answers 422).
func adminEmailOnly(admin string, next http.Handler) http.Handler {
	if admin == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if r.Method != http.MethodPost || r.URL.Path != "/setup" || mt != "application/json" {
			next.ServeHTTP(w, r)
			return
		}
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
		if err != nil {
			setupErr(w, "body too large")
			return
		}
		var body map[string]any
		if json.Unmarshal(raw, &body) == nil && body != nil {
			got, _ := body["admin_email"].(string)
			want, _ := mail.ParseAddress(admin)
			switch {
			case strings.TrimSpace(got) == "" && want != nil:
				body["admin_email"] = want.Address
				raw, _ = json.Marshal(body)
			case want == nil || !strings.EqualFold(strings.TrimSpace(got), want.Address):
				setupErr(w, "admin_email must be the address this install was deployed with (NICEDAY_ADMIN_EMAIL)")
				return
			}
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))
		r.ContentLength = int64(len(raw))
		next.ServeHTTP(w, r)
	})
}

func setupErr(w http.ResponseWriter, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusUnprocessableEntity)
	json.NewEncoder(w).Encode(map[string]string{"error": "invalid", "message": msg})
}
