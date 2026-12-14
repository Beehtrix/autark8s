// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Package rootca is the one rule for what a user's root CA may be: the engine builds a root with it, and the network
// daemon checks a root with it before the workstation trusts it.
package rootca

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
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

// Lifetime is how long a root is valid, in years from its making.
const Lifetime = 10

var oidNameConstraints = asn1.ObjectIdentifier{2, 5, 29, 30}

// ErrNotOneCertificate: what was sent is not one DER certificate and nothing else.
var ErrNotOneCertificate = errors.New("not one DER certificate")

// Constraint is the critical name constraint of every root: DNS names under the top domain, the allowed ranges, and
// email addresses and URIs only at hosts under the top domain.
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

const commonNamePrefix = "autark8s-dev root CA of uid "

// Subject is the subject of uid's root, which says whose it is.
func Subject(uid uint32) pkix.Name {
	return pkix.Name{Organization: []string{"autark8s-dev"}, CommonName: commonNamePrefix + strconv.FormatUint(uint64(uid), 10)}
}

// Owner is the user whose root a certificate's subject says it is, if it says so.
func Owner(cert *x509.Certificate) (uint32, bool) {
	id, ok := strings.CutPrefix(cert.Subject.CommonName, commonNamePrefix)
	if !ok {
		return 0, false
	}
	uid, err := strconv.ParseUint(id, 10, 32)
	if err != nil || !bytes.Equal(cert.RawSubject, RawSubject(uint32(uid))) {
		return 0, false
	}
	return uint32(uid), true
}

// RawSubject is Subject(uid) as a certificate holds it.
func RawSubject(uid uint32) []byte {
	raw, err := asn1.Marshal(Subject(uid).ToRDNSequence())
	if err != nil {
		panic(err)
	}
	return raw
}

// New makes uid's root, valid from an hour before now, with its key.
func New(uid uint32, now time.Time) ([]byte, *ecdsa.PrivateKey, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, nil, err
	}
	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               Subject(uid),
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.AddDate(Lifetime, 0, 0),
		IsCA:                  true,
		BasicConstraintsValid: true,
		MaxPathLen:            1,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		ExtraExtensions:       []pkix.Extension{Constraint()},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	return der, key, nil
}

// Check holds a certificate, in DER, to the rule for uid's root, and answers it parsed. A failure wraps
// ErrNotOneCertificate when it is not one certificate; any other failure says which part of the rule it breaks.
func Check(der []byte, uid uint32) (*x509.Certificate, error) {
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotOneCertificate, err)
	}
	if !cert.BasicConstraintsValid || !cert.IsCA {
		return nil, errors.New("the certificate is not a CA")
	}
	if cert.KeyUsage&x509.KeyUsageCertSign == 0 {
		return nil, errors.New("the certificate may not sign certificates")
	}
	if len(cert.ExtKeyUsage) != 1 || cert.ExtKeyUsage[0] != x509.ExtKeyUsageServerAuth || len(cert.UnknownExtKeyUsage) != 0 {
		return nil, errors.New("the certificate is not limited to server authentication")
	}
	if !bytes.Equal(cert.RawIssuer, cert.RawSubject) || cert.CheckSignatureFrom(cert) != nil {
		return nil, errors.New("the certificate is not self-signed")
	}
	if key, ok := cert.PublicKey.(*ecdsa.PublicKey); !ok || key.Curve != elliptic.P256() {
		return nil, errors.New("the certificate's key is not ECDSA P-256")
	}
	if len(cert.UnhandledCriticalExtensions) != 0 {
		return nil, errors.New("the certificate has a critical extension this rule does not know")
	}
	var constraints []pkix.Extension
	for _, e := range cert.Extensions {
		if e.Id.Equal(oidNameConstraints) {
			constraints = append(constraints, e)
		}
	}
	switch want := Constraint(); {
	case len(constraints) == 0:
		return nil, errors.New("the certificate has no name constraint")
	case len(constraints) > 1:
		return nil, errors.New("the certificate has more than one name constraint")
	case !constraints[0].Critical:
		return nil, errors.New("the certificate's name constraint is not critical")
	case !bytes.Equal(constraints[0].Value, want.Value):
		return nil, fmt.Errorf("the certificate's name constraint is not exactly names under .%s and the private and documentation ranges", protocol.TopDomain)
	}
	if owner, ok := Owner(cert); !ok || owner != uid {
		return nil, fmt.Errorf("the certificate is not the root of uid %d: its subject is %q", uid, cert.Subject.String())
	}
	return cert, nil
}
