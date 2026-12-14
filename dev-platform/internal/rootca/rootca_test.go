// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package rootca

import (
	"bytes"
	"crypto"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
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

// constraintOf is a name constraint that permits the subtrees given, encoded as the rule encodes its own.
func constraintOf(critical bool, subtrees []subtree) pkix.Extension {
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
	return pkix.Extension{Id: oidNameConstraints, Critical: critical, Value: b.BytesOrPanic()}
}

// without is the rule's subtrees with every one of a tag removed.
func without(tag uint8) []subtree {
	return slices.DeleteFunc(ruleSubtrees(), func(s subtree) bool { return s.tag == tag })
}

func ecKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// issued is a root and an intermediate the rule makes for a new key, parsed, with the key.
func issued(t *testing.T) (*x509.Certificate, *x509.Certificate, *ecdsa.PrivateKey) {
	t.Helper()
	key := ecKey(t)
	rootDER, intermediateDER, err := Issue(uid, &key.PublicKey, time.Now())
	must(t, err)
	root, intermediate, err := CheckIssued(rootDER, intermediateDER, &key.PublicKey, uid)
	if err != nil {
		t.Fatalf("the rule refuses the CA it makes: %v", err)
	}
	return root, intermediate, key
}

func TestIssueMakesARootAndAnIntermediateForTheKeyWithTheLimits(t *testing.T) {
	root, intermediate, key := issued(t)
	if !key.PublicKey.Equal(intermediate.PublicKey) || key.PublicKey.Equal(root.PublicKey) {
		t.Error("the intermediate is not for the key, or the root is")
	}
	if owner, ok := Owner(root); !ok || owner != uid {
		t.Errorf("the root's owner: %d %v", owner, ok)
	}
	if _, ok := Owner(intermediate); ok {
		t.Error("the intermediate reads as a root")
	}
	for name, cert := range map[string]*x509.Certificate{"root": root, "intermediate": intermediate} {
		if !cert.PermittedDNSDomainsCritical || !slices.Equal(cert.PermittedDNSDomains, []string{protocol.TopDomain}) {
			t.Errorf("%s's DNS constraint: critical %v, %v", name, cert.PermittedDNSDomainsCritical, cert.PermittedDNSDomains)
		}
		var got, want []string
		for _, r := range cert.PermittedIPRanges {
			got = append(got, r.String())
		}
		for _, r := range protocol.AllowedRanges() {
			want = append(want, r.String())
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s's IP constraint: %v, want %v", name, got, want)
		}
		if years := cert.NotAfter.Sub(cert.NotBefore).Hours() / 24 / 365; years < Lifetime || years > Lifetime+0.1 {
			t.Errorf("%s is valid %.2f years", name, years)
		}
	}
	if root.MaxPathLen != 2 || intermediate.MaxPathLen != 1 {
		t.Errorf("path lengths: root %d, intermediate %d", root.MaxPathLen, intermediate.MaxPathLen)
	}
	if !intermediate.NotAfter.Equal(root.NotAfter) {
		t.Errorf("the intermediate ends %v, the root %v", intermediate.NotAfter, root.NotAfter)
	}
	other, _, _ := issued(t)
	if bytes.Equal(other.Raw, root.Raw) || other.PublicKey.(*ecdsa.PublicKey).Equal(root.PublicKey) {
		t.Error("two roots share a key")
	}
}

// signed signs a certificate of the template under a parent with the parent's key, for a new key it answers.
func signed(t *testing.T, template x509.Certificate, parent *x509.Certificate, parentKey crypto.Signer) (*x509.Certificate, *ecdsa.PrivateKey) {
	t.Helper()
	template.SerialNumber = big.NewInt(time.Now().UnixNano())
	template.NotBefore = time.Now().Add(-time.Hour)
	template.NotAfter = time.Now().Add(time.Hour)
	if template.KeyUsage == 0 {
		template.KeyUsage = x509.KeyUsageDigitalSignature
	}
	key := ecKey(t)
	der, err := x509.CreateCertificate(rand.Reader, &template, parent, &key.PublicKey, parentKey)
	must(t, err)
	cert, err := x509.ParseCertificate(der)
	must(t, err)
	return cert, key
}

func TestTheIntermediateSignsOnlyWithinTheLimit(t *testing.T) {
	root, intermediate, key := issued(t)
	roots := x509.NewCertPool()
	roots.AddCert(root)
	server := []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
	uri := func(text string) []*url.URL {
		u, err := url.Parse(text)
		must(t, err)
		return []*url.URL{u}
	}
	subCA := x509.Certificate{Subject: pkix.Name{CommonName: "a namespace's ACME CA"}, IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	acme, acmeKey := signed(t, subCA, intermediate, key)
	below, belowKey := signed(t, subCA, acme, acmeKey)
	for _, c := range []struct {
		name   string
		leaf   x509.Certificate
		usage  x509.ExtKeyUsage
		ok     bool
		issuer []*x509.Certificate
	}{
		{"a server under .internal", x509.Certificate{DNSNames: []string{"x.dev.internal"}, ExtKeyUsage: server}, x509.ExtKeyUsageServerAuth, true, nil},
		{"a server at a documentation address", x509.Certificate{IPAddresses: []net.IP{net.ParseIP("198.51.100.7")}, ExtKeyUsage: server}, x509.ExtKeyUsageServerAuth, true, nil},
		{"a server at a private address", x509.Certificate{IPAddresses: []net.IP{net.ParseIP("10.20.30.40")}, ExtKeyUsage: server}, x509.ExtKeyUsageServerAuth, true, nil},
		{"a server with a URI under .internal", x509.Certificate{URIs: uri("https://x.dev.internal/"), ExtKeyUsage: server}, x509.ExtKeyUsageServerAuth, true, nil},
		{"a server under a CA below the intermediate", x509.Certificate{DNSNames: []string{"git.dev.internal"}, ExtKeyUsage: server}, x509.ExtKeyUsageServerAuth, true, []*x509.Certificate{acme}},
		{"a server for a public name", x509.Certificate{DNSNames: []string{"example.com"}, ExtKeyUsage: server}, x509.ExtKeyUsageServerAuth, false, nil},
		{"a server for a name ending in internal", x509.Certificate{DNSNames: []string{"internal.example.com"}, ExtKeyUsage: server}, x509.ExtKeyUsageServerAuth, false, nil},
		{"a server at a public address", x509.Certificate{IPAddresses: []net.IP{net.ParseIP("8.8.8.8")}, ExtKeyUsage: server}, x509.ExtKeyUsageServerAuth, false, nil},
		{"a server at an IPv6 address", x509.Certificate{IPAddresses: []net.IP{net.ParseIP("2001:db8::1")}, ExtKeyUsage: server}, x509.ExtKeyUsageServerAuth, false, nil},
		{"a server with only a public URI", x509.Certificate{URIs: uri("https://example.com/"), ExtKeyUsage: server}, x509.ExtKeyUsageServerAuth, false, nil},
		{"a public URI, for any purpose", x509.Certificate{URIs: uri("spiffe://example.com/admin"), ExtKeyUsage: server}, x509.ExtKeyUsageAny, false, nil},
		{"an email address", x509.Certificate{EmailAddresses: []string{"ceo@example.com"}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageEmailProtection}}, x509.ExtKeyUsageEmailProtection, false, nil},
		{"an email address, for any purpose", x509.Certificate{EmailAddresses: []string{"ceo@example.com"}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageEmailProtection}}, x509.ExtKeyUsageAny, false, nil},
		{"an email address under .internal", x509.Certificate{EmailAddresses: []string{"me@x.internal"}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageEmailProtection}}, x509.ExtKeyUsageEmailProtection, false, nil},
		{"a code signer", x509.Certificate{Subject: pkix.Name{Organization: []string{"Example Corp"}, CommonName: "Example Corp Code Signing"}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning}}, x509.ExtKeyUsageCodeSigning, false, nil},
		{"a client by its subject", x509.Certificate{Subject: pkix.Name{CommonName: "admin"}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}, x509.ExtKeyUsageClientAuth, false, nil},
		{"a server certificate used as a client", x509.Certificate{DNSNames: []string{"x.dev.internal"}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}}, x509.ExtKeyUsageClientAuth, false, nil},
		{"a server for a public name under a CA below the intermediate", x509.Certificate{DNSNames: []string{"example.com"}, ExtKeyUsage: server}, x509.ExtKeyUsageServerAuth, false, []*x509.Certificate{acme}},
		{"a server two CAs below the intermediate", x509.Certificate{DNSNames: []string{"x.dev.internal"}, ExtKeyUsage: server}, x509.ExtKeyUsageServerAuth, false, []*x509.Certificate{below, acme}},
	} {
		t.Run(c.name, func(t *testing.T) {
			parent, parentKey := intermediate, crypto.Signer(key)
			intermediates := x509.NewCertPool()
			intermediates.AddCert(intermediate)
			for _, ca := range c.issuer {
				intermediates.AddCert(ca)
			}
			if len(c.issuer) > 0 {
				parent = c.issuer[0]
				parentKey = map[*x509.Certificate]crypto.Signer{acme: acmeKey, below: belowKey}[parent]
			}
			leaf, _ := signed(t, c.leaf, parent, parentKey)
			_, err := leaf.Verify(x509.VerifyOptions{Roots: roots, Intermediates: intermediates, KeyUsages: []x509.ExtKeyUsage{c.usage}})
			if (err == nil) != c.ok {
				t.Errorf("verified %v, want %v (%v)", err == nil, c.ok, err)
			}
		})
	}
}

func TestPublicKeyTakesOnlyAnECDSAP256Key(t *testing.T) {
	spki := func(key any) []byte {
		der, err := x509.MarshalPKIXPublicKey(key)
		must(t, err)
		return der
	}
	p256 := spki(&ecKey(t).PublicKey)
	if key, err := PublicKey(p256); err != nil || !bytes.Equal(spki(key), p256) {
		t.Fatalf("a P-256 key: %v", err)
	}
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	must(t, err)
	edKey, _, err := ed25519.GenerateKey(rand.Reader)
	must(t, err)
	p384, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	must(t, err)
	x25519, err := ecdh.X25519().GenerateKey(rand.Reader)
	must(t, err)
	root, _, _ := issued(t)
	for _, c := range []struct {
		name string
		der  []byte
		want string
	}{
		{"nothing", nil, "not one DER public key"},
		{"bytes that are not a key", []byte("not a key"), "not one DER public key"},
		{"a key with bytes after it", append(slices.Clone(p256), 0), "not one DER public key"},
		{"a certificate", root.Raw, "not one DER public key"},
		{"an RSA key", spki(&rsaKey.PublicKey), "RSA of 2048 bits"},
		{"an Ed25519 key", spki(edKey), "Ed25519"},
		{"a P-384 key", spki(&p384.PublicKey), "ECDSA P-384"},
		{"an X25519 key", spki(x25519.PublicKey()), "ECDH"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := PublicKey(c.der)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want a refusal with %q", err, c.want)
			}
			if invalid := errors.Is(err, ErrNotAKey); invalid != (c.want == "not one DER public key") {
				t.Errorf("errors.Is(ErrNotAKey) = %v", invalid)
			}
		})
	}
}

// caLike is the template of a CA as the rule makes it, for a test to change one thing of.
func caLike(subject pkix.Name, pathLength int) *x509.Certificate {
	return &x509.Certificate{
		SerialNumber:          big.NewInt(7),
		Subject:               subject,
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		MaxPathLen:            pathLength,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		ExtraExtensions:       []pkix.Extension{Constraint()},
	}
}

// chain is a root and an intermediate for key as the rule makes them but for the changes, in DER.
func chain(t *testing.T, key *ecdsa.PrivateKey, changeRoot, changeIntermediate func(c *x509.Certificate)) ([]byte, []byte) {
	t.Helper()
	rootKey := ecKey(t)
	rootTemplate := caLike(Subject(uid), 2)
	rootTemplate.NotAfter = time.Now().Add(2 * time.Hour)
	if changeRoot != nil {
		changeRoot(rootTemplate)
	}
	rootDER, err := x509.CreateCertificate(rand.Reader, rootTemplate, rootTemplate, &rootKey.PublicKey, rootKey)
	must(t, err)
	root, err := x509.ParseCertificate(rootDER)
	must(t, err)
	template := caLike(IntermediateSubject(uid), 1)
	if changeIntermediate != nil {
		changeIntermediate(template)
	}
	der, err := x509.CreateCertificate(rand.Reader, template, root, &key.PublicKey, rootKey)
	must(t, err)
	return rootDER, der
}

func TestCheckIssuedRefusesWhatIsNotTheRulesCA(t *testing.T) {
	key := ecKey(t)
	constraint := func(e pkix.Extension) func(c *x509.Certificate) {
		return func(c *x509.Certificate) { c.ExtraExtensions = []pkix.Extension{e} }
	}
	set := func(change func(c *x509.Certificate)) func(c *x509.Certificate) { return change }
	good, goodIntermediate := chain(t, key, nil, nil)
	if _, _, err := CheckIssued(good, goodIntermediate, &key.PublicKey, uid); err != nil {
		t.Fatalf("the test's own chain: %v", err)
	}
	otherRoot, _ := chain(t, key, nil, nil)
	notSelfSigned := func() []byte {
		template := caLike(Subject(uid), 2)
		signer := ecKey(t)
		der, err := x509.CreateCertificate(rand.Reader, template, template, &ecKey(t).PublicKey, signer)
		must(t, err)
		return der
	}
	cases := []struct {
		name               string
		root, intermediate func(c *x509.Certificate)
		pair               func() ([]byte, []byte)
		want               string
	}{
		{name: "no root", pair: func() ([]byte, []byte) { return nil, goodIntermediate }, want: "the root is not one DER certificate"},
		{name: "two certificates for the intermediate", pair: func() ([]byte, []byte) { return good, slices.Concat(goodIntermediate, goodIntermediate) }, want: "the intermediate is not one DER certificate"},
		{name: "an intermediate without the limit", intermediate: set(func(c *x509.Certificate) { c.ExtraExtensions = nil }), want: "the intermediate has 0 name constraints"},
		{name: "an intermediate whose limit is not critical", intermediate: constraint(constraintOf(false, ruleSubtrees())), want: "not critical"},
		{name: "an intermediate that permits every DNS name", intermediate: constraint(constraintOf(true, append(without(2), subtree{2, nil}))), want: "is not exactly"},
		{name: "an intermediate that permits a public domain too", intermediate: constraint(constraintOf(true, append(ruleSubtrees(), subtree{2, []byte("example.com")}))), want: "is not exactly"},
		{name: "an intermediate without the address limit", intermediate: constraint(constraintOf(true, without(7))), want: "is not exactly"},
		{name: "an intermediate with a public range too", intermediate: constraint(constraintOf(true, append(ruleSubtrees(), ipSubtree("8.8.8.0/24")))), want: "is not exactly"},
		{name: "an intermediate without the email limit", intermediate: constraint(constraintOf(true, without(1))), want: "is not exactly"},
		{name: "an intermediate without the URI limit", intermediate: constraint(constraintOf(true, without(6))), want: "is not exactly"},
		{name: "an intermediate that also limits directory names", intermediate: constraint(withDirectoryName()), want: "critical extension"},
		{name: "an intermediate for every purpose", intermediate: set(func(c *x509.Certificate) { c.ExtKeyUsage = nil }), want: "the intermediate is not limited to server authentication"},
		{name: "an intermediate for clients too", intermediate: set(func(c *x509.Certificate) {
			c.ExtKeyUsage = append(c.ExtKeyUsage, x509.ExtKeyUsageClientAuth)
		}), want: "the intermediate is not limited to server authentication"},
		{name: "an intermediate with an unknown purpose too", intermediate: set(func(c *x509.Certificate) {
			c.UnknownExtKeyUsage = []asn1.ObjectIdentifier{{1, 3, 6, 1, 4, 1, 99999, 2}}
		}), want: "not limited to server authentication"},
		{name: "an intermediate that lets two CAs below it sign", intermediate: set(func(c *x509.Certificate) { c.MaxPathLen = 2 }), want: "the intermediate has the path length 2"},
		{name: "an intermediate without a path length", intermediate: set(func(c *x509.Certificate) { c.MaxPathLen = -1 }), want: "the intermediate has the path length -1"},
		{name: "an intermediate that is not a CA", intermediate: set(func(c *x509.Certificate) { c.IsCA = false; c.MaxPathLen = 0 }), want: "the intermediate is not a CA"},
		{name: "an intermediate that may not sign", intermediate: set(func(c *x509.Certificate) { c.KeyUsage = x509.KeyUsageCRLSign }), want: "may not sign"},
		{name: "an intermediate with an unknown critical extension", intermediate: set(func(c *x509.Certificate) {
			c.ExtraExtensions = append(c.ExtraExtensions, pkix.Extension{Id: asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 99999, 1}, Critical: true, Value: []byte{5, 0}})
		}), want: "critical extension"},
		{name: "an intermediate for another key", pair: func() ([]byte, []byte) { return chain(t, ecKey(t), nil, nil) }, want: "not for the key"},
		{name: "an intermediate another root signed", pair: func() ([]byte, []byte) { return otherRoot, goodIntermediate }, want: "not signed by the root"},
		{name: "an intermediate of another user", intermediate: set(func(c *x509.Certificate) { c.Subject = IntermediateSubject(uid + 1) }), want: "the intermediate is not uid 1000's"},
		{name: "an intermediate valid after the root", intermediate: set(func(c *x509.Certificate) { c.NotAfter = time.Now().Add(3 * time.Hour) }), want: "outside the root's validity"},
		{name: "a root without the limit", root: set(func(c *x509.Certificate) { c.ExtraExtensions = nil }), want: "the root has 0 name constraints"},
		{name: "a root for every purpose", root: set(func(c *x509.Certificate) { c.ExtKeyUsage = nil }), want: "the root is not limited to server authentication"},
		{name: "a root that lets three CAs below it sign", root: set(func(c *x509.Certificate) { c.MaxPathLen = 3 }), want: "the root has the path length 3"},
		{name: "a root of another user", root: set(func(c *x509.Certificate) { c.Subject = Subject(uid + 1) }), want: "the root is not uid 1000's"},
		{name: "a root another key signed", pair: func() ([]byte, []byte) { return notSelfSigned(), goodIntermediate }, want: "the root is not self-signed"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var root, intermediate []byte
			if c.pair != nil {
				root, intermediate = c.pair()
			} else {
				root, intermediate = chain(t, key, c.root, c.intermediate)
			}
			_, _, err := CheckIssued(root, intermediate, &key.PublicKey, uid)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want a refusal with %q", err, c.want)
			}
		})
	}
}

// withDirectoryName is the rule's name constraint with a directory name permitted too.
func withDirectoryName() pkix.Extension {
	dn, err := asn1.Marshal(Subject(uid).ToRDNSequence())
	if err != nil {
		panic(err)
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
	return pkix.Extension{Id: oidNameConstraints, Critical: true, Value: b.BytesOrPanic()}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
