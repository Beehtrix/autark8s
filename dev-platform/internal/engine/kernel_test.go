// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package engine

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestSysfsReadsWhoseNetworkABridgeIs(t *testing.T) {
	root := t.TempDir()
	links := map[string]string{
		"a8s1": "autark8s-dev network uid=1000\n",
		"a8s2": "autark8s-dev network uid=10000\n",
		"a8s3": "\n",
		"a8s8": "autark8s-dev network uid=1000\n",
		"a8s9": "autark8s-dev network uid=1000\n",
	}
	for name, alias := range links {
		if err := os.Mkdir(filepath.Join(root, name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name, "ifalias"), []byte(alias), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{"a8s4/bridge", "a8s4/brif", "a8s5/bridge", "a8s5/brif/tap", "a8s6/bridge", "a8s6/brif", "a8s7/bridge", "a8s7/brif"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("../br0", filepath.Join(root, "a8s7", "master")); err != nil {
		t.Fatal(err)
	}
	for name, filtering := range map[string]string{"a8s1": "1\n", "a8s2": "1\n", "a8s8": "0\n"} { // a8s9 is no bridge
		if err := os.MkdirAll(filepath.Join(root, name, "bridge"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name, "bridge", "vlan_filtering"), []byte(filtering), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"a8s4", "a8s5", "a8s6", "a8s7"} {
		if err := os.WriteFile(filepath.Join(root, name, "ifalias"), []byte("\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ipv4 := func(name string) (bool, error) { return name == "a8s6", nil }
	sysfs := Sysfs{Root: root, UID: 1000, IPv4: ipv4}
	want := map[int]Bridge{0: BridgeMissing, 1: BridgeMine, 2: BridgeOther, 3: BridgeOther, 4: BridgeLeftover, 5: BridgeOther, 6: BridgeOther, 7: BridgeOther, 8: BridgeOther, 9: BridgeOther}
	for network, want := range want {
		if got, err := sysfs.Bridge(network); err != nil || got != want {
			t.Errorf("network %d: %v, %v; want %v", network, got, err, want)
		}
	}
}

func TestSysfsReadsABridgeGoneBeforeItsAddressesAsMissing(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"a8s4/bridge", "a8s4/brif"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "a8s4", "ifalias"), []byte("\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	failing := func(string) (bool, error) { return false, errors.New("netlink: permission denied") }
	if _, err := (Sysfs{Root: root, UID: 1000, IPv4: failing}).Bridge(4); err == nil {
		t.Error("a failed read of a bridge that is there gave no error")
	}
	gone := func(name string) (bool, error) {
		if err := os.RemoveAll(filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
		return false, errors.New("route ip+net: no such network interface")
	}
	if got, err := (Sysfs{Root: root, UID: 1000, IPv4: gone}).Bridge(4); err != nil || got != BridgeMissing {
		t.Errorf("a bridge gone before its addresses were read: %v, %v; want %v", got, err, BridgeMissing)
	}
}
