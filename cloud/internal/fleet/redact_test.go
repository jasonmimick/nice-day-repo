// SPDX-License-Identifier: Apache-2.0

package fleet

import (
	"strings"
	"testing"
)

// Windows paths in a reason must not survive hashed or none mode.
func TestRedactWindowsReason(t *testing.T) {
	it := Item{Kind: "temp", Path: `C:\Users\dev\acme-secret\tmp1`, Reason: `cannot read D:\work\acme-secret\other`}
	for _, mode := range []string{PathHashed, PathNone} {
		r := redactor{mode: mode, key: []byte("k")}
		got, _ := r.item(it)
		if strings.Contains(got.Reason, "acme-secret") || strings.Contains(got.Path, "acme-secret") {
			t.Errorf("%s: %+v", mode, got)
		}
	}
}
