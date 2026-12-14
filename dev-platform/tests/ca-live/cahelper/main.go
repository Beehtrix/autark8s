// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Command cahelper is the private root CA's live proof's hands. Every root and key it makes is a throwaway, held in
// memory and never printed. Usage:
//
//	cahelper refuse                  send the network daemon roots outside the rule; print each answer, fail unless all are refused
//	cahelper own                     put a throwaway root of the caller's user in the system trust store
//	cahelper drop                    take the caller's root out of the system trust store
//	cahelper serve <record> <ports>  serve leaves the root in the engine's record <record> signed; write "<leaf> <port>" lines to <ports>
//	cahelper get <url> <port>        GET url with the system's roots, connecting to 127.0.0.1:<port>; fail when TLS refuses it
//	cahelper store-proof             in a container as root: trust a root with the daemon's code, check curl and Go, untrust it
//	cahelper purposes <record>       check OpenSSL, GnuTLS, NSS and Go refuse leaves of the record's root for other names and purposes
//	cahelper verify <leaf> <purpose> [<name>]  verify a PEM leaf with Go against the system's roots, for a purpose and a name
package main

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/a-h-i/autark8s/dev-platform/internal/netd"
	"github.com/a-h-i/autark8s/dev-platform/internal/rootca"
	"github.com/a-h-i/autark8s/dev-platform/protocol"
	_ "modernc.org/sqlite"
)

// leaves are the names of the test server's leaves, with the DNS name or address each is for; ok- ones are within
// the root's limit.
var leaves = []struct{ name, host string }{
	{"ok-dns", "x.ca-live.internal"},
	{"ok-ip", "198.51.100.7"},
	{"bad-dns", "example.com"},
	{"bad-ip", "8.8.8.8"},
}

func main() {
	log.SetFlags(0)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	args := os.Args[1:]
	var err error
	switch {
	case len(args) == 1 && args[0] == "refuse":
		err = refuse(ctx)
	case len(args) == 1 && args[0] == "own":
		err = own(ctx)
	case len(args) == 1 && args[0] == "drop":
		err = protocol.NewNetClient(protocol.NetSocket).UntrustRoot(ctx)
	case len(args) == 3 && args[0] == "serve":
		err = serve(args[1], args[2])
	case len(args) == 3 && args[0] == "get":
		err = get(args[1], args[2])
	case len(args) == 1 && args[0] == "store-proof":
		err = storeProof(ctx)
	case len(args) == 2 && args[0] == "purposes":
		err = purposes(args[1])
	case (len(args) == 3 || len(args) == 4) && args[0] == "verify":
		err = verify(args[1:])
	default:
		err = errors.New("usage: cahelper refuse|own|drop|serve <record> <ports>|get <url> <port>|store-proof|purposes <record>|verify <leaf> <purpose> [<name>]")
	}
	if err != nil {
		log.Fatalf("cahelper: %v", err)
	}
}

func uid() uint32 { return uint32(os.Getuid()) }

func newKey() *ecdsa.PrivateKey {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		log.Fatal(err)
	}
	return key
}

// rootWith is a root of the caller's user as the rule makes it but for change, signed by its own throwaway key.
func rootWith(change func(c *x509.Certificate)) []byte {
	template := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: rootca.Subject(uid()),
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, ExtraExtensions: []pkix.Extension{rootca.Constraint()}}
	change(template)
	key := newKey()
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		log.Fatal(err)
	}
	return der
}

func allowedNets() []*net.IPNet {
	var nets []*net.IPNet
	for _, r := range protocol.AllowedRanges() {
		_, n, _ := net.ParseCIDR(r.String())
		nets = append(nets, n)
	}
	return nets
}

// goConstraint has Go build the name constraint from fields: DNS names and ranges.
func goConstraint(dns []string, ranges []*net.IPNet) func(c *x509.Certificate) {
	return func(c *x509.Certificate) {
		c.ExtraExtensions = nil
		c.PermittedDNSDomainsCritical = true
		c.PermittedDNSDomains = dns
		c.PermittedIPRanges = ranges
	}
}

// refuse sends roots outside the rule to the network daemon, each of which it must refuse.
func refuse(ctx context.Context) error {
	client := protocol.NewNetClient(protocol.NetSocket)
	good, _, err := rootca.New(uid(), time.Now())
	if err != nil {
		return err
	}
	other, _, err := rootca.New(uid()+1, time.Now())
	if err != nil {
		return err
	}
	_, wide, _ := net.ParseCIDR("0.0.0.0/0")
	_, public, _ := net.ParseCIDR("8.8.8.0/24")
	cases := []struct {
		name string
		der  []byte
		code protocol.ErrorCode
	}{
		{"a root without the limit", rootWith(func(c *x509.Certificate) { c.ExtraExtensions = nil }), protocol.CodeRefused},
		{"a root whose limit is not critical", rootWith(func(c *x509.Certificate) {
			goConstraint([]string{protocol.TopDomain}, allowedNets())(c)
			c.PermittedDNSDomainsCritical = false
		}), protocol.CodeRefused},
		{"a root with a wider name (every name)", rootWith(goConstraint([]string{""}, allowedNets())), protocol.CodeRefused},
		{"a root with a wider name (.internal and example.com)", rootWith(goConstraint([]string{protocol.TopDomain, "example.com"}, allowedNets())), protocol.CodeRefused},
		{"a root with a wider range (0.0.0.0/0)", rootWith(goConstraint([]string{protocol.TopDomain}, []*net.IPNet{wide})), protocol.CodeRefused},
		{"a root with a public range too", rootWith(goConstraint([]string{protocol.TopDomain}, append(allowedNets(), public))), protocol.CodeRefused},
		{"a root missing the ranges (DNS only)", rootWith(goConstraint([]string{protocol.TopDomain}, nil)), protocol.CodeRefused},
		{"a root without the email and URI limits", rootWith(goConstraint([]string{protocol.TopDomain}, allowedNets())), protocol.CodeRefused},
		{"a root for every purpose", rootWith(func(c *x509.Certificate) { c.ExtKeyUsage = nil }), protocol.CodeRefused},
		{"a root for clients too", rootWith(func(c *x509.Certificate) {
			c.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}
		}), protocol.CodeRefused},
		{"a certificate that is not a CA", rootWith(func(c *x509.Certificate) { c.IsCA = false }), protocol.CodeRefused},
		{"two certificates", slices.Concat(good, good), protocol.CodeInvalid},
		{"another user's root", other, protocol.CodeRefused},
	}
	failed := false
	for _, c := range cases {
		_, err := client.TrustRoot(ctx, protocol.TrustedRootSpec{Certificate: c.der})
		var answer *protocol.Error
		if errors.As(err, &answer) && answer.Code == c.code {
			fmt.Printf("refused   %s: %s: %s\n", c.name, answer.Code, answer.Message)
			continue
		}
		failed = true
		fmt.Printf("ACCEPTED  %s: %v\n", c.name, err)
	}
	if failed {
		return errors.New("the network daemon took a root outside the rule")
	}
	return nil
}

// own puts a throwaway root of the caller's user in the system trust store.
func own(ctx context.Context) error {
	der, _, err := rootca.New(uid(), time.Now())
	if err != nil {
		return err
	}
	trusted, err := protocol.NewNetClient(protocol.NetSocket).TrustRoot(ctx, protocol.TrustedRootSpec{Certificate: der})
	if err != nil {
		return err
	}
	fmt.Printf("uid %d's root %s is trusted\n", trusted.UID, trusted.SHA256)
	return nil
}

// recordRoot reads the root and its key from the engine's record in a folder.
func recordRoot(folder string) (*x509.Certificate, crypto.Signer, error) {
	db, err := sql.Open("sqlite", filepath.Join(folder, "engine.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, nil, err
	}
	defer db.Close()
	var der, pkcs8 []byte
	if err := db.QueryRow("SELECT certificate, key FROM root_ca WHERE state = 'held'").Scan(&der, &pkcs8); err != nil {
		return nil, nil, fmt.Errorf("the record holds no root: %w", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, nil, err
	}
	key, err := x509.ParsePKCS8PrivateKey(pkcs8)
	if err != nil {
		return nil, nil, errors.New("the record's key does not parse")
	}
	return cert, key.(crypto.Signer), nil
}

// leafFor signs a server leaf for a DNS name or an address, with an empty subject.
func leafFor(host string, root *x509.Certificate, rootKey crypto.Signer) (tls.Certificate, error) {
	key := newKey()
	template := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	if ip := net.ParseIP(host); ip != nil {
		template.IPAddresses = []net.IP{ip}
	} else {
		template.DNSNames = []string{host}
	}
	der, err := x509.CreateCertificate(rand.Reader, template, root, &key.PublicKey, rootKey)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}

// serveLeaves serves each leaf on its own port of 127.0.0.1, and answers the ports by leaf.
func serveLeaves(root *x509.Certificate, rootKey crypto.Signer) (map[string]string, error) {
	ports := map[string]string{}
	for _, l := range leaves {
		cert, err := leafFor(l.host, root, rootKey)
		if err != nil {
			return nil, err
		}
		listener, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}})
		if err != nil {
			return nil, err
		}
		name := l.name
		go func() {
			server := &http.Server{ErrorLog: log.New(io.Discard, "", 0),
				Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, name) })}
			_ = server.Serve(listener)
		}()
		_, port, _ := net.SplitHostPort(listener.Addr().String())
		ports[l.name] = port
	}
	return ports, nil
}

// serve serves leaves the record's root signed, until it is ended.
func serve(record, portsFile string) error {
	root, key, err := recordRoot(record)
	if err != nil {
		return err
	}
	ports, err := serveLeaves(root, key)
	if err != nil {
		return err
	}
	var lines strings.Builder
	for _, l := range leaves {
		fmt.Fprintf(&lines, "%s %s %s\n", l.name, l.host, ports[l.name])
	}
	if err := os.WriteFile(portsFile, []byte(lines.String()), 0o600); err != nil {
		return err
	}
	select {}
}

// get fetches a URL with the system's roots and no CA setting, connecting to a port of 127.0.0.1.
func get(url, port string) error {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, "127.0.0.1:"+port)
		},
	}}
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	fmt.Println(resp.Status)
	return nil
}

// storeProof trusts a throwaway root with the daemon's own code, checks curl and Go accept only leaves within its
// limit and every verifier refuses leaves for other names and purposes, untrusts it, checks they refuse, and checks the
// removal of every root. It runs as root in a container.
func storeProof(ctx context.Context) error {
	const user = 1000
	sys := netd.NewLinux()
	if _, err := sys.TrustStore(ctx); err != nil {
		return err
	}
	m := netd.NewManager(sys)
	der, key, err := rootca.New(user, time.Now())
	if err != nil {
		return err
	}
	root, _ := x509.ParseCertificate(der)
	ports, err := serveLeaves(root, key)
	if err != nil {
		return err
	}
	passed, failures := 0, 0
	check := func(what string, ok bool) {
		if ok {
			passed++
			fmt.Printf("ok    %s\n", what)
			return
		}
		failures++
		fmt.Printf("FAIL  %s\n", what)
	}
	clients := func(trusted bool) {
		for _, l := range leaves {
			want := trusted && strings.HasPrefix(l.name, "ok-")
			url := "https://" + hostPort(l.host, ports[l.name]) + "/"
			curl := exec.Command("curl", "-sS", "-o", "/dev/null", "--max-time", "10", "--connect-to", hostPort(l.host, ports[l.name])+":127.0.0.1:"+ports[l.name], url)
			check(fmt.Sprintf("curl %s the %s leaf", verb(want), l.name), (curl.Run() == nil) == want)
			goGet := exec.Command("/proc/self/exe", "get", url, ports[l.name])
			goGet.Stdout, goGet.Stderr = nil, nil
			check(fmt.Sprintf("a new Go program %s the %s leaf", verb(want), l.name), (goGet.Run() == nil) == want)
		}
	}
	clients(false)
	if _, err := m.TrustRoot(ctx, user, protocol.TrustedRootSpec{Certificate: der}); err != nil {
		return err
	}
	anchor := "/usr/local/share/ca-certificates/autark8s-dev-uid-1000.crt"
	_, statErr := os.Stat(anchor)
	check("the root is the anchor "+anchor, statErr == nil)
	clients(true)
	p, f, gaps := purposeProof(root, key)
	passed, failures = passed+p, failures+f
	_, err = m.TrustRoot(ctx, user, protocol.TrustedRootSpec{Certificate: rootWith(func(c *x509.Certificate) { c.ExtraExtensions = nil })})
	var answer *protocol.Error
	check("a root without the limit is refused", errors.As(err, &answer) && answer.Code == protocol.CodeRefused)
	if err := m.UntrustRoot(ctx, user); err != nil {
		return err
	}
	_, statErr = os.Stat(anchor)
	check("the anchor is gone", errors.Is(statErr, os.ErrNotExist))
	links, _ := filepath.Glob("/etc/ssl/certs/autark8s-dev-uid-*")
	check("no link of it is left in /etc/ssl/certs", len(links) == 0)
	clients(false)
	for _, u := range []uint32{user, user + 1} {
		d, _, _ := rootca.New(u, time.Now())
		if _, err := m.TrustRoot(ctx, u, protocol.TrustedRootSpec{Certificate: d}); err != nil {
			return err
		}
	}
	removed, err := netd.RemoveRoots(ctx, sys)
	if err != nil {
		return err
	}
	left, _ := filepath.Glob("/usr/local/share/ca-certificates/autark8s-dev-uid-*")
	links, _ = filepath.Glob("/etc/ssl/certs/autark8s-dev-uid-*")
	check(fmt.Sprintf("removing every root removes both users' (%s), and leaves no anchor or link", strings.Join(removed, ", ")), len(removed) == 2 && len(left) == 0 && len(links) == 0)
	sum := sha256.Sum256(der)
	fmt.Printf("the root was %s\n", hex.EncodeToString(sum[:8]))
	fmt.Printf("%d passed, %d failed, %d known gaps left\n", passed, failures, gaps)
	if failures > 0 {
		return fmt.Errorf("%d checks failed", failures)
	}
	return nil
}

func hostPort(host, port string) string { return net.JoinHostPort(host, port) }

func verb(accepts bool) string {
	if accepts {
		return "accepts"
	}
	return "refuses"
}
