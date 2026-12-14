// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Command cahelper is the private CA's live proof's hands. Every key it makes is a throwaway, held in memory and never
// printed. Usage:
//
//	cahelper refuse                  send the network daemon keys outside the rule; print each answer, fail unless all are refused
//	cahelper own                     have the network daemon make the caller's root for a throwaway key; check what it answers
//	cahelper race                    ask twice at once for the caller's root; fail unless one is refused as under way
//	cahelper drop                    take the caller's root out of the system trust store
//	cahelper trusted                 print the caller's root in the system trust store, once no request on it is under way
//	cahelper keys <record>           count the private keys in the engine's record <record>; fail unless it holds one, the intermediate's
//	cahelper serve <record> <ports>  serve leaves the record's intermediate signed, sending it too; write "<leaf> <host> <port>" lines to <ports>
//	cahelper get <url> [<port>]      GET url with the system's roots, connecting to 127.0.0.1:<port> when given; fail when TLS refuses it
//	cahelper purposes <record>       check OpenSSL, GnuTLS, NSS, Go and Java against leaves of the record's intermediate for every name and purpose
//	cahelper verify <leaf> <intermediate> <purpose> [<name>]  verify a PEM leaf and its intermediate with Go against the system's roots
//	cahelper store-proof             in a container as root: make a root with the daemon's code, check the clients, the purposes and the removal
//
// Java is asked when CA_JAVA names a java binary and CA_PROBE the probe's Probe.java. CA_JAVA_STORE is the trust store
// it reads: a keystore file, or "scratch" for one holding only the root under proof.
package main

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/a-h-i/autark8s/dev-platform/internal/rootca"
	"github.com/a-h-i/autark8s/dev-platform/protocol"
	_ "modernc.org/sqlite"
)

// leaves are the names of the test server's leaves, with the DNS name or address each is for; ok- ones are within
// the limit.
var leaves = []struct{ name, host string }{
	{"ok-dns", "x.ca-live.internal"},
	{"ok-ip", "198.51.100.7"},
	{"bad-dns", "example.com"},
	{"bad-ip", "8.8.8.8"},
}

func main() {
	log.SetFlags(0)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	args := os.Args[1:]
	var err error
	switch {
	case len(args) == 1 && args[0] == "refuse":
		err = refuse(ctx)
	case len(args) == 1 && args[0] == "own":
		err = own(ctx)
	case len(args) == 1 && args[0] == "race":
		err = race(ctx)
	case len(args) == 1 && args[0] == "drop":
		err = protocol.NewNetClient(protocol.NetSocket).UntrustRoot(ctx)
	case len(args) == 1 && args[0] == "trusted":
		var root protocol.TrustedRoot
		if root, err = protocol.NewNetClient(protocol.NetSocket).TrustedRoot(ctx); err == nil {
			fmt.Printf("uid %d's root %s\n", root.UID, root.SHA256)
		}
	case len(args) == 2 && args[0] == "keys":
		err = keys(args[1])
	case len(args) == 3 && args[0] == "serve":
		err = serve(args[1], args[2])
	case (len(args) == 2 || len(args) == 3) && args[0] == "get":
		err = get(args[1], strings.Join(args[2:], ""))
	case len(args) == 1 && args[0] == "store-proof":
		err = storeProof(ctx)
	case len(args) == 2 && args[0] == "purposes":
		err = purposes(args[1])
	case (len(args) == 4 || len(args) == 5) && args[0] == "verify":
		err = verify(args[1:])
	default:
		err = errors.New("usage: cahelper refuse|own|race|drop|trusted|keys <record>|serve <record> <ports>|get <url> [<port>]|purposes <record>|verify <leaf> <intermediate> <purpose> [<name>]|store-proof")
	}
	if err != nil {
		log.Fatalf("cahelper: %v", err)
	}
}

func newKey() *ecdsa.PrivateKey {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		log.Fatal(err)
	}
	return key
}

func publicDER(key any) []byte {
	der, err := x509.MarshalPKIXPublicKey(key)
	if err != nil {
		log.Fatal(err)
	}
	return der
}

// ca is a CA the helper signs leaves with: the intermediate, its key, and the root above it.
type ca struct {
	root, intermediate *x509.Certificate
	key                crypto.Signer
}

// made has the network daemon make the caller's root for a new throwaway key, and checks the answer with the rule.
func made(ctx context.Context, client *protocol.NetClient) (ca, error) {
	key := newKey()
	answer, err := client.MakeRoot(ctx, protocol.TrustedRootSpec{PublicKey: publicDER(&key.PublicKey)})
	if err != nil {
		return ca{}, err
	}
	root, intermediate, err := rootca.CheckIssued(answer.Root, answer.Intermediate, &key.PublicKey, uint32(os.Getuid()))
	if err != nil {
		return ca{}, fmt.Errorf("the daemon's answer breaks the rule: %w", err)
	}
	return ca{root: root, intermediate: intermediate, key: key}, nil
}

// refuse sends the network daemon keys outside the rule, each of which it must refuse.
func refuse(ctx context.Context) error {
	client := protocol.NewNetClient(protocol.NetSocket)
	good := publicDER(&newKey().PublicKey)
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return err
	}
	edKey, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	p384, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		return err
	}
	cases := []struct {
		name string
		der  []byte
		code protocol.ErrorCode
	}{
		{"no key", nil, protocol.CodeInvalid},
		{"bytes that are not a key", []byte("not a key"), protocol.CodeInvalid},
		{"a key with bytes after it", slices.Concat(good, good), protocol.CodeInvalid},
		{"a PEM key, not DER", pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: good}), protocol.CodeInvalid},
		{"an RSA key", publicDER(&rsaKey.PublicKey), protocol.CodeRefused},
		{"an Ed25519 key", publicDER(edKey), protocol.CodeRefused},
		{"a P-384 key", publicDER(&p384.PublicKey), protocol.CodeRefused},
	}
	failed := false
	for _, c := range cases {
		_, err := client.MakeRoot(ctx, protocol.TrustedRootSpec{PublicKey: c.der})
		var answer *protocol.Error
		if errors.As(err, &answer) && answer.Code == c.code {
			fmt.Printf("refused   %s: %s: %s\n", c.name, answer.Code, answer.Message)
			continue
		}
		failed = true
		fmt.Printf("ACCEPTED  %s: %v\n", c.name, err)
	}
	if failed {
		return errors.New("the network daemon took a key outside the rule")
	}
	return nil
}

// own has the network daemon make the caller's root for a throwaway key, and checks what it answers.
func own(ctx context.Context) error {
	made, err := made(ctx, protocol.NewNetClient(protocol.NetSocket))
	if err != nil {
		return err
	}
	fmt.Printf("uid %d's root is %q, its intermediate %q\n", os.Getuid(), made.root.Subject.String(), made.intermediate.Subject.String())
	return nil
}

// race asks for the caller's root twice at once: one must be made, the other refused as under way.
func race(ctx context.Context) error {
	client := protocol.NewNetClient(protocol.NetSocket)
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Go(func() { _, errs[i] = made(ctx, client) })
	}
	wg.Wait()
	conflicts, ok := 0, 0
	for _, err := range errs {
		var answer *protocol.Error
		switch {
		case err == nil:
			ok++
		case errors.As(err, &answer) && answer.Code == protocol.CodeConflict:
			conflicts++
			fmt.Printf("refused   the second request: %s: %s\n", answer.Code, answer.Message)
		default:
			fmt.Printf("failed    %v\n", err)
		}
	}
	if ok != 1 || conflicts != 1 {
		return fmt.Errorf("%d made and %d refused as under way, not one of each", ok, conflicts)
	}
	return nil
}

// recordCA reads the CA the engine's record in a folder holds.
func recordCA(folder string) (ca, error) {
	db, err := sql.Open("sqlite", filepath.Join(folder, "engine.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return ca{}, err
	}
	defer db.Close()
	var pkcs8, intermediateDER, rootDER []byte
	if err := db.QueryRow("SELECT key, intermediate, root FROM ca WHERE state = 'held'").Scan(&pkcs8, &intermediateDER, &rootDER); err != nil {
		return ca{}, fmt.Errorf("the record holds no CA: %w", err)
	}
	root, err := x509.ParseCertificate(rootDER)
	if err != nil {
		return ca{}, err
	}
	intermediate, err := x509.ParseCertificate(intermediateDER)
	if err != nil {
		return ca{}, err
	}
	key, err := x509.ParsePKCS8PrivateKey(pkcs8)
	if err != nil {
		return ca{}, errors.New("the record's key does not parse")
	}
	return ca{root: root, intermediate: intermediate, key: key.(crypto.Signer)}, nil
}

// keys reads every value of every table of the engine's record as a private key, and fails unless exactly one is,
// the intermediate's.
func keys(folder string) error {
	db, err := sql.Open("sqlite", filepath.Join(folder, "engine.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	defer db.Close()
	held, err := recordCA(folder)
	if err != nil {
		return err
	}
	tables, err := db.Query("SELECT name FROM sqlite_master WHERE type = 'table'")
	if err != nil {
		return err
	}
	var names []string
	for tables.Next() {
		var name string
		if err := tables.Scan(&name); err != nil {
			return err
		}
		names = append(names, name)
	}
	tables.Close()
	found, intermediates, roots, values := 0, 0, 0, 0
	for _, table := range names {
		rows, err := db.Query(fmt.Sprintf("SELECT * FROM %q", table))
		if err != nil {
			return err
		}
		columns, _ := rows.Columns()
		for rows.Next() {
			cells := make([]any, len(columns))
			pointers := make([]any, len(columns))
			for i := range cells {
				pointers[i] = &cells[i]
			}
			if err := rows.Scan(pointers...); err != nil {
				return err
			}
			for _, cell := range cells {
				values++
				var data []byte
				switch v := cell.(type) {
				case []byte:
					data = v
				case string:
					data = []byte(v)
				}
				public, ok := privateKeyIn(data)
				if !ok {
					continue
				}
				found++
				if public.Equal(held.intermediate.PublicKey) {
					intermediates++
				}
				if public.Equal(held.root.PublicKey) {
					roots++
				}
			}
		}
		rows.Close()
	}
	fmt.Printf("the record holds %d private keys in %d values of %d tables: %d the intermediate's, %d the root's\n", found, values, len(names), intermediates, roots)
	if found != 1 || intermediates != 1 || roots != 0 {
		return errors.New("the record does not hold only the intermediate's key")
	}
	return nil
}

// privateKeyIn answers the public half of a private key that data is, in DER or PEM, in any form Go reads.
func privateKeyIn(data []byte) (interface{ Equal(crypto.PublicKey) bool }, bool) {
	if block, _ := pem.Decode(data); block != nil {
		data = block.Bytes
	}
	var key any
	var err error
	if key, err = x509.ParsePKCS8PrivateKey(data); err != nil {
		if key, err = x509.ParseECPrivateKey(data); err != nil {
			if key, err = x509.ParsePKCS1PrivateKey(data); err != nil {
				return nil, false
			}
		}
	}
	public, ok := key.(crypto.Signer).Public().(interface{ Equal(crypto.PublicKey) bool })
	return public, ok
}

// leafFor signs a server leaf for a DNS name or an address, with an empty subject, and answers it with the
// intermediate after it.
func leafFor(host string, signer ca) (tls.Certificate, error) {
	key := newKey()
	template := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	if ip := net.ParseIP(host); ip != nil {
		template.IPAddresses = []net.IP{ip}
	} else {
		template.DNSNames = []string{host}
	}
	der, err := x509.CreateCertificate(rand.Reader, template, signer.intermediate, &key.PublicKey, signer.key)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der, signer.intermediate.Raw}, PrivateKey: key}, nil
}

// testServer serves each leaf on its own port, and counts the requests each port got: a request means the client
// accepted the leaf.
type testServer struct {
	ports    map[string]string
	requests map[string]*atomic.Int64
}

// serveLeaves serves each leaf on its own port of an address.
func serveLeaves(signer ca, address string) (*testServer, error) {
	s := &testServer{ports: map[string]string{}, requests: map[string]*atomic.Int64{}}
	for _, l := range leaves {
		cert, err := leafFor(l.host, signer)
		if err != nil {
			return nil, err
		}
		listener, err := tls.Listen("tcp", net.JoinHostPort(address, "0"), &tls.Config{Certificates: []tls.Certificate{cert}})
		if err != nil {
			return nil, err
		}
		name, count := l.name, &atomic.Int64{}
		go func() {
			server := &http.Server{ErrorLog: log.New(io.Discard, "", 0),
				Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { count.Add(1); fmt.Fprintln(w, name) })}
			_ = server.Serve(listener)
		}()
		_, port, _ := net.SplitHostPort(listener.Addr().String())
		s.ports[l.name], s.requests[l.name] = port, count
	}
	return s, nil
}

// serve serves leaves the record's intermediate signed, until it is ended.
func serve(record, portsFile string) error {
	signer, err := recordCA(record)
	if err != nil {
		return err
	}
	s, err := serveLeaves(signer, "127.0.0.1")
	if err != nil {
		return err
	}
	var lines strings.Builder
	for _, l := range leaves {
		fmt.Fprintf(&lines, "%s %s %s\n", l.name, l.host, s.ports[l.name])
	}
	if err := os.WriteFile(portsFile, []byte(lines.String()), 0o600); err != nil {
		return err
	}
	select {}
}

// get fetches a URL with the system's roots and no CA setting, connecting to a port of 127.0.0.1 when one is given.
func get(url, port string) error {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	transport := &http.Transport{}
	if port != "" {
		transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, "127.0.0.1:"+port)
		}
	}
	resp, err := (&http.Client{Timeout: 10 * time.Second, Transport: transport}).Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	fmt.Println(resp.Status)
	return nil
}

func verb(accepts bool) string {
	if accepts {
		return "accepts"
	}
	return "refuses"
}
