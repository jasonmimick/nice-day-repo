// SPDX-License-Identifier: Apache-2.0

package saml

import (
	"encoding/base64"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/crewjam/saml"

	"github.com/jasonmimick/nice-day-repo/cloud/internal/identity/internal/testidp"
)

type memReplay struct {
	mu   sync.Mutex
	seen map[string]bool
}

func (m *memReplay) Consume(id string, _ time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.seen[id] {
		return saml.ErrAssertionReplayed
	}
	m.seen[id] = true
	return nil
}

const base = "https://app.test"

func setup(t *testing.T, idpInit bool) (*testidp.SAML, *saml.ServiceProvider) {
	t.Helper()
	idp := testidp.NewSAML("https://idp.test/metadata")
	sp, err := SP(Connection{ID: "c1", BaseURL: base, IDPMetadataXML: idp.MetadataXML(), AllowIDPInitiated: idpInit},
		&memReplay{seen: map[string]bool{}})
	if err != nil {
		t.Fatal(err)
	}
	md, err := Metadata(sp)
	if err != nil {
		t.Fatal(err)
	}
	if err := idp.AddSP(md); err != nil {
		t.Fatal(err)
	}
	return idp, sp
}

func run(t *testing.T, idp *testidp.SAML, sp *saml.ServiceProvider, o testidp.Opts) (Identity, error) {
	t.Helper()
	u, reqID, err := StartURL(sp, "rs")
	if err != nil {
		t.Fatal(err)
	}
	form, err := idp.Respond(u, o)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := Decode(form)
	if err != nil {
		return Identity{}, err
	}
	irt, err := InResponseTo(raw)
	if err != nil {
		return Identity{}, err
	}
	if irt != reqID {
		t.Fatalf("InResponseTo %q != %q", irt, reqID)
	}
	return Parse(sp, raw, []string{reqID})
}

func TestLoginOK(t *testing.T) {
	idp, sp := setup(t, false)
	id, err := run(t, idp, sp, testidp.Opts{Email: "Alice@Example.com"})
	if err != nil || id.Email != "alice@example.com" {
		t.Fatalf("%+v %v", id, err)
	}
	// Response signed as well as assertion: fine.
	if _, err := run(t, idp, sp, testidp.Opts{Email: "b@example.com", SignResponse: true}); err != nil {
		t.Fatal(err)
	}
}

func TestMustFail(t *testing.T) {
	other := testidp.NewSAML("https://idp.test/metadata")
	cases := []struct {
		name string
		o    testidp.Opts
		want error
	}{
		{"unsigned assertion", testidp.Opts{UnsignedAssert: true}, ErrInvalid},
		{"response-only signature", testidp.Opts{UnsignedAssert: true, SignResponse: true}, ErrUnsignedAssertion},
		{"signed by another IdP cert", testidp.Opts{SignWith: other}, ErrInvalid},
		{"forged email after signing", testidp.Opts{Tamper: [2]string{"a@example.com", "ceo@example.com"}}, ErrInvalid},
		{"wrong audience", testidp.Opts{Audience: "https://other-sp.test/metadata"}, ErrInvalid},
		{"no audience restriction", testidp.Opts{NoAudience: true}, ErrInvalid},
		{"wrong recipient", testidp.Opts{Recipient: "https://other-sp.test/acs"}, ErrInvalid},
		{"expired", testidp.Opts{Expire: -10 * time.Minute}, ErrInvalid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			idp, sp := setup(t, false)
			tc.o.Email = "a@example.com"
			if _, err := run(t, idp, sp, tc.o); !errors.Is(err, tc.want) {
				t.Fatalf("want %v, got %v", tc.want, err)
			}
		})
	}
}

func TestReplayedAssertion(t *testing.T) {
	idp, sp := setup(t, true)
	form, err := idp.Unsolicited(sp.EntityID, testidp.Opts{Email: "a@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := Decode(form)
	if _, err := Parse(sp, raw, nil); err != nil {
		t.Fatalf("first use: %v", err)
	}
	if _, err := Parse(sp, raw, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("replay accepted: %v", err)
	}
}

func TestIDPInitiatedDisabled(t *testing.T) {
	idp, sp := setup(t, false)
	form, _ := idp.Unsolicited(sp.EntityID, testidp.Opts{Email: "a@example.com"})
	raw, _ := Decode(form)
	if _, err := Parse(sp, raw, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unsolicited accepted: %v", err)
	}
}

func TestWrongRequestID(t *testing.T) {
	idp, sp := setup(t, false)
	u, _, _ := StartURL(sp, "")
	form, _ := idp.Respond(u, testidp.Opts{Email: "a@example.com"})
	raw, _ := Decode(form)
	if _, err := Parse(sp, raw, []string{"id-other"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("got %v", err)
	}
}

// XML signature wrapping: a second copy of the signed assertion is placed
// inside the response while the outer one is altered.
func TestSignatureWrapping(t *testing.T) {
	idp, sp := setup(t, false)
	u, reqID, _ := StartURL(sp, "")
	form, _ := idp.Respond(u, testidp.Opts{Email: "a@example.com"})
	raw, _ := Decode(form)
	s := string(raw)
	i := strings.Index(s, "<saml:Assertion")
	j := strings.Index(s, "</saml:Assertion>") + len("</saml:Assertion>")
	if i < 0 || j < i {
		t.Fatalf("unexpected XML: %s", s)
	}
	orig := s[i:j]
	evil := strings.Replace(orig, "a@example.com", "ceo@example.com", -1)
	wrapped := s[:i] + evil + "<samlp:Extensions>" + orig + "</samlp:Extensions>" + s[j:]
	if _, err := Parse(sp, []byte(wrapped), []string{reqID}); err == nil {
		t.Fatal("wrapped response accepted")
	}
}

func TestMalformedInput(t *testing.T) {
	for _, in := range []string{"", "!!!", base64.StdEncoding.EncodeToString([]byte("<x/>")),
		base64.StdEncoding.EncodeToString(make([]byte, MaxResponseBytes+10))} {
		raw, err := Decode(in)
		if err == nil {
			_, err = InResponseTo(raw)
		}
		if err == nil {
			t.Errorf("accepted %q", in[:min(len(in), 20)])
		}
	}
}

func FuzzACSParse(f *testing.F) {
	idp := testidp.NewSAML("https://idp.test/metadata")
	sp, _ := SP(Connection{ID: "c1", BaseURL: base, IDPMetadataXML: idp.MetadataXML()}, &memReplay{seen: map[string]bool{}})
	md, _ := Metadata(sp)
	idp.AddSP(md)
	u, reqID, _ := StartURL(sp, "")
	form, _ := idp.Respond(u, testidp.Opts{Email: "a@example.com"})
	raw, _ := Decode(form)
	f.Add(raw)
	f.Add([]byte("<samlp:Response xmlns:samlp=\"urn:oasis:names:tc:SAML:2.0:protocol\"/>"))
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > MaxResponseBytes {
			return
		}
		InResponseTo(b)
		// Anything other than the untouched seed must be rejected.
		if _, err := Parse(sp, b, []string{reqID}); err == nil && string(b) != string(raw) {
			t.Fatalf("accepted mutated response")
		}
	})
}
