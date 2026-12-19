// SPDX-License-Identifier: Apache-2.0

package saml

import (
	"encoding/base64"
	"encoding/xml"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/beevik/etree"
	"github.com/crewjam/saml"
	"github.com/crewjam/saml/samlsp"
)

// MaxResponseBytes caps a decoded SAMLResponse. Real responses are a few KiB;
// the cap bounds XML parsing work before authentication.
const MaxResponseBytes = 128 << 10

// Connection is one org's SAML IdP trust.
type Connection struct {
	ID             string // sso_connections.id
	BaseURL        string // https://app.<cell>...; no trailing slash
	IDPMetadataXML []byte
	// AllowIDPInitiated accepts unsolicited responses. Off by default: without a
	// request ID only the replay cache stops a captured assertion.
	AllowIDPInitiated bool
}

// Identity is what a verified assertion says.
type Identity struct {
	Email       string // lower case
	NameID      string
	AssertionID string
}

// Errors. Callers answer 401 for all of them and never echo details.
var (
	ErrMetadata          = errors.New("saml: invalid IdP metadata")
	ErrMalformed         = errors.New("saml: malformed response")
	ErrInvalid           = errors.New("saml: response rejected") // signature, audience, recipient, time, issuer, replay
	ErrUnsignedAssertion = errors.New("saml: assertion is not signed")
	ErrNoEmail           = errors.New("saml: no email in assertion")
)

// EntityID returns the SP entity ID (= metadata URL) for a connection.
func EntityID(baseURL, id string) string { return baseURL + "/auth/saml/" + id + "/metadata" }

// ACSURL returns the assertion consumer service URL for a connection.
func ACSURL(baseURL, id string) string { return baseURL + "/auth/saml/" + id + "/acs" }

// ParseIDPMetadata parses and minimally checks IdP metadata (an
// EntityDescriptor, or an EntitiesDescriptor with one IdP).
func ParseIDPMetadata(b []byte) (*saml.EntityDescriptor, error) {
	if len(b) == 0 || len(b) > 1<<20 {
		return nil, ErrMetadata
	}
	md, err := samlsp.ParseMetadata(b)
	if err != nil || md.EntityID == "" || len(md.IDPSSODescriptors) == 0 {
		return nil, ErrMetadata
	}
	return md, nil
}

// SP builds the service provider for c. replay records accepted assertion IDs.
func SP(c Connection, replay saml.AssertionReplayCache) (*saml.ServiceProvider, error) {
	md, err := ParseIDPMetadata(c.IDPMetadataXML)
	if err != nil {
		return nil, err
	}
	meta, err := url.Parse(EntityID(c.BaseURL, c.ID))
	if err != nil {
		return nil, ErrMetadata
	}
	acs, _ := url.Parse(ACSURL(c.BaseURL, c.ID))
	return &saml.ServiceProvider{
		EntityID:                         meta.String(),
		MetadataURL:                      *meta,
		AcsURL:                           *acs,
		IDPMetadata:                      md,
		AllowIDPInitiated:                c.AllowIDPInitiated,
		AssertionConsumerServiceBindings: []string{saml.HTTPPostBinding},
		AuthnNameIDFormat:                saml.EmailAddressNameIDFormat,
		RejectSHA1Signatures:             true,
		ReplayCache:                      replay,
		MetadataValidDuration:            48 * time.Hour,
	}, nil
}

// Metadata is the SP metadata XML to give the IdP.
func Metadata(sp *saml.ServiceProvider) ([]byte, error) {
	b, err := xml.MarshalIndent(sp.Metadata(), "", "  ")
	if err != nil {
		return nil, err
	}
	return append([]byte(xml.Header), b...), nil
}

// StartURL returns the IdP redirect for an SP-initiated login and the
// AuthnRequest ID, which the caller stores and later passes to Parse.
func StartURL(sp *saml.ServiceProvider, relayState string) (string, string, error) {
	loc := sp.GetSSOBindingLocation(saml.HTTPRedirectBinding)
	if loc == "" {
		return "", "", ErrMetadata
	}
	req, err := sp.MakeAuthenticationRequest(loc, saml.HTTPRedirectBinding, saml.HTTPPostBinding)
	if err != nil {
		return "", "", err
	}
	u, err := req.Redirect(relayState, sp)
	if err != nil {
		return "", "", err
	}
	return u.String(), req.ID, nil
}

// Decode base64-decodes a SAMLResponse form value within MaxResponseBytes.
func Decode(form string) ([]byte, error) {
	if len(form) == 0 || base64.StdEncoding.DecodedLen(len(form)) > MaxResponseBytes {
		return nil, ErrMalformed
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(form))
	if err != nil {
		return nil, ErrMalformed
	}
	return raw, nil
}

// InResponseTo reads the Response's InResponseTo attribute WITHOUT verifying
// anything. It is only a lookup key for the pending request; Parse verifies.
func InResponseTo(raw []byte) (string, error) {
	doc := etree.NewDocument()
	doc.ReadSettings.Permissive = false
	if err := doc.ReadFromBytes(raw); err != nil || doc.Root() == nil || doc.Root().Tag != "Response" {
		return "", ErrMalformed
	}
	return doc.Root().SelectAttrValue("InResponseTo", ""), nil
}

// Parse verifies a decoded response for sp: crewjam checks the signatures
// (response or assertion, XML signature wrapping), issuer, Destination,
// Recipient, audience (an AudienceRestriction naming this SP is required),
// NotBefore/NotOnOrAfter, InResponseTo against requestIDs, and records the
// assertion ID in the replay cache. On top of that the assertion itself must
// carry a signature: a response-only signature is refused.
func Parse(sp *saml.ServiceProvider, raw []byte, requestIDs []string) (Identity, error) {
	a, err := sp.ParseXMLResponse(raw, requestIDs, sp.AcsURL)
	if err != nil {
		return Identity{}, ErrInvalid
	}
	if err := assertionSigned(raw, a.ID); err != nil {
		return Identity{}, err
	}
	email := emailOf(a)
	if email == "" {
		return Identity{}, ErrNoEmail
	}
	id := Identity{Email: email, AssertionID: a.ID}
	if a.Subject != nil && a.Subject.NameID != nil {
		id.NameID = a.Subject.NameID.Value
	}
	return id, nil
}

const (
	nsAssertion = "urn:oasis:names:tc:SAML:2.0:assertion"
	nsDSig      = "http://www.w3.org/2000/09/xmldsig#"
)

// assertionSigned checks that exactly one Assertion element in the document
// has the accepted assertion's ID, and that it has a direct ds:Signature
// child. crewjam has already verified any signature present on the assertion
// it accepted; requiring a unique ID stops a second, signed copy elsewhere in
// the document from satisfying this check.
func assertionSigned(raw []byte, id string) error {
	doc := etree.NewDocument()
	if err := doc.ReadFromBytes(raw); err != nil {
		return ErrMalformed
	}
	var found []*etree.Element
	var walk func(e *etree.Element)
	walk = func(e *etree.Element) {
		if e.Tag == "Assertion" && e.NamespaceURI() == nsAssertion && e.SelectAttrValue("ID", "") == id {
			found = append(found, e)
		}
		for _, c := range e.ChildElements() {
			walk(c)
		}
	}
	walk(doc.Root())
	if len(found) != 1 {
		return ErrUnsignedAssertion
	}
	for _, c := range found[0].ChildElements() {
		if c.Tag == "Signature" && c.NamespaceURI() == nsDSig {
			return nil
		}
	}
	return ErrUnsignedAssertion
}

var emailAttrs = []string{
	"email", "mail", "emailaddress", "email_address",
	"http://schemas.xmlsoap.org/ws/2005/05/identity/claims/emailaddress",
	"urn:oid:0.9.2342.19200300.100.1.3",
}

func emailOf(a *saml.Assertion) string {
	if a.Subject != nil && a.Subject.NameID != nil {
		v := strings.TrimSpace(a.Subject.NameID.Value)
		if a.Subject.NameID.Format == string(saml.EmailAddressNameIDFormat) || strings.Contains(v, "@") {
			return normEmail(v)
		}
	}
	for _, st := range a.AttributeStatements {
		for _, at := range st.Attributes {
			for _, n := range emailAttrs {
				if strings.EqualFold(at.Name, n) || strings.EqualFold(at.FriendlyName, n) {
					for _, v := range at.Values {
						if e := normEmail(v.Value); e != "" {
							return e
						}
					}
				}
			}
		}
	}
	return ""
}

func normEmail(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	at := strings.IndexByte(s, '@')
	if at <= 0 || at == len(s)-1 || strings.ContainsAny(s, " \t\r\n<>\"") {
		return ""
	}
	return s
}
