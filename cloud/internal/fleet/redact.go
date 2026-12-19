// SPDX-License-Identifier: Apache-2.0

package fleet

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"path"
	"strings"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/tenant"
)

// Path modes (orgs.path_mode).
const (
	PathFull   = "full"
	PathHashed = "hashed"
	PathNone   = "none"
)

// PathKeyFunc returns the org's HMAC key for hashed paths. Keys must be stable
// per org; see OrgPathKey.
type PathKeyFunc func(org tenant.OrgID) []byte

// OrgPathKey derives a per-org key from one cell secret:
// HMAC-SHA256(cellSecret, "niceday-path-key:" + org). No key is stored per org,
// and one org's hashes say nothing about another's.
func OrgPathKey(cellSecret []byte) PathKeyFunc {
	return func(org tenant.OrgID) []byte {
		m := hmac.New(sha256.New, cellSecret)
		m.Write([]byte("niceday-path-key:" + string(org)))
		return m.Sum(nil)
	}
}

// redactor applies an org's path_mode to report contents before any write.
type redactor struct {
	mode string
	key  []byte
}

func (r redactor) mac(parts ...string) []byte {
	m := hmac.New(sha256.New, r.key)
	for _, p := range parts {
		m.Write([]byte(p))
		m.Write([]byte{0})
	}
	return m.Sum(nil)
}

// pathHash is the HMAC of a full path (hashed mode), nil otherwise.
func (r redactor) pathHash(p string) []byte {
	if r.mode != PathHashed || p == "" {
		return nil
	}
	return r.mac("path", p)
}

// itemKey identifies a review item across reports. Plain SHA-256 in full mode;
// keyed in the other modes so the key cannot be used to confirm a guessed path.
func (r redactor) itemKey(kind, repo, p string) []byte {
	if r.mode == PathFull {
		h := sha256.Sum256([]byte(kind + "\x00" + repo + "\x00" + p))
		return h[:]
	}
	return r.mac("item", kind, repo, p)
}

func base(p string) string {
	if p == "" {
		return ""
	}
	return path.Base(strings.ReplaceAll(p, "\\", "/"))
}

// reason scrubs a reason string: reasons can quote paths (e.g. an error message).
func (r redactor) reason(s string, it Item) string {
	switch r.mode {
	case PathHashed:
		for _, p := range []string{it.Path, it.Repo} {
			if p != "" && len(p) > 1 {
				s = strings.ReplaceAll(s, p, base(p))
			}
		}
		if strings.Contains(s, "/") || strings.Contains(s, "\\") {
			return "(reason hidden: path_mode hashed)"
		}
	case PathNone:
		if strings.Contains(s, "/") || strings.Contains(s, "\\") {
			return "(reason hidden: path_mode none)"
		}
	}
	return s
}

func (r redactor) item(it Item) (Item, []byte) {
	h := r.pathHash(it.Path)
	switch r.mode {
	case PathHashed:
		it.Reason = r.reason(it.Reason, it)
		it.Path, it.Repo, it.Admin = base(it.Path), base(it.Repo), base(it.Admin)
	case PathNone:
		it.Reason = r.reason(it.Reason, it)
		it.Path, it.Repo, it.Branch, it.SHA, it.Admin = "", "", "", "", ""
	}
	return it, h
}

func (r redactor) action(a Action) (Action, []byte) {
	h := r.pathHash(a.Path)
	switch r.mode {
	case PathHashed:
		a.Path, a.Repo = base(a.Path), base(a.Repo)
	case PathNone:
		a.Path, a.Repo = "", ""
	}
	return a, h
}

func hexOrEmpty(b []byte) string {
	if b == nil {
		return ""
	}
	return hex.EncodeToString(b)
}
