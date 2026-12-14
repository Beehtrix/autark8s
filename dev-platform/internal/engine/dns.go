// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package engine

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

// DNSImage is BIND 9.20, pinned by digest; the digest is of an amd64 image only.
const DNSImage = "docker.io/internetsystemsconsortium/bind9@sha256:978201d91548ec63c3b1c1befd5e6a3c9fa127f79f9058fd82d8e3493fe90ce1"

// DNSPort is the port the DNS service listens on, on its namespace's first gateway.
const DNSPort = 10053

// dnsForwarder is systemd-resolved's stub: names outside .internal follow the workstation's own resolvers.
var dnsForwarder = netip.MustParseAddr("127.0.0.53")

// The DNS service's files: its configuration folder, mounted read-only, and its zones folder, which BIND writes.
const (
	dnsConfDir  = "/etc/bind"
	dnsZonesDir = "/var/lib/bind"
)

// zoneFiles are the names of a zone's files in the zones folder: its records, and BIND's journal of their updates.
func zoneFiles(zone string) (records, journal string) {
	return zone + ".db", zone + ".db.jnl"
}

var zoneLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// checkZone holds a zone's name to lower-case labels under .internal.
func checkZone(zone string) error {
	labels := strings.Split(zone, ".")
	if len(zone) > protocol.MaxZoneName || len(labels) < 2 || labels[len(labels)-1] != protocol.TopDomain {
		return fail(protocol.CodeInvalid, "%q is not a zone's name: lower-case labels ending in .internal, such as dev.internal, up to %d characters",
			zone, protocol.MaxZoneName)
	}
	for _, label := range labels {
		if !zoneLabel.MatchString(label) {
			return fail(protocol.CodeInvalid, "%q is not a zone's name: each label is 1 to 63 lower-case letters, digits and hyphens, not starting or ending with a hyphen", zone)
		}
	}
	return nil
}

// nested says whether one zone is the other or under it.
func nested(a, b string) bool {
	return a == b || strings.HasSuffix(a, "."+b) || strings.HasSuffix(b, "."+a)
}

// newTSIGSecret draws a TSIG key's secret: 32 random bytes, as tsig-keygen makes for hmac-sha256.
func newTSIGSecret() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.StdEncoding.EncodeToString(b)
}

// dnsConfig is what a namespace's DNS service is configured from.
type dnsConfig struct {
	// Listen is the namespace's first gateway, the only address the service listens on.
	Listen netip.Addr
	// Ranges are the namespace's and its vSwitches' ranges, the only sources it resolves other names for.
	Ranges []netip.Prefix
	// Zones are the zones it serves, each updated with the key.
	Zones   []string
	KeyName string
	Secret  string
}

// files are the configuration folder's files, by name. A zone's own file is written once, when it is added.
func (c dnsConfig) files() map[string]string {
	return map[string]string{
		"named.conf":               c.namedConf(),
		"key.conf":                 fmt.Sprintf("key %q {\n\talgorithm %s;\n\tsecret %q;\n};\n", c.KeyName, protocol.TSIGAlgorithm, c.Secret),
		protocol.TopDomain + ".db": zoneFile(protocol.TopDomain, c.Listen),
	}
}

// namedConf answers the namespace's zones and refuses every other .internal name; it forwards the rest. It answers only
// the namespace's ranges, which hold the gateway the workstation's own queries come from, and opens no control channel.
func (c dnsConfig) namedConf() string {
	ranges := make([]string, len(c.Ranges))
	for i, r := range c.Ranges {
		ranges[i] = r.Masked().String() + ";"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "include %q;\n", dnsConfDir+"/key.conf")
	b.WriteString("controls { };\n")
	fmt.Fprintf(&b, `options {
	directory %[1]q;
	pid-file none;
	session-keyfile none;
	max-cache-size 64m;
	listen-on port %[2]d { %[3]s; };
	listen-on-v6 { none; };
	allow-query { %[4]s };
	recursion yes;
	allow-recursion { %[4]s };
	allow-query-cache { %[4]s };
	forwarders { %[5]s; };
	forward only;
	dnssec-validation no;
	allow-transfer { none; };
	notify no;
};
`, dnsZonesDir, DNSPort, c.Listen, strings.Join(ranges, " "), dnsForwarder)
	fmt.Fprintf(&b, "zone %q { type primary; file %q; };\n", protocol.TopDomain, dnsConfDir+"/"+protocol.TopDomain+".db")
	for _, zone := range c.Zones {
		records, _ := zoneFiles(zone)
		fmt.Fprintf(&b, "zone %q { type primary; file %q; update-policy { grant %q zonesub ANY; }; };\n",
			zone, dnsZonesDir+"/"+records, c.KeyName)
	}
	return b.String()
}

// zoneFile is an empty zone whose name server is the service's address.
func zoneFile(zone string, listen netip.Addr) string {
	return fmt.Sprintf("$TTL 60\n@ IN SOA ns.%[1]s. hostmaster.%[1]s. 1 3600 600 86400 60\n@ IN NS ns.%[1]s.\nns IN A %[2]s\n", zone, listen)
}

// dnsReadyLimit bounds the wait for a started DNS service to answer.
const dnsReadyLimit = 15 * time.Second

// portFree fails when another process holds the address's port, TCP or UDP.
func portFree(at netip.AddrPort) error {
	listener, err := net.Listen("tcp4", at.String())
	if err == nil {
		_ = listener.Close()
		var conn net.PacketConn
		if conn, err = net.ListenPacket("udp4", at.String()); err == nil {
			return conn.Close()
		}
	}
	if errors.Is(err, syscall.EADDRINUSE) {
		return fail(protocol.CodeConflict, "port %d on %s is taken by another process: see ss -lntup 'sport = :%d'", at.Port(), at.Addr(), at.Port())
	}
	return fail(protocol.CodeInternal, "port %d on %s cannot be bound: %v", at.Port(), at.Addr(), err)
}

// dnsAnswers waits until a DNS server answers a query for the SOA of internal. at an address and port.
func dnsAnswers(ctx context.Context, at netip.AddrPort) error {
	ctx, cancel := context.WithTimeout(ctx, dnsReadyLimit)
	defer cancel()
	query := []byte{0x5a, 0x38, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 8, 'i', 'n', 't', 'e', 'r', 'n', 'a', 'l', 0, 0, 6, 0, 1}
	var last error
	for {
		conn, err := net.DialUDP("udp4", nil, net.UDPAddrFromAddrPort(at))
		if err == nil {
			_ = conn.SetDeadline(time.Now().Add(500 * time.Millisecond))
			answer := make([]byte, 512)
			var n int
			if _, err = conn.Write(query); err == nil {
				n, err = conn.Read(answer)
			}
			_ = conn.Close()
			if err == nil && n >= 12 && answer[0] == query[0] && answer[1] == query[1] && answer[2]&0x80 != 0 && answer[3]&0x0f == 0 {
				return nil
			}
		}
		last = err
		select {
		case <-ctx.Done():
			return fail(protocol.CodeInternal, "the DNS service did not answer on %s within %s: %v", at, dnsReadyLimit, last)
		case <-time.After(200 * time.Millisecond):
		}
	}
}
