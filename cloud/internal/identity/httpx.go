// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/mail"
	"regexp"
	"strings"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity/session"
)

const maxBody = 64 << 10

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// writeErr writes the Error schema. message must never contain secrets or say
// whether a user, org or key exists.
func writeErr(w http.ResponseWriter, status int, code, message string) {
	body := map[string]string{"error": code}
	if message != "" {
		body["message"] = message
	}
	if id := w.Header().Get("X-Request-Id"); id != "" {
		body["request_id"] = id
	}
	writeJSON(w, status, body)
}

var (
	errBadJSON     = errors.New("invalid JSON body")
	errContentType = errors.New("Content-Type must be application/json")
)

// decode reads a JSON body (64 KiB cap, unknown fields rejected). The body
// must be declared application/json, which a cross-site HTML form cannot send
// without a CORS preflight; this also covers the unauthenticated /auth routes.
func decode(w http.ResponseWriter, r *http.Request, v any) error {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		return errContentType
	}
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil || bytes.Contains(b, []byte(`\u0000`)) { // Postgres text cannot hold NUL
		return errBadJSON
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return errBadJSON
	}
	if dec.More() {
		return errBadJSON
	}
	if _, err := dec.Token(); err != io.EOF {
		return errBadJSON
	}
	return nil
}

func csrfOK(r *http.Request, want string) bool { return session.CheckCSRF(r, want) }

// normEmail validates and lower-cases a bare address (no display name).
func normEmail(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if len(s) > 254 || s == "" {
		return "", false
	}
	a, err := mail.ParseAddress(s)
	if err != nil || a.Name != "" || a.Address != s {
		return "", false
	}
	at := strings.LastIndexByte(s, '@')
	if at <= 0 || !domainRe.MatchString(strings.ToLower(s[at+1:])) {
		return "", false
	}
	return strings.ToLower(s), true
}

func emailDomain(e string) string { return e[strings.LastIndexByte(e, '@')+1:] }

var (
	slugRe      = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,62}$`)
	domainRe    = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{0,61}[a-z0-9]$`)
	fleetSlugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	uuidRe      = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	keyIDRe     = regexp.MustCompile(`^[0-9a-f]{16}$`)
)

// newUUID returns a random (v4) UUID.
func newUUID() string {
	b := make([]byte, 16)
	rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// sqlState returns the SQLSTATE of a driver error (pgconn.PgError has
// SQLState()), or "".
func sqlState(err error) string {
	var se interface{ SQLState() string }
	if errors.As(err, &se) {
		return se.SQLState()
	}
	return ""
}

const uniqueViolation = "23505"
