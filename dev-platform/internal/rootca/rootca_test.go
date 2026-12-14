// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package rootca

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

const uid = 1000

func mustNew(t *testing.T) ([]byte, *ecdsa.PrivateKey) {
	t.Helper()
	der, key, err := New(uid, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return der, key
}

// rootLike is the template of a root as the rule makes it, for a test to change one thing of.
func rootLike() *x509.Certificate {
	return &x509.Certificate{
		SerialNumber:          big.NewInt(7),
		Subject:               Subject(uid),
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		ExtraExtensions:       []pkix.Extension{Constraint()},
	}
}

func ecKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// selfSigned signs a template with a new key of its own.
func selfSigned(t *testing.T, template *x509.Certificate) []byte {
	t.Helper()
	key := ecKey(t)
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return der
}

func ranges(t *testing.T, texts ...string) []*net.IPNet {
	t.Helper()
	var out []*net.IPNet
	for _, text := range texts {
		_, n, err := net.ParseCIDR(text)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, n)
	}
	return out
}

func allowed(t *testing.T) []*net.IPNet {
	t.Helper()
	var texts []string
	for _, r := range protocol.AllowedRanges() {
		texts = append(texts, r.String())
	}
	return ranges(t, texts...)
}

// withConstraint is a root whose name constraint Go builds from the fields set by change.
func withConstraint(t *testing.T, change func(c *x509.Certificate)) []byte {
	t.Helper()
	template := rootLike()
	template.ExtraExtensions = nil
	template.PermittedDNSDomainsCritical = true
	template.PermittedDNSDomains = []string{protocol.TopDomain}
	template.PermittedIPRanges = allowed(t)
	change(template)
	return selfSigned(t, template)
}

func TestNewMakesARootThatPassesTheRuleAndCarriesTheLimit(t *testing.T) {
	der, key := mustNew(t)
	cert, err := Check(der, uid)
	if err != nil {
		t.Fatalf("the rule refuses the root it makes: %v", err)
	}
	if !cert.PermittedDNSDomainsCritical || !slices.Equal(cert.PermittedDNSDomains, []string{protocol.TopDomain}) {
		t.Errorf("DNS constraint: critical %v, %v", cert.PermittedDNSDomainsCritical, cert.PermittedDNSDomains)
	}
	var got []string
	for _, r := range cert.PermittedIPRanges {
		got = append(got, r.String())
	}
	var want []string
	for _, r := range protocol.AllowedRanges() {
		want = append(want, r.String())
	}
	if !slices.Equal(got, want) {
		t.Errorf("IP constraint: %v, want %v", got, want)
	}
	if len(cert.ExcludedDNSDomains)+len(cert.ExcludedIPRanges)+len(cert.PermittedEmailAddresses)+len(cert.PermittedURIDomains) != 0 {
		t.Errorf("the root has other constraints: %+v", cert)
	}
	if !cert.PublicKey.(*ecdsa.PublicKey).Equal(key.Public()) {
		t.Error("the key is not the root's")
	}
	if years := cert.NotAfter.Sub(cert.NotBefore).Hours() / 24 / 365; years < Lifetime || years > Lifetime+0.1 {
		t.Errorf("the root is valid %.2f years", years)
	}
}

func TestARootTheRuleMakesSignsOnlyWithinTheLimit(t *testing.T) {
	der, key := mustNew(t)
	root, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(root)
	leaf := func(dns string, ip string) *x509.Certificate {
		template := &x509.Certificate{SerialNumber: big.NewInt(9), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
			KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
		if dns != "" {
			template.DNSNames = []string{dns}
		}
		if ip != "" {
			template.IPAddresses = []net.IP{net.ParseIP(ip)}
		}
		leafKey := ecKey(t)
		leafDER, err := x509.CreateCertificate(rand.Reader, template, root, &leafKey.PublicKey, key)
		if err != nil {
			t.Fatal(err)
		}
		cert, err := x509.ParseCertificate(leafDER)
		if err != nil {
			t.Fatal(err)
		}
		return cert
	}
	for _, c := range []struct {
		dns, ip string
		ok      bool
	}{
		{"x.dev.internal", "", true},
		{"", "198.51.100.7", true},
		{"", "10.20.30.40", true},
		{"example.com", "", false},
		{"internal.example.com", "", false},
		{"", "8.8.8.8", false},
		{"", "2001:db8::1", false},
	} {
		_, err := leaf(c.dns, c.ip).Verify(x509.VerifyOptions{Roots: roots})
		if (err == nil) != c.ok {
			t.Errorf("a leaf for %q %q: verified %v, want %v (%v)", c.dns, c.ip, err == nil, c.ok, err)
		}
	}
}

func TestCheckRefusesWhatIsNotTheRulesRoot(t *testing.T) {
	good, _ := mustNew(t)
	key := ecKey(t)
	notSelf := func() []byte {
		other := ecKey(t)
		template := rootLike()
		der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, other)
		if err != nil {
			t.Fatal(err)
		}
		return der
	}
	rsaRoot := func() []byte {
		k, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatal(err)
		}
		template := rootLike()
		der, err := x509.CreateCertificate(rand.Reader, template, template, k.Public(), crypto.Signer(k))
		if err != nil {
			t.Fatal(err)
		}
		return der
	}
	for _, c := range []struct {
		name string
		der  []byte
		want string
	}{
		{"nothing", nil, "not one DER certificate"},
		{"two certificates", append(slices.Clone(good), good...), "not one DER certificate"},
		{"PEM, not DER", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: good}), "not one DER certificate"},
		{"a root without the limit", selfSigned(t, func() *x509.Certificate { c := rootLike(); c.ExtraExtensions = nil; return c }()), "has no name constraint"},
		{"a root whose limit is not critical", withConstraint(t, func(c *x509.Certificate) { c.PermittedDNSDomainsCritical = false }), "is not critical"},
		{"a root that permits every DNS name", withConstraint(t, func(c *x509.Certificate) { c.PermittedDNSDomains = []string{""} }), "is not exactly"},
		{"a root that permits a public domain too", withConstraint(t, func(c *x509.Certificate) { c.PermittedDNSDomains = []string{"internal", "example.com"} }), "is not exactly"},
		{"a root with only the DNS limit", withConstraint(t, func(c *x509.Certificate) { c.PermittedIPRanges = nil }), "is not exactly"},
		{"a root missing a range", withConstraint(t, func(c *x509.Certificate) { c.PermittedIPRanges = c.PermittedIPRanges[1:] }), "is not exactly"},
		{"a root with a wider range", withConstraint(t, func(c *x509.Certificate) { c.PermittedIPRanges = ranges(t, "0.0.0.0/0") }), "is not exactly"},
		{"a root with a public range too", withConstraint(t, func(c *x509.Certificate) {
			c.PermittedIPRanges = append(c.PermittedIPRanges, ranges(t, "8.8.8.0/24")...)
		}), "is not exactly"},
		{"a root with an IPv6 range too", withConstraint(t, func(c *x509.Certificate) { c.PermittedIPRanges = append(c.PermittedIPRanges, ranges(t, "::/0")...) }), "is not exactly"},
		{"a root that also limits URIs", withConstraint(t, func(c *x509.Certificate) { c.PermittedURIDomains = []string{".internal"} }), "is not exactly"},
		{"a root with the limit twice", selfSigned(t, func() *x509.Certificate {
			c := rootLike()
			c.ExtraExtensions = append(c.ExtraExtensions, Constraint())
			return c
		}()), "not one DER certificate"},
		{"a certificate that is not a CA", selfSigned(t, func() *x509.Certificate { c := rootLike(); c.IsCA = false; return c }()), "is not a CA"},
		{"a CA that may not sign", selfSigned(t, func() *x509.Certificate { c := rootLike(); c.KeyUsage = x509.KeyUsageCRLSign; return c }()), "may not sign"},
		{"a certificate another key signed", notSelf(), "is not self-signed"},
		{"a root with an RSA key", rsaRoot(), "is not ECDSA P-256"},
		{"a root with an unknown critical extension", selfSigned(t, func() *x509.Certificate {
			c := rootLike()
			c.ExtraExtensions = append(c.ExtraExtensions, pkix.Extension{Id: asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 99999, 1}, Critical: true, Value: []byte{5, 0}})
			return c
		}()), "critical extension"},
		{"another user's root", func() []byte { der, _, err := New(uid+1, time.Now()); must(t, err); return der }(), "is not the root of uid 1000"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := Check(c.der, uid)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want a refusal with %q", err, c.want)
			}
			if one := errors.Is(err, ErrNotOneCertificate); one != (c.want == "not one DER certificate") {
				t.Errorf("errors.Is(ErrNotOneCertificate) = %v", one)
			}
		})
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
