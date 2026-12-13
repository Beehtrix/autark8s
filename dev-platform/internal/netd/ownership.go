// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package netd

import (
	"errors"
	"slices"

	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

// ownership is what an interface is to the caller of a request.
type ownership int

const (
	// missing: no interface has the name.
	missing ownership = iota
	// leftover: one the daemon began and never marked.
	leftover
	// mine: the daemon's, and the caller's own, or a VLAN interface on the bridge.
	mine
	// asRoot: the daemon's and another user's, with root as the caller.
	asRoot
	// othersOwn: the daemon's, and another user's.
	othersOwn
	// foreign: not the daemon's.
	foreign
)

// classify finds a link by name and says what it is to uid, as a link of a kind on a bridge.
func classify(links []Link, name, kind, bridge string, uid uint32) (Link, ownership) {
	link, exists := findLink(links, name)
	if !exists {
		return link, missing
	}
	return link, classifyLink(links, link, kind, bridge, uid)
}

// classifyLink says what a link is to uid, as a link of a kind on a bridge.
func classifyLink(links []Link, link Link, kind, bridge string, uid uint32) ownership {
	if isLeftover(links, link, kind, bridge) {
		return leftover
	}
	var owner uint32
	var marked bool
	switch kind {
	case protocol.KindBridge:
		owner, marked = protocol.MarkedNetwork(stateOf(links, link))
	case protocol.KindTap:
		owner, marked = protocol.UplinkOwner(link.Alias)
		marked = marked && link.Kind == kind && (link.Master == "" || link.Master == bridge)
	case protocol.KindVLAN:
		owner, marked = uid, isOwnVSwitch(link, bridge) // a vSwitch is its bridge's owner's
	}
	switch {
	case !marked:
		return foreign
	case owner == uid:
		return mine
	case uid == 0:
		return asRoot
	}
	return othersOwn
}

// stateOf is what the kernel shows of a link, with whether another link is its port.
func stateOf(links []Link, link Link) protocol.LinkState {
	return protocol.LinkState{
		Kind: link.Kind, Alias: link.Alias, Master: link.Master, IPv4: len(link.Addresses) != 0, VLANFiltering: link.VLANFiltering,
		Ports: slices.ContainsFunc(links, func(other Link) bool { return other.Master == link.Name }),
	}
}

// isLeftover says whether the daemon began a link and never marked it: its kind, on its bridge, with nothing on it.
func isLeftover(links []Link, link Link, kind, bridge string) bool {
	return protocol.IsLeftover(stateOf(links, link), kind) && (kind != protocol.KindVLAN || link.Parent == bridge)
}

func isOwnVSwitch(link Link, bridge string) bool {
	return link.Kind == protocol.KindVLAN && link.Parent == bridge && link.Alias == vswitchAlias
}

// isUplinkOf says whether a link is a tap the daemon made, for any user, and a port of a bridge.
func isUplinkOf(link Link, bridge string) bool {
	_, marked := protocol.UplinkOwner(link.Alias)
	return link.Kind == protocol.KindTap && link.Master == bridge && marked
}

// partKind is the kind of link the daemon gives a name on a bridge: a host's tap, a vSwitch's VLAN interface, or none.
func partKind(name, bridge string) string {
	if network, _, ok := protocol.ParseTapName(name); ok && protocol.BridgeName(network) == bridge {
		return protocol.KindTap
	}
	if network, _, ok := protocol.ParseVLANName(name); ok && protocol.BridgeName(network) == bridge {
		return protocol.KindVLAN
	}
	return ""
}

// refuseNetwork answers a request on a bridge that is another user's or not the daemon's.
func refuseNetwork(is ownership, bridge string, network int) *protocol.Error {
	if is == othersOwn {
		return fail(protocol.CodeRefused, "network %d belongs to another user", network)
	}
	return fail(protocol.CodeRefused, "the interface %s was not made by this daemon", bridge)
}

// absent is the refusal of a request for something that is not there, which a removal counts as done.
type absent struct{ refusal *protocol.Error }

func (a absent) Error() string { return a.refusal.Error() }

func (a absent) Unwrap() error { return a.refusal }

func isAbsent(err error) bool {
	var gone absent
	return errors.As(err, &gone)
}

func notMadeHere(name string) *protocol.Error {
	return fail(protocol.CodeConflict, "an interface %s exists that this daemon did not make", name)
}

func othersUplink(name string) *protocol.Error {
	return fail(protocol.CodeConflict, "the uplink %s belongs to another user", name)
}
