// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package protocol

import (
	"context"
	"net/http"
)

// NetClient sends the network daemon's requests; a failure is an *Error when it answered, a *DialError when unreached.
type NetClient struct {
	socket socket
}

// NewNetClient returns a client of the network daemon on a Unix domain socket.
func NewNetClient(socket string) *NetClient {
	return &NetClient{socket: newSocket(socket)}
}

// CreateNetwork makes a network's bridge with its gateways, firewall zone and outbound NAT; repeated, it sets the gateways to the list.
func (c *NetClient) CreateNetwork(ctx context.Context, network int, spec NetworkSpec) (Network, error) {
	var out Network
	return out, c.socket.do(ctx, http.MethodPut, NetworkPath(network), spec, &out)
}

// CreateUplink makes a host's tap on a network's bridge, owned by the caller.
func (c *NetClient) CreateUplink(ctx context.Context, network, host int) (Uplink, error) {
	var out Uplink
	return out, c.socket.do(ctx, http.MethodPut, UplinkPath(network, host), nil, &out)
}

// CreateVSwitch makes a VLAN interface of a network's bridge with each subnet's gateway; repeated, it sets the gateways to the list.
func (c *NetClient) CreateVSwitch(ctx context.Context, network, vlan int, spec VSwitchSpec) (VSwitch, error) {
	var out VSwitch
	return out, c.socket.do(ctx, http.MethodPut, VSwitchPath(network, vlan), spec, &out)
}

// Attach adds a vSwitch's VLAN to a host's uplink.
func (c *NetClient) Attach(ctx context.Context, network, vlan, host int) error {
	return c.socket.do(ctx, http.MethodPut, AttachmentPath(network, vlan, host), nil, nil)
}

// Detach removes a vSwitch's VLAN from a host's uplink.
func (c *NetClient) Detach(ctx context.Context, network, vlan, host int) error {
	return c.socket.do(ctx, http.MethodDelete, AttachmentPath(network, vlan, host), nil, nil)
}

// RouteDomain sends one domain's names to a resolver on a network's bridge.
func (c *NetClient) RouteDomain(ctx context.Context, network int, domain string, spec DomainRouteSpec) (DomainRoute, error) {
	var out DomainRoute
	return out, c.socket.do(ctx, http.MethodPut, DomainPath(network, domain), spec, &out)
}

// RemoveUplink removes a host's tap, detached from every vSwitch; it is refused while a VM holds the tap open.
func (c *NetClient) RemoveUplink(ctx context.Context, network, host int) error {
	return c.socket.do(ctx, http.MethodDelete, UplinkPath(network, host), nil, nil)
}

// RemoveVSwitch removes a vSwitch's VLAN interface, its gateways and every host's attachment to it.
func (c *NetClient) RemoveVSwitch(ctx context.Context, network, vlan int) error {
	return c.socket.do(ctx, http.MethodDelete, VSwitchPath(network, vlan), nil, nil)
}

// RemoveDomain stops sending one domain's names to a network's resolver.
func (c *NetClient) RemoveDomain(ctx context.Context, network int, domain string) error {
	return c.socket.do(ctx, http.MethodDelete, DomainPath(network, domain), nil, nil)
}

// RedirectDNS sends DNS arriving on a network's gateway, from the network, to a DNS service on a high port.
func (c *NetClient) RedirectDNS(ctx context.Context, network int, spec DNSRedirectSpec) (DNSRedirect, error) {
	var out DNSRedirect
	return out, c.socket.do(ctx, http.MethodPut, DNSRedirectPath(network), spec, &out)
}

// RemoveDNSRedirect stops redirecting a network's DNS.
func (c *NetClient) RemoveDNSRedirect(ctx context.Context, network int) error {
	return c.socket.do(ctx, http.MethodDelete, DNSRedirectPath(network), nil, nil)
}

// RemoveNetwork removes a network and everything made for it.
func (c *NetClient) RemoveNetwork(ctx context.Context, network int) error {
	return c.socket.do(ctx, http.MethodDelete, NetworkPath(network), nil, nil)
}

// MakeRoot has the daemon make a root for the caller, in place of the caller's last one, sign an intermediate for the
// key with it, and put the root in the workstation's system trust store.
func (c *NetClient) MakeRoot(ctx context.Context, spec TrustedRootSpec) (TrustedRoot, error) {
	var out TrustedRoot
	return out, c.socket.do(ctx, http.MethodPut, TrustedRootPath, spec, &out)
}

// TrustedRoot answers the caller's root in the workstation's system trust store; without one it is not found.
func (c *NetClient) TrustedRoot(ctx context.Context) (TrustedRoot, error) {
	var out TrustedRoot
	return out, c.socket.do(ctx, http.MethodGet, TrustedRootPath, nil, &out)
}

// UntrustRoot takes the caller's root out of the workstation's system trust store.
func (c *NetClient) UntrustRoot(ctx context.Context) error {
	return c.socket.do(ctx, http.MethodDelete, TrustedRootPath, nil, nil)
}
