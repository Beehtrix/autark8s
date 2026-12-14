// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package engine

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/a-h-i/autark8s/dev-platform/internal/rootca"
	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

const (
	me    = uint32(1000)
	other = uint32(1001)
)

type fakeNetwork struct {
	owner    uint32
	gateways []netip.Prefix
	// leftover: a bridge the daemon began and never marked.
	leftover bool
}

// fakeNetd is the network daemon's two requests the engine sends, and the kernel's view of what it made.
type fakeNetd struct {
	mu       sync.Mutex
	networks map[int]fakeNetwork
	// takenFirst: a network another user makes just before the engine's request for it arrives.
	takenFirst map[int]bool
	// stall: a create request waits until its caller gives up.
	stall bool
	// refusal: the answer to every create request, made before anything is made.
	refusal *protocol.Error
	// failAfterMaking: a create request makes the network, then fails.
	failAfterMaking bool
	// leaveLeftover: a create request begins the bridge, then fails.
	leaveLeftover bool
	// whileCreating runs as a create request is answered, outside the daemon's lock.
	whileCreating func()
	// removeFailure: the answer to every remove request.
	removeFailure *protocol.Error
	creates       int
	// uplinks are the taps made on each network, by host.
	uplinks map[int]map[int]bool
	// uplinkStall: a create request for an uplink waits until its caller gives up.
	uplinkStall bool
	// uplinkRefusal: the answer to the next create request for an uplink.
	uplinkRefusal *protocol.Error
	// uplinkRemoveFailure: the answer to the next remove request for an uplink.
	uplinkRemoveFailure *protocol.Error
	// held says whether a VM holds a tap open.
	held func(tap string) bool
	// vswitches are the vSwitches made on each network: their gateways, by VLAN ID.
	vswitches map[int]map[int][]netip.Prefix
	// attached are the hosts whose uplinks carry each vSwitch's VLAN, on each network.
	attached map[int]map[int]map[int]bool
	// stalls: the requests, as "PUT vswitch" or "DELETE attachment", that wait until their caller gives up.
	stalls map[string]bool
	// vswitchRefusal: the answer to every create request for a vSwitch, made before anything is made.
	vswitchRefusal *protocol.Error
	// refusedVLAN: when set, vswitchRefusal answers only the create requests for this VLAN ID.
	refusedVLAN int
	// vswitchRemoveFailure: the answer to the next remove request for a vSwitch.
	vswitchRemoveFailure *protocol.Error
	// attachFailure: the answer to the next attach request.
	attachFailure *protocol.Error
	// detachFailure: the answer to the next detach request.
	detachFailure *protocol.Error
	// vswitchCreates counts the create requests for a vSwitch.
	vswitchCreates int
	// domains are the domains routed on each network, each to its resolver.
	domains map[int]map[string]netip.AddrPort
	// redirects are where each network's DNS is redirected to.
	redirects map[int]netip.AddrPort
	// domainRefusal: the answer to every request to route a domain.
	domainRefusal *protocol.Error
	// trusted is the user's root in the system trust store, in DER.
	trusted []byte
	// trustFailure and untrustFailure: the answer to the next request to make and to untrust a root.
	trustFailure, untrustFailure *protocol.Error
	// lostAnswer: the next request to make a root makes it and puts it in the store, and its answer is lost.
	lostAnswer bool
	// otherKey: the next root's intermediate is for another key than the one asked for.
	otherKey bool
	// makeRequests counts the requests to make a root.
	makeRequests int
}

// trustHTTP answers the requests to make, read and untrust the user's root, with the rule.
func (f *fakeNetd) trustHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	refuse := func(e *protocol.Error) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(e.Status())
		_ = json.NewEncoder(w).Encode(protocol.ErrorBody{Error: e})
	}
	answer := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	uid := uint32(os.Getuid())
	switch r.Method {
	case http.MethodDelete:
		if failure := f.untrustFailure; failure != nil {
			f.untrustFailure = nil
			refuse(failure)
			return
		}
		f.trusted = nil
		w.WriteHeader(http.StatusNoContent)
		return
	case http.MethodGet:
		if f.trusted == nil {
			refuse(&protocol.Error{Code: protocol.CodeNotFound, Message: "no root"})
			return
		}
		answer(protocol.TrustedRoot{UID: uid, SHA256: fingerprint(f.trusted)})
		return
	}
	f.makeRequests++
	var spec protocol.TrustedRootSpec
	if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if failure := f.trustFailure; failure != nil {
		f.trustFailure = nil
		refuse(failure)
		return
	}
	key, err := rootca.PublicKey(spec.PublicKey)
	if err != nil {
		refuse(&protocol.Error{Code: protocol.CodeRefused, Message: err.Error()})
		return
	}
	if f.otherKey {
		f.otherKey = false
		other, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		key = &other.PublicKey
	}
	root, intermediate, err := rootca.Issue(uid, key, time.Now())
	if err != nil {
		refuse(&protocol.Error{Code: protocol.CodeInternal, Message: err.Error()})
		return
	}
	f.trusted = root
	if f.lostAnswer {
		f.lostAnswer = false
		refuse(&protocol.Error{Code: protocol.CodeInternal, Message: "the answer was lost"})
		return
	}
	answer(protocol.TrustedRoot{UID: uid, SHA256: fingerprint(root), Root: root, Intermediate: intermediate})
}

// dnsHTTP answers the requests to route a domain and redirect DNS, on a network of the caller.
func (f *fakeNetd) dnsHTTP(w http.ResponseWriter, r *http.Request) {
	network, err := strconv.Atoi(r.PathValue("network"))
	if err != nil {
		http.Error(w, "bad network", http.StatusBadRequest)
		return
	}
	answer := func(status int, value any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(value)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	n, ok := f.networks[network]
	if !ok || n.owner != me {
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		e := &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("network %d does not exist", network)}
		answer(e.Status(), protocol.ErrorBody{Error: e})
		return
	}
	domain := r.PathValue("domain")
	switch {
	case r.Method == http.MethodPut && domain != "":
		if f.domainRefusal != nil {
			answer(f.domainRefusal.Status(), protocol.ErrorBody{Error: f.domainRefusal})
			return
		}
		var spec protocol.DomainRouteSpec
		if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if f.domains[network] == nil {
			f.domains[network] = map[string]netip.AddrPort{}
		}
		f.domains[network][domain] = spec.Resolver
		answer(http.StatusOK, protocol.DomainRoute{Network: network, Resolver: spec.Resolver})
	case r.Method == http.MethodDelete && domain != "":
		delete(f.domains[network], domain)
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodPut:
		var spec protocol.DNSRedirectSpec
		if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f.redirects[network] = spec.To
		answer(http.StatusOK, protocol.DNSRedirect{Network: network, To: spec.To})
	default:
		delete(f.redirects, network)
		w.WriteHeader(http.StatusNoContent)
	}
}

// routed reads the domains a network routes, with their resolver, and where its DNS is redirected.
func (f *fakeNetd) routed(network int) (map[string]netip.AddrPort, netip.AddrPort) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return maps.Clone(f.domains[network]), f.redirects[network]
}

func (f *fakeNetd) Link(name string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for network, n := range f.networks {
		if !n.leftover && name == fmt.Sprintf("a8s%d", network) {
			return true, nil
		}
		for host := range f.uplinks[network] {
			if name == fmt.Sprintf("a8s%d-h%d", network, host) {
				return true, nil
			}
		}
		for vlan := range f.vswitches[network] {
			if name == fmt.Sprintf("a8s%d.%d", network, vlan) {
				return true, nil
			}
		}
	}
	return false, nil
}

// stallOn sets whether a kind of request waits until its caller gives up.
func (f *fakeNetd) stallOn(request string, on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stalls[request] = on
}

// vswitch reads the gateways of a vSwitch the network daemon holds.
func (f *fakeNetd) vswitch(network, vlan int) ([]netip.Prefix, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	gateways, ok := f.vswitches[network][vlan]
	return gateways, ok
}

// setVSwitch puts a vSwitch on a network, as a daemon that made it after its caller gave up.
func (f *fakeNetd) setVSwitch(network, vlan int, gateways []netip.Prefix) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.vswitches[network] == nil {
		f.vswitches[network] = map[int][]netip.Prefix{}
	}
	f.vswitches[network][vlan] = gateways
}

// vswitchCount is how many vSwitches the network daemon holds on every network.
func (f *fakeNetd) vswitchCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, vlans := range f.vswitches {
		n += len(vlans)
	}
	return n
}

// carries says whether a host's uplink carries a vSwitch's VLAN.
func (f *fakeNetd) carries(network, vlan, host int) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.attached[network][vlan][host]
}

// vswitchHTTP answers the requests for a vSwitch and for a host's attachment to it.
func (f *fakeNetd) vswitchHTTP(w http.ResponseWriter, r *http.Request) {
	network, err1 := strconv.Atoi(r.PathValue("network"))
	vlan, err2 := strconv.Atoi(r.PathValue("vlan"))
	if err1 != nil || err2 != nil {
		http.Error(w, "bad path", http.StatusBadRequest)
		return
	}
	refuse := func(e *protocol.Error) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(e.Status())
		_ = json.NewEncoder(w).Encode(protocol.ErrorBody{Error: e})
	}
	kind := "vswitch"
	if r.PathValue("host") != "" {
		kind = "attachment"
	}
	f.mu.Lock()
	if f.stalls[r.Method+" "+kind] {
		f.mu.Unlock()
		<-r.Context().Done()
		return
	}
	defer f.mu.Unlock()
	// detach: a detach of an attachment whose network, vSwitch or uplink is gone is done, as netd answers it.
	detach := kind == "attachment" && r.Method == http.MethodDelete
	n, ok := f.networks[network]
	switch {
	case !ok && detach:
		w.WriteHeader(http.StatusNoContent)
		return
	case !ok:
		refuse(&protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("network %d does not exist", network)})
		return
	case n.owner != me:
		refuse(&protocol.Error{Code: protocol.CodeRefused, Message: fmt.Sprintf("network %d belongs to another user", network)})
		return
	}
	if f.vswitches[network] == nil {
		f.vswitches[network] = map[int][]netip.Prefix{}
		f.attached[network] = map[int]map[int]bool{}
	}
	if kind == "vswitch" {
		if r.Method == http.MethodDelete {
			if e := f.vswitchRemoveFailure; e != nil {
				f.vswitchRemoveFailure = nil
				refuse(e)
				return
			}
			delete(f.vswitches[network], vlan)
			delete(f.attached[network], vlan)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		f.vswitchCreates++
		if f.vswitchRefusal != nil && (f.refusedVLAN == 0 || f.refusedVLAN == vlan) {
			refuse(f.vswitchRefusal)
			return
		}
		var spec protocol.VSwitchSpec
		if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f.vswitches[network][vlan] = spec.Gateways
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(protocol.VSwitch{Network: network, VLAN: vlan, Name: fmt.Sprintf("a8s%d.%d", network, vlan), Gateways: spec.Gateways})
		return
	}
	host, err := strconv.Atoi(r.PathValue("host"))
	if err != nil {
		http.Error(w, "bad host", http.StatusBadRequest)
		return
	}
	if detach {
		if e := f.detachFailure; e != nil {
			f.detachFailure = nil
			refuse(e)
			return
		}
		delete(f.attached[network][vlan], host)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if _, ok := f.vswitches[network][vlan]; !ok {
		refuse(&protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("network %d has no vSwitch %d", network, vlan)})
		return
	}
	if !f.uplinks[network][host] {
		refuse(&protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("network %d has no uplink for host %d", network, host)})
		return
	}
	if e := f.attachFailure; e != nil {
		f.attachFailure = nil
		refuse(e)
		return
	}
	if f.attached[network][vlan] == nil {
		f.attached[network][vlan] = map[int]bool{}
	}
	f.attached[network][vlan][host] = true
	w.WriteHeader(http.StatusNoContent)
}

func (f *fakeNetd) Bridge(network int) (Bridge, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n, ok := f.networks[network]
	switch {
	case !ok:
		return BridgeMissing, nil
	case n.leftover:
		return BridgeLeftover, nil
	case n.owner == me:
		return BridgeMine, nil
	default:
		return BridgeOther, nil
	}
}

// reboot: every network is gone, as after a restart of the workstation.
func (f *fakeNetd) reboot() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.networks = map[int]fakeNetwork{}
	f.uplinks = map[int]map[int]bool{}
	f.vswitches = map[int]map[int][]netip.Prefix{}
	f.attached = map[int]map[int]map[int]bool{}
	f.domains = map[int]map[string]netip.AddrPort{}
	f.redirects = map[int]netip.AddrPort{}
}

// uplinkCount is how many uplinks the network daemon holds on every network.
func (f *fakeNetd) uplinkCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, hosts := range f.uplinks {
		n += len(hosts)
	}
	return n
}

// uplinkHTTP answers the requests for a host's uplink.
func (f *fakeNetd) uplinkHTTP(w http.ResponseWriter, r *http.Request) {
	network, err1 := strconv.Atoi(r.PathValue("network"))
	host, err2 := strconv.Atoi(r.PathValue("host"))
	if err1 != nil || err2 != nil {
		http.Error(w, "bad path", http.StatusBadRequest)
		return
	}
	refuse := func(e *protocol.Error) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(e.Status())
		_ = json.NewEncoder(w).Encode(protocol.ErrorBody{Error: e})
	}
	tap := fmt.Sprintf("a8s%d-h%d", network, host)
	f.mu.Lock()
	if r.Method == http.MethodPut && f.uplinkStall {
		f.mu.Unlock()
		<-r.Context().Done()
		return
	}
	defer f.mu.Unlock()
	n, ok := f.networks[network]
	switch {
	case !ok:
		refuse(&protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("network %d does not exist", network)})
		return
	case n.owner != me:
		refuse(&protocol.Error{Code: protocol.CodeRefused, Message: fmt.Sprintf("network %d belongs to another user", network)})
		return
	}
	if r.Method == http.MethodDelete {
		if e := f.uplinkRemoveFailure; e != nil {
			f.uplinkRemoveFailure = nil
			refuse(e)
			return
		}
		if f.held != nil && f.held(tap) {
			refuse(&protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf("the uplink %s is held open, by a running VM: stop it first", tap)})
			return
		}
		delete(f.uplinks[network], host)
		for _, hosts := range f.attached[network] {
			delete(hosts, host)
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if e := f.uplinkRefusal; e != nil {
		f.uplinkRefusal = nil
		refuse(e)
		return
	}
	if f.uplinks[network] == nil {
		f.uplinks[network] = map[int]bool{}
	}
	f.uplinks[network][host] = true
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(protocol.Uplink{Network: network, Host: host, Name: tap, UID: me})
}

func (f *fakeNetd) set(network int, n fakeNetwork) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.networks[network] = n
}

func (f *fakeNetd) network(network int) (fakeNetwork, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n, ok := f.networks[network]
	return n, ok
}

func (f *fakeNetd) mine() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []int
	for id, n := range f.networks {
		if n.owner == me {
			out = append(out, id)
		}
	}
	return out
}

func (f *fakeNetd) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	network, err := strconv.Atoi(r.PathValue("network"))
	if err != nil {
		http.Error(w, "bad network", http.StatusBadRequest)
		return
	}
	answer := func(status int, value any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(value)
	}
	refuse := func(e *protocol.Error) { answer(e.Status(), protocol.ErrorBody{Error: e}) }
	f.mu.Lock()
	if r.Method == http.MethodPut && f.stall {
		f.mu.Unlock()
		<-r.Context().Done()
		return
	}
	if hook := f.whileCreating; r.Method == http.MethodPut && hook != nil {
		f.whileCreating = nil
		defer hook()
	}
	defer f.mu.Unlock()
	if r.Method == http.MethodPut {
		f.creates++
	}
	if f.takenFirst[network] {
		delete(f.takenFirst, network)
		f.networks[network] = fakeNetwork{owner: other}
	}
	if n, ok := f.networks[network]; ok && !n.leftover && n.owner != me {
		refuse(&protocol.Error{Code: protocol.CodeRefused, Message: fmt.Sprintf("network %d belongs to another user", network)})
		return
	}
	if r.Method == http.MethodDelete {
		if f.removeFailure != nil {
			refuse(f.removeFailure)
			return
		}
		delete(f.networks, network)
		delete(f.uplinks, network)
		delete(f.vswitches, network)
		delete(f.attached, network)
		delete(f.domains, network)
		delete(f.redirects, network)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var spec protocol.NetworkSpec
	if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if f.refusal != nil {
		refuse(f.refusal)
		return
	}
	for id, n := range f.networks {
		for _, held := range n.gateways {
			for _, gateway := range spec.Gateways {
				if id != network && held.Masked().Overlaps(gateway.Masked()) {
					refuse(&protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf("%s overlaps the route %s on a8s%d", gateway, held.Masked(), id)})
					return
				}
			}
		}
	}
	if f.leaveLeftover {
		f.leaveLeftover = false
		f.networks[network] = fakeNetwork{leftover: true}
		refuse(&protocol.Error{Code: protocol.CodeInternal, Message: "ip: failed"})
		return
	}
	f.networks[network] = fakeNetwork{owner: me, gateways: spec.Gateways}
	if f.failAfterMaking {
		refuse(&protocol.Error{Code: protocol.CodeInternal, Message: "nft: failed"})
		return
	}
	answer(http.StatusOK, protocol.Network{ID: network, Name: fmt.Sprintf("a8s%d", network), Gateways: spec.Gateways})
}

// fakeVM is a VM as the fake of systemd holds it.
type fakeVM struct {
	state  protocol.VMState
	args   []string
	resets int
}

// fakeMachines is systemd and QEMU: units that run until shut down or killed.
type fakeMachines struct {
	mu  sync.Mutex
	vms map[string]*fakeVM
	// ignoreShutdown: a guest that does not shut down when asked.
	ignoreShutdown bool
	// startFailure: the answer to every start.
	startFailure error
	// whenStarting runs as a VM's unit is started.
	whenStarting func(unit string)
	// shutdownFailure: the answer to every request to shut a guest down, as from a QMP socket that does not answer.
	shutdownFailure error
	// resetFailure: the answer to every request to reset a VM in place, as from a QMP socket that does not answer.
	resetFailure error
	// killFailure: the answer to a power cut of each unit it names, which leaves the unit as it is.
	killFailure              map[string]error
	starts, shutdowns, kills int
	// left is how long the last start, shutdown and kill each had before its deadline.
	left map[string]time.Duration
}

// record keeps how long a call had before its deadline; the caller holds mu.
func (m *fakeMachines) record(call string, ctx context.Context) {
	if m.left == nil {
		m.left = map[string]time.Duration{}
	}
	if deadline, ok := ctx.Deadline(); ok {
		m.left[call] = time.Until(deadline)
	}
}

func (m *fakeMachines) Start(ctx context.Context, unit string, args []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.record("start", ctx)
	if m.whenStarting != nil {
		m.whenStarting(unit)
	}
	if m.startFailure != nil {
		return m.startFailure
	}
	if vm, ok := m.vms[unit]; ok && vm.state == protocol.VMRunning {
		return fmt.Errorf("unit %s already runs", unit)
	}
	m.starts++
	m.vms[unit] = &fakeVM{state: protocol.VMRunning, args: args}
	return nil
}

func (m *fakeMachines) States(_ context.Context, units []string) (map[string]protocol.VMState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]protocol.VMState{}
	for _, u := range units {
		out[u] = protocol.VMStopped
		if vm, ok := m.vms[u]; ok {
			out[u] = vm.state
		}
	}
	return out, nil
}

func (m *fakeMachines) Shutdown(ctx context.Context, qmp string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.record("shutdown", ctx)
	m.shutdowns++
	if m.shutdownFailure != nil {
		return m.shutdownFailure
	}
	u := unit(strings.TrimSuffix(filepath.Base(qmp), ".qmp"))
	if vm, ok := m.vms[u]; ok && !m.ignoreShutdown && vm.state == protocol.VMRunning {
		delete(m.vms, u)
	}
	return nil
}

func (m *fakeMachines) Reset(_ context.Context, qmp string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.resetFailure != nil {
		return m.resetFailure
	}
	vm, ok := m.vms[unit(strings.TrimSuffix(filepath.Base(qmp), ".qmp"))]
	if !ok || vm.state != protocol.VMRunning {
		return fmt.Errorf("no VM answers on %s", qmp)
	}
	vm.resets++
	return nil
}

func (m *fakeMachines) Kill(ctx context.Context, unit string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.record("kill", ctx)
	m.kills++
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := m.killFailure[unit]; err != nil {
		return err
	}
	delete(m.vms, unit)
	return nil
}

// set puts a unit in a state, as a crash does.
func (m *fakeMachines) set(unit string, state protocol.VMState) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.vms[unit].state = state
}

// vm reads a unit.
func (m *fakeMachines) vm(unit string) (fakeVM, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	vm, ok := m.vms[unit]
	if !ok {
		return fakeVM{state: protocol.VMStopped}, false
	}
	return *vm, true
}

// holds says whether a running VM holds a tap.
func (m *fakeMachines) holds(tap string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, vm := range m.vms {
		if vm.state == protocol.VMRunning && slices.Contains(vm.args, "tap,id=uplink,ifname="+tap+",script=no,downscript=no") {
			return true
		}
	}
	return false
}

// reboot: every unit is gone, as after a restart of the workstation.
func (m *fakeMachines) reboot() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.vms = map[string]*fakeVM{}
}

// fakeImages reads an image's format from its first bytes and its size from its file's, from the one file it opens with
// openRegular, and copies its bytes.
// A stalled copy writes a few bytes, says so on stalled when it is set, then waits until its caller gives up, or until
// release is closed.
type fakeImages struct {
	stall   bool
	release chan struct{}
	stalled chan string
	// remakeFolder: a stalled copy makes its folder again once it stops waiting, as a copy that began before its
	// server's removal and made its folder after it does; a released one then writes the drive.
	remakeFolder bool
	// dataFile: the external data file every image reads as having.
	dataFile string
	// backing: the backing file every image reads as having.
	backing string
	// failRead, when set, answers each read of an image whose path it is given, with an error in place of the image when
	// it gives one.
	failRead func(path string) error
	// reading, when set, runs before each read of an image with the path read.
	reading func(path string)
	// inspected, when set, runs after each read of an image with the count of reads so far.
	inspected func(reads int)
	reads     int
	// hang: a read of the image at this path says so on hung, when it is set, and waits until its caller gives up.
	hang string
	hung chan string
}

func (f *fakeImages) Inspect(ctx context.Context, path string) (Image, error) {
	if path == f.hang {
		if f.hung != nil {
			f.hung <- path
		}
		<-ctx.Done()
		return Image{}, ctx.Err()
	}
	if f.reading != nil {
		f.reading(path)
	}
	file, err := openRegular(path)
	if err != nil {
		return Image{}, err
	}
	defer file.Close()
	if f.failRead != nil {
		if err := f.failRead(path); err != nil {
			return Image{}, err
		}
	}
	info, err := file.Stat()
	if err != nil {
		return Image{}, err
	}
	head := make([]byte, probeBytes)
	n, err := file.ReadAt(head, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return Image{}, err
	}
	image := Image{Path: path, Format: imageFormat(head[:n]), Size: info.Size(), Backing: f.backing}
	image.Specific.Data.DataFile = f.dataFile
	if f.inspected != nil {
		f.reads++
		f.inspected(f.reads)
	}
	return image, nil
}

func (f *fakeImages) CopyRaw(ctx context.Context, image Image, to string) error {
	if f.stall {
		if err := os.WriteFile(to, []byte("half"), 0o600); err != nil {
			return err
		}
		if f.stalled != nil {
			f.stalled <- to
		}
		select {
		case <-ctx.Done():
		case <-f.release:
		}
		if f.remakeFolder {
			if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
				return err
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if f.remakeFolder {
			return os.WriteFile(to, []byte("whole"), 0o600)
		}
		if err := os.Remove(to); err != nil {
			return err
		}
	}
	return copyFile(image.Path, to)
}

// world is an engine on a record in a folder, served on its socket, with fakes of the network daemon, systemd, QEMU
// and qemu-img.
type world struct {
	t          *testing.T
	dir        string
	netd       *fakeNetd
	netSock    string
	machines   *fakeMachines
	images     *fakeImages
	containers *fakeContainers
	serverHost ServerHost
	services   ServiceHost
	engine     *Engine
	client     *protocol.EngineClient
	stop       func()
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{t: t, dir: socketDir(t), netd: &fakeNetd{networks: map[int]fakeNetwork{}, takenFirst: map[int]bool{}, uplinks: map[int]map[int]bool{},
		vswitches: map[int]map[int][]netip.Prefix{}, attached: map[int]map[int]map[int]bool{}, stalls: map[string]bool{},
		domains: map[int]map[string]netip.AddrPort{}, redirects: map[int]netip.AddrPort{}},
		machines: &fakeMachines{vms: map[string]*fakeVM{}}, images: &fakeImages{}, containers: newFakeContainers()}
	w.netd.held = w.machines.holds
	firmware := Firmware{Code: filepath.Join(w.dir, "OVMF_CODE.fd"), Vars: filepath.Join(w.dir, "OVMF_VARS.fd")}
	for path, size := range map[string]int{firmware.Code: 4096, firmware.Vars: 1024} {
		if err := os.WriteFile(path, bytes.Repeat([]byte{0xa5}, size), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	w.serverHost = ServerHost{
		Machines:  w.machines,
		Images:    w.images,
		Dir:       filepath.Join(w.dir, "state", "servers"),
		Runtime:   filepath.Join(w.dir, "run"),
		Firmware:  []Firmware{{Code: filepath.Join(w.dir, "missing"), Vars: filepath.Join(w.dir, "missing")}, firmware},
		StopLimit: 300 * time.Millisecond,
		MemoryMiB: 8192,
		CPUs:      4,
	}
	w.services = ServiceHost{
		Containers: w.containers,
		Dir:        filepath.Join(w.dir, "state", "services"),
		Free:       w.containers.free,
		Answers:    w.containers.answers,
		Git:        w.containers.git.dial,
	}
	w.netSock = filepath.Join(w.dir, "net.sock")
	listener, err := net.Listen("unix", w.netSock)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("PUT /v1/networks/{network}", w.netd)
	mux.Handle("DELETE /v1/networks/{network}", w.netd)
	mux.HandleFunc("PUT /v1/networks/{network}/uplinks/{host}", w.netd.uplinkHTTP)
	mux.HandleFunc("DELETE /v1/networks/{network}/uplinks/{host}", w.netd.uplinkHTTP)
	mux.HandleFunc("PUT /v1/networks/{network}/vswitches/{vlan}", w.netd.vswitchHTTP)
	mux.HandleFunc("DELETE /v1/networks/{network}/vswitches/{vlan}", w.netd.vswitchHTTP)
	mux.HandleFunc("PUT /v1/networks/{network}/vswitches/{vlan}/uplinks/{host}", w.netd.vswitchHTTP)
	mux.HandleFunc("DELETE /v1/networks/{network}/vswitches/{vlan}/uplinks/{host}", w.netd.vswitchHTTP)
	mux.HandleFunc("PUT /v1/networks/{network}/domains/{domain}", w.netd.dnsHTTP)
	mux.HandleFunc("DELETE /v1/networks/{network}/domains/{domain}", w.netd.dnsHTTP)
	mux.HandleFunc("PUT /v1/networks/{network}/dns-redirect", w.netd.dnsHTTP)
	mux.HandleFunc("DELETE /v1/networks/{network}/dns-redirect", w.netd.dnsHTTP)
	mux.HandleFunc("PUT /v1/trusted-root", w.netd.trustHTTP)
	mux.HandleFunc("GET /v1/trusted-root", w.netd.trustHTTP)
	mux.HandleFunc("DELETE /v1/trusted-root", w.netd.trustHTTP)
	netd := &http.Server{Handler: mux}
	go func() { _ = netd.Serve(listener) }()
	t.Cleanup(func() { _ = netd.Close() })
	w.start(w.netSock)
	t.Cleanup(func() { w.stop() })
	return w
}

// start opens the record and serves a new engine on it, which reaches the network daemon on netSock.
func (w *world) start(netSock string) {
	w.t.Helper()
	store, err := OpenStore(context.Background(), filepath.Join(w.dir, "state"))
	if err != nil {
		w.t.Fatal(err)
	}
	w.engine = New(store, protocol.NewNetClient(netSock), w.netd, w.serverHost, w.services)
	engineSock := filepath.Join(w.dir, "engine.sock")
	listener, err := net.Listen("unix", engineSock)
	if err != nil {
		w.t.Fatal(err)
	}
	server := &http.Server{Handler: NewHandler(w.engine)}
	go func() { _ = server.Serve(listener) }()
	w.client = protocol.NewEngineClient(engineSock)
	w.stop = func() {
		_ = server.Close()
		_ = listener.Close() // server.Close misses a listener its Serve has not taken yet
		_ = store.Close()
	}
}

// restart stops the engine and starts a new one on the same record.
func (w *world) restart() {
	w.stop()
	w.start(w.netSock)
}

func (w *world) create(name string, gateways ...string) (protocol.Namespace, error) {
	return w.client.CreateNamespace(context.Background(), name, protocol.NamespaceSpec{Gateways: prefixes(gateways...)})
}

func (w *world) mustCreate(name string, gateways ...string) protocol.Namespace {
	w.t.Helper()
	ns, err := w.create(name, gateways...)
	if err != nil {
		w.t.Fatalf("create %s: %v", name, err)
	}
	return ns
}

func (w *world) list() []protocol.Namespace {
	w.t.Helper()
	namespaces, err := w.client.Namespaces(context.Background())
	if err != nil {
		w.t.Fatalf("list: %v", err)
	}
	return namespaces
}

// socketDir is a temporary folder with a path short enough for a Unix domain socket in it.
func socketDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "engine")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func prefixes(texts ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(texts))
	for i, text := range texts {
		out[i] = netip.MustParsePrefix(text)
	}
	return out
}

// code reads the protocol's error code of a failed request.
func code(err error) protocol.ErrorCode {
	var answer *protocol.Error
	if errors.As(err, &answer) {
		return answer.Code
	}
	return ""
}

// source reads which daemon a failed request's error comes from.
func source(err error) protocol.ErrorSource {
	var answer *protocol.Error
	if errors.As(err, &answer) {
		return answer.Source
	}
	return ""
}

// fakeService is a service's unit as the fake of systemd and Podman holds it.
type fakeService struct {
	state     protocol.ServiceState
	container Container
	reloads   int
}

// fakeContainers is Podman and systemd for services: an image store, and units that run until stopped. Each started
// DNS service answers on its address.
type fakeContainers struct {
	mu sync.Mutex
	// images are the images in the user's store.
	images map[string]bool
	// registry says whether a pull reaches the registry.
	registry bool
	// missing: Podman is not installed.
	missing bool
	units   map[string]*fakeService
	// checked are the named.conf files BIND was asked to check, in order.
	checked []string
	// refuse: the answer to every check.
	refuse error
	// taken are the addresses another process holds.
	taken map[netip.AddrPort]bool
	// silent: a started DNS service never answers.
	silent bool
	// answering are the addresses where a started DNS service listens.
	answering map[netip.AddrPort]string
	pulls     int
	// pulling, when set, is closed as the next pull begins, which then waits for release.
	pulling, release chan struct{}
	// startFailure: the answer to every start, after which systemd keeps starting the unit again.
	startFailure error
	// git is every Git service's Soft Serve.
	git *fakeGit
}

func newFakeContainers() *fakeContainers {
	return &fakeContainers{images: map[string]bool{DNSImage: true}, registry: true, units: map[string]*fakeService{},
		taken: map[netip.AddrPort]bool{}, answering: map[netip.AddrPort]string{}, git: newFakeGit()}
}

var errNoPodman = &protocol.Error{Code: protocol.CodeUnsupported, Message: "Podman is not installed"}

func (c *fakeContainers) Present(_ context.Context, image string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.missing {
		return false, errNoPodman
	}
	return c.images[image], nil
}

func (c *fakeContainers) Pull(_ context.Context, image string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pulling != nil {
		pulling, release := c.pulling, c.release
		c.pulling = nil
		c.mu.Unlock()
		close(pulling)
		<-release
		c.mu.Lock()
	}
	c.pulls++
	if !c.registry {
		return &protocol.Error{Code: protocol.CodeUnavailable, Message: "the image " + image + " is not on this workstation and could not be pulled: no registry"}
	}
	c.images[image] = true
	return nil
}

func (c *fakeContainers) Check(_ context.Context, ct Container) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.images[ct.Image] {
		return fmt.Errorf("no image %s", ct.Image)
	}
	conf, err := os.ReadFile(filepath.Join(ct.Mounts[0].Host, "named.conf"))
	if err != nil {
		return err
	}
	c.checked = append(c.checked, string(conf))
	return c.refuse
}

func (c *fakeContainers) Start(_ context.Context, unit string, ct Container) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.missing {
		return errNoPodman
	}
	if c.startFailure != nil {
		c.units[unit] = &fakeService{state: protocol.ServiceStarting, container: ct}
		return c.startFailure
	}
	c.units[unit] = &fakeService{state: protocol.ServiceRunning, container: ct}
	if ct.Image == GitImage {
		return c.git.start(unit, ct)
	}
	if !c.silent {
		conf, err := os.ReadFile(filepath.Join(ct.Mounts[0].Host, "named.conf"))
		if err != nil {
			return err
		}
		c.answering[listenOf(string(conf))] = unit
	}
	return nil
}

// listenOf reads the address and port a named.conf listens on.
func listenOf(conf string) netip.AddrPort {
	var port int
	var addr string
	for _, line := range strings.Split(conf, "\n") {
		if _, err := fmt.Sscanf(strings.TrimSpace(line), "listen-on port %d { %s", &port, &addr); err == nil {
			return netip.AddrPortFrom(netip.MustParseAddr(strings.TrimSuffix(addr, ";")), uint16(port))
		}
	}
	return netip.AddrPort{}
}

func (c *fakeContainers) Stop(_ context.Context, unit string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.git.stop(unit)
	delete(c.units, unit)
	for at, holder := range c.answering {
		if holder == unit {
			delete(c.answering, at)
		}
	}
	return nil
}

func (c *fakeContainers) Reload(_ context.Context, unit string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	u, ok := c.units[unit]
	if !ok || u.state != protocol.ServiceRunning {
		return fmt.Errorf("no container with name or ID %q found", strings.TrimSuffix(unit, ".service"))
	}
	u.reloads++
	return nil
}

func (c *fakeContainers) States(_ context.Context, units []string) (map[string]protocol.ServiceState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	states := map[string]protocol.ServiceState{}
	for _, unit := range units {
		if u, ok := c.units[unit]; ok {
			states[unit] = u.state
		}
	}
	return states, nil
}

func (c *fakeContainers) free(at netip.AddrPort) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.taken[at] {
		return &protocol.Error{Code: protocol.CodeConflict, Message: fmt.Sprintf("port %d on %s is taken by another process", at.Port(), at.Addr())}
	}
	return nil
}

func (c *fakeContainers) answers(_ context.Context, at netip.AddrPort) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	unit, ok := c.answering[at]
	if !ok {
		return &protocol.Error{Code: protocol.CodeInternal, Message: fmt.Sprintf("the DNS service did not answer on %s", at)}
	}
	if u := c.units[unit]; u != nil {
		u.state = protocol.ServiceRunning // a container that answers has told systemd it runs
	}
	return nil
}

// running says whether a unit runs.
func (c *fakeContainers) running(unit string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.units[unit]
	return ok
}

// reloads counts the SIGHUPs a unit was sent.
func (c *fakeContainers) reloads(unit string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if u, ok := c.units[unit]; ok {
		return u.reloads
	}
	return 0
}

// lastChecked is the last named.conf BIND was asked to check.
func (c *fakeContainers) lastChecked() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.checked) == 0 {
		return ""
	}
	return c.checked[len(c.checked)-1]
}

// fail: a unit's container exited, as when named crashes and systemd gives up starting it again.
func (c *fakeContainers) fail(unit string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if u, ok := c.units[unit]; ok {
		u.state = protocol.ServiceFailed
	}
	for at, holder := range c.answering {
		if holder == unit {
			delete(c.answering, at)
		}
	}
}

// restarting: a unit's container exited and systemd is starting it again; it answers again when comesBack says so.
func (c *fakeContainers) restarting(unit string, at netip.AddrPort, comesBack bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.units[unit].state = protocol.ServiceStarting
	delete(c.answering, at)
	if comesBack {
		c.answering[at] = unit
	}
}

// reboot: no unit runs, as after a restart of the workstation.
func (c *fakeContainers) reboot() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.units = map[string]*fakeService{}
	c.answering = map[netip.AddrPort]string{}
	c.git.reboot()
}
