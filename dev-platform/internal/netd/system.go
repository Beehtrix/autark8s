// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Package netd is the dev platform's network daemon: fourteen requests, each checked against its own limit.
package netd

import (
	"context"
	"net/netip"
)

// Link is a network interface of the workstation.
type Link struct {
	Name string
	// Kind is the interface's type as the kernel names it: bridge, tun, vlan.
	Kind string
	// Master is the bridge the interface is a port of.
	Master string
	// Parent is the interface a VLAN interface sits on.
	Parent string
	Alias  string
	VLAN   int
	// VLANFiltering says whether a bridge is VLAN-aware.
	VLANFiltering bool
	// Addresses are the interface's IPv4 addresses with their prefix lengths.
	Addresses []netip.Prefix
	// Carrier says whether an interface that is up has a carrier: a tap has one while a process holds it open.
	Carrier bool
}

// Route is an IPv4 route of the workstation, from any routing table.
type Route struct {
	Dst netip.Prefix
	Dev string
	// Type is empty for a unicast route.
	Type string
}

// DomainRouting is what systemd-resolved sends to an interface's DNS servers.
type DomainRouting struct {
	Resolvers []netip.AddrPort
	Domains   []string
}

// FirewalldBinding is what firewalld holds of the interfaces' wildcard in its zone.
type FirewalldBinding struct {
	Running bool
	Version string
	// Runtime and Permanent say whether the zone holds the wildcard now, and after firewalld's next reload.
	Runtime   bool
	Permanent bool
}

// System is the workstation as the daemon reads and changes it.
type System interface {
	Links(ctx context.Context) ([]Link, error)
	Routes(ctx context.Context) ([]Route, error)
	// AddBridge makes a VLAN-aware bridge, up, with an alias.
	AddBridge(ctx context.Context, name, alias string) error
	// AddTap makes a tap owned by a user, up, as a port of a bridge.
	AddTap(ctx context.Context, name, alias string, uid uint32, bridge string) error
	// AddVLAN makes a VLAN interface of a bridge, up.
	AddVLAN(ctx context.Context, name, alias, bridge string, vlan int) error
	AddAddress(ctx context.Context, link string, address netip.Prefix) error
	DeleteAddress(ctx context.Context, link string, address netip.Prefix) error
	DeleteLink(ctx context.Context, name string) error
	// BringUp sets a link up, as a port of master when one is named.
	BringUp(ctx context.Context, name, master string) error
	// AddPortVLAN lets a bridge port carry a VLAN, tagged.
	AddPortVLAN(ctx context.Context, port string, vlan int) error
	DeletePortVLAN(ctx context.Context, port string, vlan int) error
	// DeleteBridgeVLAN stops a bridge itself carrying a VLAN.
	DeleteBridgeVLAN(ctx context.Context, bridge string, vlan int) error
	// Forwarding says whether the workstation forwards IPv4.
	Forwarding(ctx context.Context) (bool, error)
	// UnsupportedFirewall names an active firewall the daemon does not handle, or is empty.
	UnsupportedFirewall(ctx context.Context) (string, error)
	// FirewalldBinding reads what firewalld holds of the interfaces' wildcard; only that it does not run, when it does not.
	FirewalldBinding(ctx context.Context) (FirewalldBinding, error)
	// SetNetworkRules makes a bridge's nftables table: it drops what leaves the bridge or its VLAN interfaces, for the
	// workstation or another interface, with a source outside the sources, masquerades what the workstation routes
	// from the sources out of the bridge to anywhere else, TCP and UDP to source ports 1024-65535, and drops the
	// IPv6 it would route out of them.
	SetNetworkRules(ctx context.Context, table, bridge string, sources []netip.Prefix) error
	DeleteNetworkRules(ctx context.Context, table string) error
	// SetDNSRedirect makes a table that sends TCP and UDP to port 53 of the address in to, arriving on the bridge or
	// its VLAN interfaces, to the address and port in to.
	SetDNSRedirect(ctx context.Context, table, bridge string, to netip.AddrPort) error
	// DeleteDNSRedirect deletes the table; a missing one is deleted.
	DeleteDNSRedirect(ctx context.Context, table string) error
	// DNSRedirect reads where the table sends DNS; without the table it is the zero AddrPort.
	DNSRedirect(ctx context.Context, table string) (netip.AddrPort, error)
	// AllowDockerForward lets Docker's forward chain pass a bridge's traffic; it does nothing without the chain.
	AllowDockerForward(ctx context.Context, bridge string) error
	DisallowDockerForward(ctx context.Context, bridge string) error
	DomainRouting(ctx context.Context, link string) (DomainRouting, error)
	// SetDomainRouting sends only the domains' names to the resolver, through the interface.
	SetDomainRouting(ctx context.Context, link string, resolver netip.AddrPort, domains []string) error
	// RevertDomainRouting drops the interface's DNS servers and domains from systemd-resolved.
	RevertDomainRouting(ctx context.Context, link string) error
	// TrustStore finds the workstation's system trust store; one the daemon does not handle is unsupported.
	TrustStore(ctx context.Context) (TrustStore, error)
}
