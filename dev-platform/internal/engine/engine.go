// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Package engine is the dev platform's engine: the record of the user's namespaces, and their networks.
package engine

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

// Engine carries out the protocol's requests on its record and the network daemon, one at a time, apart from the copy
// of a server's image, which runs without the lock.
type Engine struct {
	mu              sync.Mutex
	store           *Store
	networks        Networks
	kernel          Kernel
	images          Images
	firmware        []Firmware
	memoryMiB, cpus int
	files           serverFiles
	vms             vms
	services        ServiceHost
	// uid is the user the engine runs as, whose root it holds.
	uid uint32
	// copying names the servers whose image a request is copying without the lock: no other request copies it, and no
	// new server takes its ID.
	copying map[string]bool
}

// New returns an engine on a record, the network daemon's client, the kernel's networks, and what runs servers and
// services.
func New(store *Store, client *protocol.NetClient, kernel Kernel, serverHost ServerHost, serviceHost ServiceHost) *Engine {
	files := serverFiles{dir: serverHost.Dir, runtime: serverHost.Runtime}
	return &Engine{
		store:     store,
		networks:  netd{client: client},
		kernel:    kernel,
		images:    serverHost.Images,
		firmware:  serverHost.Firmware,
		memoryMiB: serverHost.MemoryMiB,
		cpus:      serverHost.CPUs,
		files:     files,
		vms:       vms{machines: serverHost.Machines, files: files, firmware: serverHost.Firmware, stopLimit: serverHost.StopLimit},
		copying:   map[string]bool{},
		services:  serviceHost,
		uid:       uint32(os.Getuid()),
	}
}

var namespaceName = regexp.MustCompile(`^[a-z]([a-z0-9-]*[a-z0-9])?$`)

// checkName holds a namespace's name to lower-case letters, digits and hyphens, starting with a letter.
func checkName(name string) error {
	if len(name) > protocol.MaxNamespaceName || !namespaceName.MatchString(name) {
		return fail(protocol.CodeInvalid,
			"%q is not a namespace's name: 1 to %d lower-case letters, digits and hyphens, starting with a letter and not ending with a hyphen",
			name, protocol.MaxNamespaceName)
	}
	return nil
}

// checkGateways holds a request's gateways to IPv4 addresses with a prefix, apart from each other.
func checkGateways(gateways []netip.Prefix) error {
	if len(gateways) == 0 || len(gateways) > protocol.MaxGateways {
		return fail(protocol.CodeInvalid, "a request names 1 to %d gateways", protocol.MaxGateways)
	}
	for i, gateway := range gateways {
		if !gateway.IsValid() || !gateway.Addr().Is4() {
			return fail(protocol.CodeInvalid, "a gateway is an IPv4 address with a prefix length, such as 198.51.100.1/24")
		}
		if gateway.Bits() < protocol.WidestGateway {
			return fail(protocol.CodeRefused, "%s is wider than /%d: a gateway's prefix is /%d or longer, such as %s/24",
				gateway, protocol.WidestGateway, protocol.WidestGateway, gateway.Addr())
		}
		for _, other := range gateways[:i] {
			if other.Masked().Overlaps(gateway.Masked()) {
				return fail(protocol.CodeInvalid, "%s and %s overlap", other, gateway)
			}
		}
	}
	return nil
}

// Create records a namespace, makes its network and starts its DNS service. A namespace already recorded with every
// gateway named is finished instead. The service's image is pulled first, without the lock; a new namespace whose
// service does not start is removed again.
func (e *Engine) Create(ctx context.Context, name string, spec protocol.NamespaceSpec) (protocol.Namespace, error) {
	if err := checkName(name); err != nil {
		return protocol.Namespace{}, err
	}
	if err := checkGateways(spec.Gateways); err != nil {
		return protocol.Namespace{}, err
	}
	if err := e.pullImage(ctx, DNSImage); err != nil {
		return protocol.Namespace{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	var ns namespaceRecord
	inserted := false
	err := e.store.inTx(ctx, func(tx storeTx) error {
		records, err := tx.namespaces(ctx)
		if err != nil {
			return err
		}
		if i := slices.IndexFunc(records, func(r namespaceRecord) bool { return r.Name == name }); i >= 0 {
			ns = records[i]
			if i := slices.IndexFunc(spec.Gateways, func(p netip.Prefix) bool { return !slices.Contains(ns.Gateways, p) }); i >= 0 {
				return fail(protocol.CodeConflict, "namespace %s exists without the gateway %s: it holds %s. Remove it first to create it with others",
					name, spec.Gateways[i], joinPrefixes(ns.Gateways))
			}
			return nil
		}
		held, err := tx.vswitches(ctx, "")
		if err != nil {
			return err
		}
		if err := checkOverlaps(records, held, spec.Gateways); err != nil {
			return err
		}
		network, err := e.freeNetwork(records)
		if err != nil {
			return err
		}
		ns = namespaceRecord{Name: name, Network: network, Gateways: spec.Gateways, State: protocol.NamespaceCreating}
		inserted = true
		return tx.insertNamespace(ctx, ns)
	})
	if err != nil {
		return protocol.Namespace{}, err
	}
	made, err := e.makeNetwork(ctx, ns)
	var notStarted *serviceNotStarted
	if !inserted || !errors.As(err, &notStarted) {
		return made, err
	}
	if _, found, readErr := e.store.namespace(ctx, name); readErr != nil || !found {
		return protocol.Namespace{}, errors.Join(err, readErr)
	}
	if undoErr := e.removeNamespace(ctx, name); undoErr != nil {
		return protocol.Namespace{}, errors.Join(err, undoErr)
	}
	return protocol.Namespace{}, reworded(err, func(message string) string {
		return fmt.Sprintf("%s. Namespace %s was not created, and nothing of it is left", message, name)
	})
}

// MakeNetwork makes a recorded namespace's network, its DNS service and its created vSwitches again, as after a
// restart of the workstation; it finishes a namespace still being created. A vSwitch the network daemon refuses leaves
// the others made.
func (e *Engine) MakeNetwork(ctx context.Context, name string) (protocol.Namespace, error) {
	if err := checkName(name); err != nil {
		return protocol.Namespace{}, err
	}
	if err := e.pullImage(ctx, DNSImage); err != nil {
		return protocol.Namespace{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	ns, err := e.recorded(ctx, name)
	if err != nil {
		return protocol.Namespace{}, err
	}
	made, err := e.makeNetwork(ctx, ns)
	if err != nil {
		return protocol.Namespace{}, err
	}
	return made, e.makeVSwitches(ctx, made.Name, made.Network)
}

// Get reads one namespace.
func (e *Engine) Get(ctx context.Context, name string) (protocol.Namespace, error) {
	ns, err := e.recorded(ctx, name)
	if err != nil {
		return protocol.Namespace{}, err
	}
	return e.view(ns)
}

// List reads every namespace, with whether its network is on the workstation now.
func (e *Engine) List(ctx context.Context) ([]protocol.Namespace, error) {
	records, err := e.store.namespaces(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]protocol.Namespace, 0, len(records))
	for _, r := range records {
		ns, err := e.view(r)
		if err != nil {
			return nil, err
		}
		out = append(out, ns)
	}
	return out, nil
}

// Remove removes a namespace's servers, its vSwitches, its network, its services, then its record. A namespace that is
// not recorded is already removed.
func (e *Engine) Remove(ctx context.Context, name string) error {
	if err := checkName(name); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.removeNamespace(ctx, name)
}

func (e *Engine) removeNamespace(ctx context.Context, name string) error {
	ns, found, err := e.store.namespace(ctx, name)
	if err != nil || !found {
		return err
	}
	held, err := e.store.servers(ctx, name)
	if err != nil {
		return err
	}
	if err := e.removeServers(ctx, held); err != nil {
		return err
	}
	switches, err := e.store.vswitches(ctx, name)
	if err != nil {
		return err
	}
	for _, v := range switches {
		if err := e.removeVSwitch(ctx, v); err != nil {
			return err
		}
	}
	bridge, err := e.kernel.Bridge(ns.Network)
	if err != nil {
		return err
	}
	if bridge != BridgeOther {
		if err := e.networks.RemoveNetwork(ctx, ns.Network); err != nil {
			return reworded(err, func(message string) string {
				return fmt.Sprintf("%s. Namespace %s is kept: remove it again once the network daemon answers", message, name)
			})
		}
	}
	if err := e.removeServices(ctx, name); err != nil {
		return err
	}
	return e.store.inTx(ctx, func(tx storeTx) error { return tx.removeNamespace(ctx, name) })
}

// makeNetwork asks the network daemon for a namespace's network, records it as created, and brings its DNS service in
// line with it, restarted when the network was not there before.
// A number another user's network holds is given up for the next free one. A namespace never created is forgotten when
// the daemon refused it and made nothing. A network made for a namespace removed meanwhile is removed.
func (e *Engine) makeNetwork(ctx context.Context, ns namespaceRecord) (protocol.Namespace, error) {
	for {
		before, err := e.kernel.Bridge(ns.Network)
		if err != nil {
			return protocol.Namespace{}, err
		}
		_, err = e.networks.CreateNetwork(ctx, ns.Network, protocol.NetworkSpec{Gateways: ns.Gateways})
		bridge, kernelErr := e.kernel.Bridge(ns.Network)
		if kernelErr != nil {
			return protocol.Namespace{}, errors.Join(err, kernelErr)
		}
		switch {
		case err == nil:
			ns.State = protocol.NamespaceCreated
			err := e.store.inTx(ctx, func(tx storeTx) error { return tx.updateNamespace(ctx, ns.Name, ns.Network, ns.State) })
			if errors.Is(err, errNamespaceGone) {
				return protocol.Namespace{}, errors.Join(
					fail(protocol.CodeConflict, "namespace %s was removed while its network was made; its network is removed too", ns.Name),
					e.networks.RemoveNetwork(ctx, ns.Network))
			}
			if err != nil {
				return protocol.Namespace{}, err
			}
			if err := e.serviceUp(ctx, ns, before != BridgeMine); err != nil {
				return protocol.Namespace{}, &serviceNotStarted{err}
			}
			if err := e.gitUpWhenRecorded(ctx, ns, before != BridgeMine); err != nil {
				return protocol.Namespace{}, err
			}
			return e.view(ns)
		case bridge == BridgeOther:
			err := e.store.inTx(ctx, func(tx storeTx) error {
				records, err := tx.namespaces(ctx)
				if err != nil {
					return err
				}
				if ns.Network, err = e.freeNetwork(records); err != nil {
					return err
				}
				return tx.updateNamespace(ctx, ns.Name, ns.Network, ns.State)
			})
			if err != nil {
				return protocol.Namespace{}, err
			}
		case ns.State == protocol.NamespaceCreating && bridge == BridgeMissing && madeNothing(err):
			if forgetErr := e.store.inTx(ctx, func(tx storeTx) error { return tx.removeNamespace(ctx, ns.Name) }); forgetErr != nil {
				return protocol.Namespace{}, errors.Join(err, forgetErr)
			}
			return protocol.Namespace{}, err
		default:
			return protocol.Namespace{}, err
		}
	}
}

// serviceNotStarted: a namespace's network was made, and its DNS service was not brought up.
type serviceNotStarted struct{ err error }

func (s *serviceNotStarted) Error() string { return s.err.Error() }
func (s *serviceNotStarted) Unwrap() error { return s.err }

// freeNetwork picks the lowest network number that no namespace holds and that the kernel has no interface for.
func (e *Engine) freeNetwork(records []namespaceRecord) (int, error) {
	for network := 0; network <= protocol.MaxNetworkID; network++ {
		if slices.ContainsFunc(records, func(r namespaceRecord) bool { return r.Network == network }) {
			continue
		}
		bridge, err := e.kernel.Bridge(network)
		if err != nil {
			return 0, err
		}
		if bridge == BridgeMissing {
			return network, nil
		}
	}
	return 0, fail(protocol.CodeConflict, "every network number, 0 to %d, is taken on this workstation", protocol.MaxNetworkID)
}

func (e *Engine) recorded(ctx context.Context, name string) (namespaceRecord, error) {
	if err := checkName(name); err != nil {
		return namespaceRecord{}, err
	}
	ns, found, err := e.store.namespace(ctx, name)
	if err != nil {
		return namespaceRecord{}, err
	}
	if !found {
		return namespaceRecord{}, fail(protocol.CodeNotFound, "there is no namespace %s", name)
	}
	return ns, nil
}

// readyNamespace reads a namespace whose creation ended; next is what the person does once it has.
func (e *Engine) readyNamespace(ctx context.Context, name, next string) (namespaceRecord, error) {
	ns, err := e.recorded(ctx, name)
	if err != nil {
		return namespaceRecord{}, err
	}
	if ns.State != protocol.NamespaceCreated {
		return namespaceRecord{}, fail(protocol.CodeConflict, "namespace %s is still being created: run autark8s-dev namespace up %s, then %s",
			ns.Name, ns.Name, next)
	}
	return ns, nil
}

// ensureNetwork makes a namespace's network when it is missing, and answers its number, moved if another user took it.
func (e *Engine) ensureNetwork(ctx context.Context, name string) (int, error) {
	ns, found, err := e.store.namespace(ctx, name)
	if err != nil {
		return 0, err
	}
	if !found {
		return 0, errNamespaceGone
	}
	bridge, err := e.kernel.Bridge(ns.Network)
	if err != nil || bridge == BridgeMine {
		return ns.Network, err
	}
	made, err := e.makeNetwork(ctx, ns)
	return made.Network, err
}

// liveNetwork reads a namespace's network number, and whether this user's network is on the workstation at it now.
func (e *Engine) liveNetwork(ctx context.Context, name string) (int, bool, error) {
	ns, found, err := e.store.namespace(ctx, name)
	if err != nil {
		return 0, false, err
	}
	if !found {
		return 0, false, errNamespaceGone
	}
	bridge, err := e.kernel.Bridge(ns.Network)
	return ns.Network, bridge == BridgeMine, err
}

func (e *Engine) view(r namespaceRecord) (protocol.Namespace, error) {
	bridge, err := e.kernel.Bridge(r.Network)
	if err != nil {
		return protocol.Namespace{}, err
	}
	return protocol.Namespace{
		Name:          r.Name,
		Network:       r.Network,
		Gateways:      r.Gateways,
		State:         r.State,
		NetworkExists: bridge == BridgeMine,
	}, nil
}

// checkOverlaps refuses gateways whose range overlaps one a namespace or a vSwitch holds: the workstation routes them
// all.
func checkOverlaps(records []namespaceRecord, switches []vswitchRecord, gateways []netip.Prefix) error {
	overlap := func(held []netip.Prefix) (netip.Prefix, netip.Prefix, bool) {
		for _, h := range held {
			for _, gateway := range gateways {
				if h.Masked().Overlaps(gateway.Masked()) {
					return gateway.Masked(), h.Masked(), true
				}
			}
		}
		return netip.Prefix{}, netip.Prefix{}, false
	}
	for _, r := range records {
		if asked, held, ok := overlap(r.Gateways); ok {
			return fail(protocol.CodeConflict, "%s overlaps %s, which namespace %s holds", asked, held, r.Name)
		}
	}
	for _, v := range switches {
		if asked, held, ok := overlap(v.Spec.Gateways); ok {
			return fail(protocol.CodeConflict, "%s overlaps %s, which vSwitch %s of namespace %s holds", asked, held, v.ID, v.Spec.Namespace)
		}
	}
	return nil
}

func joinPrefixes(prefixes []netip.Prefix) string {
	texts := make([]string, len(prefixes))
	for i, p := range prefixes {
		texts[i] = p.String()
	}
	return strings.Join(texts, ", ")
}

func fail(code protocol.ErrorCode, format string, args ...any) *protocol.Error {
	return &protocol.Error{Code: code, Message: fmt.Sprintf(format, args...), Source: protocol.SourceEngine}
}
