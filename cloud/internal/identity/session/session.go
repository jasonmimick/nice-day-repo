// SPDX-License-Identifier: Apache-2.0

package session

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"mime"
	"net/http"
	"time"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/redact"
)

const (
	// CookieName is the console session cookie (api/openapi.yaml securitySchemes).
	CookieName = "nd_session"
	// CSRFHeader must echo the session's CSRF value on every cookie mutation.
	CSRFHeader = "X-Niceday-CSRF"
	// IdleTimeout ends a session not used for this long.
	IdleTimeout = 12 * time.Hour
	// AbsoluteTimeout ends a session this long after login, used or not.
	AbsoluteTimeout = 7 * 24 * time.Hour
	// MagicLinkTTL is how long a login or signup link is valid. Links are single-use.
	MagicLinkTTL = 15 * time.Minute
)

// Login methods, as stored in sessions.via.
const (
	ViaMagicLink  = "magic_link"
	ViaOIDC       = "oidc"
	ViaSAML       = "saml"
	ViaBreakGlass = "break_glass"
)

// NewSecret returns 32 random bytes, base64url without padding: session
// cookies, CSRF values, magic links, OIDC state and nonce.
func NewSecret() redact.Secret {
	b := make([]byte, 32)
	rand.Read(b) // crypto/rand.Read never fails (Go 1.24+)
	return redact.Secret(base64.RawURLEncoding.EncodeToString(b))
}

// Hash is the stored form of a cookie, magic link or state value.
func Hash(s string) []byte {
	h := sha256.Sum256([]byte(s))
	return h[:]
}

// WellFormed reports whether s looks like a NewSecret value (43 base64url
// characters), so junk never reaches the database.
func WellFormed(s string) bool {
	if len(s) != 43 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// Cookie builds the session cookie. secure is false only for plain-HTTP local
// development (Config.InsecureCookies); production always sets Secure.
func Cookie(value redact.Secret, expires time.Time, secure bool) *http.Cookie {
	return &http.Cookie{
		Name:     CookieName,
		Value:    value.Reveal(),
		Path:     "/",
		Expires:  expires,
		MaxAge:   int(time.Until(expires).Seconds()),
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	}
}

// ClearCookie removes the session cookie.
func ClearCookie(secure bool) *http.Cookie {
	return &http.Cookie{Name: CookieName, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: secure, SameSite: http.SameSiteLaxMode}
}

// FromRequest returns the session cookie value, or "" if absent or malformed.
func FromRequest(r *http.Request) string {
	c, err := r.Cookie(CookieName)
	if err != nil || !WellFormed(c.Value) {
		return ""
	}
	return c.Value
}

// Mutation reports whether the method changes state.
func Mutation(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	}
	return true
}

// CheckCSRF reports whether a cookie-authenticated mutation may proceed: the
// body is declared application/json (a cross-site form cannot send that without
// a CORS preflight) and X-Niceday-CSRF equals the session's value.
func CheckCSRF(r *http.Request, want string) bool {
	if !Mutation(r.Method) {
		return true
	}
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mt != "application/json" {
		return false
	}
	got := r.Header.Get(CSRFHeader)
	return want != "" && got != "" && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}
