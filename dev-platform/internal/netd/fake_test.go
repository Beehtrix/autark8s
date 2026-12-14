// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package netd

import (
	"context"
	"encoding/pem"
	"fmt"
	"maps"
	"net/netip"
	"slices"

	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

// fakeSystem is a workstation in memory: it holds what the daemon made and what the test put there.
type fakeSystem struct {
	links     map[string]*Link
	routes    []Route
	portVLANs map[string][]int
	// bridgeVLANs are the VLANs each bridge itself carries.
	bridgeVLANs map[string][]int
	forwarding  bool
	firewall    string
	binding     FirewalldBinding
	masquerade  map[string][]netip.Prefix
	guarded     map[string]string
	docker      map[string]bool
	routing     map[string]DomainRouting
	// redirects are the DNS redirect tables: their bridge and where they send DNS.
	redirects map[string]fakeRedirect
	up        map[string]bool
	// noResolved makes systemd-resolved not answer.
	noResolved bool
	// before runs ahead of each change, named by its method; an error stops the change.
	before func(ctx context.Context, change string) error
	// trust is the system trust store; nil when the workstation has none the daemon handles.
	trust *fakeTrust
}

// fakeTrust is a system trust store in memory: its anchors by name, and the bundle its last rebuild made.
type fakeTrust struct {
	anchors map[string][]byte
	bundle  [][]byte
	// rebuilds counts the rebuilds.
	rebuilds int
	// ignores: a rebuild leaves the bundle as it was.
	ignores bool
	// before runs ahead of each change, named by its method; an error stops the change.
	before func(change string) error
}

func (f *fakeTrust) step(change string) error {
	if f.before == nil {
		return nil
	}
	return f.before(change)
}

func (f *fakeTrust) Anchor(name string) ([]byte, error) { return f.anchors[name], nil }

func (f *fakeTrust) SetAnchor(name string, data []byte) error {
	if err := f.step("SetAnchor"); err != nil {
		return err
	}
	f.anchors[name] = data
	return nil
}

func (f *fakeTrust) DeleteAnchor(name string) (bool, error) {
	if err := f.step("DeleteAnchor"); err != nil {
		return false, err
	}
	_, held := f.anchors[name]
	delete(f.anchors, name)
	return held, nil
}

func (f *fakeTrust) Anchors() ([]string, error) { return slices.Sorted(maps.Keys(f.anchors)), nil }

func (f *fakeTrust) Trusted() ([][]byte, error) { return f.bundle, nil }

func (f *fakeTrust) Rebuild(context.Context) error {
	if err := f.step("Rebuild"); err != nil {
		return err
	}
	f.rebuilds++
	if f.ignores {
		return nil
	}
	f.bundle = nil
	for _, name := range slices.Sorted(maps.Keys(f.anchors)) {
		block, _ := pem.Decode(f.anchors[name])
		f.bundle = append(f.bundle, block.Bytes)
	}
	return nil
}

// state renders everything the fake holds, to compare before and after a request.
type fakeRedirect struct {
	bridge string
	to     netip.AddrPort
}

func (f *fakeSystem) state() string {
	links, _ := f.Links(context.Background())
	return fmt.Sprintf("links %+v\nroutes %+v\nport VLANs %v\nbridge VLANs %v\nforwarding %v\nfirewall %q\nbinding %+v\nmasquerade %v\nguarded %v\ndocker %v\nrouting %+v\nredirects %v\nup %v",
		links, f.routes, f.portVLANs, f.bridgeVLANs, f.forwarding, f.firewall, f.binding, f.masquerade, f.guarded, f.docker, f.routing, f.redirects, f.up)
}

func (f *fakeSystem) step(ctx context.Context, change string) error {
	if f.before == nil {
		return nil
	}
	return f.before(ctx, change)
}

func newFakeSystem() *fakeSystem {
	return &fakeSystem{
		links:       map[string]*Link{},
		forwarding:  true,
		routes:      []Route{{Dst: netip.MustParsePrefix("0.0.0.0/0"), Dev: "eth0"}, {Dst: netip.MustParsePrefix("192.168.1.0/24"), Dev: "eth0"}},
		portVLANs:   map[string][]int{},
		bridgeVLANs: map[string][]int{},
		binding:     FirewalldBinding{Running: true, Version: "2.5.2", Runtime: true, Permanent: true},
		masquerade:  map[string][]netip.Prefix{},
		guarded:     map[string]string{},
		docker:      map[string]bool{},
		routing:     map[string]DomainRouting{},
		redirects:   map[string]fakeRedirect{},
		up:          map[string]bool{},
		trust:       &fakeTrust{anchors: map[string][]byte{}},
	}
}

func (f *fakeSystem) TrustStore(context.Context) (TrustStore, error) {
	if f.trust == nil {
		return nil, fail(protocol.CodeUnsupported, "this workstation's system trust store is not one the daemon handles")
	}
	return f.trust, nil
}

func (f *fakeSystem) Links(context.Context) ([]Link, error) {
	names := make([]string, 0, len(f.links))
	for name := range f.links {
		names = append(names, name)
	}
	slices.Sort(names)
	links := make([]Link, len(names))
	for i, name := range names {
		links[i] = *f.links[name]
	}
	return links, nil
}

func (f *fakeSystem) Routes(context.Context) ([]Route, error) { return f.routes, nil }

func (f *fakeSystem) add(link Link) error {
	if _, exists := f.links[link.Name]; exists {
		return fmt.Errorf("RTNETLINK answers: File exists: %s", link.Name)
	}
	f.links[link.Name] = &link
	f.up[link.Name] = true
	return nil
}

func (f *fakeSystem) BringUp(ctx context.Context, name, master string) error {
	if err := f.step(ctx, "BringUp"); err != nil {
		return err
	}
	if master != "" {
		f.links[name].Master = master
	}
	f.up[name] = true
	return nil
}

func (f *fakeSystem) AddBridge(ctx context.Context, name, alias string) error {
	if err := f.step(ctx, "AddBridge"); err != nil {
		return err
	}
	return f.add(Link{Name: name, Kind: "bridge", Alias: alias, VLANFiltering: true})
}

func (f *fakeSystem) AddTap(ctx context.Context, name, alias string, _ uint32, bridge string) error {
	if err := f.step(ctx, "AddTap"); err != nil {
		return err
	}
	return f.add(Link{Name: name, Kind: "tun", Alias: alias, Master: bridge})
}

func (f *fakeSystem) AddVLAN(ctx context.Context, name, alias, bridge string, vlan int) error {
	if err := f.step(ctx, "AddVLAN"); err != nil {
		return err
	}
	if !slices.Contains(f.bridgeVLANs[bridge], vlan) {
		f.bridgeVLANs[bridge] = append(f.bridgeVLANs[bridge], vlan)
	}
	return f.add(Link{Name: name, Kind: "vlan", Alias: alias, Parent: bridge, VLAN: vlan})
}

func (f *fakeSystem) DeleteBridgeVLAN(ctx context.Context, bridge string, vlan int) error {
	if err := f.step(ctx, "DeleteBridgeVLAN"); err != nil {
		return err
	}
	f.bridgeVLANs[bridge] = slices.DeleteFunc(f.bridgeVLANs[bridge], func(v int) bool { return v == vlan })
	return nil
}

func (f *fakeSystem) AddAddress(ctx context.Context, link string, address netip.Prefix) error {
	if err := f.step(ctx, "AddAddress"); err != nil {
		return err
	}
	f.links[link].Addresses = append(f.links[link].Addresses, address)
	f.routes = append(f.routes, Route{Dst: address.Masked(), Dev: link})
	return nil
}

func (f *fakeSystem) DeleteAddress(ctx context.Context, link string, address netip.Prefix) error {
	if err := f.step(ctx, "DeleteAddress"); err != nil {
		return err
	}
	if !slices.Contains(f.links[link].Addresses, address) {
		return fmt.Errorf("RTNETLINK answers: Cannot assign requested address: %s", address)
	}
	f.links[link].Addresses = slices.DeleteFunc(f.links[link].Addresses, func(a netip.Prefix) bool { return a == address })
	f.routes = slices.DeleteFunc(f.routes, func(r Route) bool { return r.Dev == link && r.Dst == address.Masked() })
	return nil
}

func (f *fakeSystem) DeleteLink(ctx context.Context, name string) error {
	if err := f.step(ctx, "DeleteLink"); err != nil {
		return err
	}
	if _, exists := f.links[name]; !exists {
		return fmt.Errorf("Cannot find device %q", name)
	}
	delete(f.links, name)
	delete(f.up, name)
	delete(f.portVLANs, name)
	delete(f.bridgeVLANs, name)
	delete(f.routing, name)
	f.routes = slices.DeleteFunc(f.routes, func(r Route) bool { return r.Dev == name })
	return nil
}

func (f *fakeSystem) AddPortVLAN(ctx context.Context, port string, vlan int) error {
	if err := f.step(ctx, "AddPortVLAN"); err != nil {
		return err
	}
	if !slices.Contains(f.portVLANs[port], vlan) {
		f.portVLANs[port] = append(f.portVLANs[port], vlan)
	}
	return nil
}

func (f *fakeSystem) DeletePortVLAN(ctx context.Context, port string, vlan int) error {
	if err := f.step(ctx, "DeletePortVLAN"); err != nil {
		return err
	}
	if link, exists := f.links[port]; exists && link.Master == "" {
		return fmt.Errorf("RTNETLINK answers: Operation not supported: %s is no bridge's port", port)
	}
	f.portVLANs[port] = slices.DeleteFunc(f.portVLANs[port], func(v int) bool { return v == vlan })
	return nil
}

func (f *fakeSystem) Forwarding(context.Context) (bool, error) { return f.forwarding, nil }

func (f *fakeSystem) UnsupportedFirewall(context.Context) (string, error) { return f.firewall, nil }

func (f *fakeSystem) FirewalldBinding(context.Context) (FirewalldBinding, error) {
	return f.binding, nil
}

func (f *fakeSystem) SetNetworkRules(ctx context.Context, table, bridge string, sources []netip.Prefix) error {
	if err := f.step(ctx, "SetNetworkRules"); err != nil {
		return err
	}
	f.masquerade[table] = sources
	f.guarded[table] = bridge
	return nil
}

func (f *fakeSystem) DeleteNetworkRules(ctx context.Context, table string) error {
	if err := f.step(ctx, "DeleteNetworkRules"); err != nil {
		return err
	}
	delete(f.masquerade, table)
	delete(f.guarded, table)
	return nil
}

func (f *fakeSystem) SetDNSRedirect(ctx context.Context, table, bridge string, to netip.AddrPort) error {
	if err := f.step(ctx, "SetDNSRedirect"); err != nil {
		return err
	}
	f.redirects[table] = fakeRedirect{bridge: bridge, to: to}
	return nil
}

func (f *fakeSystem) DeleteDNSRedirect(ctx context.Context, table string) error {
	if err := f.step(ctx, "DeleteDNSRedirect"); err != nil {
		return err
	}
	delete(f.redirects, table)
	return nil
}

func (f *fakeSystem) DNSRedirect(_ context.Context, table string) (netip.AddrPort, error) {
	return f.redirects[table].to, nil
}

func (f *fakeSystem) AllowDockerForward(ctx context.Context, bridge string) error {
	if err := f.step(ctx, "AllowDockerForward"); err != nil {
		return err
	}
	f.docker[bridge] = true
	return nil
}

func (f *fakeSystem) DisallowDockerForward(ctx context.Context, bridge string) error {
	if err := f.step(ctx, "DisallowDockerForward"); err != nil {
		return err
	}
	delete(f.docker, bridge)
	return nil
}

func (f *fakeSystem) DomainRouting(_ context.Context, link string) (DomainRouting, error) {
	if f.noResolved {
		return DomainRouting{}, fail(protocol.CodeUnsupported, "systemd-resolved does not answer for %s", link)
	}
	return f.routing[link], nil
}

func (f *fakeSystem) SetDomainRouting(ctx context.Context, link string, resolver netip.AddrPort, domains []string) error {
	if err := f.step(ctx, "SetDomainRouting"); err != nil {
		return err
	}
	f.routing[link] = DomainRouting{Resolvers: []netip.AddrPort{resolver}, Domains: domains}
	return nil
}

func (f *fakeSystem) RevertDomainRouting(ctx context.Context, link string) error {
	if err := f.step(ctx, "RevertDomainRouting"); err != nil {
		return err
	}
	delete(f.routing, link)
	return nil
}
