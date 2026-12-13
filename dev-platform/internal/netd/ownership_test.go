// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package netd

import (
	"context"
	"slices"
	"testing"

	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

const otherUID = 1001

// answer is what a request answers: nothing for success, or an error's code and a part of its message.
type answer struct {
	code   protocol.ErrorCode
	reason string
}

var (
	ok              = answer{}
	noNetwork       = answer{protocol.CodeNotFound, "network 0 does not exist"}
	othersNetwork   = answer{protocol.CodeRefused, "network 0 belongs to another user"}
	foreignBridge   = answer{protocol.CodeRefused, "the interface a8s0 was not made by this daemon"}
	othersTap       = answer{protocol.CodeConflict, "the uplink a8s0-h9 belongs to another user"}
	foreignTap      = answer{protocol.CodeConflict, "an interface a8s0-h9 exists that this daemon did not make"}
	noUplink        = answer{protocol.CodeNotFound, "network 0 has no uplink for host 9"}
	foreignVSwitch  = answer{protocol.CodeConflict, "an interface a8s0.4009 exists that this daemon did not make"}
	noVSwitch       = answer{protocol.CodeNotFound, "network 0 has no vSwitch 4009"}
	ownershipCtx    = context.Background()
	vswitchGateways = vswitchSpec("10.9.0.1/24")
)

// situation is a workstation and the caller of a request on it.
type situation struct {
	name    string
	prepare func(t *testing.T) (*fakeSystem, *Manager)
	uid     uint32
}

// request is one of the daemon's requests, on network 0.
type request struct {
	call func(m *Manager, uid uint32) error
}

// networkOf makes network 0 for owner, with two uplinks, vSwitch 4000 and a domain.
func networkOf(t *testing.T, owner uint32) (*fakeSystem, *Manager) {
	t.Helper()
	sys := newFakeSystem()
	m := NewManager(sys)
	_, err := m.CreateNetwork(ownershipCtx, 0, owner, networkSpec("198.51.100.1/24"))
	must(t, err)
	for _, host := range []int{1, 2} {
		_, err = m.CreateUplink(ownershipCtx, 0, host, owner)
		must(t, err)
	}
	_, err = m.CreateVSwitch(ownershipCtx, 0, 4000, owner, vswitchSpec("192.0.2.1/29"))
	must(t, err)
	_, err = m.RouteDomain(ownershipCtx, 0, "other.internal", owner, resolverSpec("198.51.100.1:5354"))
	must(t, err)
	return sys, m
}

// with is the caller's network with one more link put there by hand.
func with(link Link) func(t *testing.T) (*fakeSystem, *Manager) {
	return func(t *testing.T) (*fakeSystem, *Manager) {
		sys, m := networkOf(t, testUID)
		put := link
		put.Addresses = slices.Clone(link.Addresses)
		sys.links[put.Name] = &put
		return sys, m
	}
}

var networkSituations = []situation{
	{name: "missing", uid: testUID, prepare: func(*testing.T) (*fakeSystem, *Manager) {
		sys := newFakeSystem()
		return sys, NewManager(sys)
	}},
	{name: "leftover", uid: testUID, prepare: func(*testing.T) (*fakeSystem, *Manager) {
		sys := newFakeSystem()
		sys.links["a8s0"] = &Link{Name: "a8s0", Kind: "bridge"}
		return sys, NewManager(sys)
	}},
	{name: "mine", uid: testUID, prepare: func(t *testing.T) (*fakeSystem, *Manager) { return networkOf(t, testUID) }},
	{name: "another user's", uid: testUID, prepare: func(t *testing.T) (*fakeSystem, *Manager) { return networkOf(t, otherUID) }},
	{name: "not the daemon's", uid: testUID, prepare: func(*testing.T) (*fakeSystem, *Manager) {
		sys := newFakeSystem()
		sys.links["a8s0"] = &Link{Name: "a8s0", Kind: "bridge", VLANFiltering: true, Addresses: prefixes("198.51.100.1/24")}
		return sys, NewManager(sys)
	}},
	{name: "root on another user's", uid: 0, prepare: func(t *testing.T) (*fakeSystem, *Manager) { return networkOf(t, testUID) }},
	{name: "mine by its alias, not VLAN-aware", uid: testUID, prepare: func(*testing.T) (*fakeSystem, *Manager) {
		sys := newFakeSystem()
		sys.links["a8s0"] = &Link{Name: "a8s0", Kind: "bridge", Alias: protocol.NetworkAlias(testUID)}
		return sys, NewManager(sys)
	}},
}

var requests = map[string]request{
	"create network": {call: func(m *Manager, uid uint32) error {
		_, err := m.CreateNetwork(ownershipCtx, 0, uid, networkSpec("198.51.100.1/24"))
		return err
	}},
	"remove network": {call: func(m *Manager, uid uint32) error { return m.RemoveNetwork(ownershipCtx, 0, uid) }},
	"create uplink": {call: func(m *Manager, uid uint32) error {
		_, err := m.CreateUplink(ownershipCtx, 0, 9, uid)
		return err
	}},
	"remove uplink": {call: func(m *Manager, uid uint32) error { return m.RemoveUplink(ownershipCtx, 0, 9, uid) }},
	"create vSwitch": {call: func(m *Manager, uid uint32) error {
		_, err := m.CreateVSwitch(ownershipCtx, 0, 4009, uid, vswitchGateways)
		return err
	}},
	"remove vSwitch": {call: func(m *Manager, uid uint32) error { return m.RemoveVSwitch(ownershipCtx, 0, 4009, uid) }},
	"attach host 1":  {call: func(m *Manager, uid uint32) error { return m.Attach(ownershipCtx, 0, 4009, 1, uid) }},
	"detach host 1":  {call: func(m *Manager, uid uint32) error { return m.Detach(ownershipCtx, 0, 4009, 1, uid) }},
	"attach host 9":  {call: func(m *Manager, uid uint32) error { return m.Attach(ownershipCtx, 0, 4000, 9, uid) }},
	"detach host 9":  {call: func(m *Manager, uid uint32) error { return m.Detach(ownershipCtx, 0, 4000, 9, uid) }},
	"route domain": {call: func(m *Manager, uid uint32) error {
		_, err := m.RouteDomain(ownershipCtx, 0, "dev.internal", uid, resolverSpec("198.51.100.1:5354"))
		return err
	}},
	"remove domain": {call: func(m *Manager, uid uint32) error { return m.RemoveDomain(ownershipCtx, 0, "dev.internal", uid) }},
	"redirect DNS": {call: func(m *Manager, uid uint32) error {
		_, err := m.RedirectDNS(ownershipCtx, 0, uid, redirectSpec("198.51.100.1:10053"))
		return err
	}},
	"remove DNS redirect": {call: func(m *Manager, uid uint32) error { return m.RemoveDNSRedirect(ownershipCtx, 0, uid) }},
}

// TestEachRequestAnswersByWhatTheNetworkIsToItsCaller holds each request's answer for each kind of bridge it finds.
func TestEachRequestAnswersByWhatTheNetworkIsToItsCaller(t *testing.T) {
	// The answers in the order of networkSituations: missing, leftover, mine, another user's, not the daemon's, root, not VLAN-aware.
	answers := map[string][7]answer{
		"create network":      {ok, ok, ok, othersNetwork, foreignBridge, ok, foreignBridge},
		"remove network":      {ok, ok, ok, othersNetwork, foreignBridge, ok, foreignBridge},
		"create uplink":       {noNetwork, noNetwork, ok, othersNetwork, foreignBridge, ok, foreignBridge},
		"remove uplink":       {ok, ok, ok, othersNetwork, foreignBridge, ok, foreignBridge},
		"create vSwitch":      {noNetwork, noNetwork, ok, othersNetwork, foreignBridge, ok, foreignBridge},
		"remove vSwitch":      {ok, ok, ok, othersNetwork, foreignBridge, ok, foreignBridge},
		"attach host 9":       {noNetwork, noNetwork, noUplink, othersNetwork, foreignBridge, noUplink, foreignBridge},
		"detach host 9":       {ok, ok, ok, othersNetwork, foreignBridge, ok, foreignBridge},
		"attach host 1":       {noNetwork, noNetwork, noVSwitch, othersNetwork, foreignBridge, noVSwitch, foreignBridge},
		"detach host 1":       {ok, ok, ok, othersNetwork, foreignBridge, ok, foreignBridge},
		"route domain":        {noNetwork, noNetwork, ok, othersNetwork, foreignBridge, ok, foreignBridge},
		"remove domain":       {ok, ok, ok, othersNetwork, foreignBridge, ok, foreignBridge},
		"redirect DNS":        {noNetwork, noNetwork, ok, othersNetwork, foreignBridge, ok, foreignBridge},
		"remove DNS redirect": {ok, ok, ok, othersNetwork, foreignBridge, ok, foreignBridge},
	}
	for name, want := range answers {
		for i, s := range networkSituations {
			t.Run(name+"/"+s.name, func(t *testing.T) {
				sys, m := s.prepare(t)
				wantAnswer(t, sys, m, s, name, want[i])
			})
		}
	}
}

// tapSituations put host 9's tap on network 0 of testUID.
var tapSituations = []situation{
	{name: "missing", uid: testUID, prepare: func(t *testing.T) (*fakeSystem, *Manager) { return networkOf(t, testUID) }},
	{name: "leftover", uid: testUID, prepare: with(Link{Name: "a8s0-h9", Kind: "tun"})},
	{name: "mine", uid: testUID, prepare: func(t *testing.T) (*fakeSystem, *Manager) {
		sys, m := networkOf(t, testUID)
		_, err := m.CreateUplink(ownershipCtx, 0, 9, testUID)
		must(t, err)
		return sys, m
	}},
	{name: "mine, no bridge's port", uid: testUID, prepare: with(Link{Name: "a8s0-h9", Kind: "tun", Alias: protocol.UplinkAlias(testUID)})},
	{name: "another user's", uid: testUID, prepare: with(Link{Name: "a8s0-h9", Kind: "tun", Alias: protocol.UplinkAlias(otherUID), Master: "a8s0"})},
	{name: "not the daemon's", uid: testUID, prepare: with(Link{Name: "a8s0-h9", Kind: "tun", Master: "a8s0"})},
	{name: "the daemon's, on another bridge", uid: testUID, prepare: with(Link{Name: "a8s0-h9", Kind: "tun", Alias: protocol.UplinkAlias(testUID), Master: "virbr0"})},
	{name: "root on another user's", uid: 0, prepare: with(Link{Name: "a8s0-h9", Kind: "tun", Alias: protocol.UplinkAlias(otherUID), Master: "a8s0"})},
}

// TestEachRequestAnswersByWhatTheTapIsToItsCaller holds each request's answer for each kind of tap it finds.
func TestEachRequestAnswersByWhatTheTapIsToItsCaller(t *testing.T) {
	// The answers in the order of tapSituations, and whether the tap is there after.
	type outcome struct {
		answer answer
		tap    bool
	}
	answers := map[string][8]outcome{
		"create uplink": {
			{ok, true}, {ok, true}, {ok, true}, {ok, true},
			{othersTap, true}, {foreignTap, true}, {foreignTap, true}, {othersTap, true},
		},
		"remove uplink": {
			{ok, false}, {ok, false}, {ok, false}, {ok, false},
			{othersTap, true}, {foreignTap, true}, {foreignTap, true}, {ok, false},
		},
		"attach host 9": {
			{noUplink, false}, {noUplink, true}, {ok, true}, {noUplink, true},
			{ok, true}, {noUplink, true}, {noUplink, true}, {ok, true},
		},
		"detach host 9": {
			{ok, false}, {ok, true}, {ok, true}, {ok, true},
			{ok, true}, {noUplink, true}, {noUplink, true}, {ok, true},
		},
		"remove network": {
			{ok, false}, {ok, false}, {ok, false}, {ok, false},
			{ok, false}, {ok, true}, {ok, true}, {ok, false},
		},
	}
	for name, want := range answers {
		for i, s := range tapSituations {
			t.Run(name+"/"+s.name, func(t *testing.T) {
				sys, m := s.prepare(t)
				wantAnswer(t, sys, m, s, name, want[i].answer)
				if _, there := sys.links["a8s0-h9"]; there != want[i].tap {
					t.Errorf("a8s0-h9 there after: %v, want %v", there, want[i].tap)
				}
				_, bridge := sys.links["a8s0"]
				_, rules := sys.guarded["autark8s_dev_0"]
				if name == "remove network" && (bridge || rules) {
					t.Errorf("the network is half removed: bridge %v, rules %v", bridge, rules)
				}
			})
		}
	}
}

// vswitchSituations put vSwitch 4009's VLAN interface on network 0 of testUID.
var vswitchSituations = []situation{
	{name: "missing", uid: testUID, prepare: func(t *testing.T) (*fakeSystem, *Manager) { return networkOf(t, testUID) }},
	{name: "leftover", uid: testUID, prepare: with(Link{Name: "a8s0.4009", Kind: "vlan", Parent: "a8s0", VLAN: 4009})},
	{name: "leftover on another parent", uid: testUID, prepare: with(Link{Name: "a8s0.4009", Kind: "vlan", Parent: "eth0", VLAN: 4009})},
	{name: "mine", uid: testUID, prepare: func(t *testing.T) (*fakeSystem, *Manager) {
		sys, m := networkOf(t, testUID)
		_, err := m.CreateVSwitch(ownershipCtx, 0, 4009, testUID, vswitchGateways)
		must(t, err)
		return sys, m
	}},
	{name: "not the daemon's", uid: testUID, prepare: with(Link{Name: "a8s0.4009", Kind: "vlan", Parent: "a8s0", VLAN: 4009, Addresses: prefixes("10.9.0.1/24")})},
}

// TestEachRequestAnswersByWhatTheVSwitchIsToItsCaller holds each request's answer for each kind of VLAN interface it finds.
func TestEachRequestAnswersByWhatTheVSwitchIsToItsCaller(t *testing.T) {
	// The answers in the order of vswitchSituations, and whether the vSwitch is there after, marked as the daemon's.
	type outcome struct {
		answer answer
		marked bool
	}
	answers := map[string][5]outcome{
		"create vSwitch": {{ok, true}, {ok, true}, {foreignVSwitch, false}, {ok, true}, {foreignVSwitch, false}},
		"remove vSwitch": {{ok, false}, {ok, false}, {foreignVSwitch, false}, {ok, false}, {foreignVSwitch, false}},
		"attach host 1":  {{noVSwitch, false}, {noVSwitch, false}, {noVSwitch, false}, {ok, true}, {noVSwitch, false}},
		"detach host 1":  {{ok, false}, {ok, false}, {noVSwitch, false}, {ok, true}, {noVSwitch, false}},
	}
	for name, want := range answers {
		for i, s := range vswitchSituations {
			t.Run(name+"/"+s.name, func(t *testing.T) {
				sys, m := s.prepare(t)
				wantAnswer(t, sys, m, s, name, want[i].answer)
				link, there := sys.links["a8s0.4009"]
				if marked := there && isOwnVSwitch(*link, "a8s0"); marked != want[i].marked {
					t.Errorf("a8s0.4009 the daemon's after: %v, want %v", marked, want[i].marked)
				}
			})
		}
	}
}

// TestRemoveNetworkTakesWhatTheDaemonMadeForIt holds which VLAN interfaces named like a network's it removes.
func TestRemoveNetworkTakesWhatTheDaemonMadeForIt(t *testing.T) {
	kept := map[string]bool{"leftover": false, "leftover on another parent": true, "mine": false, "not the daemon's": true}
	for _, s := range vswitchSituations[1:] {
		t.Run(s.name, func(t *testing.T) {
			sys, m := s.prepare(t)
			must(t, m.RemoveNetwork(ownershipCtx, 0, s.uid))
			if _, there := sys.links["a8s0.4009"]; there != kept[s.name] {
				t.Errorf("a8s0.4009 there after: %v, want %v", there, kept[s.name])
			}
		})
	}
}

// wantAnswer runs a request and requires its answer, and a refusal to have changed nothing on the system.
func wantAnswer(t *testing.T, sys *fakeSystem, m *Manager, s situation, name string, want answer) {
	t.Helper()
	before := sys.state()
	err := requests[name].call(m, s.uid)
	if want == ok {
		must(t, err)
		return
	}
	wantError(t, err, want.code, want.reason)
	if after := sys.state(); after != before {
		t.Errorf("a refused request changed the system:\nbefore\n%s\nafter\n%s", before, after)
	}
}

// TestRemoveNetworkLeavesTheNetworkWhoseNumberStartsWithItsOwn holds that network 7 takes nothing of network 77.
func TestRemoveNetworkLeavesTheNetworkWhoseNumberStartsWithItsOwn(t *testing.T) {
	sys := newFakeSystem()
	m := NewManager(sys)
	for network, ranges := range map[int][2]string{7: {"198.51.100.1/24", "192.0.2.1/29"}, 77: {"203.0.113.1/24", "192.0.2.17/29"}} {
		_, err := m.CreateNetwork(ownershipCtx, network, testUID, networkSpec(ranges[0]))
		must(t, err)
		_, err = m.CreateUplink(ownershipCtx, network, 1, testUID)
		must(t, err)
		_, err = m.CreateVSwitch(ownershipCtx, network, 4000, testUID, vswitchSpec(ranges[1]))
		must(t, err)
	}
	sys.links["a8s77-h1"].Master = "" // a tap that has lost its bridge
	must(t, m.RemoveNetwork(ownershipCtx, 7, testUID))
	for _, name := range []string{"a8s77", "a8s77-h1", "a8s77.4000"} {
		if _, there := sys.links[name]; !there {
			t.Errorf("removing network 7 removed %s", name)
		}
	}
}

// TestANetworksPartsAreNamedForItsNumberAlone holds which links of the daemon's kinds are a bridge's parts.
func TestANetworksPartsAreNamedForItsNumberAlone(t *testing.T) {
	links := []Link{
		{Name: "a8s7-h1", Kind: "tun", Alias: protocol.UplinkAlias(testUID)},
		{Name: "a8s7.4000", Kind: "vlan", Parent: "a8s7", Alias: vswitchAlias},
		{Name: "a8s77-h1", Kind: "tun", Alias: protocol.UplinkAlias(testUID)},
		{Name: "a8s77.4000", Kind: "vlan", Parent: "a8s7", Alias: vswitchAlias},
		{Name: "a8s07-h1", Kind: "tun", Alias: protocol.UplinkAlias(testUID)},
		{Name: "a8s7-h01", Kind: "tun", Alias: protocol.UplinkAlias(testUID)},
	}
	want := map[string]bool{"a8s7-h1": true, "a8s7.4000": true}
	for _, link := range links {
		if got := isNetworkPart(links, link, "a8s7"); got != want[link.Name] {
			t.Errorf("%s a part of a8s7: %v, want %v", link.Name, got, want[link.Name])
		}
	}
}
