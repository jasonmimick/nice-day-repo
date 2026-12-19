// SPDX-License-Identifier: Apache-2.0

package testidp

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/beevik/etree"
	"github.com/crewjam/saml"
	"github.com/crewjam/saml/samlsp"
	dsig "github.com/russellhaering/goxmldsig"
)

// SAML is a test IdP. It signs with its own self-signed certificate.
type SAML struct {
	IDP  *saml.IdentityProvider
	Key  *rsa.PrivateKey
	Cert *x509.Certificate
	sps  map[string]*saml.EntityDescriptor
}

// NewSAML creates an IdP whose entity ID is entityURL.
func NewSAML(entityURL string) *SAML {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test idp"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		panic(err)
	}
	cert, _ := x509.ParseCertificate(der)
	md, _ := url.Parse(entityURL)
	sso, _ := url.Parse(entityURL + "/sso")
	s := &SAML{Key: key, Cert: cert, sps: map[string]*saml.EntityDescriptor{}}
	s.IDP = &saml.IdentityProvider{Key: key, Certificate: cert, MetadataURL: *md, SSOURL: *sso,
		ServiceProviderProvider: s}
	return s
}

// GetServiceProvider implements saml.ServiceProviderProvider.
func (s *SAML) GetServiceProvider(_ *http.Request, id string) (*saml.EntityDescriptor, error) {
	if sp, ok := s.sps[id]; ok {
		return sp, nil
	}
	return nil, os.ErrNotExist
}

// AddSP trusts an SP by its metadata XML.
func (s *SAML) AddSP(metadata []byte) error {
	md, err := samlsp.ParseMetadata(metadata)
	if err != nil {
		return err
	}
	s.sps[md.EntityID] = md
	return nil
}

// MetadataXML is the IdP metadata to configure on the SP.
func (s *SAML) MetadataXML() []byte {
	b, err := xml.Marshal(s.IDP.Metadata())
	if err != nil {
		panic(err)
	}
	return b
}

// Opts tweak a response, mostly to make it invalid.
type Opts struct {
	Email          string
	Audience       string        // replaces the SP entity ID in AudienceRestriction
	NoAudience     bool          // drop AudienceRestriction
	Recipient      string        // replaces the ACS URL in SubjectConfirmationData
	Expire         time.Duration // if non-zero, NotOnOrAfter = now + Expire (negative: expired)
	UnsignedAssert bool          // do not sign the assertion
	SignResponse   bool          // also sign the Response
	SignWith       *SAML         // sign with another IdP's key (same entity ID)
	Tamper         [2]string     // replace Tamper[0] with Tamper[1] in the XML after signing
}

// Respond answers an SP-initiated AuthnRequest (the SP's redirect URL) and
// returns the SAMLResponse form value.
func (s *SAML) Respond(authURL string, o Opts) (string, error) {
	r, _ := http.NewRequest("GET", authURL, nil)
	req, err := saml.NewIdpAuthnRequest(s.IDP, r)
	if err != nil {
		return "", err
	}
	if err := req.Validate(); err != nil {
		return "", err
	}
	return s.finish(req, o)
}

// Unsolicited makes an IdP-initiated response for the SP entity ID.
func (s *SAML) Unsolicited(spEntityID string, o Opts) (string, error) {
	r, _ := http.NewRequest("GET", "https://idp.test/init", nil)
	req, err := s.IDP.NewIdpInitiatedRequest(r, spEntityID, "")
	if err != nil {
		return "", err
	}
	return s.finish(req, o)
}

func (s *SAML) finish(req *saml.IdpAuthnRequest, o Opts) (string, error) {
	sess := &saml.Session{ID: "s1", NameID: o.Email, NameIDFormat: string(saml.EmailAddressNameIDFormat),
		UserEmail: o.Email, CreateTime: time.Now(), ExpireTime: time.Now().Add(time.Hour), Index: "1"}
	if err := (saml.DefaultAssertionMaker{}).MakeAssertion(req, sess); err != nil {
		return "", err
	}
	a := req.Assertion
	if a.Conditions == nil {
		return "", errors.New("testidp: no conditions")
	}
	if o.Audience != "" {
		for i := range a.Conditions.AudienceRestrictions {
			a.Conditions.AudienceRestrictions[i].Audience = saml.Audience{Value: o.Audience}
		}
	}
	if o.NoAudience {
		a.Conditions.AudienceRestrictions = nil
	}
	if o.Expire != 0 {
		t := time.Now().Add(o.Expire)
		a.Conditions.NotOnOrAfter = t
		for i := range a.Subject.SubjectConfirmations {
			if d := a.Subject.SubjectConfirmations[i].SubjectConfirmationData; d != nil {
				d.NotOnOrAfter = t
			}
		}
		if o.Expire < 0 {
			a.IssueInstant = t.Add(-time.Minute)
			a.Conditions.NotBefore = t.Add(-time.Minute)
		}
	}
	if o.Recipient != "" {
		for i := range a.Subject.SubjectConfirmations {
			if d := a.Subject.SubjectConfirmations[i].SubjectConfirmationData; d != nil {
				d.Recipient = o.Recipient
			}
		}
	}
	signer := s
	if o.SignWith != nil {
		signer = o.SignWith
	}
	ctx := signer.signing()
	assertionEl := a.Element()
	if !o.UnsignedAssert {
		signed, err := ctx.SignEnveloped(assertionEl)
		if err != nil {
			return "", err
		}
		a.Signature = signed.Child[len(signed.Child)-1].(*etree.Element)
		assertionEl = a.Element()
	}
	resp := &saml.Response{
		Destination: req.ACSEndpoint.Location, ID: "id-resp-" + b64(randBytes(8)), InResponseTo: req.Request.ID,
		IssueInstant: time.Now(), Version: "2.0",
		Issuer: &saml.Issuer{Format: "urn:oasis:names:tc:SAML:2.0:nameid-format:entity", Value: s.IDP.MetadataURL.String()},
		Status: saml.Status{StatusCode: saml.StatusCode{Value: saml.StatusSuccess}},
	}
	respEl := resp.Element()
	respEl.AddChild(assertionEl)
	if o.SignResponse {
		signed, err := ctx.SignEnveloped(respEl)
		if err != nil {
			return "", err
		}
		resp.Signature = signed.ChildElements()[len(signed.ChildElements())-1]
		respEl = resp.Element()
		respEl.AddChild(assertionEl)
	}
	doc := etree.NewDocument()
	doc.SetRoot(respEl)
	out, err := doc.WriteToString()
	if err != nil {
		return "", err
	}
	if o.Tamper[0] != "" {
		out = strings.ReplaceAll(out, o.Tamper[0], o.Tamper[1])
	}
	return base64.StdEncoding.EncodeToString([]byte(out)), nil
}

func (s *SAML) signing() *dsig.SigningContext {
	ks := dsig.TLSCertKeyStore(tls.Certificate{Certificate: [][]byte{s.Cert.Raw}, PrivateKey: s.Key, Leaf: s.Cert})
	ctx := dsig.NewDefaultSigningContext(ks)
	ctx.Canonicalizer = dsig.MakeC14N10ExclusiveCanonicalizerWithPrefixList("")
	if err := ctx.SetSignatureMethod(dsig.RSASHA256SignatureMethod); err != nil {
		panic(err)
	}
	return ctx
}
