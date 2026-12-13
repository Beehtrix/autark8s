// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package engine

import (
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

// Bridge is what the kernel holds at a network's number.
type Bridge int

const (
	// BridgeMissing: no interface has the network's name.
	BridgeMissing Bridge = iota
	// BridgeMine: the network daemon made the network for this user.
	BridgeMine
	// BridgeOther: the name is taken by another user's network, or by an interface the daemon did not make.
	BridgeOther
	// BridgeLeftover: a bridge the network daemon began and never marked, which it finishes or removes on request.
	BridgeLeftover
)

// Kernel reads the workstation's networks, without root.
type Kernel interface {
	Bridge(network int) (Bridge, error)
	// Link says whether an interface of a name exists.
	Link(name string) (bool, error)
}

// Sysfs reads the networks from /sys/class/net, by the name, alias and VLAN filtering the network daemon gives a network's bridge.
type Sysfs struct {
	Root string
	UID  uint32
	// IPv4 says whether an interface holds an IPv4 address.
	IPv4 func(name string) (bool, error)
}

// NewSysfs reads the networks of the user running the engine.
func NewSysfs() Sysfs {
	return Sysfs{Root: "/sys/class/net", UID: uint32(os.Getuid()), IPv4: holdsIPv4}
}

// Bridge reads a network's bridge and the owner its alias names.
func (s Sysfs) Bridge(network int) (Bridge, error) {
	link := filepath.Join(s.Root, protocol.BridgeName(network))
	raw, err := os.ReadFile(filepath.Join(link, "ifalias"))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return BridgeMissing, nil
	case err != nil:
		return BridgeMissing, err
	}
	state := linkState(link, strings.TrimSpace(string(raw)))
	if owner, marked := protocol.MarkedNetwork(state); marked && owner == s.UID {
		return BridgeMine, nil
	}
	leftover, err := s.isLeftover(link, state)
	switch {
	case !exists(link): // gone between the reads
		return BridgeMissing, nil
	case leftover:
		return BridgeLeftover, err
	}
	return BridgeOther, err
}

// linkState is what sysfs shows of a link, but its addresses.
func linkState(link, alias string) protocol.LinkState {
	state := protocol.LinkState{
		Alias: alias, Master: readlinkBase(filepath.Join(link, "master")), Ports: !isEmptyDir(filepath.Join(link, "brif")),
	}
	if isDir(filepath.Join(link, "bridge")) {
		state.Kind = protocol.KindBridge
	}
	filtering, err := os.ReadFile(filepath.Join(link, "bridge", "vlan_filtering"))
	state.VLANFiltering = err == nil && strings.TrimSpace(string(filtering)) == "1"
	return state
}

// isLeftover says whether a bridge is one the network daemon began and never marked.
func (s Sysfs) isLeftover(link string, state protocol.LinkState) (bool, error) {
	if !protocol.IsLeftover(state, protocol.KindBridge) {
		return false, nil
	}
	var err error // the addresses are read only when the rest of the rule holds
	state.IPv4, err = s.IPv4(filepath.Base(link))
	return protocol.IsLeftover(state, protocol.KindBridge), err
}

// Link says whether /sys/class/net holds an interface of the name.
func (s Sysfs) Link(name string) (bool, error) {
	_, err := os.Lstat(filepath.Join(s.Root, name))
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, fs.ErrNotExist):
		return false, nil
	default:
		return false, err
	}
}

// holdsIPv4 says whether an interface of the workstation holds an IPv4 address.
func holdsIPv4(name string) (bool, error) {
	iface, err := net.InterfaceByName(name)
	if err != nil {
		return false, err
	}
	addresses, err := iface.Addrs()
	return slices.ContainsFunc(addresses, func(a net.Addr) bool {
		ip, ok := a.(*net.IPNet)
		return ok && ip.IP.To4() != nil
	}), err
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, fs.ErrNotExist)
}

func readlinkBase(path string) string {
	target, err := os.Readlink(path)
	if err != nil {
		return ""
	}
	return filepath.Base(target)
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func isEmptyDir(path string) bool {
	entries, err := os.ReadDir(path)
	return err == nil && len(entries) == 0
}
