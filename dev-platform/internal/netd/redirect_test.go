// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package netd

import (
	"context"
	"net/netip"
	"reflect"
	"testing"

	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

func redirectSpec(to string) protocol.DNSRedirectSpec {
	return protocol.DNSRedirectSpec{To: netip.MustParseAddrPort(to)}
}

func TestRedirectDNSSendsTheGatewaysDNSToTheServicesPort(t *testing.T) {
	sys, m := madeNetwork(t)
	ctx := context.Background()
	_, err := m.RedirectDNS(ctx, 0, testUID, redirectSpec("198.51.100.1:10053"))
	must(t, err)
	redirect, err := m.RedirectDNS(ctx, 0, testUID, redirectSpec("198.51.100.1:20053"))
	must(t, err)
	want := protocol.DNSRedirect{Network: 0, To: netip.MustParseAddrPort("198.51.100.1:20053")}
	if redirect != want {
		t.Errorf("answered %+v, want %+v", redirect, want)
	}
	if got := sys.redirects; !reflect.DeepEqual(got, map[string]fakeRedirect{"autark8s_dev_0_dns": {bridge: "a8s0", to: want.To}}) {
		t.Errorf("the redirects are %v", got)
	}
}

func TestMakingTheNetworkAgainKeepsItsDNSRedirect(t *testing.T) {
	sys, m := madeNetwork(t)
	ctx := context.Background()
	_, err := m.RedirectDNS(ctx, 0, testUID, redirectSpec("198.51.100.1:10053"))
	must(t, err)
	_, err = m.CreateNetwork(ctx, 0, testUID, networkSpec("198.51.100.1/24"))
	must(t, err)
	if _, kept := sys.redirects["autark8s_dev_0_dns"]; !kept {
		t.Errorf("the redirect is gone after the network was made again: %v", sys.redirects)
	}
}

func TestRedirectDNSRefusals(t *testing.T) {
	cases := []struct {
		name    string
		network int
		to      string
		code    protocol.ErrorCode
		reason  string
	}{
		{name: "to port 53", to: "198.51.100.1:53", code: protocol.CodeRefused, reason: "only to a port from 1024 up"},
		{name: "to the last privileged port", to: "198.51.100.1:1023", code: protocol.CodeRefused, reason: "only to a port from 1024 up"},
		{name: "to an address off the bridge", to: "192.168.1.53:10053", code: protocol.CodeRefused, reason: "192.168.1.53 is not an address of a8s0"},
		{name: "to the vSwitch's gateway", to: "192.0.2.1:10053", code: protocol.CodeRefused, reason: "192.0.2.1 is not an address of a8s0"},
		{name: "to IPv6", to: "[2001:db8::1]:10053", code: protocol.CodeInvalid, reason: "an IPv4 address and a port"},
		{name: "on no such network", network: 4, to: "198.51.100.1:10053", code: protocol.CodeNotFound, reason: "network 4 does not exist"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sys, m := madeNetwork(t)
			_, err := m.RedirectDNS(context.Background(), c.network, testUID, redirectSpec(c.to))
			wantError(t, err, c.code, c.reason)
			if len(sys.redirects) != 0 {
				t.Errorf("a refused request made a redirect: %v", sys.redirects)
			}
		})
	}
}

func TestRemoveDNSRedirectCanBeRepeated(t *testing.T) {
	sys, m := madeNetwork(t)
	ctx := context.Background()
	_, err := m.RedirectDNS(ctx, 0, testUID, redirectSpec("198.51.100.1:10053"))
	must(t, err)
	for range 2 {
		must(t, m.RemoveDNSRedirect(ctx, 0, testUID))
	}
	if len(sys.redirects) != 0 {
		t.Errorf("redirects left: %v", sys.redirects)
	}
	if sys.guarded["autark8s_dev_0"] != "a8s0" {
		t.Error("removing the redirect took the network's own rules")
	}
}

func TestRemoveNetworkTakesItsDNSRedirect(t *testing.T) {
	for _, bridgeGone := range []bool{false, true} {
		sys, m := madeNetwork(t)
		ctx := context.Background()
		_, err := m.RedirectDNS(ctx, 0, testUID, redirectSpec("198.51.100.1:10053"))
		must(t, err)
		if bridgeGone {
			for name := range sys.links {
				delete(sys.links, name)
			}
		}
		must(t, m.RemoveNetwork(ctx, 0, testUID))
		if len(sys.redirects) != 0 || len(sys.masquerade) != 0 {
			t.Errorf("bridge gone first %v: redirects %v, network rules %v left", bridgeGone, sys.redirects, sys.masquerade)
		}
	}
}

func TestRemoveDNSRedirectTakesTheTableOfABridgeThatIsGone(t *testing.T) {
	for _, bridge := range []string{"gone", "half made"} {
		sys, m := madeNetwork(t)
		ctx := context.Background()
		_, err := m.RedirectDNS(ctx, 0, testUID, redirectSpec("198.51.100.1:10053"))
		must(t, err)
		for name := range sys.links {
			delete(sys.links, name)
		}
		if bridge == "half made" {
			sys.links["a8s0"] = &Link{Name: "a8s0", Kind: protocol.KindBridge}
		}
		must(t, m.RemoveDNSRedirect(ctx, 0, testUID))
		if len(sys.redirects) != 0 {
			t.Errorf("bridge %s: redirects left %v", bridge, sys.redirects)
		}
	}
}

func TestANewNetworkStartsWithNoDNSRedirect(t *testing.T) {
	for _, bridge := range []string{"gone", "half made"} {
		sys, m := madeNetwork(t)
		ctx := context.Background()
		_, err := m.RedirectDNS(ctx, 0, testUID, redirectSpec("198.51.100.1:10053"))
		must(t, err)
		for name := range sys.links {
			delete(sys.links, name)
		}
		if bridge == "half made" {
			sys.links["a8s0"] = &Link{Name: "a8s0", Kind: protocol.KindBridge}
		}
		_, err = m.CreateNetwork(ctx, 0, testUID, networkSpec("203.0.113.1/24"))
		must(t, err)
		if len(sys.redirects) != 0 {
			t.Errorf("bridge %s: the new network inherited %v", bridge, sys.redirects)
		}
	}
}

func TestTheRedirectsGatewayIsNotRemovedFromUnderIt(t *testing.T) {
	sys, m := madeNetwork(t)
	ctx := context.Background()
	_, err := m.CreateNetwork(ctx, 0, testUID, networkSpec("198.51.100.1/24", "203.0.113.1/24"))
	must(t, err)
	_, err = m.RedirectDNS(ctx, 0, testUID, redirectSpec("198.51.100.1:10053"))
	must(t, err)
	_, err = m.CreateNetwork(ctx, 0, testUID, networkSpec("203.0.113.1/24"))
	wantError(t, err, protocol.CodeConflict, "198.51.100.1:10053 is where network 0's DNS is redirected: remove the redirect first")
	if got := sys.links["a8s0"].Addresses; !reflect.DeepEqual(got, prefixes("198.51.100.1/24", "203.0.113.1/24")) {
		t.Errorf("a refused request changed the gateways to %v", got)
	}
	_, err = m.CreateNetwork(ctx, 0, testUID, networkSpec("198.51.100.1/24"))
	must(t, err)
	must(t, m.RemoveDNSRedirect(ctx, 0, testUID))
	_, err = m.CreateNetwork(ctx, 0, testUID, networkSpec("203.0.113.1/24"))
	must(t, err)
}
