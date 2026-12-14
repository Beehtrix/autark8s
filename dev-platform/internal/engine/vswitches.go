// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package engine

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"

	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

var vswitchID = regexp.MustCompile(`^vsw-[0-9a-f]{4}$`)

// checkVSwitchSpec holds a vSwitch's request to what the network daemon takes, without reading the record.
func checkVSwitchSpec(spec protocol.ProviderVSwitchSpec) error {
	if err := checkName(spec.Namespace); err != nil {
		return err
	}
	if spec.Name != "" && (len(spec.Name) > protocol.MaxVSwitchName || !serverName.MatchString(spec.Name)) {
		return fail(protocol.CodeInvalid, "%q is not a vSwitch's name: 1 to %d lower-case letters, digits and hyphens, not starting or ending with a hyphen",
			spec.Name, protocol.MaxVSwitchName)
	}
	if spec.VLAN < protocol.MinVLAN || spec.VLAN > protocol.MaxVLAN {
		return fail(protocol.CodeRefused, "a vSwitch's VLAN ID is %d to %d", protocol.MinVLAN, protocol.MaxVLAN)
	}
	return checkGateways(spec.Gateways)
}

// CreateVSwitch records a vSwitch and has the network daemon make it. The same request again, for the VLAN ID its
// namespace holds, answers that vSwitch and finishes a creation that was cut off.
func (e *Engine) CreateVSwitch(ctx context.Context, spec protocol.ProviderVSwitchSpec) (protocol.ProviderVSwitch, error) {
	spec.Gateways = slices.Clone(spec.Gateways)
	if err := checkVSwitchSpec(spec); err != nil {
		return protocol.ProviderVSwitch{}, err
	}
	if err := e.pullImage(ctx, DNSImage); err != nil {
		return protocol.ProviderVSwitch{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, err := e.readyNamespace(ctx, spec.Namespace, "create the vSwitch"); err != nil {
		return protocol.ProviderVSwitch{}, err
	}
	var r vswitchRecord
	err := e.store.inTx(ctx, func(tx storeTx) error {
		every, err := tx.vswitches(ctx, "")
		if err != nil {
			return err
		}
		held := slices.DeleteFunc(slices.Clone(every), func(v vswitchRecord) bool { return v.Spec.Namespace != spec.Namespace })
		if i := slices.IndexFunc(held, func(v vswitchRecord) bool { return v.Spec.VLAN == spec.VLAN }); i >= 0 {
			if !sameVSwitch(spec, held[i].Spec) {
				return fail(protocol.CodeConflict, "namespace %s holds vSwitch %s on VLAN %d, made with another request: remove it first to make it again",
					spec.Namespace, held[i].ID, spec.VLAN)
			}
			r = held[i]
			return nil
		}
		if i := slices.IndexFunc(held, func(v vswitchRecord) bool { return spec.Name != "" && v.Spec.Name == spec.Name }); i >= 0 {
			return fail(protocol.CodeConflict, "namespace %s holds a vSwitch %s (%s) on VLAN %d", spec.Namespace, spec.Name, held[i].ID, held[i].Spec.VLAN)
		}
		records, err := tx.namespaces(ctx)
		if err != nil {
			return err
		}
		if err := checkOverlaps(records, every, spec.Gateways); err != nil {
			return err
		}
		r = vswitchRecord{Spec: spec, State: protocol.VSwitchCreating}
		for r.ID == "" || slices.ContainsFunc(every, func(v vswitchRecord) bool { return v.ID == r.ID }) {
			r.ID = "vsw-" + randomHex(2)
		}
		return tx.insertVSwitch(ctx, r)
	})
	if err != nil {
		return protocol.ProviderVSwitch{}, err
	}
	if r.State == protocol.VSwitchRemoving {
		return protocol.ProviderVSwitch{}, fail(protocol.CodeConflict, "vSwitch %s is being removed: remove it again to finish", r.ID)
	}
	if err := e.makeVSwitch(ctx, &r); err != nil {
		return protocol.ProviderVSwitch{}, err
	}
	if err := e.refreshDNS(ctx, spec.Namespace); err != nil {
		return protocol.ProviderVSwitch{}, dnsNotRefreshed(err, fmt.Sprintf("vSwitch %s was made", r.ID), "create it again", spec.Namespace)
	}
	return e.vswitchView(ctx, r)
}

// sameVSwitch says whether a request asks for what a vSwitch was made with, its gateways in any order.
func sameVSwitch(asked, made protocol.ProviderVSwitchSpec) bool {
	return asked.Namespace == made.Namespace && asked.Name == made.Name && asked.VLAN == made.VLAN &&
		len(asked.Gateways) == len(made.Gateways) &&
		!slices.ContainsFunc(asked.Gateways, func(p netip.Prefix) bool { return !slices.Contains(made.Gateways, p) })
}

// makeVSwitch has the network daemon make a vSwitch, making its namespace's network first when it is missing, and
// records it as created. A vSwitch never created is forgotten when the daemon refused it and its interface does not
// exist.
func (e *Engine) makeVSwitch(ctx context.Context, r *vswitchRecord) error {
	network, err := e.ensureNetwork(ctx, r.Spec.Namespace)
	if err != nil {
		return err
	}
	_, err = e.networks.CreateVSwitch(ctx, network, r.Spec.VLAN, protocol.VSwitchSpec{Gateways: r.Spec.Gateways})
	if err != nil {
		exists, linkErr := e.kernel.Link(protocol.VLANName(network, r.Spec.VLAN))
		if linkErr != nil {
			return errors.Join(err, linkErr)
		}
		if r.State == protocol.VSwitchCreating && !exists && madeNothing(err) {
			if forgetErr := e.store.inTx(ctx, func(tx storeTx) error { return tx.removeVSwitch(ctx, r.ID) }); forgetErr != nil {
				return errors.Join(err, forgetErr)
			}
		}
		return err
	}
	if r.State == protocol.VSwitchCreating {
		r.State = protocol.VSwitchCreated
		return e.store.inTx(ctx, func(tx storeTx) error { return tx.setVSwitchState(ctx, r.ID, r.State) })
	}
	return nil
}

// makeVSwitches has the network daemon make each of a namespace's created vSwitches again, as after its network was
// made again. It tries every one, and names each it did not make.
func (e *Engine) makeVSwitches(ctx context.Context, namespace string, network int) error {
	held, err := e.store.vswitches(ctx, namespace)
	if err != nil {
		return err
	}
	var first *protocol.Error
	var messages []string
	for _, v := range held {
		if v.State != protocol.VSwitchCreated {
			continue
		}
		err := e.makeAgain(ctx, network, v, fmt.Sprintf(
			"Remove it with autark8s-dev vswitch rm %s, or run autark8s-dev namespace up %s again once the network daemon makes it", v.ID, namespace))
		var failure *protocol.Error
		if err == nil {
			continue
		}
		if !errors.As(err, &failure) {
			return err
		}
		if first == nil {
			first = failure
		}
		messages = append(messages, failure.Message)
	}
	if first != nil {
		return &protocol.Error{Code: first.Code, Source: first.Source, Message: strings.Join(messages, "; ")}
	}
	return nil
}

// makeAgain has the network daemon make a created vSwitch on a network, which it does again safely when the vSwitch
// is there. A failure names the vSwitch and says what to do.
func (e *Engine) makeAgain(ctx context.Context, network int, v vswitchRecord, todo string) error {
	_, err := e.networks.CreateVSwitch(ctx, network, v.Spec.VLAN, protocol.VSwitchSpec{Gateways: v.Spec.Gateways})
	return aboutVSwitch(err, v, "was not made again", todo)
}

// aboutVSwitch names the vSwitch in the network daemon's failure, and says what to do.
func aboutVSwitch(err error, v vswitchRecord, what, todo string) error {
	label := v.ID
	if v.Spec.Name != "" {
		label += " (" + v.Spec.Name + ")"
	}
	return reworded(err, func(message string) string {
		return fmt.Sprintf("vSwitch %s on VLAN %d of namespace %s %s: %s. %s", label, v.Spec.VLAN, v.Spec.Namespace, what, message, todo)
	})
}

// RemoveVSwitch detaches a vSwitch's servers and removes it, then its record. A vSwitch not recorded is already removed.
func (e *Engine) RemoveVSwitch(ctx context.Context, id string) error {
	if err := checkVSwitchID(id); err != nil {
		return err
	}
	if err := e.pullImage(ctx, DNSImage); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	v, found, err := e.store.vswitch(ctx, id)
	if err != nil || !found {
		return err
	}
	if err := e.removeVSwitch(ctx, v); err != nil {
		return err
	}
	if err := e.refreshDNS(ctx, v.Spec.Namespace); err != nil {
		return dnsNotRefreshed(err, fmt.Sprintf("vSwitch %s was removed", id), "run autark8s-dev namespace up "+v.Spec.Namespace, v.Spec.Namespace)
	}
	return nil
}

// removeVSwitch marks a vSwitch as being removed, has the network daemon remove it with every server's attachment to
// it, then removes its record with its attachments.
func (e *Engine) removeVSwitch(ctx context.Context, v vswitchRecord) error {
	if err := e.store.inTx(ctx, func(tx storeTx) error { return tx.setVSwitchState(ctx, v.ID, protocol.VSwitchRemoving) }); err != nil {
		return err
	}
	network, present, err := e.liveNetwork(ctx, v.Spec.Namespace)
	if err != nil {
		return err
	}
	if present {
		if err := e.networks.RemoveVSwitch(ctx, network, v.Spec.VLAN); err != nil {
			return reworded(err, func(message string) string {
				return fmt.Sprintf("%s. vSwitch %s is kept: remove it again once the network daemon answers", message, v.ID)
			})
		}
	}
	return e.store.inTx(ctx, func(tx storeTx) error { return tx.removeVSwitch(ctx, v.ID) })
}

// Attach attaches a server to a vSwitch of its namespace: the record first, then the server's uplink when it exists.
// An uplink made later, as by a start, is attached as it is made.
func (e *Engine) Attach(ctx context.Context, vswitchID, serverID string) (protocol.ProviderVSwitch, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	v, s, err := e.pair(ctx, vswitchID, serverID)
	if err != nil {
		return protocol.ProviderVSwitch{}, err
	}
	switch {
	case v.State == protocol.VSwitchCreating:
		return protocol.ProviderVSwitch{}, fail(protocol.CodeConflict, "vSwitch %s is still being created: run its create again to finish it", v.ID)
	case v.State == protocol.VSwitchRemoving:
		return protocol.ProviderVSwitch{}, fail(protocol.CodeConflict, "vSwitch %s is being removed: remove it again to finish", v.ID)
	case s.State == protocol.ServerRemoving:
		return protocol.ProviderVSwitch{}, fail(protocol.CodeConflict, "server %s is being removed: remove it again to finish", s.ID)
	}
	var added bool
	if err := e.store.inTx(ctx, func(tx storeTx) (err error) { added, err = tx.attach(ctx, v.ID, s.ID); return err }); err != nil {
		return protocol.ProviderVSwitch{}, err
	}
	network, exists, err := e.uplinkOf(ctx, s)
	if err != nil {
		return protocol.ProviderVSwitch{}, err
	}
	if exists {
		err := e.makeAgain(ctx, network, v, fmt.Sprintf("Remove it with autark8s-dev vswitch rm %s, or attach the server again once the network daemon makes it", v.ID))
		if err == nil {
			err = e.networks.Attach(ctx, network, v.Spec.VLAN, s.Host)
		}
		if err != nil {
			if added && madeNothing(err) {
				if forgetErr := e.store.inTx(ctx, func(tx storeTx) error { return tx.detach(ctx, v.ID, s.ID) }); forgetErr != nil {
					return protocol.ProviderVSwitch{}, errors.Join(err, forgetErr)
				}
			}
			return protocol.ProviderVSwitch{}, err
		}
	}
	return e.recordedVSwitchView(ctx, v.ID)
}

// Detach detaches a server from a vSwitch: its uplink first, when it exists, then the record.
func (e *Engine) Detach(ctx context.Context, vswitchID, serverID string) (protocol.ProviderVSwitch, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	v, s, err := e.pair(ctx, vswitchID, serverID)
	if err != nil {
		return protocol.ProviderVSwitch{}, err
	}
	network, exists, err := e.uplinkOf(ctx, s)
	if err != nil {
		return protocol.ProviderVSwitch{}, err
	}
	if exists {
		if err := e.networks.Detach(ctx, network, v.Spec.VLAN, s.Host); err != nil {
			return protocol.ProviderVSwitch{}, err
		}
	}
	if err := e.store.inTx(ctx, func(tx storeTx) error { return tx.detach(ctx, v.ID, s.ID) }); err != nil {
		return protocol.ProviderVSwitch{}, err
	}
	return e.recordedVSwitchView(ctx, v.ID)
}

// pair reads a vSwitch and a server, and holds them to one namespace.
func (e *Engine) pair(ctx context.Context, vswitchID, serverID string) (vswitchRecord, serverRecord, error) {
	v, err := e.recordedVSwitch(ctx, vswitchID)
	if err != nil {
		return vswitchRecord{}, serverRecord{}, err
	}
	s, err := e.recordedServer(ctx, serverID)
	if err != nil {
		return vswitchRecord{}, serverRecord{}, err
	}
	if v.Spec.Namespace != s.Spec.Namespace {
		return vswitchRecord{}, serverRecord{}, fail(protocol.CodeRefused,
			"server %s is in namespace %s and vSwitch %s in namespace %s: a server is attached only to a vSwitch of its own namespace",
			s.ID, s.Spec.Namespace, v.ID, v.Spec.Namespace)
	}
	return v, s, nil
}

// uplinkOf reads the network a server's uplink is on, and whether the uplink exists on the workstation now.
func (e *Engine) uplinkOf(ctx context.Context, s serverRecord) (int, bool, error) {
	network, present, err := e.liveNetwork(ctx, s.Spec.Namespace)
	if err != nil || !present {
		return network, false, err
	}
	exists, err := e.kernel.Link(protocol.TapName(network, s.Host))
	return network, exists, err
}

// reattach puts a server's uplink on each created vSwitch the record attaches it to, as when the uplink is made again,
// making the vSwitch again first. A failure names the vSwitch and how to start the server without it.
func (e *Engine) reattach(ctx context.Context, network int, s serverRecord) error {
	ids, err := e.store.attachedTo(ctx, s.ID)
	if err != nil {
		return err
	}
	for _, id := range ids {
		v, found, err := e.store.vswitch(ctx, id)
		if err != nil {
			return err
		}
		if !found || v.State != protocol.VSwitchCreated {
			continue
		}
		todo := fmt.Sprintf("Detach the server with autark8s-dev vswitch detach %s %s to start it without the vSwitch, or remove the vSwitch with autark8s-dev vswitch rm %s",
			v.ID, s.ID, v.ID)
		if err := e.makeAgain(ctx, network, v, todo); err != nil {
			return err
		}
		if err := e.networks.Attach(ctx, network, v.Spec.VLAN, s.Host); err != nil {
			return aboutVSwitch(err, v, "did not take server "+s.ID, todo)
		}
	}
	return nil
}

// VSwitches lists every vSwitch, or one namespace's.
func (e *Engine) VSwitches(ctx context.Context, namespace string) ([]protocol.ProviderVSwitch, error) {
	if namespace != "" {
		if _, err := e.recorded(ctx, namespace); err != nil {
			return nil, err
		}
	}
	records, err := e.store.vswitches(ctx, namespace)
	if err != nil {
		return nil, err
	}
	out := make([]protocol.ProviderVSwitch, 0, len(records))
	for _, r := range records {
		v, err := e.vswitchView(ctx, r)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// VSwitch reads one vSwitch, with the servers attached to it.
func (e *Engine) VSwitch(ctx context.Context, id string) (protocol.ProviderVSwitch, error) {
	return e.recordedVSwitchView(ctx, id)
}

func checkVSwitchID(id string) error {
	if !vswitchID.MatchString(id) {
		return fail(protocol.CodeInvalid, "%q is not a vSwitch's ID, such as vsw-91c2", id)
	}
	return nil
}

func (e *Engine) recordedVSwitch(ctx context.Context, id string) (vswitchRecord, error) {
	if err := checkVSwitchID(id); err != nil {
		return vswitchRecord{}, err
	}
	r, found, err := e.store.vswitch(ctx, id)
	if err != nil {
		return vswitchRecord{}, err
	}
	if !found {
		return vswitchRecord{}, fail(protocol.CodeNotFound, "there is no vSwitch %s", id)
	}
	return r, nil
}

func (e *Engine) recordedVSwitchView(ctx context.Context, id string) (protocol.ProviderVSwitch, error) {
	r, err := e.recordedVSwitch(ctx, id)
	if err != nil {
		return protocol.ProviderVSwitch{}, err
	}
	return e.vswitchView(ctx, r)
}

func (e *Engine) vswitchView(ctx context.Context, r vswitchRecord) (protocol.ProviderVSwitch, error) {
	v := protocol.ProviderVSwitch{ID: r.ID, ProviderVSwitchSpec: r.Spec, State: r.State, Servers: r.Servers}
	if v.Servers == nil {
		v.Servers = []string{}
	}
	ns, found, err := e.store.namespace(ctx, r.Spec.Namespace)
	if err != nil {
		return protocol.ProviderVSwitch{}, err
	}
	if !found {
		return v, nil
	}
	exists, err := e.kernel.Link(protocol.VLANName(ns.Network, r.Spec.VLAN))
	if err != nil {
		return protocol.ProviderVSwitch{}, err
	}
	if exists {
		v.Interface = protocol.VLANName(ns.Network, r.Spec.VLAN)
	}
	return v, nil
}
