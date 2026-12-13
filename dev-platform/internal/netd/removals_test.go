// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package netd

import (
	"context"
	"errors"
	"net/netip"
	"reflect"
	"slices"
	"testing"

	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

// fullNetwork is madeNetwork with vSwitch 4001, host 1 attached to both vSwitches, host 2 to 4000, and two domains routed.
func fullNetwork(t *testing.T) (*fakeSystem, *Manager) {
	t.Helper()
	sys, m := madeNetwork(t)
	ctx := context.Background()
	_, err := m.CreateVSwitch(ctx, 0, 4001, testUID, vswitchSpec("10.9.0.1/24"))
	must(t, err)
	must(t, m.Attach(ctx, 0, 4000, 1, testUID))
	must(t, m.Attach(ctx, 0, 4001, 1, testUID))
	must(t, m.Attach(ctx, 0, 4000, 2, testUID))
	for _, domain := range []string{"dev.internal", "ci.internal"} {
		_, err = m.RouteDomain(ctx, 0, domain, testUID, resolverSpec("198.51.100.1:5354"))
		must(t, err)
	}
	return sys, m
}

// workstation is what a fake workstation holds, for comparing two of them.
type workstation struct {
	Links       []Link
	PortVLANs   map[string][]int
	BridgeVLANs map[string][]int
	Sources     map[string][]netip.Prefix
	Docker      map[string]bool
	Routing     map[string]DomainRouting
	Routes      []Route
}

func snapshot(sys *fakeSystem) workstation {
	links, _ := sys.Links(context.Background())
	routes := slices.Clone(sys.routes)
	slices.SortFunc(routes, func(a, b Route) int { return a.Dst.Addr().Compare(b.Dst.Addr()) })
	portVLANs := map[string][]int{}
	for port, vlans := range sys.portVLANs {
		if len(vlans) > 0 {
			portVLANs[port] = slices.Sorted(slices.Values(vlans))
		}
	}
	bridgeVLANs := map[string][]int{}
	for bridge, vlans := range sys.bridgeVLANs {
		if len(vlans) > 0 {
			bridgeVLANs[bridge] = slices.Sorted(slices.Values(vlans))
		}
	}
	return workstation{links, portVLANs, bridgeVLANs, sys.masquerade, sys.docker, sys.routing, routes}
}

func TestRemoveDomainKeepsTheOtherDomainsResolving(t *testing.T) {
	sys, m := fullNetwork(t)
	for range 2 {
		must(t, m.RemoveDomain(context.Background(), 0, "dev.internal", testUID))
	}
	want := DomainRouting{Resolvers: []netip.AddrPort{netip.MustParseAddrPort("198.51.100.1:5354")}, Domains: []string{"ci.internal"}}
	if got := sys.routing["a8s0"]; !reflect.DeepEqual(got, want) {
		t.Errorf("the bridge routes %+v, want %+v", got, want)
	}
}

func TestRemovingTheLastDomainTakesTheResolverWithIt(t *testing.T) {
	sys, m := fullNetwork(t)
	ctx := context.Background()
	must(t, m.RemoveDomain(ctx, 0, "dev.internal", testUID))
	must(t, m.RemoveDomain(ctx, 0, "ci.internal", testUID))
	if routing, routed := sys.routing["a8s0"]; routed {
		t.Errorf("after the last domain the bridge routes %+v", routing)
	}
	must(t, m.RemoveDomain(ctx, 0, "ci.internal", testUID))
}

func TestRemoveDomainPutsBackNoResolverLeftWithoutDomains(t *testing.T) {
	sys, m := madeNetwork(t)
	sys.routing["a8s0"] = DomainRouting{Resolvers: []netip.AddrPort{netip.MustParseAddrPort("198.51.100.1:5354")}}
	must(t, m.RemoveDomain(context.Background(), 0, "dev.internal", testUID))
	if routing, routed := sys.routing["a8s0"]; routed {
		t.Errorf("the bridge still routes %+v", routing)
	}
}

func TestRemoveDomainRefusals(t *testing.T) {
	cases := []struct {
		name    string
		network int
		domain  string
		code    protocol.ErrorCode
		reason  string
	}{
		{name: "a public domain", domain: "example.com", code: protocol.CodeRefused, reason: "ending in .internal"},
		{name: "every domain", domain: ".", code: protocol.CodeInvalid, reason: "not a domain name"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sys, m := fullNetwork(t)
			before := snapshot(sys)
			wantError(t, m.RemoveDomain(context.Background(), c.network, c.domain, testUID), c.code, c.reason)
			if after := snapshot(sys); !reflect.DeepEqual(before, after) {
				t.Errorf("a refused request changed the workstation: %+v", after)
			}
		})
	}
}

func TestRemoveUplinkDetachesItFirstAndRemovesOnlyThatTap(t *testing.T) {
	sys, m := fullNetwork(t)
	sys.before = func(_ context.Context, change string) error {
		if change == "DeleteLink" && len(sys.portVLANs["a8s0-h1"]) != 0 {
			return errors.New("the tap was deleted while attached")
		}
		return nil
	}
	for range 2 {
		must(t, m.RemoveUplink(context.Background(), 0, 1, testUID))
	}
	if _, kept := sys.links["a8s0-h1"]; kept {
		t.Error("the tap is still there")
	}
	if sys.links["a8s0-h2"] == nil || !reflect.DeepEqual(sys.portVLANs["a8s0-h2"], []int{4000}) {
		t.Errorf("host 2's uplink changed: %+v, %v", sys.links["a8s0-h2"], sys.portVLANs)
	}
}

func TestAnUplinkAVMHoldsOpenIsKept(t *testing.T) {
	sys, m := fullNetwork(t)
	sys.links["a8s0-h1"].Carrier = true
	before := snapshot(sys)
	wantError(t, m.RemoveUplink(context.Background(), 0, 1, testUID), protocol.CodeConflict, "a8s0-h1 is held open, by a running VM")
	if after := snapshot(sys); !reflect.DeepEqual(before, after) {
		t.Errorf("a refused request changed the workstation: %+v", after)
	}
}

func TestRemoveUplinkRefusals(t *testing.T) {
	cases := []struct {
		name          string
		network, host int
		tap           *Link
		code          protocol.ErrorCode
		reason        string
	}{
		{name: "a host outside the range", host: 1000, code: protocol.CodeInvalid, reason: "0 to 999"},
		{
			name: "a tap the daemon did not make", host: 9,
			tap:  &Link{Name: "a8s0-h9", Kind: "tun", Master: "a8s0"},
			code: protocol.CodeConflict, reason: "a8s0-h9 exists that this daemon did not make",
		},
		{
			name: "a marked tap of another bridge", host: 9,
			tap:  &Link{Name: "a8s0-h9", Kind: "tun", Master: "virbr0", Alias: protocol.UplinkAlias(testUID)},
			code: protocol.CodeConflict, reason: "a8s0-h9 exists that this daemon did not make",
		},
		{
			name: "another user's tap", host: 9,
			tap:  &Link{Name: "a8s0-h9", Kind: "tun", Master: "a8s0", Alias: protocol.UplinkAlias(1001)},
			code: protocol.CodeConflict, reason: "a8s0-h9 belongs to another user",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sys, m := fullNetwork(t)
			if c.tap != nil {
				sys.links[c.tap.Name] = c.tap
			}
			before := snapshot(sys)
			wantError(t, m.RemoveUplink(context.Background(), c.network, c.host, testUID), c.code, c.reason)
			if after := snapshot(sys); !reflect.DeepEqual(before, after) {
				t.Errorf("a refused request changed the workstation: %+v", after)
			}
		})
	}
}

func TestRootRemovesAnotherUsersUplink(t *testing.T) {
	sys, m := fullNetwork(t)
	sys.links["a8s0-h9"] = &Link{Name: "a8s0-h9", Kind: "tun", Master: "a8s0", Alias: protocol.UplinkAlias(1001)}
	must(t, m.RemoveUplink(context.Background(), 0, 9, 0))
	if _, kept := sys.links["a8s0-h9"]; kept {
		t.Error("the tap is still there")
	}
}

func TestRemoveUplinkRemovesAMarkedTapThatLostItsBridge(t *testing.T) {
	sys, m := fullNetwork(t)
	sys.links["a8s0-h9"] = &Link{Name: "a8s0-h9", Kind: "tun", Alias: protocol.UplinkAlias(testUID)}
	for range 2 {
		must(t, m.RemoveUplink(context.Background(), 0, 9, testUID))
	}
	if _, kept := sys.links["a8s0-h9"]; kept {
		t.Error("the tap is still there")
	}
}

func TestRemoveUplinkRemovesATapTheDaemonBeganAndNeverMarked(t *testing.T) {
	sys, m := fullNetwork(t)
	sys.links["a8s0-h9"] = &Link{Name: "a8s0-h9", Kind: "tun"}
	must(t, m.RemoveUplink(context.Background(), 0, 9, testUID))
	if _, kept := sys.links["a8s0-h9"]; kept {
		t.Error("the tap is still there")
	}
}

func TestRemoveVSwitchTakesItsGatewaysAndAttachmentsAndLeavesTheOther(t *testing.T) {
	sys, m := fullNetwork(t)
	for range 2 {
		must(t, m.RemoveVSwitch(context.Background(), 0, 4000, testUID))
	}
	if _, kept := sys.links["a8s0.4000"]; kept {
		t.Error("the VLAN interface is still there")
	}
	got := snapshot(sys)
	if want := map[string][]int{"a8s0-h1": {4001}}; !reflect.DeepEqual(got.PortVLANs, want) {
		t.Errorf("the taps carry %v, want %v", got.PortVLANs, want)
	}
	if want := map[string][]int{"a8s0": {4001}}; !reflect.DeepEqual(got.BridgeVLANs, want) {
		t.Errorf("the bridge carries %v, want %v", got.BridgeVLANs, want)
	}
	if want := prefixes("10.9.0.0/24", "198.51.100.0/24"); !reflect.DeepEqual(sys.masquerade["autark8s_dev_0"], want) {
		t.Errorf("the rules' sources are %v, want %v", sys.masquerade["autark8s_dev_0"], want)
	}
	if slices.ContainsFunc(sys.routes, func(r Route) bool { return r.Dst == netip.MustParsePrefix("192.0.2.0/29") }) {
		t.Errorf("the vSwitch's subnet is still routed: %v", sys.routes)
	}
}

func TestRemoveVSwitchRefusals(t *testing.T) {
	cases := []struct {
		name          string
		network, vlan int
		link          *Link
		code          protocol.ErrorCode
		reason        string
	}{
		{name: "a VLAN outside the range", vlan: 4092, code: protocol.CodeRefused, reason: "4000 to 4091"},
		{
			name: "a VLAN interface the daemon did not make", vlan: 4005,
			link: &Link{Name: "a8s0.4005", Kind: "vlan", Parent: "a8s0", VLAN: 4005, Alias: "mine"},
			code: protocol.CodeConflict, reason: "a8s0.4005 exists that this daemon did not make",
		},
		{
			name: "a VLAN interface of another bridge", vlan: 4005,
			link: &Link{Name: "a8s0.4005", Kind: "vlan", Parent: "virbr0", VLAN: 4005, Alias: vswitchAlias},
			code: protocol.CodeConflict, reason: "a8s0.4005 exists that this daemon did not make",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sys, m := fullNetwork(t)
			if c.link != nil {
				sys.links[c.link.Name] = c.link
			}
			before := snapshot(sys)
			wantError(t, m.RemoveVSwitch(context.Background(), c.network, c.vlan, testUID), c.code, c.reason)
			if after := snapshot(sys); !reflect.DeepEqual(before, after) {
				t.Errorf("a refused request changed the workstation: %+v", after)
			}
		})
	}
}

func TestRemoveVSwitchRemovesAVLANInterfaceTheDaemonBeganAndNeverMarked(t *testing.T) {
	sys, m := fullNetwork(t)
	sys.links["a8s0.4009"] = &Link{Name: "a8s0.4009", Kind: "vlan", Parent: "a8s0", VLAN: 4009}
	must(t, m.RemoveVSwitch(context.Background(), 0, 4009, testUID))
	if _, kept := sys.links["a8s0.4009"]; kept {
		t.Error("the VLAN interface is still there")
	}
}

func TestRepeatedCreateNetworkSetsItsGatewaysToTheList(t *testing.T) {
	sys, m := fullNetwork(t)
	ctx := context.Background()
	_, err := m.CreateNetwork(ctx, 0, testUID, networkSpec("198.51.100.1/24", "203.0.113.1/26"))
	must(t, err)
	must(t, m.RemoveDomain(ctx, 0, "dev.internal", testUID))
	must(t, m.RemoveDomain(ctx, 0, "ci.internal", testUID))
	for range 2 {
		_, err = m.CreateNetwork(ctx, 0, testUID, networkSpec("203.0.113.1/26"))
		must(t, err)
	}
	if got := sys.links["a8s0"].Addresses; !reflect.DeepEqual(got, prefixes("203.0.113.1/26")) {
		t.Errorf("the bridge holds %v", got)
	}
	if want := prefixes("10.9.0.0/24", "192.0.2.0/29", "203.0.113.0/26"); !reflect.DeepEqual(sys.masquerade["autark8s_dev_0"], want) {
		t.Errorf("the rules' sources are %v, want %v", sys.masquerade["autark8s_dev_0"], want)
	}
	if slices.ContainsFunc(sys.routes, func(r Route) bool { return r.Dst == netip.MustParsePrefix("198.51.100.0/24") }) {
		t.Errorf("the removed range is still routed: %v", sys.routes)
	}
}

func TestAGatewayMayChangeWithinItsOwnRange(t *testing.T) {
	sys, m := madeNetwork(t)
	_, err := m.CreateNetwork(context.Background(), 0, testUID, networkSpec("198.51.100.1/25"))
	must(t, err)
	if got := sys.links["a8s0"].Addresses; !reflect.DeepEqual(got, prefixes("198.51.100.1/25")) {
		t.Errorf("the bridge holds %v", got)
	}
}

func TestAGatewayIsRemovedWithoutSystemdResolved(t *testing.T) {
	sys, m := madeNetwork(t)
	sys.noResolved = true
	_, err := m.CreateNetwork(context.Background(), 0, testUID, networkSpec("203.0.113.1/26"))
	must(t, err)
	if got := sys.links["a8s0"].Addresses; !reflect.DeepEqual(got, prefixes("203.0.113.1/26")) {
		t.Errorf("the bridge holds %v", got)
	}
}

func TestRepeatedCreateVSwitchSetsItsGatewaysToTheList(t *testing.T) {
	sys, m := fullNetwork(t)
	for range 2 {
		_, err := m.CreateVSwitch(context.Background(), 0, 4000, testUID, vswitchSpec("192.0.2.17/29"))
		must(t, err)
	}
	if got := sys.links["a8s0.4000"].Addresses; !reflect.DeepEqual(got, prefixes("192.0.2.17/29")) {
		t.Errorf("the vSwitch holds %v", got)
	}
	if want := prefixes("10.9.0.0/24", "192.0.2.16/29", "198.51.100.0/24"); !reflect.DeepEqual(sys.masquerade["autark8s_dev_0"], want) {
		t.Errorf("the rules' sources are %v, want %v", sys.masquerade["autark8s_dev_0"], want)
	}
}

func TestAChangedListOfGatewaysRefusals(t *testing.T) {
	cases := []struct {
		name    string
		prepare func(sys *fakeSystem)
		change  func(m *Manager) error
		code    protocol.ErrorCode
		reason  string
	}{
		{
			name: "moving a gateway into a route of another interface that covers the gateway it replaces",
			prepare: func(sys *fakeSystem) {
				sys.routes = append(sys.routes, Route{Dst: netip.MustParsePrefix("10.0.0.0/8"), Dev: "wg0"})
			},
			change: func(m *Manager) error {
				_, err := m.CreateVSwitch(context.Background(), 0, 4001, testUID, vswitchSpec("10.20.0.1/24"))
				return err
			},
			code: protocol.CodeConflict, reason: "overlaps the route 10.0.0.0/8 on wg0",
		},
		{
			name: "removing the gateway the domains are sent to",
			change: func(m *Manager) error {
				_, err := m.CreateNetwork(context.Background(), 0, testUID, networkSpec("203.0.113.1/26"))
				return err
			},
			code: protocol.CodeConflict, reason: "198.51.100.1:5354 is the resolver of the domains a8s0 routes",
		},
		{
			name: "adding a gateway wider than /20",
			change: func(m *Manager) error {
				_, err := m.CreateNetwork(context.Background(), 0, testUID, networkSpec("198.51.100.1/24", "10.99.0.1/16"))
				return err
			},
			code: protocol.CodeRefused, reason: "/20 or longer",
		},
		{
			name: "adding a gateway that overlaps a route, while removing one",
			change: func(m *Manager) error {
				_, err := m.CreateVSwitch(context.Background(), 0, 4000, testUID, vswitchSpec("192.168.1.1/29"))
				return err
			},
			code: protocol.CodeConflict, reason: "overlaps the route 192.168.1.0/24 on eth0",
		},
		{
			name: "moving a vSwitch's gateway onto the other vSwitch",
			change: func(m *Manager) error {
				_, err := m.CreateVSwitch(context.Background(), 0, 4000, testUID, vswitchSpec("10.9.0.9/29"))
				return err
			},
			code: protocol.CodeConflict, reason: "overlaps the route 10.9.0.0/24 on a8s0.4001",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sys, m := fullNetwork(t)
			if c.prepare != nil {
				c.prepare(sys)
			}
			before := snapshot(sys)
			wantError(t, c.change(m), c.code, c.reason)
			if after := snapshot(sys); !reflect.DeepEqual(before, after) {
				t.Errorf("a refused request changed the workstation: %+v", after)
			}
		})
	}
}

// removals are each removal, and a change of gateways, on fullNetwork.
var removals = map[string]func(m *Manager) error{
	"remove domain": func(m *Manager) error { return m.RemoveDomain(context.Background(), 0, "dev.internal", testUID) },
	"remove uplink": func(m *Manager) error { return m.RemoveUplink(context.Background(), 0, 1, testUID) },
	"remove vSwitch": func(m *Manager) error {
		return m.RemoveVSwitch(context.Background(), 0, 4000, testUID)
	},
	"change a vSwitch's gateways": func(m *Manager) error {
		_, err := m.CreateVSwitch(context.Background(), 0, 4000, testUID, vswitchSpec("192.0.2.17/29"))
		return err
	},
	"change the network's gateways": func(m *Manager) error {
		_, err := m.CreateNetwork(context.Background(), 0, testUID, networkSpec("198.51.100.1/24", "203.0.113.1/26"))
		if err == nil {
			_, err = m.CreateNetwork(context.Background(), 0, testUID, networkSpec("198.51.100.1/24", "203.0.113.65/26"))
		}
		return err
	},
}

// staleSources names a source the network's rules allow that none of its interfaces holds.
func staleSources(sys *fakeSystem) []netip.Prefix {
	var stale []netip.Prefix
	for _, source := range sys.masquerade["autark8s_dev_0"] {
		held := false
		for _, link := range sys.links {
			held = held || slices.ContainsFunc(link.Addresses, func(a netip.Prefix) bool { return a.Masked() == source })
		}
		if !held {
			stale = append(stale, source)
		}
	}
	return stale
}

func TestARemovalCutOffAtAnyStepIsFinishedByItsRepeat(t *testing.T) {
	for name, removal := range removals {
		t.Run(name, func(t *testing.T) {
			whole, m := fullNetwork(t)
			must(t, removal(m))
			want := snapshot(whole)
			for failing := 1; ; failing++ {
				sys, m := fullNetwork(t)
				changes := 0
				sys.before = func(context.Context, string) error {
					if changes++; changes == failing {
						return errors.New("cut off")
					}
					return nil
				}
				err := removal(m)
				sys.before = nil
				if err == nil {
					break
				}
				if stale := staleSources(sys); stale != nil {
					t.Errorf("cut off at change %d, the rules allow %v, which no interface holds", failing, stale)
				}
				must(t, removal(m))
				if got := snapshot(sys); !reflect.DeepEqual(got, want) {
					t.Errorf("cut off at change %d, the repeat leaves\n%+v, want\n%+v", failing, got, want)
				}
			}
		})
	}
}

func TestRemoveNetworkAfterEachRemovalLeavesNothing(t *testing.T) {
	for name, removal := range removals {
		t.Run(name, func(t *testing.T) {
			sys, m := fullNetwork(t)
			must(t, removal(m))
			must(t, m.RemoveNetwork(context.Background(), 0, testUID))
			if got := snapshot(sys); len(got.Links) != 0 || len(got.PortVLANs) != 0 || len(got.BridgeVLANs) != 0 ||
				len(got.Sources) != 0 || len(got.Docker) != 0 || len(got.Routing) != 0 {
				t.Errorf("left: %+v", got)
			}
		})
	}
}

func TestACreateNetworkHasItsRulesBeforeItAddsAnAddress(t *testing.T) {
	ctx := context.Background()
	cutAtAddress := func(_ context.Context, change string) error {
		if change == "AddAddress" {
			return errors.New("cut off")
		}
		return nil
	}
	t.Run("a repeat that found its rules lost", func(t *testing.T) {
		sys, m := madeNetwork(t)
		must(t, sys.DeleteNetworkRules(ctx, "autark8s_dev_0"))
		sys.before = cutAtAddress
		if _, err := m.CreateNetwork(ctx, 0, testUID, networkSpec("198.51.100.1/24", "203.0.113.1/24")); err == nil {
			t.Fatal("the create was not cut off")
		}
		if got := sys.masquerade["autark8s_dev_0"]; !reflect.DeepEqual(got, prefixes("192.0.2.0/29", "198.51.100.0/24")) {
			t.Errorf("the rules allow %v", got)
		}
	})
	t.Run("a new network", func(t *testing.T) {
		sys := newFakeSystem()
		sys.before = cutAtAddress
		if _, err := NewManager(sys).CreateNetwork(ctx, 0, testUID, networkSpec("198.51.100.1/24")); err == nil {
			t.Fatal("the create was not cut off")
		}
		if sources, set := sys.masquerade["autark8s_dev_0"]; !set || len(sources) != 0 {
			t.Errorf("the rules are set %v, allowing %v", set, sources)
		}
	})
}
