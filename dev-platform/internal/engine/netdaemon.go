// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package engine

import (
	"context"
	"errors"
	"fmt"
	"net/netip"

	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

// Networks is the network daemon's requests the engine sends; a failure is a *protocol.Error that says what to do next.
type Networks interface {
	CreateNetwork(ctx context.Context, network int, spec protocol.NetworkSpec) (protocol.Network, error)
	RemoveNetwork(ctx context.Context, network int) error
	CreateUplink(ctx context.Context, network, host int) (protocol.Uplink, error)
	// RemoveUplink removes a host's tap; one already gone is removed.
	RemoveUplink(ctx context.Context, network, host int) error
	CreateVSwitch(ctx context.Context, network, vlan int, spec protocol.VSwitchSpec) (protocol.VSwitch, error)
	RemoveVSwitch(ctx context.Context, network, vlan int) error
	Attach(ctx context.Context, network, vlan, host int) error
	// Detach removes a vSwitch's VLAN from a host's uplink.
	Detach(ctx context.Context, network, vlan, host int) error
	RouteDomain(ctx context.Context, network int, domain string, resolver netip.AddrPort) error
	// RemoveDomain stops routing a domain; one not routed, or a network gone, is done.
	RemoveDomain(ctx context.Context, network int, domain string) error
	RedirectDNS(ctx context.Context, network int, to netip.AddrPort) error
	// MakeRoot has the user's root made, in place of their last one, and put in the workstation's system trust store;
	// it answers the root and the intermediate it signed for the public key, a DER SubjectPublicKeyInfo, each in DER.
	MakeRoot(ctx context.Context, publicKey []byte) (root, intermediate []byte, err error)
	// TrustedRoot answers the SHA-256 of the user's root in the system trust store, in hex, and whether it holds one.
	TrustedRoot(ctx context.Context) (sha256 string, found bool, err error)
	// UntrustRoot takes the user's root out of the system trust store; one not there is taken out.
	UntrustRoot(ctx context.Context) error
}

// netd is Networks over the protocol's client of the network daemon.
type netd struct {
	client *protocol.NetClient
}

func (n netd) CreateNetwork(ctx context.Context, network int, spec protocol.NetworkSpec) (protocol.Network, error) {
	made, err := n.client.CreateNetwork(ctx, network, spec)
	return made, fromNetworkDaemon(err)
}

func (n netd) RemoveNetwork(ctx context.Context, network int) error {
	return fromNetworkDaemon(n.client.RemoveNetwork(ctx, network))
}

func (n netd) CreateUplink(ctx context.Context, network, host int) (protocol.Uplink, error) {
	made, err := n.client.CreateUplink(ctx, network, host)
	return made, fromNetworkDaemon(err)
}

func (n netd) RemoveUplink(ctx context.Context, network, host int) error {
	return fromNetworkDaemon(n.client.RemoveUplink(ctx, network, host))
}

func (n netd) CreateVSwitch(ctx context.Context, network, vlan int, spec protocol.VSwitchSpec) (protocol.VSwitch, error) {
	made, err := n.client.CreateVSwitch(ctx, network, vlan, spec)
	return made, fromNetworkDaemon(err)
}

func (n netd) RemoveVSwitch(ctx context.Context, network, vlan int) error {
	return fromNetworkDaemon(n.client.RemoveVSwitch(ctx, network, vlan))
}

func (n netd) Attach(ctx context.Context, network, vlan, host int) error {
	return fromNetworkDaemon(n.client.Attach(ctx, network, vlan, host))
}

func (n netd) Detach(ctx context.Context, network, vlan, host int) error {
	return fromNetworkDaemon(n.client.Detach(ctx, network, vlan, host))
}

func (n netd) RouteDomain(ctx context.Context, network int, domain string, resolver netip.AddrPort) error {
	_, err := n.client.RouteDomain(ctx, network, domain, protocol.DomainRouteSpec{Resolver: resolver})
	return fromNetworkDaemon(err)
}

func (n netd) RemoveDomain(ctx context.Context, network int, domain string) error {
	return fromNetworkDaemon(n.client.RemoveDomain(ctx, network, domain))
}

func (n netd) RedirectDNS(ctx context.Context, network int, to netip.AddrPort) error {
	_, err := n.client.RedirectDNS(ctx, network, protocol.DNSRedirectSpec{To: to})
	return fromNetworkDaemon(err)
}

func (n netd) MakeRoot(ctx context.Context, publicKey []byte) ([]byte, []byte, error) {
	made, err := n.client.MakeRoot(ctx, protocol.TrustedRootSpec{PublicKey: publicKey})
	return made.Root, made.Intermediate, fromNetworkDaemon(err)
}

func (n netd) TrustedRoot(ctx context.Context) (string, bool, error) {
	root, err := n.client.TrustedRoot(ctx)
	if errorCode(err) == protocol.CodeNotFound {
		return "", false, nil
	}
	return root.SHA256, err == nil, fromNetworkDaemon(err)
}

func (n netd) UntrustRoot(ctx context.Context) error {
	return fromNetworkDaemon(n.client.UntrustRoot(ctx))
}

// fromNetworkDaemon turns the client's failure into an error that says what to do next.
func fromNetworkDaemon(err error) error {
	if err == nil {
		return nil
	}
	netd := func(code protocol.ErrorCode, format string, args ...any) *protocol.Error {
		return &protocol.Error{Code: code, Message: fmt.Sprintf(format, args...), Source: protocol.SourceNetd}
	}
	var answer *protocol.Error
	if errors.As(err, &answer) {
		return netd(answer.Code, "the network daemon: %s", answer.Message)
	}
	var unreached *protocol.DialError
	if !errors.As(err, &unreached) {
		return netd(protocol.CodeInternal, "the network daemon: %v", err)
	}
	switch unreached.Reason {
	case protocol.SocketMissing:
		return netd(protocol.CodeUnavailable,
			"the network daemon is not installed: %s does not exist. Install it as dev-platform/README.md says", protocol.NetSocket)
	case protocol.SocketDenied:
		return netd(protocol.CodeUnavailable,
			"you may not open %s: join the group autark8s-dev (sudo usermod -aG autark8s-dev $USER), then start a new login session, or reboot, so that your systemd user session has the group",
			protocol.NetSocket)
	case protocol.SocketRefused:
		return netd(protocol.CodeUnavailable,
			"the network daemon's socket %s refuses connections: see systemctl status autark8s-dev-netd.socket", protocol.NetSocket)
	default:
		return netd(protocol.CodeUnavailable, "the network daemon cannot be reached: %v", err)
	}
}

// madeNothing says whether a failed request to the network daemon cannot have changed anything: its code is not internal.
func madeNothing(err error) bool {
	var failure *protocol.Error
	return errors.As(err, &failure) && failure.Code != protocol.CodeInternal
}

// reworded is a failure with its message rewritten, keeping its code and source.
func reworded(err error, message func(string) string) error {
	var failure *protocol.Error
	if !errors.As(err, &failure) {
		return err
	}
	return &protocol.Error{Code: failure.Code, Source: failure.Source, Message: message(failure.Message)}
}

// errorCode reads the protocol's error code of a failed request.
func errorCode(err error) protocol.ErrorCode {
	var answer *protocol.Error
	if errors.As(err, &answer) {
		return answer.Code
	}
	return ""
}
