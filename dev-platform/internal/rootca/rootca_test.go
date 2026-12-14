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
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/cryptobyte"
	casn1 "golang.org/x/crypto/cryptobyte/asn1"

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
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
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

// subtree is one permitted subtree of a name constraint: its GeneralName tag and value.
type subtree struct {
	tag   uint8
	value []byte
}

// ruleSubtrees are the rule's permitted subtrees, in its order.
func ruleSubtrees() []subtree {
	out := []subtree{{1, []byte(".internal")}, {2, []byte("internal")}, {6, []byte(".internal")}}
	for _, r := range protocol.AllowedRanges() {
		out = append(out, ipSubtree(r.String()))
	}
	return out
}

func ipSubtree(cidr string) subtree {
	_, n, err := net.ParseCIDR(cidr)
	if err != nil {
		panic(err)
	}
	ip := n.IP
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	return subtree{7, append(slices.Clone([]byte(ip)), n.Mask...)}
}

// withSubtrees is a root whose name constraint permits the subtrees given, encoded as the rule encodes its own.
func withSubtrees(t *testing.T, critical bool, subtrees []subtree) []byte {
	t.Helper()
	var b cryptobyte.Builder
	b.AddASN1(casn1.SEQUENCE, func(b *cryptobyte.Builder) {
		b.AddASN1(casn1.Tag(0).ContextSpecific().Constructed(), func(b *cryptobyte.Builder) {
			for _, s := range subtrees {
				b.AddASN1(casn1.SEQUENCE, func(b *cryptobyte.Builder) {
					b.AddASN1(casn1.Tag(s.tag).ContextSpecific(), func(b *cryptobyte.Builder) { b.AddBytes(s.value) })
				})
			}
		})
	})
	template := rootLike()
	template.ExtraExtensions = []pkix.Extension{{Id: oidNameConstraints, Critical: critical, Value: b.BytesOrPanic()}}
	return selfSigned(t, template)
}

// without is the rule's subtrees with every one of a tag removed.
func without(tag uint8) []subtree {
	return slices.DeleteFunc(ruleSubtrees(), func(s subtree) bool { return s.tag == tag })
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
	server := []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
	uri := func(text string) []*url.URL {
		u, err := url.Parse(text)
		if err != nil {
			t.Fatal(err)
		}
		return []*url.URL{u}
	}
	for _, c := range []struct {
		name  string
		leaf  x509.Certificate
		usage x509.ExtKeyUsage
		ok    bool
	}{
		{"a server under .internal", x509.Certificate{DNSNames: []string{"x.dev.internal"}, ExtKeyUsage: server}, x509.ExtKeyUsageServerAuth, true},
		{"a server at a documentation address", x509.Certificate{IPAddresses: []net.IP{net.ParseIP("198.51.100.7")}, ExtKeyUsage: server}, x509.ExtKeyUsageServerAuth, true},
		{"a server at a private address", x509.Certificate{IPAddresses: []net.IP{net.ParseIP("10.20.30.40")}, ExtKeyUsage: server}, x509.ExtKeyUsageServerAuth, true},
		{"a server with a URI under .internal", x509.Certificate{URIs: uri("https://x.dev.internal/"), ExtKeyUsage: server}, x509.ExtKeyUsageServerAuth, true},
		{"a server for a public name", x509.Certificate{DNSNames: []string{"example.com"}, ExtKeyUsage: server}, x509.ExtKeyUsageServerAuth, false},
		{"a server for a name ending in internal", x509.Certificate{DNSNames: []string{"internal.example.com"}, ExtKeyUsage: server}, x509.ExtKeyUsageServerAuth, false},
		{"a server at a public address", x509.Certificate{IPAddresses: []net.IP{net.ParseIP("8.8.8.8")}, ExtKeyUsage: server}, x509.ExtKeyUsageServerAuth, false},
		{"a server at an IPv6 address", x509.Certificate{IPAddresses: []net.IP{net.ParseIP("2001:db8::1")}, ExtKeyUsage: server}, x509.ExtKeyUsageServerAuth, false},
		{"a server with only a public URI", x509.Certificate{URIs: uri("https://example.com/"), ExtKeyUsage: server}, x509.ExtKeyUsageServerAuth, false},
		{"a public URI, for any purpose", x509.Certificate{URIs: uri("spiffe://example.com/admin"), ExtKeyUsage: server}, x509.ExtKeyUsageAny, false},
		{"an email address", x509.Certificate{EmailAddresses: []string{"ceo@example.com"}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageEmailProtection}}, x509.ExtKeyUsageEmailProtection, false},
		{"an email address, for any purpose", x509.Certificate{EmailAddresses: []string{"ceo@example.com"}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageEmailProtection}}, x509.ExtKeyUsageAny, false},
		{"an email address under .internal", x509.Certificate{EmailAddresses: []string{"me@x.internal"}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageEmailProtection}}, x509.ExtKeyUsageEmailProtection, false},
		{"a code signer", x509.Certificate{Subject: pkix.Name{Organization: []string{"Example Corp"}, CommonName: "Example Corp Code Signing"}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning}}, x509.ExtKeyUsageCodeSigning, false},
		{"a client by its subject", x509.Certificate{Subject: pkix.Name{CommonName: "admin"}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}, x509.ExtKeyUsageClientAuth, false},
		{"a server certificate used as a client", x509.Certificate{DNSNames: []string{"x.dev.internal"}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}}, x509.ExtKeyUsageClientAuth, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			template := c.leaf
			template.SerialNumber = big.NewInt(9)
			template.NotBefore = time.Now().Add(-time.Hour)
			template.NotAfter = time.Now().Add(time.Hour)
			template.KeyUsage = x509.KeyUsageDigitalSignature
			leafKey := ecKey(t)
			leafDER, err := x509.CreateCertificate(rand.Reader, &template, root, &leafKey.PublicKey, key)
			if err != nil {
				t.Fatal(err)
			}
			leaf, err := x509.ParseCertificate(leafDER)
			if err != nil {
				t.Fatal(err)
			}
			_, err = leaf.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{c.usage}})
			if (err == nil) != c.ok {
				t.Errorf("verified %v, want %v (%v)", err == nil, c.ok, err)
			}
		})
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
		{"a root whose limit is not critical", withSubtrees(t, false, ruleSubtrees()), "is not critical"},
		{"a root that permits every DNS name", withSubtrees(t, true, append(without(2), subtree{2, nil})), "is not exactly"},
		{"a root that permits a public domain too", withSubtrees(t, true, append(ruleSubtrees(), subtree{2, []byte("example.com")})), "is not exactly"},
		{"a root with only the DNS limit", withSubtrees(t, true, []subtree{{2, []byte("internal")}}), "is not exactly"},
		{"a root without the address limit", withSubtrees(t, true, without(7)), "is not exactly"},
		{"a root missing a range", withSubtrees(t, true, ruleSubtrees()[:len(ruleSubtrees())-1]), "is not exactly"},
		{"a root with a wider range", withSubtrees(t, true, append(without(7), ipSubtree("0.0.0.0/0"))), "is not exactly"},
		{"a root with a public range too", withSubtrees(t, true, append(ruleSubtrees(), ipSubtree("8.8.8.0/24"))), "is not exactly"},
		{"a root with an IPv6 range too", withSubtrees(t, true, append(ruleSubtrees(), ipSubtree("::/0"))), "is not exactly"},
		{"a root without the email limit", withSubtrees(t, true, without(1)), "is not exactly"},
		{"a root that permits public email addresses too", withSubtrees(t, true, append(ruleSubtrees(), subtree{1, []byte("example.com")})), "is not exactly"},
		{"a root without the URI limit", withSubtrees(t, true, without(6)), "is not exactly"},
		{"a root that permits public URIs too", withSubtrees(t, true, append(ruleSubtrees(), subtree{6, []byte(".example.com")})), "is not exactly"},
		{"a root that also limits directory names", withConstraintAndDirectoryName(t), "critical extension"},
		{"a root for every purpose", selfSigned(t, func() *x509.Certificate { c := rootLike(); c.ExtKeyUsage = nil; return c }()), "not limited to server authentication"},
		{"a root for any purpose", selfSigned(t, func() *x509.Certificate {
			c := rootLike()
			c.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageAny}
			return c
		}()), "not limited to server authentication"},
		{"a root for clients too", selfSigned(t, func() *x509.Certificate {
			c := rootLike()
			c.ExtKeyUsage = append(c.ExtKeyUsage, x509.ExtKeyUsageClientAuth)
			return c
		}()), "not limited to server authentication"},
		{"a root for code signing", selfSigned(t, func() *x509.Certificate {
			c := rootLike()
			c.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning}
			return c
		}()), "not limited to server authentication"},
		{"a root with an unknown purpose too", selfSigned(t, func() *x509.Certificate {
			c := rootLike()
			c.UnknownExtKeyUsage = []asn1.ObjectIdentifier{{1, 3, 6, 1, 4, 1, 99999, 2}}
			return c
		}()), "not limited to server authentication"},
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

// withConstraintAndDirectoryName is a root whose limit is the rule's and a directory name.
func withConstraintAndDirectoryName(t *testing.T) []byte {
	t.Helper()
	dn, err := asn1.Marshal(Subject(uid).ToRDNSequence())
	if err != nil {
		t.Fatal(err)
	}
	var b cryptobyte.Builder
	b.AddASN1(casn1.SEQUENCE, func(b *cryptobyte.Builder) {
		b.AddASN1(casn1.Tag(0).ContextSpecific().Constructed(), func(b *cryptobyte.Builder) {
			for _, s := range ruleSubtrees() {
				b.AddASN1(casn1.SEQUENCE, func(b *cryptobyte.Builder) {
					b.AddASN1(casn1.Tag(s.tag).ContextSpecific(), func(b *cryptobyte.Builder) { b.AddBytes(s.value) })
				})
			}
			b.AddASN1(casn1.SEQUENCE, func(b *cryptobyte.Builder) {
				b.AddASN1(casn1.Tag(4).ContextSpecific().Constructed(), func(b *cryptobyte.Builder) { b.AddBytes(dn) })
			})
		})
	})
	template := rootLike()
	template.ExtraExtensions = []pkix.Extension{{Id: oidNameConstraints, Critical: true, Value: b.BytesOrPanic()}}
	return selfSigned(t, template)
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
