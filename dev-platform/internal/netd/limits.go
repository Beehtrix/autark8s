// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package netd

import (
	"fmt"
	"net/netip"
	"regexp"
	"strings"

	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

// vswitchAlias marks a VLAN interface as made by the daemon; only root can set one.
const vswitchAlias = "autark8s-dev vswitch"

// allowedRanges are the private ranges and the documentation ranges.
var allowedRanges = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
}

var domainLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// interfaceWildcard is firewalld's name for every interface the daemon makes.
const interfaceWildcard = protocol.InterfacePrefix + "+"

func natTable(network int) string { return fmt.Sprintf("autark8s_dev_%d", network) }

func dnsTable(network int) string { return natTable(network) + "_dns" }

func fail(code protocol.ErrorCode, format string, args ...any) *protocol.Error {
	return &protocol.Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

func checkNetworkID(network int) *protocol.Error {
	if network < 0 || network > protocol.MaxNetworkID {
		return fail(protocol.CodeInvalid, "a network's number is 0 to %d", protocol.MaxNetworkID)
	}
	return nil
}

func checkHostID(host int) *protocol.Error {
	if host < 0 || host > protocol.MaxHostID {
		return fail(protocol.CodeInvalid, "a host's number is 0 to %d", protocol.MaxHostID)
	}
	return nil
}

func checkVLAN(vlan int) *protocol.Error {
	if vlan < protocol.MinVLAN || vlan > protocol.MaxVLAN {
		return fail(protocol.CodeRefused, "a vSwitch's VLAN ID is %d to %d", protocol.MinVLAN, protocol.MaxVLAN)
	}
	return nil
}

// checkGateway holds one gateway address to the allow-list.
func checkGateway(gateway netip.Prefix) *protocol.Error {
	if !gateway.IsValid() || !gateway.Addr().Is4() {
		return fail(protocol.CodeInvalid, "a gateway is an IPv4 address with a prefix length, such as 198.51.100.1/24")
	}
	if gateway.Bits() > 30 {
		return fail(protocol.CodeInvalid, "%s: a gateway's prefix is /30 or shorter", gateway)
	}
	allowed := false
	for _, r := range allowedRanges {
		if r.Bits() <= gateway.Bits() && r.Contains(gateway.Addr()) {
			allowed = true
		}
	}
	if !allowed {
		return fail(protocol.CodeRefused, "%s is outside the private and documentation ranges", gateway)
	}
	if gateway.Bits() < protocol.WidestGateway {
		return fail(protocol.CodeRefused, "%s: a gateway's prefix is /%d or longer", gateway, protocol.WidestGateway)
	}
	if gateway.Addr() == gateway.Masked().Addr() || gateway.Addr() == lastAddress(gateway) {
		return fail(protocol.CodeInvalid, "%s is its subnet's network or broadcast address", gateway)
	}
	return nil
}

// checkGateways holds a request's gateways to the allow-list and to each other.
func checkGateways(gateways []netip.Prefix) *protocol.Error {
	if len(gateways) == 0 || len(gateways) > protocol.MaxGateways {
		return fail(protocol.CodeInvalid, "a request names 1 to %d gateways", protocol.MaxGateways)
	}
	for i, gateway := range gateways {
		if err := checkGateway(gateway); err != nil {
			return err
		}
		for _, other := range gateways[:i] {
			if other.Masked().Overlaps(gateway.Masked()) {
				return fail(protocol.CodeInvalid, "%s and %s overlap", other, gateway)
			}
		}
	}
	return nil
}

func lastAddress(prefix netip.Prefix) netip.Addr {
	raw := prefix.Masked().Addr().As4()
	for bit := prefix.Bits(); bit < 32; bit++ {
		raw[bit/8] |= 1 << (7 - bit%8)
	}
	return netip.AddrFrom4(raw)
}

// overlappingRoute finds a route of the workstation that a subnet would overlap. A route that covers everything
// does not count: a default route, or one of the two halves a VPN replaces it with.
func overlappingRoute(subnet netip.Prefix, routes []Route) (Route, bool) {
	for _, route := range routes {
		if route.Type == "broadcast" || route.Dst.Bits() <= 1 {
			continue
		}
		if route.Dst.Overlaps(subnet.Masked()) {
			return route, true
		}
	}
	return Route{}, false
}

// checkDomain holds a routed domain to .internal.
func checkDomain(domain string) *protocol.Error {
	if len(domain) > 253 {
		return fail(protocol.CodeInvalid, "the domain is longer than 253 characters")
	}
	for _, label := range strings.Split(domain, ".") {
		if !domainLabel.MatchString(label) {
			return fail(protocol.CodeInvalid, "%q is not a domain name in lowercase", domain)
		}
	}
	if !strings.HasSuffix(domain, ".internal") {
		return fail(protocol.CodeRefused, "only a domain ending in .internal is routed")
	}
	return nil
}
