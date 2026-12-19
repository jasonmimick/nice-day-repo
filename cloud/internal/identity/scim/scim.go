// SPDX-License-Identifier: Apache-2.0

package scim

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Schema URNs (RFC 7643, RFC 7644).
const (
	UserSchema   = "urn:ietf:params:scim:schemas:core:2.0:User"
	GroupSchema  = "urn:ietf:params:scim:schemas:core:2.0:Group"
	ListSchema   = "urn:ietf:params:scim:api:messages:2.0:ListResponse"
	PatchSchema  = "urn:ietf:params:scim:api:messages:2.0:PatchOp"
	ErrorSchema  = "urn:ietf:params:scim:api:messages:2.0:Error"
	ContentType  = "application/scim+json"
	MaxBodyBytes = 256 << 10
)

// ErrFilter is an unsupported or malformed filter (400 invalidFilter).
var ErrFilter = errors.New("scim: unsupported filter")

// Filter is the only filter form supported: <attr> eq "<value>".
type Filter struct {
	Attr  string // canonical name: userName, externalId, displayName
	Value string
}

var filterAttrs = map[string]string{"username": "userName", "externalid": "externalId", "displayname": "displayName"}

// ParseFilter parses `attr eq "value"`. allowed lists the canonical attributes
// accepted for the resource. Anything else, including and/or, other
// operators, unquoted or unterminated values, is ErrFilter. The value is only
// ever passed to SQL as a bind parameter.
func ParseFilter(s string, allowed ...string) (Filter, error) {
	s = strings.TrimSpace(s)
	sp := strings.IndexByte(s, ' ')
	if sp <= 0 || len(s) > 512 {
		return Filter{}, ErrFilter
	}
	attr, ok := filterAttrs[strings.ToLower(s[:sp])]
	if !ok || !contains(allowed, attr) {
		return Filter{}, ErrFilter
	}
	rest := strings.TrimLeft(s[sp:], " ")
	if len(rest) < 3 || !strings.EqualFold(rest[:2], "eq") || rest[2] != ' ' {
		return Filter{}, ErrFilter
	}
	q := strings.TrimSpace(rest[3:])
	if len(q) < 2 || q[0] != '"' || q[len(q)-1] != '"' {
		return Filter{}, ErrFilter
	}
	var v string
	if err := json.Unmarshal([]byte(q), &v); err != nil || !cleanText(v) {
		return Filter{}, ErrFilter
	}
	return Filter{Attr: attr, Value: v}, nil
}

// cleanText reports whether s can be stored as Postgres text: valid UTF-8
// (encoding/json replaces invalid bytes) and no NUL, which Postgres rejects
// with an error that would otherwise surface as a 500.
func cleanText(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

// PatchOp is one operation of a PatchOp request.
type PatchOp struct {
	Op    string          `json:"op"`
	Path  string          `json:"path"`
	Value json.RawMessage `json:"value"`
}

// Patch is a PatchOp request body.
type Patch struct {
	Schemas    []string  `json:"schemas"`
	Operations []PatchOp `json:"Operations"`
}

// Bool reads a SCIM boolean, which some IdPs send as a string ("False").
func Bool(raw json.RawMessage) (bool, bool) {
	var b bool
	if json.Unmarshal(raw, &b) == nil {
		return b, true
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if v, err := strconv.ParseBool(strings.ToLower(s)); err == nil {
			return v, true
		}
	}
	return false, false
}

// Email is a SCIM multi-valued email.
type Email struct {
	Value   string `json:"value"`
	Primary bool   `json:"primary,omitempty"`
	Type    string `json:"type,omitempty"`
}

// User is the subset of the core User resource we read and return.
type User struct {
	Schemas    []string `json:"schemas"`
	ID         string   `json:"id,omitempty"`
	ExternalID string   `json:"externalId,omitempty"`
	UserName   string   `json:"userName"`
	Name       *struct {
		Formatted  string `json:"formatted,omitempty"`
		GivenName  string `json:"givenName,omitempty"`
		FamilyName string `json:"familyName,omitempty"`
	} `json:"name,omitempty"`
	DisplayName string  `json:"displayName,omitempty"`
	Emails      []Email `json:"emails,omitempty"`
	Active      *bool   `json:"active,omitempty"`
	Meta        *Meta   `json:"meta,omitempty"`
}

// Member is a group member reference.
type Member struct {
	Value   string `json:"value"`
	Display string `json:"display,omitempty"`
}

// Group is the subset of the core Group resource we read and return.
type Group struct {
	Schemas     []string `json:"schemas"`
	ID          string   `json:"id,omitempty"`
	ExternalID  string   `json:"externalId,omitempty"`
	DisplayName string   `json:"displayName"`
	Members     []Member `json:"members,omitempty"`
	Meta        *Meta    `json:"meta,omitempty"`
}

// Meta is resource metadata.
type Meta struct {
	ResourceType string `json:"resourceType"`
	Location     string `json:"location,omitempty"`
}

// List is a ListResponse.
type List struct {
	Schemas      []string `json:"schemas"`
	TotalResults int      `json:"totalResults"`
	StartIndex   int      `json:"startIndex"`
	ItemsPerPage int      `json:"itemsPerPage"`
	Resources    []any    `json:"Resources"`
}

// Write writes a SCIM JSON response.
func Write(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", ContentType)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// Error writes a SCIM error. detail must not echo secrets.
func Error(w http.ResponseWriter, status int, scimType, detail string) {
	body := map[string]any{"schemas": []string{ErrorSchema}, "status": strconv.Itoa(status)}
	if scimType != "" {
		body["scimType"] = scimType
	}
	if detail != "" {
		body["detail"] = detail
	}
	Write(w, status, body)
}

// ErrNUL is a body with a NUL character in a string, which Postgres text
// cannot hold.
var ErrNUL = errors.New("scim: NUL character in body")

// Decode reads a JSON body of at most MaxBodyBytes.
func Decode(w http.ResponseWriter, r *http.Request, v any) error {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBodyBytes))
	if err != nil {
		return err
	}
	if bytes.Contains(b, []byte(`\u0000`)) {
		return ErrNUL
	}
	return json.Unmarshal(b, v)
}

// Paging reads startIndex (1-based) and count (0..200, default 100).
func Paging(r *http.Request) (start, count int, ok bool) {
	start, count = 1, 100
	q := r.URL.Query()
	if s := q.Get("startIndex"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil {
			return 0, 0, false
		}
		start = max(n, 1)
	}
	if s := q.Get("count"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 0 {
			return 0, 0, false
		}
		count = min(n, 200)
	}
	return start, count, true
}
