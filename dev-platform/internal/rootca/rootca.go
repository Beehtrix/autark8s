// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Package rootca is the one rule for a user's CA: the network daemon makes the user's root and the engine's intermediate
// with it, and the engine checks the two it receives with it.
package rootca

import (
	"bytes"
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
	"fmt"
	"math/big"
	"net"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/cryptobyte"
	casn1 "golang.org/x/crypto/cryptobyte/asn1"

	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

// Lifetime is how long a root and its intermediate are valid, in years from their making.
const Lifetime = 10

// The root's path length lets the intermediate and one CA below it sign; the intermediate's, one CA below it.
const (
	rootPathLength         = 2
	intermediatePathLength = 1
)

var oidNameConstraints = asn1.ObjectIdentifier{2, 5, 29, 30}

// ErrNotAKey: what was sent is not one DER public key and nothing else.
var ErrNotAKey = errors.New("not one DER public key")

// Constraint is the critical name constraint of every root and intermediate: DNS names under the top domain, the
// allowed ranges, and email addresses and URIs only at hosts under the top domain.
func Constraint() pkix.Extension {
	var b cryptobyte.Builder
	name := func(b *cryptobyte.Builder, tag uint8, value string) {
		b.AddASN1(casn1.SEQUENCE, func(b *cryptobyte.Builder) {
			b.AddASN1(casn1.Tag(tag).ContextSpecific(), func(b *cryptobyte.Builder) { b.AddBytes([]byte(value)) })
		})
	}
	b.AddASN1(casn1.SEQUENCE, func(b *cryptobyte.Builder) {
		b.AddASN1(casn1.Tag(0).ContextSpecific().Constructed(), func(b *cryptobyte.Builder) {
			name(b, 1, "."+protocol.TopDomain)
			name(b, 2, protocol.TopDomain)
			name(b, 6, "."+protocol.TopDomain)
			for _, r := range protocol.AllowedRanges() {
				b.AddASN1(casn1.SEQUENCE, func(b *cryptobyte.Builder) {
					b.AddASN1(casn1.Tag(7).ContextSpecific(), func(b *cryptobyte.Builder) {
						address := r.Masked().Addr().As4()
						b.AddBytes(address[:])
						b.AddBytes(net.CIDRMask(r.Bits(), 32))
					})
				})
			}
		})
	})
	return pkix.Extension{Id: oidNameConstraints, Critical: true, Value: b.BytesOrPanic()}
}

const rootNamePrefix = "autark8s-dev root CA of uid "

// Subject is the subject of uid's root, which says whose it is.
func Subject(uid uint32) pkix.Name {
	return pkix.Name{Organization: []string{"autark8s-dev"}, CommonName: rootNamePrefix + strconv.FormatUint(uint64(uid), 10)}
}

// IntermediateSubject is the subject of the intermediate under uid's root: the engine's CA.
func IntermediateSubject(uid uint32) pkix.Name {
	return pkix.Name{Organization: []string{"autark8s-dev"}, CommonName: "autark8s-dev CA of uid " + strconv.FormatUint(uint64(uid), 10)}
}

// Owner is the user whose root a certificate's subject says it is, if it says so.
func Owner(cert *x509.Certificate) (uint32, bool) {
	id, ok := strings.CutPrefix(cert.Subject.CommonName, rootNamePrefix)
	if !ok {
		return 0, false
	}
	uid, err := strconv.ParseUint(id, 10, 32)
	if err != nil || !bytes.Equal(cert.RawSubject, rawName(Subject(uint32(uid)))) {
		return 0, false
	}
	return uint32(uid), true
}

func rawName(name pkix.Name) []byte {
	raw, err := asn1.Marshal(name.ToRDNSequence())
	if err != nil {
		panic(err)
	}
	return raw
}

// PublicKey reads the key an intermediate is asked for: a DER SubjectPublicKeyInfo of an ECDSA P-256 key. A failure
// wraps ErrNotAKey when it is not one key; any other failure names the key's type, which the rule does not take.
func PublicKey(der []byte) (*ecdsa.PublicKey, error) {
	key, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotAKey, err)
	}
	if ec, ok := key.(*ecdsa.PublicKey); ok && ec.Curve == elliptic.P256() {
		return ec, nil
	}
	return nil, fmt.Errorf("the key is %s, and only ECDSA P-256 keys are taken", keyType(key))
}

func keyType(key any) string {
	switch k := key.(type) {
	case *rsa.PublicKey:
		return fmt.Sprintf("RSA of %d bits", k.N.BitLen())
	case *ecdsa.PublicKey:
		return "ECDSA " + k.Curve.Params().Name
	case ed25519.PublicKey:
		return "Ed25519"
	case *ecdh.PublicKey:
		return "an ECDH key"
	}
	return fmt.Sprintf("%T", key)
}

// Issue makes uid's root with a key that never leaves this function, and signs with it one intermediate CA for key.
func Issue(uid uint32, key *ecdsa.PublicKey, now time.Time) (root, intermediate []byte, err error) {
	rootKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	rootTemplate, err := caTemplate(Subject(uid), rootPathLength, now)
	if err != nil {
		return nil, nil, err
	}
	if root, err = x509.CreateCertificate(rand.Reader, rootTemplate, rootTemplate, &rootKey.PublicKey, rootKey); err != nil {
		return nil, nil, err
	}
	parent, err := x509.ParseCertificate(root)
	if err != nil {
		return nil, nil, err
	}
	template, err := caTemplate(IntermediateSubject(uid), intermediatePathLength, now)
	if err != nil {
		return nil, nil, err
	}
	if intermediate, err = x509.CreateCertificate(rand.Reader, template, parent, key, rootKey); err != nil {
		return nil, nil, err
	}
	return root, intermediate, nil
}

// caTemplate is a CA of the rule: for server authentication, under the name constraint, valid from an hour before now.
func caTemplate(subject pkix.Name, pathLength int, now time.Time) (*x509.Certificate, error) {
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, err
	}
	return &x509.Certificate{
		SerialNumber:          serial,
		Subject:               subject,
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.AddDate(Lifetime, 0, 0),
		IsCA:                  true,
		BasicConstraintsValid: true,
		MaxPathLen:            pathLength,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		ExtraExtensions:       []pkix.Extension{Constraint()},
	}, nil
}

// CheckIssued holds a root and an intermediate, in DER, to the rule for uid's and for key, and answers them parsed:
// the root is uid's and self-signed, the intermediate is for key and signed by the root, and both carry the limits.
func CheckIssued(rootDER, intermediateDER []byte, key *ecdsa.PublicKey, uid uint32) (root, intermediate *x509.Certificate, err error) {
	if root, err = x509.ParseCertificate(rootDER); err != nil {
		return nil, nil, fmt.Errorf("the root is not one DER certificate: %v", err)
	}
	if intermediate, err = x509.ParseCertificate(intermediateDER); err != nil {
		return nil, nil, fmt.Errorf("the intermediate is not one DER certificate: %v", err)
	}
	if err := checkLimits(root, rootPathLength); err != nil {
		return nil, nil, fmt.Errorf("the root %w", err)
	}
	if err := checkLimits(intermediate, intermediatePathLength); err != nil {
		return nil, nil, fmt.Errorf("the intermediate %w", err)
	}
	switch owner, ok := Owner(root); {
	case !ok || owner != uid:
		return nil, nil, fmt.Errorf("the root is not uid %d's: its subject is %q", uid, root.Subject.String())
	case !bytes.Equal(root.RawIssuer, root.RawSubject) || root.CheckSignatureFrom(root) != nil:
		return nil, nil, errors.New("the root is not self-signed")
	case !bytes.Equal(intermediate.RawSubject, rawName(IntermediateSubject(uid))):
		return nil, nil, fmt.Errorf("the intermediate is not uid %d's: its subject is %q", uid, intermediate.Subject.String())
	case !bytes.Equal(intermediate.RawIssuer, root.RawSubject) || intermediate.CheckSignatureFrom(root) != nil:
		return nil, nil, errors.New("the intermediate is not signed by the root")
	case !key.Equal(intermediate.PublicKey):
		return nil, nil, errors.New("the intermediate is not for the key it was asked for")
	case intermediate.NotBefore.Before(root.NotBefore) || intermediate.NotAfter.After(root.NotAfter):
		return nil, nil, errors.New("the intermediate is valid outside the root's validity")
	}
	return root, intermediate, nil
}

// checkLimits says which limit of the rule a CA lacks: a CA that signs certificates, for server authentication only,
// with the exact critical name constraint and the path length, and no critical extension the rule does not know.
func checkLimits(cert *x509.Certificate, pathLength int) error {
	switch {
	case !cert.BasicConstraintsValid || !cert.IsCA:
		return errors.New("is not a CA")
	case cert.KeyUsage&x509.KeyUsageCertSign == 0:
		return errors.New("may not sign certificates")
	case cert.MaxPathLen != pathLength:
		return fmt.Errorf("has the path length %d, not %d", cert.MaxPathLen, pathLength)
	case len(cert.ExtKeyUsage) != 1 || cert.ExtKeyUsage[0] != x509.ExtKeyUsageServerAuth || len(cert.UnknownExtKeyUsage) != 0:
		return errors.New("is not limited to server authentication")
	case len(cert.UnhandledCriticalExtensions) != 0:
		return errors.New("has a critical extension this rule does not know")
	}
	var constraints []pkix.Extension
	for _, e := range cert.Extensions {
		if e.Id.Equal(oidNameConstraints) {
			constraints = append(constraints, e)
		}
	}
	switch want := Constraint(); {
	case len(constraints) != 1:
		return fmt.Errorf("has %d name constraints, not one", len(constraints))
	case !constraints[0].Critical:
		return errors.New("has a name constraint that is not critical")
	case !bytes.Equal(constraints[0].Value, want.Value):
		return fmt.Errorf("has a name constraint that is not exactly names under .%s and the private and documentation ranges", protocol.TopDomain)
	}
	return nil
}
