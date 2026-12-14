// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Package protocol holds the dev platform's wire types: JSON over HTTP on Unix domain sockets, versioned by path.
package protocol

import (
	"fmt"
	"net/http"
	"net/netip"
)

// NetSocket is the socket the network daemon, autark8s-dev-netd, answers on.
const NetSocket = "/run/autark8s-dev/net.sock"

// The bounds of the numbers a network daemon request names.
const (
	MaxNetworkID = 99
	MaxHostID    = 999
	MinVLAN      = 4000
	MaxVLAN      = 4091
	MaxGateways  = 16
	// WidestGateway is the shortest prefix length a gateway may have.
	WidestGateway = 20
)

// TopDomain is the only top-level domain the platform routes and serves.
const TopDomain = "internal"

// AllowedRanges returns the private ranges and the documentation ranges, the only addresses a network may use.
func AllowedRanges() []netip.Prefix {
	return []netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("172.16.0.0/12"),
		netip.MustParsePrefix("192.168.0.0/16"),
		netip.MustParsePrefix("192.0.2.0/24"),
		netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("203.0.113.0/24"),
	}
}

// NetworkSpec is the body of PUT /v1/networks/{network}.
type NetworkSpec struct {
	// Gateways are the hosts' gateway addresses with their prefix lengths, such as 198.51.100.1/24.
	Gateways []netip.Prefix `json:"gateways"`
}

// Network is a bridge the daemon made.
type Network struct {
	ID       int            `json:"id"`
	Name     string         `json:"name"`
	Gateways []netip.Prefix `json:"gateways"`
}

// Uplink is a host's tap on a network's bridge, answered by PUT /v1/networks/{network}/uplinks/{host}.
type Uplink struct {
	Network int    `json:"network"`
	Host    int    `json:"host"`
	Name    string `json:"name"`
	UID     uint32 `json:"uid"`
}

// VSwitchSpec is the body of PUT /v1/networks/{network}/vswitches/{vlan}.
type VSwitchSpec struct {
	// Gateways are the vSwitch's subnets, each as its gateway address with its prefix length.
	Gateways []netip.Prefix `json:"gateways"`
}

// VSwitch is a VLAN interface of a network's bridge.
type VSwitch struct {
	Network  int            `json:"network"`
	VLAN     int            `json:"vlan"`
	Name     string         `json:"name"`
	Gateways []netip.Prefix `json:"gateways"`
}

// DomainRouteSpec is the body of PUT /v1/networks/{network}/domains/{domain}.
type DomainRouteSpec struct {
	// Resolver is the DNS server's address and port, such as 198.51.100.1:5354.
	Resolver netip.AddrPort `json:"resolver"`
}

// DomainRoute is every domain a network sends to its resolver.
type DomainRoute struct {
	Network  int            `json:"network"`
	Resolver netip.AddrPort `json:"resolver"`
	Domains  []string       `json:"domains"`
}

// MinRedirectPort is the lowest port DNS is redirected to: a port any user may bind.
const MinRedirectPort = 1024

// DNSRedirectSpec is the body of PUT /v1/networks/{network}/dns-redirect.
type DNSRedirectSpec struct {
	// To is the DNS service's address on the network's bridge and its port, such as 198.51.100.1:10053. DNS arriving
	// from the network on that address's port 53 is sent there.
	To netip.AddrPort `json:"to"`
}

// DNSRedirect is where a network's DNS on its gateway is sent.
type DNSRedirect struct {
	Network int            `json:"network"`
	To      netip.AddrPort `json:"to"`
}

// NetworkPath is the path of a network.
func NetworkPath(network int) string {
	return fmt.Sprintf("/v1/networks/%d", network)
}

// UplinkPath is the path of a host's uplink.
func UplinkPath(network, host int) string {
	return fmt.Sprintf("/v1/networks/%d/uplinks/%d", network, host)
}

// VSwitchPath is the path of a vSwitch.
func VSwitchPath(network, vlan int) string {
	return fmt.Sprintf("/v1/networks/%d/vswitches/%d", network, vlan)
}

// AttachmentPath is the path of a host's attachment to a vSwitch.
func AttachmentPath(network, vlan, host int) string {
	return fmt.Sprintf("/v1/networks/%d/vswitches/%d/uplinks/%d", network, vlan, host)
}

// DomainPath is the path of a domain a network routes.
func DomainPath(network int, domain string) string {
	return fmt.Sprintf("/v1/networks/%d/domains/%s", network, domain)
}

// DNSRedirectPath is the path of a network's DNS redirect.
func DNSRedirectPath(network int) string {
	return fmt.Sprintf("/v1/networks/%d/dns-redirect", network)
}

// ErrorCode says why a request was not carried out.
type ErrorCode string

const (
	// CodeInvalid: the request is malformed.
	CodeInvalid ErrorCode = "invalid"
	// CodeRefused: the request is outside what the daemon may do.
	CodeRefused ErrorCode = "refused"
	// CodeNotFound: the request names something that does not exist.
	CodeNotFound ErrorCode = "not_found"
	// CodeConflict: the workstation's state does not allow the request.
	CodeConflict ErrorCode = "conflict"
	// CodeUnsupported: the workstation lacks something the request needs, or runs something the daemon does not handle.
	CodeUnsupported ErrorCode = "unsupported"
	// CodeInternal: a step on the workstation failed.
	CodeInternal ErrorCode = "internal"
	// CodeUnavailable: a daemon the request needs cannot be reached.
	CodeUnavailable ErrorCode = "unavailable"
)

// ErrorSource names the daemon a failure comes from.
type ErrorSource string

const (
	// SourceEngine: the engine refused or failed the request itself.
	SourceEngine ErrorSource = "engine"
	// SourceNetd: the network daemon refused or failed a request the engine sent it, or cannot be reached.
	SourceNetd ErrorSource = "netd"
)

// Error is the error a daemon answers with.
type Error struct {
	Code    ErrorCode `json:"code"`
	Message string    `json:"message"`
	// Source is set by the engine; the network daemon leaves it out.
	Source ErrorSource `json:"source,omitempty"`
}

func (e *Error) Error() string {
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// Status is the HTTP status an error is sent with.
func (e *Error) Status() int {
	switch e.Code {
	case CodeInvalid:
		return http.StatusBadRequest
	case CodeRefused:
		return http.StatusForbidden
	case CodeNotFound:
		return http.StatusNotFound
	case CodeConflict:
		return http.StatusConflict
	case CodeUnsupported:
		return http.StatusNotImplemented
	case CodeUnavailable:
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}

// ErrorBody is the JSON body of every answer that is not a success.
type ErrorBody struct {
	Error *Error `json:"error"`
}
