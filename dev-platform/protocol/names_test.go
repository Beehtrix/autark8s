// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package protocol

import (
	"strings"
	"testing"
)

func TestNetworkOwnerReadsTheUIDOfANetworkAlias(t *testing.T) {
	for _, uid := range []uint32{0, 1000, 4294967295} {
		if got, marked := NetworkOwner(NetworkAlias(uid)); !marked || got != uid {
			t.Errorf("NetworkOwner(NetworkAlias(%d)) = %d, %v", uid, got, marked)
		}
	}
	for _, alias := range []string{"", "autark8s-dev network uid=", "autark8s-dev network uid=01000", "autark8s-dev network uid=+1000",
		"autark8s-dev network uid=4294967296", "autark8s-dev uplink uid=1000", "autark8s-dev network uid=1000 "} {
		if _, marked := NetworkOwner(alias); marked {
			t.Errorf("NetworkOwner(%q) is marked", alias)
		}
	}
}

func TestUplinkOwnerReadsTheUIDOfAnUplinkAliasOnly(t *testing.T) {
	for _, uid := range []uint32{0, 1000, 4294967295} {
		if got, marked := UplinkOwner(UplinkAlias(uid)); !marked || got != uid {
			t.Errorf("UplinkOwner(UplinkAlias(%d)) = %d, %v", uid, got, marked)
		}
	}
	for _, alias := range []string{"", NetworkAlias(1000), "autark8s-dev uplink uid=01000", "autark8s-dev uplink uid=4294967296"} {
		if _, marked := UplinkOwner(alias); marked {
			t.Errorf("UplinkOwner(%q) is marked", alias)
		}
	}
}

func TestTheParsersReadOnlyTheNamesTheBuildersGive(t *testing.T) {
	for _, n := range [][2]int{{0, 0}, {7, 12}, {MaxNetworkID, 4094}} {
		if network, host, ok := ParseTapName(TapName(n[0], n[1])); !ok || network != n[0] || host != n[1] {
			t.Errorf("ParseTapName(TapName(%d, %d)) = %d, %d, %v", n[0], n[1], network, host, ok)
		}
		if network, vlan, ok := ParseVLANName(VLANName(n[0], n[1])); !ok || network != n[0] || vlan != n[1] {
			t.Errorf("ParseVLANName(VLANName(%d, %d)) = %d, %d, %v", n[0], n[1], network, vlan, ok)
		}
	}
	for _, name := range []string{"a8s7", "a8s7-h", "a8s-h1", "a8s07-h1", "a8s7-h01", "a8s7-h-1", "a8s7-h+1", "b8s7-h1", "a8s7-h1x", VLANName(7, 1)} {
		if _, _, ok := ParseTapName(name); ok {
			t.Errorf("ParseTapName(%q) reads a tap", name)
		}
	}
	for _, name := range []string{"a8s7", "a8s7.", "a8s.4000", "a8s07.4000", "a8s7.04000", "a8s7.4000.1", "virbr0.4000", TapName(7, 1)} {
		if _, _, ok := ParseVLANName(name); ok {
			t.Errorf("ParseVLANName(%q) reads a VLAN interface", name)
		}
	}
}

func TestVLANGlobMatchesTheVLANInterfacesOfItsBridgeOnly(t *testing.T) {
	glob, found := strings.CutSuffix(VLANGlob(BridgeName(7)), "*")
	if !found {
		t.Fatalf("VLANGlob(%q) = %q, not a prefix glob", BridgeName(7), VLANGlob(BridgeName(7)))
	}
	for _, name := range []string{VLANName(7, 2), VLANName(7, 4094)} {
		if !strings.HasPrefix(name, glob) {
			t.Errorf("%q does not match %q", name, VLANGlob(BridgeName(7)))
		}
	}
	for _, name := range []string{BridgeName(7), TapName(7, 1), VLANName(70, 2), VLANName(8, 2)} {
		if strings.HasPrefix(name, glob) {
			t.Errorf("%q matches %q", name, VLANGlob(BridgeName(7)))
		}
	}
}

func TestMarkedNetworkHoldsOnlyAVLANAwareBridgeWhoseAliasNamesAUID(t *testing.T) {
	marked := LinkState{Kind: KindBridge, Alias: NetworkAlias(1000), VLANFiltering: true}
	if uid, ok := MarkedNetwork(marked); !ok || uid != 1000 {
		t.Errorf("MarkedNetwork(%+v) = %d, %v", marked, uid, ok)
	}
	for _, link := range []LinkState{
		{Kind: KindBridge, Alias: NetworkAlias(1000)},
		{Kind: KindTap, Alias: NetworkAlias(1000), VLANFiltering: true},
		{Kind: KindBridge, Alias: UplinkAlias(1000), VLANFiltering: true},
		{Kind: KindBridge, VLANFiltering: true},
	} {
		if _, ok := MarkedNetwork(link); ok {
			t.Errorf("%+v is marked", link)
		}
	}
}

func TestIsLeftoverHoldsOnlyAnUnmarkedLinkOfItsKindWithNothingOnIt(t *testing.T) {
	begun := LinkState{Kind: KindBridge}
	if !IsLeftover(begun, KindBridge) {
		t.Errorf("%+v is not leftover", begun)
	}
	for _, link := range []LinkState{
		{Kind: KindTap},
		{Kind: KindBridge, Alias: NetworkAlias(1000)},
		{Kind: KindBridge, Master: "br0"},
		{Kind: KindBridge, IPv4: true},
		{Kind: KindBridge, Ports: true},
	} {
		if IsLeftover(link, KindBridge) {
			t.Errorf("%+v is leftover", link)
		}
	}
}

func TestTheOwnerReadersRefuseAUIDNotWrittenAsTheAliasesWriteIt(t *testing.T) {
	readers := map[string]func(string) (uint32, bool){"NetworkOwner": NetworkOwner, "UplinkOwner": UplinkOwner}
	prefixes := map[string]string{"NetworkOwner": "autark8s-dev network uid=", "UplinkOwner": "autark8s-dev uplink uid="}
	for name, read := range readers {
		for _, uid := range []string{"1000x", "1000\n", "+1000", "-1", " 1000", "1000 ", "01000", "4294967296", ""} {
			if _, marked := read(prefixes[name] + uid); marked {
				t.Errorf("%s(%q) is marked", name, prefixes[name]+uid)
			}
		}
	}
}

func TestTheNameParsersRefuseTrailingText(t *testing.T) {
	for _, name := range []string{"a8s7-h1x", "a8s7-h1\n", "a8s7-h1 ", "a8s7-h1.4000"} {
		if _, _, ok := ParseTapName(name); ok {
			t.Errorf("ParseTapName(%q) reads a tap", name)
		}
	}
	for _, name := range []string{"a8s7.4000x", "a8s7.4000\n", "a8s7.4000 ", "a8s7.4000-h1"} {
		if _, _, ok := ParseVLANName(name); ok {
			t.Errorf("ParseVLANName(%q) reads a VLAN interface", name)
		}
	}
}
