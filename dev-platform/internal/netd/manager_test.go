// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package netd

import (
	"context"
	"errors"
	"net/netip"
	"reflect"
	"strings"
	"testing"

	"fmt"
	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

const testUID = 1000

func prefixes(values ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(values))
	for i, value := range values {
		out[i] = netip.MustParsePrefix(value)
	}
	return out
}

func networkSpec(gateways ...string) protocol.NetworkSpec {
	return protocol.NetworkSpec{Gateways: prefixes(gateways...)}
}

func vswitchSpec(gateways ...string) protocol.VSwitchSpec {
	return protocol.VSwitchSpec{Gateways: prefixes(gateways...)}
}

func resolverSpec(resolver string) protocol.DomainRouteSpec {
	return protocol.DomainRouteSpec{Resolver: netip.MustParseAddrPort(resolver)}
}

// wantError requires a protocol error with a code and a message that names the reason.
func wantError(t *testing.T, err error, code protocol.ErrorCode, reason string) {
	t.Helper()
	var failure *protocol.Error
	if !errors.As(err, &failure) {
		t.Fatalf("got %v, want a %s error", err, code)
	}
	if failure.Code != code || !strings.Contains(failure.Message, reason) {
		t.Fatalf("got %s %q, want %s with %q", failure.Code, failure.Message, code, reason)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// madeNetwork is a fake workstation with network 0, its uplinks for hosts 1 and 2, and vSwitch 4000.
func madeNetwork(t *testing.T) (*fakeSystem, *Manager) {
	t.Helper()
	sys := newFakeSystem()
	m := NewManager(sys)
	ctx := context.Background()
	_, err := m.CreateNetwork(ctx, 0, testUID, networkSpec("198.51.100.1/24"))
	must(t, err)
	for _, host := range []int{1, 2} {
		_, err = m.CreateUplink(ctx, 0, host, testUID)
		must(t, err)
	}
	_, err = m.CreateVSwitch(ctx, 0, 4000, testUID, vswitchSpec("192.0.2.1/29"))
	must(t, err)
	return sys, m
}

func TestCreateNetworkMakesTheBridgeAndItsNAT(t *testing.T) {
	sys := newFakeSystem()
	network, err := NewManager(sys).CreateNetwork(context.Background(), 0, testUID, networkSpec("198.51.100.1/24"))
	must(t, err)
	want := protocol.Network{ID: 0, Name: "a8s0", Gateways: prefixes("198.51.100.1/24")}
	if !reflect.DeepEqual(network, want) {
		t.Errorf("answered %+v, want %+v", network, want)
	}
	bridge := sys.links["a8s0"]
	if bridge == nil || bridge.Kind != "bridge" || !bridge.VLANFiltering || !reflect.DeepEqual(bridge.Addresses, prefixes("198.51.100.1/24")) {
		t.Errorf("the bridge is %+v", bridge)
	}
	if !sys.docker["a8s0"] {
		t.Errorf("docker %v", sys.docker)
	}
	if got := sys.masquerade["autark8s_dev_0"]; !reflect.DeepEqual(got, prefixes("198.51.100.0/24")) || sys.guarded["autark8s_dev_0"] != "a8s0" {
		t.Errorf("the rules are for %v on %q", got, sys.guarded["autark8s_dev_0"])
	}
}

func TestRepeatedCreateNetworkPutsLostFirewallRulesBack(t *testing.T) {
	sys, m := madeNetwork(t)
	sys.masquerade = map[string][]netip.Prefix{}
	sys.docker = map[string]bool{}
	_, err := m.CreateNetwork(context.Background(), 0, testUID, networkSpec("198.51.100.1/24"))
	must(t, err)
	if !sys.docker["a8s0"] {
		t.Errorf("docker %v", sys.docker)
	}
	if got := sys.masquerade["autark8s_dev_0"]; !reflect.DeepEqual(got, prefixes("192.0.2.0/29", "198.51.100.0/24")) {
		t.Errorf("masqueraded sources are %v", got)
	}
}

func TestCreateNetworkLetsTrafficOutOnlyBehindTheDropRules(t *testing.T) {
	sys := newFakeSystem()
	m := NewManager(sys)
	opened := 0
	sys.before = func(_ context.Context, change string) error {
		if change != "AllowDockerForward" {
			return nil
		}
		opened++
		if sys.guarded["autark8s_dev_0"] != "a8s0" {
			t.Errorf("%s ran before the network's drop rules existed", change)
		}
		return nil
	}
	ctx := context.Background()
	_, err := m.CreateNetwork(ctx, 0, testUID, networkSpec("198.51.100.1/24"))
	must(t, err)
	sys.guarded, sys.masquerade, sys.docker = map[string]string{}, map[string][]netip.Prefix{}, map[string]bool{}
	_, err = m.CreateNetwork(ctx, 0, testUID, networkSpec("198.51.100.1/24"))
	must(t, err)
	if opened != 2 {
		t.Errorf("Docker's chain was opened %d times, want 2", opened)
	}
}

func TestRepeatedCreateNetworkAddsANewGateway(t *testing.T) {
	sys, m := madeNetwork(t)
	_, err := m.CreateNetwork(context.Background(), 0, testUID, networkSpec("198.51.100.1/24", "203.0.113.1/26"))
	must(t, err)
	if got := sys.links["a8s0"].Addresses; !reflect.DeepEqual(got, prefixes("198.51.100.1/24", "203.0.113.1/26")) {
		t.Errorf("the bridge holds %v", got)
	}
}

func TestCreateNetworkRefusals(t *testing.T) {
	cases := []struct {
		name    string
		network int
		spec    protocol.NetworkSpec
		prepare func(*fakeSystem)
		code    protocol.ErrorCode
		reason  string
	}{
		{name: "a public range", spec: networkSpec("8.8.8.1/24"), code: protocol.CodeRefused, reason: "outside the private and documentation ranges"},
		{name: "a range wider than the allow-list's", spec: networkSpec("10.0.0.1/7"), code: protocol.CodeRefused, reason: "outside the private and documentation ranges"},
		{name: "IPv6", spec: networkSpec("fd00::1/64"), code: protocol.CodeInvalid, reason: "IPv4"},
		{name: "a prefix too long for a host", spec: networkSpec("198.51.100.1/31"), code: protocol.CodeInvalid, reason: "/30 or shorter"},
		{name: "the network address", spec: networkSpec("198.51.100.0/24"), code: protocol.CodeInvalid, reason: "network or broadcast"},
		{name: "the broadcast address", spec: networkSpec("198.51.100.255/24"), code: protocol.CodeInvalid, reason: "network or broadcast"},
		{name: "no gateway", spec: networkSpec(), code: protocol.CodeInvalid, reason: "1 to 16 gateways"},
		{name: "two gateways in one subnet", spec: networkSpec("10.1.0.1/20", "10.1.2.1/24"), code: protocol.CodeInvalid, reason: "overlap"},
		{
			name: "a range around an address the workstation holds with no subnet route", spec: networkSpec("10.8.0.1/24"),
			prepare: func(sys *fakeSystem) {
				sys.routes = append(sys.routes, Route{Dst: netip.MustParsePrefix("10.8.0.2/32"), Dev: "wg0", Type: "local"})
			},
			code: protocol.CodeConflict, reason: "overlaps the route 10.8.0.2/32 on wg0",
		},
		{name: "a range the workstation routes", spec: networkSpec("192.168.1.129/25"), code: protocol.CodeConflict, reason: "overlaps the route 192.168.1.0/24 on eth0"},
		{name: "a range around a route", spec: networkSpec("192.168.0.1/20"), code: protocol.CodeConflict, reason: "overlaps the route 192.168.1.0/24 on eth0"},
		{name: "a number out of range", network: 100, spec: networkSpec("198.51.100.1/24"), code: protocol.CodeInvalid, reason: "0 to 99"},
		{
			name: "an interface of that name made by something else", spec: networkSpec("198.51.100.1/24"),
			prepare: func(sys *fakeSystem) {
				sys.links["a8s0"] = &Link{Name: "a8s0", Kind: "bridge", VLANFiltering: true, Addresses: prefixes("10.7.0.1/24")}
			},
			code: protocol.CodeRefused, reason: "a8s0 was not made by this daemon",
		},
		{
			name: "a workstation that does not forward", spec: networkSpec("198.51.100.1/24"),
			prepare: func(sys *fakeSystem) { sys.forwarding = false },
			code:    protocol.CodeUnsupported, reason: "sysctl -w net.ipv4.ip_forward=1",
		},
		{
			name: "firewalld without the interfaces in its zone", spec: networkSpec("198.51.100.1/24"),
			prepare: func(sys *fakeSystem) { sys.binding.Runtime, sys.binding.Permanent = false, false },
			code:    protocol.CodeUnsupported,
			reason:  "does not hold the interfaces a8s+; as root, run: firewall-cmd --permanent --zone=trusted --add-interface=a8s+ && firewall-cmd --zone=trusted --add-interface=a8s+",
		},
		{
			name: "firewalld with the interfaces in its zone until its next reload", spec: networkSpec("198.51.100.1/24"),
			prepare: func(sys *fakeSystem) { sys.binding.Permanent = false },
			code:    protocol.CodeUnsupported,
			reason:  "only until its next reload; as root, run: firewall-cmd --permanent --zone=trusted --add-interface=a8s+",
		},
		{
			name: "firewalld with the interfaces in its zone from its next reload", spec: networkSpec("198.51.100.1/24"),
			prepare: func(sys *fakeSystem) { sys.binding.Runtime = false },
			code:    protocol.CodeUnsupported,
			reason:  "only from its next reload; as root, run: firewall-cmd --zone=trusted --add-interface=a8s+",
		},
		{
			name: "a firewalld too old for an interface wildcard", spec: networkSpec("198.51.100.1/24"),
			prepare: func(sys *fakeSystem) { sys.binding.Version = "0.6.3" },
			code:    protocol.CodeUnsupported, reason: "firewalld 0.6.3 does not match an interface wildcard",
		},
		{
			name: "ufw", spec: networkSpec("198.51.100.1/24"),
			prepare: func(sys *fakeSystem) { sys.firewall = "ufw" },
			code:    protocol.CodeUnsupported, reason: "firewall is ufw",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sys := newFakeSystem()
			if c.prepare != nil {
				c.prepare(sys)
			}
			before, _ := sys.Links(context.Background())
			_, err := NewManager(sys).CreateNetwork(context.Background(), c.network, testUID, c.spec)
			wantError(t, err, c.code, c.reason)
			if after, _ := sys.Links(context.Background()); !reflect.DeepEqual(before, after) {
				t.Errorf("a refused request changed the links: %+v", after)
			}
		})
	}
}

func TestAGatewaysPrefixIsNoWiderThanA20(t *testing.T) {
	cases := []struct {
		gateway string
		refused bool
	}{
		{gateway: "10.0.0.1/8", refused: true},
		{gateway: "10.16.0.1/16", refused: true},
		{gateway: "10.32.0.1/19", refused: true},
		{gateway: "10.32.0.1/20"},
		{gateway: "10.48.0.1/24"},
		{gateway: "10.64.0.1/29"},
	}
	for _, c := range cases {
		t.Run("a network with "+c.gateway, func(t *testing.T) {
			_, err := NewManager(newFakeSystem()).CreateNetwork(context.Background(), 0, testUID, networkSpec(c.gateway))
			wantWidthLimit(t, err, c.refused)
		})
		t.Run("a vSwitch with "+c.gateway, func(t *testing.T) {
			_, m := madeNetwork(t)
			_, err := m.CreateVSwitch(context.Background(), 0, 4001, testUID, vswitchSpec(c.gateway))
			wantWidthLimit(t, err, c.refused)
		})
	}
}

func wantWidthLimit(t *testing.T, err error, refused bool) {
	t.Helper()
	if refused {
		wantError(t, err, protocol.CodeRefused, "/20 or longer")
	} else {
		must(t, err)
	}
}

func TestAVPNsHalfDefaultRoutesDoNotCountAsOverlap(t *testing.T) {
	sys := newFakeSystem()
	sys.routes = append(sys.routes,
		Route{Dst: netip.MustParsePrefix("0.0.0.0/1"), Dev: "tun0"},
		Route{Dst: netip.MustParsePrefix("128.0.0.0/1"), Dev: "tun0"},
	)
	_, err := NewManager(sys).CreateNetwork(context.Background(), 0, testUID, networkSpec("198.51.100.1/24", "10.50.0.1/24"))
	must(t, err)
}

func TestOnlyItsOwnerAndRootChangeANetwork(t *testing.T) {
	const other = 1001
	ctx := context.Background()
	requests := map[string]func(m *Manager, uid uint32) error{
		"create network": func(m *Manager, uid uint32) error {
			_, err := m.CreateNetwork(ctx, 0, uid, networkSpec("198.51.100.1/24"))
			return err
		},
		"create uplink": func(m *Manager, uid uint32) error {
			_, err := m.CreateUplink(ctx, 0, 8, uid)
			return err
		},
		"create vSwitch": func(m *Manager, uid uint32) error {
			_, err := m.CreateVSwitch(ctx, 0, 4001, uid, vswitchSpec("10.9.0.1/24"))
			return err
		},
		"attach": func(m *Manager, uid uint32) error { return m.Attach(ctx, 0, 4000, 1, uid) },
		"detach": func(m *Manager, uid uint32) error { return m.Detach(ctx, 0, 4000, 1, uid) },
		"route domain": func(m *Manager, uid uint32) error {
			_, err := m.RouteDomain(ctx, 0, "dev.internal", uid, resolverSpec("198.51.100.1:5354"))
			return err
		},
		"change the network's gateways": func(m *Manager, uid uint32) error {
			_, err := m.CreateNetwork(ctx, 0, uid, networkSpec("203.0.113.1/24"))
			return err
		},
		"remove uplink":  func(m *Manager, uid uint32) error { return m.RemoveUplink(ctx, 0, 1, uid) },
		"remove vSwitch": func(m *Manager, uid uint32) error { return m.RemoveVSwitch(ctx, 0, 4000, uid) },
		"remove domain":  func(m *Manager, uid uint32) error { return m.RemoveDomain(ctx, 0, "dev.internal", uid) },
		"remove network": func(m *Manager, uid uint32) error { return m.RemoveNetwork(ctx, 0, uid) },
	}
	for name, request := range requests {
		t.Run(name, func(t *testing.T) {
			sys, m := madeNetwork(t)
			before, _ := sys.Links(ctx)
			wantError(t, request(m, other), protocol.CodeRefused, "network 0 belongs to another user")
			if after, _ := sys.Links(ctx); !reflect.DeepEqual(before, after) || len(sys.portVLANs) != 0 || len(sys.routing) != 0 {
				t.Errorf("a refused request changed the workstation: %+v, %v, %v", after, sys.portVLANs, sys.routing)
			}
			must(t, request(m, 0))
		})
	}
}

func TestALinkTheDaemonBeganAndNeverMarkedIsMadeAgain(t *testing.T) {
	ctx := context.Background()
	sys := newFakeSystem()
	sys.links["a8s0"] = &Link{Name: "a8s0", Kind: "bridge"}
	m := NewManager(sys)
	_, err := m.CreateNetwork(ctx, 0, testUID, networkSpec("198.51.100.1/24"))
	must(t, err)
	if bridge := sys.links["a8s0"]; bridge.Alias != protocol.NetworkAlias(testUID) || !bridge.VLANFiltering {
		t.Errorf("the bridge is %+v", bridge)
	}

	sys.links["a8s0-h1"] = &Link{Name: "a8s0-h1", Kind: "tun"}
	_, err = m.CreateUplink(ctx, 0, 1, testUID)
	must(t, err)
	if tap := sys.links["a8s0-h1"]; tap.Alias != protocol.UplinkAlias(testUID) || tap.Master != "a8s0" {
		t.Errorf("the tap is %+v", tap)
	}

	sys.links["a8s0.4000"] = &Link{Name: "a8s0.4000", Kind: "vlan", Parent: "a8s0", VLAN: 4000}
	_, err = m.CreateVSwitch(ctx, 0, 4000, testUID, vswitchSpec("192.0.2.1/29"))
	must(t, err)
	if vswitch := sys.links["a8s0.4000"]; vswitch.Alias != vswitchAlias || !reflect.DeepEqual(vswitch.Addresses, prefixes("192.0.2.1/29")) {
		t.Errorf("the VLAN interface is %+v", vswitch)
	}
}

func TestAnUnmarkedBridgeInUseIsNotTheDaemons(t *testing.T) {
	ctx := context.Background()
	inUse := map[string]func(*fakeSystem){
		"with an address": func(sys *fakeSystem) {
			sys.links["a8s0"] = &Link{Name: "a8s0", Kind: "bridge", Addresses: prefixes("10.7.0.1/24")}
		},
		"with a port": func(sys *fakeSystem) {
			sys.links["a8s0"] = &Link{Name: "a8s0", Kind: "bridge"}
			sys.links["veth7"] = &Link{Name: "veth7", Kind: "veth", Master: "a8s0"}
		},
	}
	for name, prepare := range inUse {
		t.Run(name, func(t *testing.T) {
			sys := newFakeSystem()
			prepare(sys)
			before, _ := sys.Links(ctx)
			m := NewManager(sys)
			_, err := m.CreateNetwork(ctx, 0, testUID, networkSpec("198.51.100.1/24"))
			wantError(t, err, protocol.CodeRefused, "a8s0 was not made by this daemon")
			wantError(t, m.RemoveNetwork(ctx, 0, testUID), protocol.CodeRefused, "a8s0 was not made by this daemon")
			if after, _ := sys.Links(ctx); !reflect.DeepEqual(before, after) {
				t.Errorf("the links changed: %+v", after)
			}
		})
	}
}

func TestRemoveNetworkRemovesHalfMadeLinks(t *testing.T) {
	ctx := context.Background()
	sys, m := madeNetwork(t)
	sys.links["a8s0-h9"] = &Link{Name: "a8s0-h9", Kind: "tun"}
	sys.links["a8s0.4009"] = &Link{Name: "a8s0.4009", Kind: "vlan", Parent: "a8s0", VLAN: 4009}
	sys.links["a8s1"] = &Link{Name: "a8s1", Kind: "bridge"}
	must(t, m.RemoveNetwork(ctx, 0, testUID))
	must(t, m.RemoveNetwork(ctx, 1, testUID))
	if len(sys.links) != 0 {
		t.Errorf("links left: %v", sys.links)
	}
}

func TestASecondNetworkMayNotOverlapTheFirst(t *testing.T) {
	_, m := madeNetwork(t)
	_, err := m.CreateNetwork(context.Background(), 1, testUID, networkSpec("198.51.100.129/25"))
	wantError(t, err, protocol.CodeConflict, "overlaps the route 198.51.100.0/24 on a8s0")
}

func TestCreateUplinkMakesATapOfTheCallerOnTheBridge(t *testing.T) {
	sys, m := madeNetwork(t)
	uplink, err := m.CreateUplink(context.Background(), 0, 1, testUID)
	must(t, err)
	if want := (protocol.Uplink{Network: 0, Host: 1, Name: "a8s0-h1", UID: testUID}); uplink != want {
		t.Errorf("a repeated request answered %+v, want %+v", uplink, want)
	}
	tap := sys.links["a8s0-h1"]
	if tap.Kind != "tun" || tap.Master != "a8s0" || tap.Alias != "autark8s-dev uplink uid=1000" {
		t.Errorf("the tap is %+v", tap)
	}
}

func TestCreateUplinkRefusals(t *testing.T) {
	foreignBridge := func(sys *fakeSystem) {
		sys.links["a8s5"] = &Link{Name: "a8s5", Kind: "bridge", VLANFiltering: true, Alias: "someone else's"}
	}
	cases := []struct {
		name          string
		network, host int
		uid           uint32
		prepare       func(*fakeSystem)
		code          protocol.ErrorCode
		reason        string
	}{
		{name: "no such network", network: 3, host: 1, uid: testUID, code: protocol.CodeNotFound, reason: "network 3 does not exist"},
		{name: "a bridge the daemon did not make", network: 5, host: 1, uid: testUID, prepare: foreignBridge, code: protocol.CodeRefused, reason: "a8s5 was not made by this daemon"},
		{name: "another user's network", network: 0, host: 3, uid: 1001, code: protocol.CodeRefused, reason: "network 0 belongs to another user"},
		{
			name: "an uplink root made on the network", network: 0, host: 5, uid: testUID,
			prepare: func(sys *fakeSystem) {
				sys.links["a8s0-h5"] = &Link{Name: "a8s0-h5", Kind: "tun", Master: "a8s0", Alias: protocol.UplinkAlias(0)}
			},
			code: protocol.CodeConflict, reason: "a8s0-h5 belongs to another user",
		},
		{
			name: "a tap of that name made by something else", network: 0, host: 7, uid: testUID,
			prepare: func(sys *fakeSystem) { sys.links["a8s0-h7"] = &Link{Name: "a8s0-h7", Kind: "tun", Master: "a8s0"} },
			code:    protocol.CodeConflict, reason: "a8s0-h7 exists that this daemon did not make",
		},
		{name: "a host number out of range", network: 0, host: 1000, uid: testUID, code: protocol.CodeInvalid, reason: "0 to 999"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sys, m := madeNetwork(t)
			if c.prepare != nil {
				c.prepare(sys)
			}
			_, err := m.CreateUplink(context.Background(), c.network, c.host, c.uid)
			wantError(t, err, c.code, c.reason)
		})
	}
}

func TestCreateVSwitchMakesTheVLANInterfaceAndWidensTheNAT(t *testing.T) {
	sys, m := madeNetwork(t)
	vswitch, err := m.CreateVSwitch(context.Background(), 0, 4000, testUID, vswitchSpec("192.0.2.1/29"))
	must(t, err)
	want := protocol.VSwitch{Network: 0, VLAN: 4000, Name: "a8s0.4000", Gateways: prefixes("192.0.2.1/29")}
	if !reflect.DeepEqual(vswitch, want) {
		t.Errorf("a repeated request answered %+v, want %+v", vswitch, want)
	}
	link := sys.links["a8s0.4000"]
	if link.Kind != "vlan" || link.Parent != "a8s0" || link.VLAN != 4000 || !reflect.DeepEqual(link.Addresses, prefixes("192.0.2.1/29")) {
		t.Errorf("the VLAN interface is %+v", link)
	}
	if got := sys.masquerade["autark8s_dev_0"]; !reflect.DeepEqual(got, prefixes("192.0.2.0/29", "198.51.100.0/24")) {
		t.Errorf("masqueraded sources are %v", got)
	}
}

func TestCreateVSwitchRefusals(t *testing.T) {
	cases := []struct {
		name          string
		network, vlan int
		spec          protocol.VSwitchSpec
		code          protocol.ErrorCode
		reason        string
	}{
		{name: "a VLAN below the range", vlan: 3999, spec: vswitchSpec("10.9.0.1/24"), code: protocol.CodeRefused, reason: "4000 to 4091"},
		{name: "a VLAN above the range", vlan: 4092, spec: vswitchSpec("10.9.0.1/24"), code: protocol.CodeRefused, reason: "4000 to 4091"},
		{name: "a public range", vlan: 4001, spec: vswitchSpec("1.1.1.1/24"), code: protocol.CodeRefused, reason: "outside the private and documentation ranges"},
		{name: "the network's own range", vlan: 4001, spec: vswitchSpec("198.51.100.65/26"), code: protocol.CodeConflict, reason: "overlaps the route 198.51.100.0/24 on a8s0"},
		{name: "no such network", network: 2, vlan: 4001, spec: vswitchSpec("10.9.0.1/24"), code: protocol.CodeNotFound, reason: "network 2 does not exist"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, m := madeNetwork(t)
			_, err := m.CreateVSwitch(context.Background(), c.network, c.vlan, testUID, c.spec)
			wantError(t, err, c.code, c.reason)
		})
	}
}

func TestAttachAndDetachChangeOnlyThatHostsTap(t *testing.T) {
	sys, m := madeNetwork(t)
	ctx := context.Background()
	must(t, m.Attach(ctx, 0, 4000, 1, testUID))
	must(t, m.Attach(ctx, 0, 4000, 1, testUID))
	if !reflect.DeepEqual(sys.portVLANs, map[string][]int{"a8s0-h1": {4000}}) {
		t.Errorf("after attaching host 1 the taps carry %v", sys.portVLANs)
	}
	must(t, m.Detach(ctx, 0, 4000, 1, testUID))
	must(t, m.Detach(ctx, 0, 4000, 1, testUID))
	if len(sys.portVLANs["a8s0-h1"]) != 0 {
		t.Errorf("after detaching host 1 the taps carry %v", sys.portVLANs)
	}
}

func TestAttachRefusals(t *testing.T) {
	cases := []struct {
		name                string
		network, vlan, host int
		prepare             func(*fakeSystem)
		code                protocol.ErrorCode
		reason              string
		// detached says that a detach answers success: there is nothing to detach.
		detached bool
	}{
		{name: "no such vSwitch", vlan: 4001, host: 1, code: protocol.CodeNotFound, reason: "no vSwitch 4001", detached: true},
		{name: "no such uplink", vlan: 4000, host: 3, code: protocol.CodeNotFound, reason: "no uplink for host 3", detached: true},
		{name: "a VLAN outside the range", vlan: 1, host: 1, code: protocol.CodeRefused, reason: "4000 to 4091"},
		{
			name: "a tap the daemon did not make", vlan: 4000, host: 9,
			prepare: func(sys *fakeSystem) { sys.links["a8s0-h9"] = &Link{Name: "a8s0-h9", Kind: "tun", Master: "a8s0"} },
			code:    protocol.CodeNotFound, reason: "no uplink for host 9",
		},
		{
			name: "a VLAN interface the daemon began and never marked", vlan: 4005, host: 1,
			prepare: func(sys *fakeSystem) {
				sys.links["a8s0.4005"] = &Link{Name: "a8s0.4005", Kind: "vlan", Parent: "a8s0", VLAN: 4005}
			},
			code: protocol.CodeNotFound, reason: "no vSwitch 4005", detached: true,
		},
		{
			name: "a VLAN interface the daemon did not make", vlan: 4006, host: 1,
			prepare: func(sys *fakeSystem) {
				sys.links["a8s0.4006"] = &Link{Name: "a8s0.4006", Kind: "vlan", Parent: "a8s0", VLAN: 4006, Alias: "mine"}
			},
			code: protocol.CodeNotFound, reason: "no vSwitch 4006",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sys, m := madeNetwork(t)
			if c.prepare != nil {
				c.prepare(sys)
			}
			wantError(t, m.Attach(context.Background(), c.network, c.vlan, c.host, testUID), c.code, c.reason)
			if detached := m.Detach(context.Background(), c.network, c.vlan, c.host, testUID); c.detached {
				must(t, detached)
			} else {
				wantError(t, detached, c.code, c.reason)
			}
			if len(sys.portVLANs) != 0 {
				t.Errorf("a refused request changed the taps: %v", sys.portVLANs)
			}
		})
	}
}

func TestRouteDomainSendsEachDomainToTheOneResolver(t *testing.T) {
	sys, m := madeNetwork(t)
	ctx := context.Background()
	_, err := m.RouteDomain(ctx, 0, "dev.internal", testUID, resolverSpec("198.51.100.1:5354"))
	must(t, err)
	route, err := m.RouteDomain(ctx, 0, "ci.example.internal", testUID, resolverSpec("198.51.100.1:5354"))
	must(t, err)
	want := protocol.DomainRoute{Network: 0, Resolver: netip.MustParseAddrPort("198.51.100.1:5354"), Domains: []string{"ci.example.internal", "dev.internal"}}
	if !reflect.DeepEqual(route, want) {
		t.Errorf("answered %+v, want %+v", route, want)
	}
	if got := sys.routing["a8s0"]; !reflect.DeepEqual(got.Domains, want.Domains) || !reflect.DeepEqual(got.Resolvers, []netip.AddrPort{want.Resolver}) {
		t.Errorf("the bridge routes %+v", got)
	}
}

func TestRouteDomainRefusals(t *testing.T) {
	cases := []struct {
		name     string
		network  int
		domain   string
		resolver string
		code     protocol.ErrorCode
		reason   string
	}{
		{name: "a public domain", domain: "example.com", resolver: "198.51.100.1:5354", code: protocol.CodeRefused, reason: "ending in .internal"},
		{name: "the whole of internal", domain: "internal", resolver: "198.51.100.1:5354", code: protocol.CodeRefused, reason: "ending in .internal"},
		{name: "a name that only contains internal", domain: "dev.internal.example.com", resolver: "198.51.100.1:5354", code: protocol.CodeRefused, reason: "ending in .internal"},
		{name: "every domain", domain: ".", resolver: "198.51.100.1:5354", code: protocol.CodeInvalid, reason: "not a domain name"},
		{name: "a name in capitals", domain: "DEV.internal", resolver: "198.51.100.1:5354", code: protocol.CodeInvalid, reason: "not a domain name"},
		{name: "a name with a dot at its end", domain: "dev.internal.", resolver: "198.51.100.1:5354", code: protocol.CodeInvalid, reason: "not a domain name"},
		{name: "a name with a space", domain: "dev .internal", resolver: "198.51.100.1:5354", code: protocol.CodeInvalid, reason: "not a domain name"},
		{name: "a resolver off the bridge", domain: "dev.internal", resolver: "192.168.1.53:53", code: protocol.CodeRefused, reason: "192.168.1.53 is not an address of a8s0"},
		{name: "a resolver on the vSwitch", domain: "dev.internal", resolver: "192.0.2.1:53", code: protocol.CodeRefused, reason: "192.0.2.1 is not an address of a8s0"},
		{name: "a second resolver", domain: "other.internal", resolver: "198.51.100.1:5355", code: protocol.CodeConflict, reason: "already routes its domains to 198.51.100.1:5354"},
		{name: "no such network", network: 4, domain: "dev.internal", resolver: "198.51.100.1:5354", code: protocol.CodeNotFound, reason: "network 4 does not exist"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sys, m := madeNetwork(t)
			_, err := m.RouteDomain(context.Background(), 0, "first.internal", testUID, resolverSpec("198.51.100.1:5354"))
			must(t, err)
			_, err = m.RouteDomain(context.Background(), c.network, c.domain, testUID, resolverSpec(c.resolver))
			wantError(t, err, c.code, c.reason)
			if got := sys.routing["a8s0"].Domains; !reflect.DeepEqual(got, []string{"first.internal"}) {
				t.Errorf("a refused request changed the routed domains: %v", got)
			}
		})
	}
}

func TestRemoveNetworkRemovesWhatTheDaemonMadeAndNothingElse(t *testing.T) {
	sys, m := madeNetwork(t)
	ctx := context.Background()
	_, err := m.CreateNetwork(ctx, 1, testUID, networkSpec("10.50.0.1/24"))
	must(t, err)
	_, err = m.RouteDomain(ctx, 0, "dev.internal", testUID, resolverSpec("198.51.100.1:5354"))
	must(t, err)
	sys.links["a8s0-guest"] = &Link{Name: "a8s0-guest", Kind: "veth", Master: "a8s0"}
	sys.links["eth0"] = &Link{Name: "eth0"}

	must(t, m.RemoveNetwork(ctx, 0, testUID))
	must(t, m.RemoveNetwork(ctx, 0, testUID))

	left, _ := sys.Links(ctx)
	var names []string
	for _, link := range left {
		names = append(names, link.Name)
	}
	if want := []string{"a8s0-guest", "a8s1", "eth0"}; !reflect.DeepEqual(names, want) {
		t.Errorf("the links left are %v, want %v", names, want)
	}
	if !reflect.DeepEqual(sys.docker, map[string]bool{"a8s1": true}) {
		t.Errorf("docker %v", sys.docker)
	}
	if _, kept := sys.masquerade["autark8s_dev_0"]; kept || len(sys.masquerade) != 1 {
		t.Errorf("masquerade tables left: %v", sys.masquerade)
	}
	if len(sys.routing) != 0 {
		t.Errorf("routed domains left: %v", sys.routing)
	}
}

func TestRemoveNetworkRefusesABridgeTheDaemonDidNotMake(t *testing.T) {
	sys := newFakeSystem()
	sys.links["a8s0"] = &Link{Name: "a8s0", Kind: "bridge", Alias: "someone else's"}
	wantError(t, NewManager(sys).RemoveNetwork(context.Background(), 0, testUID), protocol.CodeRefused, "a8s0 was not made by this daemon")
	if sys.links["a8s0"] == nil {
		t.Error("the bridge was removed")
	}
}

func TestRemoveNetworkClearsRulesLeftAfterTheBridgeIsGone(t *testing.T) {
	sys, m := madeNetwork(t)
	for name := range sys.links {
		delete(sys.links, name)
	}
	must(t, m.RemoveNetwork(context.Background(), 0, testUID))
	if len(sys.masquerade) != 0 || len(sys.docker) != 0 {
		t.Errorf("masquerade %v, docker %v", sys.masquerade, sys.docker)
	}
}

// uplinkWithoutRules says whether the workstation holds a tap of network 0 while the network's rules are missing.
func uplinkWithoutRules(sys *fakeSystem) bool {
	for name, link := range sys.links {
		if link.Kind == "tun" && strings.HasPrefix(name, "a8s0-h") {
			return sys.guarded["autark8s_dev_0"] != "a8s0"
		}
	}
	return false
}

func TestARemoveCutOffLeavesNoUplinkWithoutTheRules(t *testing.T) {
	ctx := context.Background()
	for failing := 1; ; failing++ {
		sys, m := madeNetwork(t)
		changes := 0
		sys.before = func(context.Context, string) error {
			if changes++; changes == failing {
				return errors.New("cut off")
			}
			return nil
		}
		err := m.RemoveNetwork(ctx, 0, testUID)
		if err == nil {
			if failing == 1 {
				t.Fatal("removing changed nothing")
			}
			return
		}
		if uplinkWithoutRules(sys) {
			t.Errorf("cut off at change %d: an uplink is left without the rules: links %v, rules %v", failing, sys.links, sys.guarded)
		}
		sys.before = nil
		if _, exists := sys.links["a8s0"]; exists {
			_, err := m.CreateUplink(ctx, 0, 7, testUID)
			must(t, err)
			if uplinkWithoutRules(sys) {
				t.Errorf("cut off at change %d: a new uplink has no rules", failing)
			}
		}
		must(t, m.RemoveNetwork(ctx, 0, testUID))
		if len(sys.links) != 0 || len(sys.guarded) != 0 || len(sys.docker) != 0 {
			t.Errorf("cut off at change %d: a repeat leaves links %v, rules %v, docker %v", failing, sys.links, sys.guarded, sys.docker)
		}
	}
}

func TestARequestThatAddsToANetworkPutsItsRulesBack(t *testing.T) {
	ctx := context.Background()
	requests := map[string]func(m *Manager) error{
		"create uplink": func(m *Manager) error {
			_, err := m.CreateUplink(ctx, 0, 8, testUID)
			return err
		},
		"create vSwitch": func(m *Manager) error {
			_, err := m.CreateVSwitch(ctx, 0, 4001, testUID, vswitchSpec("10.9.0.1/24"))
			return err
		},
		"attach": func(m *Manager) error { return m.Attach(ctx, 0, 4000, 1, testUID) },
		"route domain": func(m *Manager) error {
			_, err := m.RouteDomain(ctx, 0, "dev.internal", testUID, resolverSpec("198.51.100.1:5354"))
			return err
		},
	}
	for name, request := range requests {
		t.Run(name, func(t *testing.T) {
			sys, m := madeNetwork(t)
			must(t, sys.DeleteNetworkRules(ctx, "autark8s_dev_0"))
			sys.before = func(_ context.Context, change string) error {
				if change != "SetNetworkRules" && uplinkWithoutRules(sys) {
					return fmt.Errorf("%s ran while the rules were missing", change)
				}
				return nil
			}
			must(t, request(m))
			if sys.guarded["autark8s_dev_0"] != "a8s0" {
				t.Errorf("rules %v", sys.guarded)
			}
		})
	}
}

func TestARepeatedCreateFinishesALinkThatWasMarkedAndNoMore(t *testing.T) {
	ctx := context.Background()
	sys := newFakeSystem()
	m := NewManager(sys)
	sys.links["a8s0"] = &Link{Name: "a8s0", Kind: "bridge", VLANFiltering: true, Alias: protocol.NetworkAlias(testUID)}
	_, err := m.CreateNetwork(ctx, 0, testUID, networkSpec("198.51.100.1/24"))
	must(t, err)

	sys.links["a8s0-h1"] = &Link{Name: "a8s0-h1", Kind: "tun", Alias: protocol.UplinkAlias(testUID)}
	_, err = m.CreateUplink(ctx, 0, 1, testUID)
	must(t, err)

	sys.links["a8s0.4000"] = &Link{Name: "a8s0.4000", Kind: "vlan", Parent: "a8s0", VLAN: 4000, Alias: vswitchAlias}
	_, err = m.CreateVSwitch(ctx, 0, 4000, testUID, vswitchSpec("192.0.2.1/29"))
	must(t, err)

	if !sys.up["a8s0"] || !sys.up["a8s0-h1"] || !sys.up["a8s0.4000"] {
		t.Errorf("up: %v", sys.up)
	}
	if tap := sys.links["a8s0-h1"]; tap.Master != "a8s0" {
		t.Errorf("the tap is %+v", tap)
	}
	must(t, m.Attach(ctx, 0, 4000, 1, testUID))
}

func TestAMarkedTapOfAnotherBridgeOrUserIsNotFinished(t *testing.T) {
	ctx := context.Background()
	sys, m := madeNetwork(t)
	sys.links["a8s0-h5"] = &Link{Name: "a8s0-h5", Kind: "tun", Alias: protocol.UplinkAlias(testUID), Master: "virbr0"}
	_, err := m.CreateUplink(ctx, 0, 5, testUID)
	wantError(t, err, protocol.CodeConflict, "a8s0-h5 exists that this daemon did not make")
	sys.links["a8s0-h6"] = &Link{Name: "a8s0-h6", Kind: "tun", Alias: protocol.UplinkAlias(1001)}
	_, err = m.CreateUplink(ctx, 0, 6, testUID)
	wantError(t, err, protocol.CodeConflict, "a8s0-h6 belongs to another user")
	if sys.links["a8s0-h5"].Master != "virbr0" || sys.links["a8s0-h6"].Master != "" {
		t.Errorf("the taps changed: %+v %+v", sys.links["a8s0-h5"], sys.links["a8s0-h6"])
	}
}

func TestFirewalldVersionsThatMatchAWildcardPass(t *testing.T) {
	for _, version := range []string{"0.6.4", "0.7.0", "1.0.0", "2.5.2", "an unknown build"} {
		sys := newFakeSystem()
		sys.binding.Version = version
		_, err := NewManager(sys).CreateNetwork(context.Background(), 0, testUID, networkSpec("198.51.100.1/24"))
		if err != nil {
			t.Errorf("firewalld %s: %v", version, err)
		}
	}
}

func TestFirewalldThatDoesNotRunNeedsNoBinding(t *testing.T) {
	sys := newFakeSystem()
	sys.binding = FirewalldBinding{}
	_, err := NewManager(sys).CreateNetwork(context.Background(), 0, testUID, networkSpec("198.51.100.1/24"))
	must(t, err)
}

func TestRequestsThatMakeAnInterfaceAreRefusedWithoutTheBinding(t *testing.T) {
	ctx := context.Background()
	requests := map[string]func(m *Manager) error{
		"create uplink": func(m *Manager) error {
			_, err := m.CreateUplink(ctx, 0, 8, testUID)
			return err
		},
		"create vSwitch": func(m *Manager) error {
			_, err := m.CreateVSwitch(ctx, 0, 4001, testUID, vswitchSpec("10.9.0.1/24"))
			return err
		},
	}
	for name, request := range requests {
		t.Run(name, func(t *testing.T) {
			sys, m := madeNetwork(t)
			sys.binding.Permanent = false
			before := snapshot(sys)
			wantError(t, request(m), protocol.CodeUnsupported, "only until its next reload; as root, run: firewall-cmd --permanent --zone=trusted --add-interface=a8s+")
			if after := snapshot(sys); !reflect.DeepEqual(before, after) {
				t.Errorf("the refused request changed the workstation: %+v", after)
			}
		})
	}
}
