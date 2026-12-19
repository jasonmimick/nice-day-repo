// SPDX-License-Identifier: Apache-2.0

package scim

import (
	"encoding/json"
	"testing"
)

func TestParseFilter(t *testing.T) {
	f, err := ParseFilter(`userName eq "Alice@Example.com"`, "userName", "externalId")
	if err != nil || f.Attr != "userName" || f.Value != "Alice@Example.com" {
		t.Fatalf("%+v %v", f, err)
	}
	if f, err := ParseFilter(`EXTERNALID Eq "a\"b"`, "userName", "externalId"); err != nil || f.Value != `a"b` {
		t.Fatalf("%+v %v", f, err)
	}
}

func TestParseFilterMustFail(t *testing.T) {
	for _, s := range []string{
		``, `userName`, `userName eq`, `userName eq alice`, `userName ne "a"`, `userName co "a"`,
		`userName eq "a" or userName eq "b"`, `userName eq "a" and active eq true`,
		`userName eq "a`, `password eq "x"`, `displayName eq "x"`, `userName eq "a"" or 1=1 --"`,
		`userName eq 'a'`, `emails[type eq "work"].value eq "a"`, `userName eq "a\u0000b"`,
	} {
		if _, err := ParseFilter(s, "userName", "externalId"); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
}

func TestBool(t *testing.T) {
	for in, want := range map[string]bool{`false`: false, `true`: true, `"False"`: false, `"True"`: true} {
		got, ok := Bool(json.RawMessage(in))
		if !ok || got != want {
			t.Errorf("%s: %v %v", in, got, ok)
		}
	}
	if _, ok := Bool(json.RawMessage(`"maybe"`)); ok {
		t.Error("accepted maybe")
	}
}

// FuzzParseFilter: never panics, and an accepted value is clean text.
func FuzzParseFilter(f *testing.F) {
	for _, s := range []string{`userName eq "a"`, `externalId eq "\u0000"`, `userName eq "\ud800"`, `x eq "`} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		flt, err := ParseFilter(s, "userName", "externalId")
		if err == nil && !cleanText(flt.Value) {
			t.Fatalf("accepted unclean value %q", flt.Value)
		}
	})
}
