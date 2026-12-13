// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package netd

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"sync"

	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

// Manager carries out the requests on a System, one at a time. It keeps nothing: what exists is read from the System.
type Manager struct {
	mu  sync.Mutex
	sys System
}

// NewManager returns a Manager of a System.
func NewManager(sys System) *Manager {
	return &Manager{sys: sys}
}

// CreateNetwork makes network's bridge with its gateways for uid, or completes one it made for uid before and sets its
// gateways to the list.
func (m *Manager) CreateNetwork(ctx context.Context, network int, uid uint32, spec protocol.NetworkSpec) (protocol.Network, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var none protocol.Network
	if err := checkNetworkID(network); err != nil {
		return none, err
	}
	if err := checkGateways(spec.Gateways); err != nil {
		return none, err
	}
	firewall, err := m.sys.UnsupportedFirewall(ctx)
	if err != nil {
		return none, err
	}
	if firewall != "" {
		return none, fail(protocol.CodeUnsupported, "this workstation's firewall is %s, which the daemon does not handle", firewall)
	}
	forwarding, err := m.sys.Forwarding(ctx)
	if err != nil {
		return none, err
	}
	if !forwarding {
		return none, fail(protocol.CodeUnsupported, "this workstation does not forward IPv4; as root, run: sysctl -w net.ipv4.ip_forward=1")
	}
	if err := m.checkFirewalld(ctx); err != nil {
		return none, err
	}
	links, err := m.sys.Links(ctx)
	if err != nil {
		return none, err
	}
	name := protocol.BridgeName(network)
	bridge, is := classify(links, name, protocol.KindBridge, name, uid)
	switch is {
	case othersOwn, foreign:
		return none, refuseNetwork(is, name, network)
	case leftover:
		if bridge, err = m.startOver(ctx, name); err != nil {
			return none, err
		}
	}
	added, removed, err := m.gatewayChange(ctx, bridge, spec.Gateways)
	if err != nil {
		return none, err
	}
	if err := m.keepsResolver(ctx, name, removed); err != nil {
		return none, err
	}
	if err := m.keepsRedirect(ctx, network, removed); err != nil {
		return none, err
	}
	if is != mine {
		if err := m.sys.DeleteDNSRedirect(ctx, dnsTable(network)); err != nil {
			return none, err
		}
	}
	if err := m.present(ctx, is == mine, name, "", func() error { return m.sys.AddBridge(ctx, name, protocol.NetworkAlias(uid)) }); err != nil {
		return none, err
	}
	if err := m.applyGateways(ctx, network, name, added, removed); err != nil {
		return none, err
	}
	if err := m.sys.AllowDockerForward(ctx, name); err != nil {
		return none, err
	}
	return protocol.Network{ID: network, Name: name, Gateways: spec.Gateways}, nil
}

// CreateUplink makes a host's tap on uid's network, owned by uid.
func (m *Manager) CreateUplink(ctx context.Context, network, host int, uid uint32) (protocol.Uplink, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var none protocol.Uplink
	if err := checkHostID(host); err != nil {
		return none, err
	}
	if err := m.checkFirewalld(ctx); err != nil {
		return none, err
	}
	links, bridge, err := m.securedNetwork(ctx, network, uid)
	if err != nil {
		return none, err
	}
	name := protocol.TapName(network, host)
	uplink := protocol.Uplink{Network: network, Host: host, Name: name, UID: uid}
	tap, is := classify(links, name, protocol.KindTap, bridge.Name, uid)
	switch is {
	case foreign:
		return none, notMadeHere(name)
	case othersOwn:
		return none, othersUplink(name)
	case leftover:
		if _, err := m.startOver(ctx, name); err != nil {
			return none, err
		}
		fallthrough
	case missing:
		return uplink, m.sys.AddTap(ctx, name, protocol.UplinkAlias(uid), uid, bridge.Name)
	}
	if owner, _ := protocol.UplinkOwner(tap.Alias); owner != uid { // the tap is the caller's, root's too
		return none, othersUplink(name)
	}
	return uplink, m.sys.BringUp(ctx, name, bridge.Name)
}

// CreateVSwitch makes a VLAN interface of uid's network with each subnet's gateway, or completes one it made before and
// sets its gateways to the list.
func (m *Manager) CreateVSwitch(ctx context.Context, network, vlan int, uid uint32, spec protocol.VSwitchSpec) (protocol.VSwitch, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var none protocol.VSwitch
	if err := checkVLAN(vlan); err != nil {
		return none, err
	}
	if err := checkGateways(spec.Gateways); err != nil {
		return none, err
	}
	if err := m.checkFirewalld(ctx); err != nil {
		return none, err
	}
	links, bridge, err := m.securedNetwork(ctx, network, uid)
	if err != nil {
		return none, err
	}
	name := protocol.VLANName(network, vlan)
	vswitch, is := classify(links, name, protocol.KindVLAN, bridge.Name, uid)
	switch is {
	case foreign:
		return none, notMadeHere(name)
	case leftover:
		if vswitch, err = m.startOver(ctx, name); err != nil {
			return none, err
		}
	}
	added, removed, err := m.gatewayChange(ctx, vswitch, spec.Gateways)
	if err != nil {
		return none, err
	}
	if err := m.present(ctx, is == mine, name, "", func() error { return m.sys.AddVLAN(ctx, name, vswitchAlias, bridge.Name, vlan) }); err != nil {
		return none, err
	}
	if err := m.applyGateways(ctx, network, name, added, removed); err != nil {
		return none, err
	}
	return protocol.VSwitch{Network: network, VLAN: vlan, Name: name, Gateways: spec.Gateways}, nil
}

// Attach adds a vSwitch's VLAN to a host's uplink, on uid's network.
func (m *Manager) Attach(ctx context.Context, network, vlan, host int, uid uint32) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	tap, gone, err := m.attachment(ctx, network, vlan, host, uid)
	switch {
	case err != nil:
		return err
	case gone != nil:
		return gone
	}
	return m.sys.AddPortVLAN(ctx, tap, vlan)
}

// Detach removes a vSwitch's VLAN from a host's uplink, on uid's network; with any of the three gone, it is done.
func (m *Manager) Detach(ctx context.Context, network, vlan, host int, uid uint32) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	tap, gone, err := m.attachment(ctx, network, vlan, host, uid)
	if err != nil || gone != nil {
		return err
	}
	return m.sys.DeletePortVLAN(ctx, tap, vlan)
}

// RouteDomain sends one more domain's names to a resolver on the bridge of uid's network.
func (m *Manager) RouteDomain(ctx context.Context, network int, domain string, uid uint32, spec protocol.DomainRouteSpec) (protocol.DomainRoute, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var none protocol.DomainRoute
	if err := checkDomain(domain); err != nil {
		return none, err
	}
	if !spec.Resolver.IsValid() || spec.Resolver.Port() == 0 {
		return none, fail(protocol.CodeInvalid, "a resolver is an address and a port, such as 198.51.100.1:5354")
	}
	_, bridge, err := m.securedNetwork(ctx, network, uid)
	if err != nil {
		return none, err
	}
	onBridge := slices.ContainsFunc(bridge.Addresses, func(a netip.Prefix) bool { return a.Addr() == spec.Resolver.Addr() })
	if !onBridge {
		return none, fail(protocol.CodeRefused, "%s is not an address of %s", spec.Resolver.Addr(), bridge.Name)
	}
	current, err := m.sys.DomainRouting(ctx, bridge.Name)
	if err != nil {
		return none, err
	}
	if len(current.Resolvers) > 0 && !slices.Equal(current.Resolvers, []netip.AddrPort{spec.Resolver}) {
		return none, fail(protocol.CodeConflict, "%s already routes its domains to %s", bridge.Name, current.Resolvers[0])
	}
	domains := current.Domains
	if !slices.Contains(domains, domain) {
		domains = append(slices.Clone(domains), domain)
	}
	slices.Sort(domains)
	if err := m.sys.SetDomainRouting(ctx, bridge.Name, spec.Resolver, domains); err != nil {
		return none, err
	}
	return protocol.DomainRoute{Network: network, Resolver: spec.Resolver, Domains: domains}, nil
}

// RemoveDomain stops routing one domain of uid's network, and the resolver with the last; with no network it is done.
func (m *Manager) RemoveDomain(ctx context.Context, network int, domain string, uid uint32) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := checkDomain(domain); err != nil {
		return err
	}
	_, bridge, present, err := m.network(ctx, network, uid)
	if err != nil || !present {
		return err
	}
	current, err := m.sys.DomainRouting(ctx, bridge.Name)
	if err != nil {
		return err
	}
	rest := slices.DeleteFunc(slices.Clone(current.Domains), func(d string) bool { return d == domain })
	switch {
	case len(rest) == 0 && len(current.Domains) == 0 && len(current.Resolvers) == 0:
		return nil
	case len(rest) == 0:
		return m.sys.RevertDomainRouting(ctx, bridge.Name)
	case len(rest) == len(current.Domains):
		return nil
	case len(current.Resolvers) == 0:
		return fail(protocol.CodeConflict, "%s routes its domains to no resolver: route a domain again first", bridge.Name)
	}
	return m.sys.SetDomainRouting(ctx, bridge.Name, current.Resolvers[0], rest)
}

// RedirectDNS sends DNS arriving from uid's network on a gateway of its bridge to a high port of that gateway; a
// repeated request replaces the redirect.
func (m *Manager) RedirectDNS(ctx context.Context, network int, uid uint32, spec protocol.DNSRedirectSpec) (protocol.DNSRedirect, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var none protocol.DNSRedirect
	if !spec.To.IsValid() || !spec.To.Addr().Is4() {
		return none, fail(protocol.CodeInvalid, "a redirect goes to an IPv4 address and a port, such as 198.51.100.1:10053")
	}
	if spec.To.Port() < protocol.MinRedirectPort {
		return none, fail(protocol.CodeRefused, "DNS is redirected only to a port from %d up, which any user may bind", protocol.MinRedirectPort)
	}
	_, bridge, err := m.securedNetwork(ctx, network, uid)
	if err != nil {
		return none, err
	}
	if !slices.ContainsFunc(bridge.Addresses, func(a netip.Prefix) bool { return a.Addr() == spec.To.Addr() }) {
		return none, fail(protocol.CodeRefused, "%s is not an address of %s", spec.To.Addr(), bridge.Name)
	}
	if err := m.sys.SetDNSRedirect(ctx, dnsTable(network), bridge.Name, spec.To); err != nil {
		return none, err
	}
	return protocol.DNSRedirect{Network: network, To: spec.To}, nil
}

// RemoveDNSRedirect stops redirecting the DNS of uid's network, also when its bridge is gone or half made.
func (m *Manager) RemoveDNSRedirect(ctx context.Context, network int, uid uint32) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, _, _, err := m.network(ctx, network, uid); err != nil {
		return err
	}
	return m.sys.DeleteDNSRedirect(ctx, dnsTable(network))
}

// RemoveUplink removes a host's tap of uid's network, detached first, unless a VM holds it; with either gone it is done.
func (m *Manager) RemoveUplink(ctx context.Context, network, host int, uid uint32) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := checkHostID(host); err != nil {
		return err
	}
	links, bridge, present, err := m.network(ctx, network, uid)
	if err != nil || !present {
		return err
	}
	name := protocol.TapName(network, host)
	tap, is := classify(links, name, protocol.KindTap, bridge.Name, uid)
	switch is {
	case missing:
		return nil
	case leftover:
		return m.sys.DeleteLink(ctx, name)
	case foreign:
		return notMadeHere(name)
	case othersOwn:
		return othersUplink(name)
	}
	if tap.Carrier {
		return fail(protocol.CodeConflict, "the uplink %s is held open, by a running VM: stop it first", name)
	}
	for _, link := range links {
		if tap.Master == "" || !isOwnVSwitch(link, bridge.Name) {
			continue
		}
		if err := m.sys.DeletePortVLAN(ctx, name, link.VLAN); err != nil {
			return err
		}
	}
	return m.sys.DeleteLink(ctx, name)
}

// RemoveVSwitch removes a VLAN interface of uid's network, its gateways and attachments; with no network it is done.
func (m *Manager) RemoveVSwitch(ctx context.Context, network, vlan int, uid uint32) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := checkVLAN(vlan); err != nil {
		return err
	}
	links, bridge, present, err := m.network(ctx, network, uid)
	if err != nil || !present {
		return err
	}
	name := protocol.VLANName(network, vlan)
	vswitch, is := classify(links, name, protocol.KindVLAN, bridge.Name, uid)
	if is == foreign {
		return notMadeHere(name)
	}
	if err := m.secure(ctx, network, vswitch.Addresses); err != nil {
		return err
	}
	for _, link := range links {
		if !isUplinkOf(link, bridge.Name) {
			continue
		}
		if err := m.sys.DeletePortVLAN(ctx, link.Name, vlan); err != nil {
			return err
		}
	}
	if is != missing {
		if err := m.sys.DeleteLink(ctx, name); err != nil {
			return err
		}
	}
	if err := m.sys.DeleteBridgeVLAN(ctx, bridge.Name, vlan); err != nil {
		return err
	}
	return m.secure(ctx, network, nil)
}

// RemoveNetwork removes uid's network, its links before its rules: its bridge and everything the daemon made for it, whole or half made.
func (m *Manager) RemoveNetwork(ctx context.Context, network int, uid uint32) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := checkNetworkID(network); err != nil {
		return err
	}
	links, err := m.sys.Links(ctx)
	if err != nil {
		return err
	}
	name := protocol.BridgeName(network)
	_, is := classify(links, name, protocol.KindBridge, name, uid)
	if is == othersOwn || is == foreign {
		return refuseNetwork(is, name, network)
	}
	for _, link := range links {
		if !isNetworkPart(links, link, name) {
			continue
		}
		if err := m.sys.DeleteLink(ctx, link.Name); err != nil {
			return err
		}
	}
	if is != missing {
		if err := m.sys.DeleteLink(ctx, name); err != nil {
			return err
		}
	}
	if err := m.sys.DisallowDockerForward(ctx, name); err != nil {
		return err
	}
	if err := m.sys.DeleteDNSRedirect(ctx, dnsTable(network)); err != nil {
		return err
	}
	return m.sys.DeleteNetworkRules(ctx, natTable(network))
}

// securedNetwork is ownNetwork, after putting back the network's rules.
func (m *Manager) securedNetwork(ctx context.Context, network int, uid uint32) ([]Link, Link, error) {
	links, bridge, err := m.ownNetwork(ctx, network, uid)
	if err != nil {
		return nil, Link{}, err
	}
	return links, bridge, m.secure(ctx, network, nil)
}

// present makes a link that does not exist, and sets one that does up.
func (m *Manager) present(ctx context.Context, exists bool, name, master string, add func() error) error {
	if exists {
		return m.sys.BringUp(ctx, name, master)
	}
	return add()
}

// network reads the links and finds network's bridge; present says whether it is there, the daemon's and uid's.
func (m *Manager) network(ctx context.Context, network int, uid uint32) (links []Link, bridge Link, present bool, err error) {
	if err := checkNetworkID(network); err != nil {
		return nil, Link{}, false, err
	}
	if links, err = m.sys.Links(ctx); err != nil {
		return nil, Link{}, false, err
	}
	name := protocol.BridgeName(network)
	bridge, is := classify(links, name, protocol.KindBridge, name, uid)
	switch is {
	case othersOwn, foreign:
		return nil, Link{}, false, refuseNetwork(is, name, network)
	case missing, leftover:
		return links, bridge, false, nil
	}
	return links, bridge, true, nil
}

// ownNetwork is network, with a network that is not there refused as not found.
func (m *Manager) ownNetwork(ctx context.Context, network int, uid uint32) ([]Link, Link, error) {
	links, bridge, present, err := m.network(ctx, network, uid)
	if err == nil && !present {
		err = fail(protocol.CodeNotFound, "network %d does not exist", network)
	}
	return links, bridge, err
}

// attachment finds the tap a vSwitch's VLAN goes on, on uid's network; gone names what is not there or no port.
func (m *Manager) attachment(ctx context.Context, network, vlan, host int, uid uint32) (tap string, gone, err error) {
	if err := checkVLAN(vlan); err != nil {
		return "", nil, err
	}
	if err := checkHostID(host); err != nil {
		return "", nil, err
	}
	links, bridge, present, err := m.network(ctx, network, uid)
	switch {
	case err != nil:
		return "", nil, err
	case !present:
		return "", fail(protocol.CodeNotFound, "network %d does not exist", network), nil
	}
	if err := m.secure(ctx, network, nil); err != nil {
		return "", nil, err
	}
	noVSwitch := fail(protocol.CodeNotFound, "network %d has no vSwitch %d", network, vlan)
	switch _, is := classify(links, protocol.VLANName(network, vlan), protocol.KindVLAN, bridge.Name, uid); is {
	case foreign:
		return "", nil, noVSwitch
	case missing, leftover:
		return "", noVSwitch, nil
	}
	noUplink := fail(protocol.CodeNotFound, "network %d has no uplink for host %d", network, host)
	link, is := classify(links, protocol.TapName(network, host), protocol.KindTap, bridge.Name, uid)
	switch {
	case is == foreign:
		return "", nil, noUplink
	case is == missing || is == leftover || link.Master != bridge.Name:
		return "", noUplink, nil
	}
	return link.Name, nil, nil
}

// startOver deletes a link the daemon began and never marked, so that it is made again.
func (m *Manager) startOver(ctx context.Context, name string) (Link, error) {
	return Link{Name: name}, m.sys.DeleteLink(ctx, name)
}

// gatewayChange names the gateways a link lacks and the ones it holds that the list does not name, after checking that
// each one added overlaps no route but those of the ones removed.
func (m *Manager) gatewayChange(ctx context.Context, link Link, gateways []netip.Prefix) (added, removed []netip.Prefix, err error) {
	for _, address := range link.Addresses {
		if !slices.Contains(gateways, address) {
			removed = append(removed, address)
		}
	}
	for _, gateway := range gateways {
		if !slices.Contains(link.Addresses, gateway) {
			added = append(added, gateway)
		}
	}
	if len(added) == 0 {
		return nil, removed, nil
	}
	routes, err := m.sys.Routes(ctx)
	if err != nil {
		return nil, nil, err
	}
	routes = slices.DeleteFunc(slices.Clone(routes), func(route Route) bool {
		return route.Dev == link.Name && slices.ContainsFunc(removed, func(r netip.Prefix) bool { return r.Masked().Overlaps(route.Dst) })
	})
	for _, gateway := range added {
		if route, overlaps := overlappingRoute(gateway, routes); overlaps {
			return nil, nil, fail(protocol.CodeConflict, "%s overlaps the route %s on %s", gateway, route.Dst, route.Dev)
		}
	}
	return added, removed, nil
}

// keepsResolver refuses to remove the gateway that the bridge's routed domains are sent to.
func (m *Manager) keepsResolver(ctx context.Context, bridge string, removed []netip.Prefix) error {
	if len(removed) == 0 {
		return nil
	}
	routing, err := m.sys.DomainRouting(ctx, bridge)
	var failure *protocol.Error
	if errors.As(err, &failure) && failure.Code == protocol.CodeUnsupported {
		return nil // without systemd-resolved, no domain is routed
	}
	if err != nil {
		return err
	}
	for _, resolver := range routing.Resolvers {
		for _, gateway := range removed {
			if gateway.Addr() == resolver.Addr() {
				return fail(protocol.CodeConflict, "%s is the resolver of the domains %s routes: remove them first", resolver, bridge)
			}
		}
	}
	return nil
}

// keepsRedirect refuses to remove the gateway that the network's DNS is redirected to.
func (m *Manager) keepsRedirect(ctx context.Context, network int, removed []netip.Prefix) error {
	if len(removed) == 0 {
		return nil
	}
	to, err := m.sys.DNSRedirect(ctx, dnsTable(network))
	if err != nil {
		return err
	}
	for _, gateway := range removed {
		if to.IsValid() && gateway.Addr() == to.Addr() {
			return fail(protocol.CodeConflict, "%s is where network %d's DNS is redirected: remove the redirect first", to, network)
		}
	}
	return nil
}

// changeGateways removes before it adds: a new gateway in an old one's subnet would be a secondary address, deleted with it.
func (m *Manager) changeGateways(ctx context.Context, link string, added, removed []netip.Prefix) error {
	for _, gateway := range removed {
		if err := m.sys.DeleteAddress(ctx, link, gateway); err != nil {
			return err
		}
	}
	for _, gateway := range added {
		if err := m.sys.AddAddress(ctx, link, gateway); err != nil {
			return err
		}
	}
	return nil
}

// applyGateways narrows the network's rules to the gateways that stay, changes the link's addresses, then widens them.
func (m *Manager) applyGateways(ctx context.Context, network int, link string, added, removed []netip.Prefix) error {
	// Always first: it also gives a bridge made, or found without its rules, its rules before it holds an address.
	if err := m.secure(ctx, network, removed); err != nil {
		return err
	}
	if err := m.changeGateways(ctx, link, added, removed); err != nil {
		return err
	}
	return m.secure(ctx, network, nil)
}

// secure sets the rules for network's subnets but those of the gateways it leaves out.
func (m *Manager) secure(ctx context.Context, network int, without []netip.Prefix) error {
	links, err := m.sys.Links(ctx)
	if err != nil {
		return err
	}
	name := protocol.BridgeName(network)
	var sources []netip.Prefix
	for _, link := range links {
		if link.Name != name && !isOwnVSwitch(link, name) {
			continue
		}
		for _, address := range link.Addresses {
			if !slices.Contains(without, address) {
				sources = append(sources, address.Masked())
			}
		}
	}
	slices.SortFunc(sources, func(a, b netip.Prefix) int { return a.Addr().Compare(b.Addr()) })
	return m.sys.SetNetworkRules(ctx, natTable(network), name, sources)
}

// checkFirewalld refuses a request that makes an interface while a running firewalld would not hold it in the zone, now
// or after its next reload.
func (m *Manager) checkFirewalld(ctx context.Context) error {
	binding, err := m.sys.FirewalldBinding(ctx)
	if err != nil || !binding.Running {
		return err
	}
	var major, minor, patch int
	if _, err := fmt.Sscanf(binding.Version, "%d.%d.%d", &major, &minor, &patch); err == nil && major == 0 && (minor < 6 || minor == 6 && patch < 4) {
		return fail(protocol.CodeUnsupported, "firewalld %s does not match an interface wildcard; the daemon needs firewalld 0.6.4 or later", binding.Version)
	}
	var missing []string
	if !binding.Permanent {
		missing = append(missing, "firewall-cmd --permanent --zone="+firewalldZone+" --add-interface="+interfaceWildcard)
	}
	if !binding.Runtime {
		missing = append(missing, "firewall-cmd --zone="+firewalldZone+" --add-interface="+interfaceWildcard)
	}
	switch {
	case len(missing) == 2:
		return fail(protocol.CodeUnsupported, "firewalld's zone %s does not hold the interfaces %s; as root, run: %s", firewalldZone, interfaceWildcard, strings.Join(missing, " && "))
	case !binding.Permanent:
		return fail(protocol.CodeUnsupported, "firewalld's zone %s holds the interfaces %s only until its next reload; as root, run: %s", firewalldZone, interfaceWildcard, missing[0])
	case !binding.Runtime:
		return fail(protocol.CodeUnsupported, "firewalld's zone %s holds the interfaces %s only from its next reload; as root, run: %s", firewalldZone, interfaceWildcard, missing[0])
	}
	return nil
}

func findLink(links []Link, name string) (Link, bool) {
	for _, link := range links {
		if link.Name == name {
			return link, true
		}
	}
	return Link{Name: name}, false
}

// isNetworkPart says whether a link is a tap or a VLAN interface the daemon made, or began, for a bridge, for any user, as root sees it.
func isNetworkPart(links []Link, link Link, bridge string) bool {
	kind := partKind(link.Name, bridge)
	if kind == "" {
		return false
	}
	is := classifyLink(links, link, kind, bridge, 0)
	return is == leftover || is == mine
}
