// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package protocol

import (
	"strconv"
	"strings"
)

// InterfacePrefix starts the name of every interface the network daemon makes.
const InterfacePrefix = "a8s"

// The separators between a bridge's name and a host's number in a tap's name, and a VLAN ID in a VLAN interface's.
const (
	tapSeparator  = "-h"
	vlanSeparator = "."
)

// The aliases that mark a bridge or a tap as the network daemon's, each followed by its owner's uid.
const (
	networkAliasPrefix = "autark8s-dev network uid="
	uplinkAliasPrefix  = "autark8s-dev uplink uid="
)

// The kinds of link the network daemon makes, as the kernel names them.
const (
	KindBridge = "bridge"
	KindTap    = "tun"
	KindVLAN   = "vlan"
)

// BridgeName is the name of a network's bridge.
func BridgeName(network int) string { return InterfacePrefix + strconv.Itoa(network) }

// TapName is the name of a host's tap on a network's bridge.
func TapName(network, host int) string {
	return BridgeName(network) + tapSeparator + strconv.Itoa(host)
}

// VLANName is the name of a vSwitch's VLAN interface on a network's bridge.
func VLANName(network, vlan int) string {
	return BridgeName(network) + vlanSeparator + strconv.Itoa(vlan)
}

// VLANGlob is the nftables name glob that matches every name VLANName gives on a bridge.
func VLANGlob(bridge string) string { return bridge + vlanSeparator + "*" }

// ParseTapName reads the network and host of a name TapName gives.
func ParseTapName(name string) (network, host int, ok bool) { return parseNumbered(name, tapSeparator) }

// ParseVLANName reads the network and VLAN ID of a name VLANName gives.
func ParseVLANName(name string) (network, vlan int, ok bool) {
	return parseNumbered(name, vlanSeparator)
}

// parseNumbered reads the two numbers of the interface prefix, a number, a separator and a number, each written as strconv.Itoa writes it.
func parseNumbered(name, separator string) (int, int, bool) {
	rest, prefixed := strings.CutPrefix(name, InterfacePrefix)
	first, second, separated := strings.Cut(rest, separator)
	a, aOK := plainNumber(first)
	b, bOK := plainNumber(second)
	return a, b, prefixed && separated && aOK && bOK
}

func plainNumber(digits string) (int, bool) {
	n, err := strconv.Atoi(digits)
	return n, err == nil && n >= 0 && strconv.Itoa(n) == digits
}

// NetworkAlias is the alias of a bridge the network daemon made for uid.
func NetworkAlias(uid uint32) string { return networkAliasPrefix + formatUID(uid) }

// NetworkOwner reads the uid a bridge's alias names, and whether the alias is one NetworkAlias gives.
func NetworkOwner(alias string) (uint32, bool) { return owner(alias, networkAliasPrefix) }

// UplinkAlias is the alias of a tap the network daemon made for uid.
func UplinkAlias(uid uint32) string { return uplinkAliasPrefix + formatUID(uid) }

// UplinkOwner reads the uid a tap's alias names, and whether the alias is one UplinkAlias gives.
func UplinkOwner(alias string) (uint32, bool) { return owner(alias, uplinkAliasPrefix) }

func formatUID(uid uint32) string { return strconv.FormatUint(uint64(uid), 10) }

// owner reads the uid after a prefix, and whether the alias is the prefix and a uid as formatUID writes it.
func owner(alias, prefix string) (uint32, bool) {
	digits, marked := strings.CutPrefix(alias, prefix)
	uid, err := strconv.ParseUint(digits, 10, 32)
	return uint32(uid), marked && err == nil && formatUID(uint32(uid)) == digits
}

// LinkState is what the kernel shows of an interface that says whether the network daemon began or marked it.
type LinkState struct {
	Kind  string
	Alias string
	// Master is the bridge the interface is a port of.
	Master string
	// IPv4 says whether the interface holds an IPv4 address.
	IPv4 bool
	// Ports says whether other interfaces are its ports.
	Ports bool
	// VLANFiltering says whether a bridge is VLAN-aware.
	VLANFiltering bool
}

// MarkedNetwork reads the owner of a network's bridge, and whether the network daemon marked it: a VLAN-aware bridge whose alias names a uid.
func MarkedNetwork(link LinkState) (uint32, bool) {
	uid, marked := NetworkOwner(link.Alias)
	return uid, marked && link.Kind == KindBridge && link.VLANFiltering
}

// IsLeftover says whether the network daemon began an interface of a kind and never marked it: of that kind, with no alias, not a port, no IPv4 address and no ports.
func IsLeftover(link LinkState, kind string) bool {
	return link.Kind == kind && link.Alias == "" && link.Master == "" && !link.IPv4 && !link.Ports
}
