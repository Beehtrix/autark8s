// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package main

import (
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// purposeCase is one leaf and how each verifier is asked about it; Java is asked for goUsage, and for email with its
// generic check.
type purposeCase struct {
	name    string
	leaf    x509.Certificate
	goUsage string
	goName  string
	openssl []string
	gnutls  []string
	nss     string
	accept  bool
}

const (
	oidServer   = "1.3.6.1.5.5.7.3.1"
	oidClient   = "1.3.6.1.5.5.7.3.2"
	oidCodeSign = "1.3.6.1.5.5.7.3.3"
	oidEmail    = "1.3.6.1.5.5.7.3.4"
)

// knownGaps are the verifiers and leaves the limits on the root and the intermediate do not close, each counted as
// left, not failed: OpenSSL does not check a CA's purpose for code signing, which Debian's single bundle exposes; Java
// does not check a CA's purpose at all, and holds a subject to the DNS limit only when it reads as a DNS name; an older
// GnuTLS ignores a URI limit.
var knownGaps = map[string]bool{"openssl codesign": true, "java codesign": true, "java client-name": true, "java client-internal": true, "gnutls uri": true}

func purposeCases() []purposeCase {
	server := []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
	public, _ := url.Parse("https://example.com/")
	return []purposeCase{
		{name: "ok-dns", leaf: x509.Certificate{DNSNames: []string{"x.ca-live.internal"}, ExtKeyUsage: server}, goUsage: "server", goName: "x.ca-live.internal",
			openssl: []string{"-purpose", "sslserver", "-verify_hostname", "x.ca-live.internal"}, gnutls: []string{"--verify-hostname", "x.ca-live.internal", "--verify-purpose", oidServer}, nss: "V", accept: true},
		{name: "ok-ip", leaf: x509.Certificate{IPAddresses: []net.IP{net.ParseIP("198.51.100.7")}, ExtKeyUsage: server}, goUsage: "server", goName: "198.51.100.7",
			openssl: []string{"-purpose", "sslserver", "-verify_ip", "198.51.100.7"}, gnutls: []string{"--verify-purpose", oidServer}, nss: "V", accept: true},
		{name: "bad-dns", leaf: x509.Certificate{DNSNames: []string{"example.com"}, ExtKeyUsage: server}, goUsage: "server", goName: "example.com",
			openssl: []string{"-purpose", "sslserver", "-verify_hostname", "example.com"}, gnutls: []string{"--verify-hostname", "example.com", "--verify-purpose", oidServer}, nss: "V"},
		{name: "bad-ip", leaf: x509.Certificate{IPAddresses: []net.IP{net.ParseIP("8.8.8.8")}, ExtKeyUsage: server}, goUsage: "server", goName: "8.8.8.8",
			openssl: []string{"-purpose", "sslserver", "-verify_ip", "8.8.8.8"}, gnutls: []string{"--verify-purpose", oidServer}, nss: "V"},
		{name: "email", leaf: x509.Certificate{Subject: pkix.Name{CommonName: "Alice"}, EmailAddresses: []string{"ceo@example.com"}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageEmailProtection}},
			goUsage: "email", openssl: []string{"-purpose", "smimesign", "-verify_email", "ceo@example.com"}, gnutls: []string{"--verify-email", "ceo@example.com", "--verify-purpose", oidEmail}, nss: "S"},
		{name: "codesign", leaf: x509.Certificate{Subject: pkix.Name{Organization: []string{"Example Corp"}, CommonName: "Example Corp Code Signing"}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning}},
			goUsage: "codesign", openssl: []string{"-purpose", "codesign"}, gnutls: []string{"--verify-purpose", oidCodeSign}, nss: "J"},
		{name: "client", leaf: x509.Certificate{Subject: pkix.Name{CommonName: "admin"}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}},
			goUsage: "client", openssl: []string{"-purpose", "sslclient"}, gnutls: []string{"--verify-purpose", oidClient}, nss: "C"},
		{name: "client-name", leaf: x509.Certificate{Subject: pkix.Name{CommonName: "Example Admin"}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}},
			goUsage: "client", openssl: []string{"-purpose", "sslclient"}, gnutls: []string{"--verify-purpose", oidClient}, nss: "C"},
		{name: "client-internal", leaf: x509.Certificate{DNSNames: []string{"x.ca-live.internal"}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}},
			goUsage: "client", openssl: []string{"-purpose", "sslclient"}, gnutls: []string{"--verify-purpose", oidClient}, nss: "C"},
		{name: "uri", leaf: x509.Certificate{URIs: []*url.URL{public}, ExtKeyUsage: server}, goUsage: "server",
			openssl: []string{"-purpose", "sslserver"}, gnutls: []string{"--verify-purpose", oidServer}, nss: "V"},
	}
}

// bundleFor is the bundle of the system trust store a verifier of a purpose reads: Fedora's per purpose, or Debian's one.
func bundleFor(purpose string) string {
	const fedora = "/etc/pki/ca-trust/extracted/pem/"
	if _, err := os.Stat(fedora); err != nil {
		return "/etc/ssl/certs/ca-certificates.crt"
	}
	switch purpose {
	case "email":
		return fedora + "email-ca-bundle.pem"
	case "codesign":
		return fedora + "objsign-ca-bundle.pem"
	}
	return fedora + "tls-ca-bundle.pem"
}

// purposeProof signs each case's leaf with the intermediate, and checks that OpenSSL, GnuTLS, NSS (where p11-kit serves
// the store), a new Go program and Java accept the ok- leaves and refuse the others, against the system trust store and
// given the intermediate. A known gap that accepts is counted as left, not failed.
func purposeProof(signer ca) (passed, failed, left int) {
	dir, err := os.MkdirTemp("", "ca-live-leaves.")
	if err != nil {
		fmt.Printf("FAIL  a folder for the leaves: %v\n", err)
		return 0, 1, 0
	}
	defer os.RemoveAll(dir)
	intermediate := filepath.Join(dir, "intermediate.pem")
	if err := os.WriteFile(intermediate, pemOf(signer.intermediate.Raw), 0o644); err != nil {
		fmt.Printf("FAIL  writing the intermediate: %v\n", err)
		return 0, 1, 0
	}
	java := newJava(signer, dir)
	if java != nil {
		fmt.Printf("      Java: %s, trust store %s\n", java.version, java.store)
	}
	nssDB := nssDatabase(dir)
	if nssDB != "" {
		_ = exec.Command("certutil", "-A", "-d", "sql:"+nssDB, "-n", "intermediate", "-t", ",,", "-a", "-i", intermediate).Run()
	}
	for _, c := range purposeCases() {
		file := filepath.Join(dir, c.name+".pem")
		if err := signLeaf(c.leaf, signer, file); err != nil {
			fmt.Printf("FAIL  signing the %s leaf: %v\n", c.name, err)
			failed++
			continue
		}
		chain := filepath.Join(dir, c.name+"-chain.pem")
		leafPEM, _ := os.ReadFile(file)
		_ = os.WriteFile(chain, slices.Concat(leafPEM, pemOf(signer.intermediate.Raw)), 0o644)
		results := map[string]bool{}
		self, _ := os.Executable()
		goArgs := []string{"verify", file, intermediate, c.goUsage}
		if c.goName != "" {
			goArgs = append(goArgs, c.goName)
		}
		results["go"] = exec.Command(self, goArgs...).Run() == nil
		if _, err := exec.LookPath("openssl"); err == nil {
			args := append([]string{"verify", "-no-CApath", "-CAfile", bundleFor(c.goUsage), "-untrusted", intermediate}, c.openssl...)
			out, _ := exec.Command("openssl", append(args, file)...).CombinedOutput()
			results["openssl"] = strings.HasSuffix(strings.TrimSpace(string(out)), ": OK")
		}
		if _, err := exec.LookPath("certtool"); err == nil {
			out, _ := exec.Command("certtool", append([]string{"--verify", "--load-ca-certificate", bundleFor(c.goUsage), "--infile", chain}, c.gnutls...)...).CombinedOutput()
			results["gnutls"] = strings.Contains(string(out), "Chain verification output: Verified")
		}
		if nssDB != "" {
			_ = exec.Command("certutil", "-A", "-d", "sql:"+nssDB, "-n", c.name, "-t", ",,", "-a", "-i", file).Run()
			out, _ := exec.Command("certutil", "-V", "-d", "sql:"+nssDB, "-n", c.name, "-u", c.nss).CombinedOutput()
			results["nss"] = strings.Contains(string(out), "certificate is valid")
		}
		if java != nil {
			err := java.run("verify", c.goUsage, file, intermediate)
			results["java"] = err == nil
			if err != nil {
				fmt.Printf("      java: %v\n", err)
			}
		}
		for _, verifier := range []string{"openssl", "gnutls", "nss", "go", "java"} {
			accepted, tried := results[verifier]
			if !tried {
				continue
			}
			what := fmt.Sprintf("%s %s the %s leaf", verifier, verb(c.accept), c.name)
			switch {
			case accepted == c.accept:
				passed++
				fmt.Printf("ok    %s\n", what)
			case accepted && knownGaps[verifier+" "+c.name]:
				left++
				fmt.Printf("left  %s accepts the %s leaf: a known gap\n", verifier, c.name)
			default:
				failed++
				fmt.Printf("FAIL  %s\n", what)
			}
		}
	}
	return passed, failed, left
}

func pemOf(der []byte) []byte { return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}) }

// nssDatabase is an NSS database in dir that reads the system trust store through p11-kit, or "" without one.
func nssDatabase(dir string) string {
	const module = "/usr/lib64/pkcs11/p11-kit-trust.so"
	if _, err := exec.LookPath("certutil"); err != nil {
		return ""
	}
	if _, err := os.Stat(module); err != nil {
		return ""
	}
	db := filepath.Join(dir, "nss")
	if err := os.Mkdir(db, 0o700); err != nil {
		return ""
	}
	if exec.Command("certutil", "-N", "-d", "sql:"+db, "--empty-password").Run() != nil ||
		exec.Command("modutil", "-dbdir", "sql:"+db, "-force", "-add", "p11-kit-trust", "-libfile", module).Run() != nil {
		return ""
	}
	return db
}

// signLeaf signs a leaf of the template with the intermediate, for a throwaway key it does not keep, and writes it as PEM.
func signLeaf(template x509.Certificate, signer ca, file string) error {
	template.SerialNumber = big.NewInt(time.Now().UnixNano())
	template.NotBefore = time.Now().Add(-time.Hour)
	template.NotAfter = time.Now().Add(time.Hour)
	template.KeyUsage = x509.KeyUsageDigitalSignature
	der, err := x509.CreateCertificate(rand.Reader, &template, signer.intermediate, &newKey().PublicKey, signer.key)
	if err != nil {
		return err
	}
	return os.WriteFile(file, pemOf(der), 0o644)
}

// purposes runs purposeProof with the CA in the engine's record, and fails on a failed check.
func purposes(record string) error {
	signer, err := recordCA(record)
	if err != nil {
		return err
	}
	passed, failed, left := purposeProof(signer)
	fmt.Printf("%d passed, %d failed, %d known gaps left\n", passed, failed, left)
	if failed > 0 {
		return fmt.Errorf("%d checks failed", failed)
	}
	return nil
}

// verify verifies a PEM leaf and its intermediate with Go against the system's roots, for a purpose and, when given, a
// DNS name or address.
func verify(args []string) error {
	var certs []*x509.Certificate
	for _, file := range args[:2] {
		data, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		block, _ := pem.Decode(data)
		if block == nil {
			return errors.New("no PEM certificate")
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return err
		}
		certs = append(certs, cert)
	}
	usages := map[string]x509.ExtKeyUsage{"server": x509.ExtKeyUsageServerAuth, "client": x509.ExtKeyUsageClientAuth,
		"email": x509.ExtKeyUsageEmailProtection, "codesign": x509.ExtKeyUsageCodeSigning}
	usage, ok := usages[args[2]]
	if !ok {
		return fmt.Errorf("no purpose %q", args[2])
	}
	roots, err := x509.SystemCertPool()
	if err != nil {
		return err
	}
	intermediates := x509.NewCertPool()
	intermediates.AddCert(certs[1])
	opts := x509.VerifyOptions{Roots: roots, Intermediates: intermediates, KeyUsages: []x509.ExtKeyUsage{usage}}
	if len(args) == 4 {
		opts.DNSName = args[3]
	}
	_, err = certs[0].Verify(opts)
	return err
}

// java is the Java probe, with the trust store it reads.
type java struct {
	binary, probe, store, hosts, version string
}

// newJava is the Java probe named by CA_JAVA and CA_PROBE, or nil when they are not set. A scratch store holds only
// the root under proof, written in dir.
func newJava(signer ca, dir string) *java {
	binary, probe, store := os.Getenv("CA_JAVA"), os.Getenv("CA_PROBE"), os.Getenv("CA_JAVA_STORE")
	if binary == "" || probe == "" {
		return nil
	}
	if store == "scratch" {
		file := filepath.Join(dir, "scratch-store.pem")
		if err := os.WriteFile(file, pemOf(signer.root.Raw), 0o644); err != nil {
			return nil
		}
		store = "pem:" + file
	}
	hosts := filepath.Join(dir, "java-hosts")
	if err := os.WriteFile(hosts, []byte("127.0.0.1 x.ca-live.internal example.com\n"), 0o644); err != nil {
		return nil
	}
	out, _ := exec.Command(binary, "-version").CombinedOutput()
	version, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	return &java{binary: binary, probe: probe, store: store, hosts: hosts, version: version}
}

// run runs the probe with arguments after its store; a failure is Java's refusal.
func (j *java) run(args ...string) error {
	command := append([]string{"-Djdk.net.hosts.file=" + j.hosts, "--add-exports", "java.base/sun.security.validator=ALL-UNNAMED", j.probe, j.store}, args...)
	out, err := exec.Command(j.binary, command...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s", strings.TrimSpace(string(out)))
	}
	return nil
}
