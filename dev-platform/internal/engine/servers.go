// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/a-h-i/autark8s/dev-platform/protocol"
	"golang.org/x/sys/unix"
)

// ServerHost is what the engine runs servers with: their machines, images, files, firmware and limits.
type ServerHost struct {
	Machines Machines
	Images   Images
	// Dir holds a folder of files for each server.
	Dir string
	// Runtime holds each running server's QMP socket.
	Runtime  string
	Firmware []Firmware
	// StopLimit is how long a stop waits for the guest to shut down before it cuts the power.
	StopLimit time.Duration
	// CheckLimit is how long a create's first read of the image named may take, while it holds the engine's lock.
	CheckLimit time.Duration
	// MemoryMiB and CPUs are the workstation's; a server may not ask for more.
	MemoryMiB int
	CPUs      int
}

// DefaultCheckLimit is how long a create's first read of an image may take.
const DefaultCheckLimit = 30 * time.Second

// DefaultResolver is the DNS server a guest is given when its request names none.
var DefaultResolver = netip.MustParseAddr("1.1.1.1")

// NewServerHost runs servers as transient units of the user's systemd session, with their files in a folder of the
// engine's state and their QMP sockets in a folder of the user's runtime.
func NewServerHost(state, sockets string) (ServerHost, error) {
	memory, err := memTotalMiB()
	if err != nil {
		return ServerHost{}, err
	}
	return ServerHost{
		Machines:   Systemd{},
		Images:     QemuImg{},
		Dir:        filepath.Join(state, "servers"),
		Runtime:    sockets,
		Firmware:   DefaultFirmware,
		StopLimit:  protocol.StopLimit,
		CheckLimit: DefaultCheckLimit,
		MemoryMiB:  memory,
		CPUs:       runtime.NumCPU(),
	}, nil
}

var (
	serverID   = regexp.MustCompile(`^srv-[0-9a-f]{4}$`)
	serverName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)
	sshKey     = regexp.MustCompile(`^(ssh-[a-z0-9-]+|ecdsa-sha2-[a-z0-9-]+|sk-[a-z0-9@.-]+) [A-Za-z0-9+/]+={0,2}( [ -~]*)?$`)
)

// unit is the user unit of systemd that runs a server's VM.
func unit(id string) string { return "autark8s-dev-" + id + ".service" }

func (s ServerHost) files(id string) string { return filepath.Join(s.Dir, id) }
func (s ServerHost) drive(id string, i int) string {
	return filepath.Join(s.files(id), fmt.Sprintf("drive%d.raw", i))
}
func (s ServerHost) vars(id string) string    { return filepath.Join(s.files(id), "efivars.fd") }
func (s ServerHost) seed(id string) string    { return filepath.Join(s.files(id), "seed.iso") }
func (s ServerHost) console(id string) string { return filepath.Join(s.files(id), "console.log") }
func (s ServerHost) qmp(id string) string     { return filepath.Join(s.Runtime, id+".qmp") }
func gib(n int) int64                         { return int64(n) << 30 }
func driveSerial(id string, position int) string {
	return fmt.Sprintf("%s-%d", strings.ToUpper(id), position)
}

// checkSpec holds a server's request to what the engine runs, without reading the record or the image.
func (e *Engine) checkSpec(spec *protocol.ServerSpec) error {
	invalid := func(format string, args ...any) error { return fail(protocol.CodeInvalid, format, args...) }
	if err := checkName(spec.Namespace); err != nil {
		return err
	}
	if spec.Name != "" && (len(spec.Name) > protocol.MaxServerName || !serverName.MatchString(spec.Name)) {
		return invalid("%q is not a server's name: 1 to %d lower-case letters, digits and hyphens, not starting or ending with a hyphen",
			spec.Name, protocol.MaxServerName)
	}
	if !filepath.IsAbs(spec.Image) {
		return invalid("the image %q is not an absolute path", spec.Image)
	}
	if spec.MemoryMiB < protocol.MinMemoryMiB {
		return invalid("a server has at least %d MiB of memory", protocol.MinMemoryMiB)
	}
	if spec.MemoryMiB > e.serverHost.MemoryMiB {
		return fail(protocol.CodeRefused, "%d MiB of memory is more than this workstation has (%d MiB)", spec.MemoryMiB, e.serverHost.MemoryMiB)
	}
	if spec.CPUs < 1 || spec.CPUs > e.serverHost.CPUs {
		return fail(protocol.CodeRefused, "a server has 1 to %d CPUs, as many as this workstation has", e.serverHost.CPUs)
	}
	if len(spec.Drives) == 0 || len(spec.Drives) > protocol.MaxDrives {
		return invalid("a server has 1 to %d drives", protocol.MaxDrives)
	}
	for i, d := range spec.Drives {
		if !slices.Contains([]protocol.DriveType{protocol.DriveNVMe, protocol.DriveSSD, protocol.DriveHDD}, d.Type) {
			return invalid("drive %d: the type %q is not nvme, ssd or hdd", i, d.Type)
		}
		if d.CapacityGiB < 1 || d.CapacityGiB > protocol.MaxDriveGiB {
			return invalid("drive %d: a drive holds 1 to %d GiB", i, protocol.MaxDriveGiB)
		}
		if !printable(d.Model, protocol.MaxModel) || !printable(d.Serial, protocol.MaxSerial) {
			return invalid("drive %d: a model is up to %d and a serial up to %d printable ASCII characters, not starting or ending with a space",
				i, protocol.MaxModel, protocol.MaxSerial)
		}
	}
	if spec.MAC != "" {
		mac, err := net.ParseMAC(spec.MAC)
		if err != nil || len(mac) != 6 || mac[0]&1 == 1 {
			return invalid("%q is not a unicast MAC address, such as 02:00:00:00:00:01", spec.MAC)
		}
		spec.MAC = mac.String()
	}
	if !spec.Address.Is4() {
		return invalid("a server's address is an IPv4 address")
	}
	if !spec.Resolver.IsValid() {
		spec.Resolver = DefaultResolver
	}
	if !spec.Resolver.Is4() {
		return invalid("a resolver is an IPv4 address")
	}
	if len(spec.SSHKeys) == 0 || len(spec.SSHKeys) > protocol.MaxSSHKeys {
		return invalid("a server has 1 to %d SSH keys for root", protocol.MaxSSHKeys)
	}
	for i, key := range spec.SSHKeys {
		spec.SSHKeys[i] = strings.TrimSpace(key)
		if len(spec.SSHKeys[i]) > 8<<10 || !sshKey.MatchString(spec.SSHKeys[i]) {
			return invalid("SSH key %d is not one public key in OpenSSH's format, such as ssh-ed25519 AAAA... comment", i)
		}
	}
	return nil
}

func printable(text string, most int) bool {
	if len(text) > most || strings.TrimSpace(text) != text {
		return false
	}
	return !strings.ContainsFunc(text, func(r rune) bool { return r < ' ' || r > '~' })
}

// checkImage reads the image named, or the copy of it at path, and holds it to what a server's first drive takes.
func (e *Engine) checkImage(ctx context.Context, name, path string, capacityGiB int) (Image, error) {
	info, err := os.Stat(path)
	if err != nil {
		return Image{}, fail(protocol.CodeInvalid, "the image: %v", err)
	}
	if !info.Mode().IsRegular() {
		return Image{}, fail(protocol.CodeInvalid, "the image %s is not a regular file", name)
	}
	image, err := e.serverHost.Images.Inspect(ctx, path)
	if err != nil {
		return Image{}, err
	}
	switch {
	case image.Format != "qcow2" && image.Format != "raw":
		return Image{}, fail(protocol.CodeInvalid, "the image %s is %s, not qcow2 or raw", name, image.Format)
	case image.Backing != "":
		return Image{}, fail(protocol.CodeInvalid, "the image %s has a backing file, %s: give an image that stands alone", name, image.Backing)
	case image.Specific.Data.DataFile != "":
		return Image{}, fail(protocol.CodeInvalid, "the image %s keeps its data in another file, %s: give an image that stands alone", name, image.Specific.Data.DataFile)
	case image.Size > gib(capacityGiB):
		return Image{}, fail(protocol.CodeInvalid, "the image %s needs a first drive of %d GiB or more", name, (image.Size+gib(1)-1)>>30)
	}
	return image, nil
}

// CreateServer records a server, makes its files, and starts it. The same request again, for a server its namespace
// holds by name or, without a name, by address, answers that server: it finishes a creation that was cut off, and
// starts the server when it does not run.
func (e *Engine) CreateServer(ctx context.Context, spec protocol.ServerSpec) (protocol.Server, error) {
	spec.Drives = slices.Clone(spec.Drives)
	spec.SSHKeys = slices.Clone(spec.SSHKeys)
	if err := e.checkSpec(&spec); err != nil {
		return protocol.Server{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	ns, err := e.readyNamespace(ctx, spec.Namespace, "create the server")
	if err != nil {
		return protocol.Server{}, err
	}
	held, err := e.store.servers(ctx, spec.Namespace)
	if err != nil {
		return protocol.Server{}, err
	}
	same := func(h serverRecord) bool {
		if spec.Name != "" {
			return h.Spec.Name == spec.Name
		}
		return h.Spec.Address == spec.Address
	}
	var r serverRecord
	if i := slices.IndexFunc(held, same); i >= 0 && sameSpec(spec, held[i].Spec) {
		r = held[i]
	} else {
		if i >= 0 && spec.Name != "" {
			return protocol.Server{}, fail(protocol.CodeConflict, "namespace %s holds a server %s (%s) made with another request: remove it first to make it again",
				spec.Namespace, spec.Name, held[i].ID)
		}
		if err := checkAddress(ns, held, spec.Address); err != nil {
			return protocol.Server{}, err
		}
		checkCtx, cancel := context.WithTimeout(ctx, e.serverHost.CheckLimit)
		_, err := e.checkImage(checkCtx, spec.Image, spec.Image, spec.Drives[0].CapacityGiB)
		cancel()
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			return protocol.Server{}, fail(protocol.CodeInvalid, "the image %s was not read within %s", spec.Image, e.serverHost.CheckLimit)
		}
		if err != nil {
			return protocol.Server{}, err
		}
		err = e.store.inTx(ctx, func(tx storeTx) error {
			all, err := tx.servers(ctx, "")
			if err != nil {
				return err
			}
			if r, err = newServer(spec, held, all, e.copying); err != nil {
				return err
			}
			return tx.insertServer(ctx, r)
		})
		if err != nil {
			return protocol.Server{}, err
		}
	}
	claimed, err := e.claimCopy(r)
	if err != nil {
		return protocol.Server{}, err
	}
	if claimed {
		e.mu.Unlock()
		copyErr := e.copyDrive(ctx, r.ID, r.Spec.Image, r.Spec.Drives[0].CapacityGiB)
		e.mu.Lock()
		if r, err = e.afterCopy(ctx, r.ID, copyErr); err != nil {
			return protocol.Server{}, err
		}
	}
	if err := e.prepare(ctx, &r); err != nil {
		return protocol.Server{}, err
	}
	if err := e.start(ctx, r); err != nil {
		return protocol.Server{}, err
	}
	return e.serverView(ctx, r)
}

// prepare refuses a server being removed, and finishes one whose creation was cut off.
func (e *Engine) prepare(ctx context.Context, r *serverRecord) error {
	switch r.State {
	case protocol.ServerRemoving:
		return fail(protocol.CodeConflict, "server %s is being removed: remove it again to finish", r.ID)
	case protocol.ServerCreating:
		return e.finish(ctx, r)
	}
	return nil
}

// claimCopy claims the copy of the image onto a server's first drive for this request, when its creation still lacks
// that drive, and refuses a server whose copy another request holds.
func (e *Engine) claimCopy(r serverRecord) (bool, error) {
	if r.State != protocol.ServerCreating {
		return false, nil
	}
	if _, err := os.Stat(e.serverHost.drive(r.ID, 0)); err == nil || !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if e.copying[r.ID] {
		return false, fail(protocol.CodeConflict, "server %s is still copying its image for another request: it is listed as creating until then", r.ID)
	}
	e.copying[r.ID] = true
	return true, nil
}

// afterCopy gives up a server's copy claim and reads its record again, answering the copy's error when it is still
// recorded. A server removed meanwhile loses the folder its copy may have made again. It runs on when the request's
// time has ended or its caller has gone.
func (e *Engine) afterCopy(ctx context.Context, id string, copyErr error) (serverRecord, error) {
	delete(e.copying, id)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), afterCopyTimeout)
	defer cancel()
	r, found, err := e.store.server(ctx, id)
	switch {
	case err != nil:
		return serverRecord{}, err
	case !found:
		if err := os.RemoveAll(e.serverHost.files(id)); err != nil {
			log.Printf("server %s: the folder its image was copied into after its removal could not be removed: %v", id, err)
		}
		return serverRecord{}, fail(protocol.CodeConflict, "server %s was removed while its image was copied", id)
	case copyErr != nil:
		return serverRecord{}, copyErr
	}
	return r, nil
}

// afterCopyTimeout bounds reading a server's record after its copy, apart from the request's own time.
const afterCopyTimeout = 30 * time.Second

// copyDrive writes the first drive from the engine's own copy of the image, grown to the drive's capacity.
func (e *Engine) copyDrive(ctx context.Context, id, image string, capacityGiB int) error {
	if err := os.MkdirAll(e.serverHost.files(id), 0o700); err != nil {
		return err
	}
	own := filepath.Join(e.serverHost.files(id), "image"+filepath.Ext(image))
	defer os.Remove(own)
	return whole(e.serverHost.drive(id, 0), func(part string) error {
		if err := takeImage(ctx, image, own); err != nil {
			return err
		}
		checked, err := e.checkImage(ctx, image, own, capacityGiB)
		if err != nil {
			return err
		}
		if err := e.serverHost.Images.CopyRaw(ctx, checked, part); err != nil {
			return err
		}
		return os.Truncate(part, gib(capacityGiB))
	})
}

// sameSpec says whether a request asks for what a server was made with; a MAC address or serial it leaves out is
// the one the engine made.
func sameSpec(asked, made protocol.ServerSpec) bool {
	if asked.MAC == "" {
		asked.MAC = made.MAC
	}
	if len(asked.Drives) != len(made.Drives) {
		return false
	}
	for i := range asked.Drives {
		if asked.Drives[i].Serial == "" {
			asked.Drives[i].Serial = made.Drives[i].Serial
		}
		if asked.Drives[i] != made.Drives[i] {
			return false
		}
	}
	return asked.Namespace == made.Namespace && asked.Name == made.Name && asked.Image == made.Image &&
		asked.MemoryMiB == made.MemoryMiB && asked.CPUs == made.CPUs && asked.MAC == made.MAC &&
		asked.Address == made.Address && asked.Resolver == made.Resolver && slices.Equal(asked.SSHKeys, made.SSHKeys)
}

// checkAddress holds a server's address to a range of its namespace, apart from the range's gateway, its network and
// broadcast addresses, and every other server's.
func checkAddress(ns namespaceRecord, held []serverRecord, address netip.Addr) error {
	gateway, ok := gatewayOf(ns.Gateways, address)
	if !ok {
		return fail(protocol.CodeRefused, "%s is in none of namespace %s's ranges: %s", address, ns.Name, joinPrefixes(maskedAll(ns.Gateways)))
	}
	network := gateway.Masked().Addr()
	if address == gateway.Addr() || (gateway.Bits() < 31 && (address == network || address == lastAddress(gateway.Masked()))) {
		return fail(protocol.CodeRefused, "%s is the gateway, network or broadcast address of %s", address, gateway.Masked())
	}
	if i := slices.IndexFunc(held, func(h serverRecord) bool { return h.Spec.Address == address }); i >= 0 {
		return fail(protocol.CodeConflict, "%s is taken by server %s in namespace %s", address, held[i].ID, ns.Name)
	}
	return nil
}

func gatewayOf(gateways []netip.Prefix, address netip.Addr) (netip.Prefix, bool) {
	for _, gateway := range gateways {
		if gateway.Masked().Contains(address) {
			return gateway, true
		}
	}
	return netip.Prefix{}, false
}

func maskedAll(prefixes []netip.Prefix) []netip.Prefix {
	out := make([]netip.Prefix, len(prefixes))
	for i, p := range prefixes {
		out[i] = p.Masked()
	}
	return out
}

func lastAddress(prefix netip.Prefix) netip.Addr {
	b := prefix.Addr().As4()
	for i := prefix.Bits(); i < 32; i++ {
		b[i/8] |= 1 << (7 - i%8)
	}
	return netip.AddrFrom4(b)
}

// newServer gives a request its ID, apart from every recorded server's and every one being copied, its uplink's host
// number, and the MAC address and serials it leaves out.
func newServer(spec protocol.ServerSpec, held, all []serverRecord, copying map[string]bool) (serverRecord, error) {
	r := serverRecord{Spec: spec, State: protocol.ServerCreating, Host: -1}
	for host := 0; host <= protocol.MaxHostID && r.Host < 0; host++ {
		if !slices.ContainsFunc(held, func(h serverRecord) bool { return h.Host == host }) {
			r.Host = host
		}
	}
	if r.Host < 0 {
		return serverRecord{}, fail(protocol.CodeConflict, "namespace %s holds %d servers, as many as one network takes", spec.Namespace, protocol.MaxHostID+1)
	}
	for r.ID == "" || copying[r.ID] || slices.ContainsFunc(all, func(h serverRecord) bool { return h.ID == r.ID }) {
		r.ID = drawServerID()
	}
	if r.Spec.MAC == "" {
		for r.Spec.MAC == "" || slices.ContainsFunc(held, func(h serverRecord) bool { return h.Spec.MAC == r.Spec.MAC }) {
			r.Spec.MAC = "02:" + strings.Join(splitHex(randomHex(5)), ":")
		}
	} else if i := slices.IndexFunc(held, func(h serverRecord) bool { return h.Spec.MAC == r.Spec.MAC }); i >= 0 {
		return serverRecord{}, fail(protocol.CodeConflict, "the MAC address %s is taken by server %s in namespace %s", r.Spec.MAC, held[i].ID, spec.Namespace)
	}
	for i := range r.Spec.Drives {
		if r.Spec.Drives[i].Serial == "" {
			r.Spec.Drives[i].Serial = driveSerial(r.ID, i)
		}
	}
	return r, nil
}

// drawServerID draws a server's ID at random.
var drawServerID = func() string { return "srv-" + randomHex(2) }

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func splitHex(text string) []string {
	var out []string
	for i := 0; i < len(text); i += 2 {
		out = append(out, text[i:i+2])
	}
	return out
}

// finish makes what a server still lacks after its first drive: its other drives, its firmware variables and its seed
// drive. Each file is written beside its name and moved there once whole, so a cut-off finish is taken up by the next.
func (e *Engine) finish(ctx context.Context, r *serverRecord) error {
	dir := e.serverHost.files(r.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for i, d := range r.Spec.Drives[1:] {
		i++
		path := e.serverHost.drive(r.ID, i)
		_, err := os.Stat(path)
		switch {
		case err == nil:
			continue
		case !errors.Is(err, os.ErrNotExist):
			return err
		}
		err = whole(path, func(part string) error {
			file, err := os.OpenFile(part, os.O_WRONLY|os.O_CREATE, 0o600)
			if err != nil {
				return err
			}
			return errors.Join(file.Truncate(gib(d.CapacityGiB)), file.Close())
		})
		if err != nil {
			return err
		}
	}
	if _, err := os.Stat(e.serverHost.vars(r.ID)); errors.Is(err, os.ErrNotExist) {
		firmware, err := firmwareFor(e.serverHost.Firmware, -1)
		if err != nil {
			return err
		}
		if err := whole(e.serverHost.vars(r.ID), func(part string) error { return copyFile(firmware.Vars, part) }); err != nil {
			return err
		}
	}
	ns, _, err := e.store.namespace(ctx, r.Spec.Namespace)
	if err != nil {
		return err
	}
	gateway, _ := gatewayOf(ns.Gateways, r.Spec.Address)
	hostname := r.Spec.Name
	if hostname == "" {
		hostname = r.ID
	}
	seed := seedImage(seedFiles(seedConfig{
		InstanceID: r.ID,
		Hostname:   hostname,
		MAC:        r.Spec.MAC,
		Address:    netip.PrefixFrom(r.Spec.Address, gateway.Bits()),
		Gateway:    gateway.Addr(),
		Resolver:   r.Spec.Resolver,
		Keys:       r.Spec.SSHKeys,
	}))
	if err := whole(e.serverHost.seed(r.ID), func(part string) error { return os.WriteFile(part, seed, 0o400) }); err != nil {
		return err
	}
	r.State = protocol.ServerCreated
	return e.store.inTx(ctx, func(tx storeTx) error { return tx.setServerState(ctx, r.ID, r.State) })
}

// whole writes a file through write at path.part, and moves it to path once write has returned.
func whole(path string, write func(part string) error) error {
	part := path + ".part"
	if err := os.Remove(part); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := write(part); err != nil {
		_ = os.Remove(part)
		return err
	}
	return os.Rename(part, path)
}

// openRegular opens a file for reading without waiting on it, and refuses one that is not a regular file.
func openRegular(path string) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fail(protocol.CodeInvalid, "the image: %v", err)
	}
	info, err := file.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = fail(protocol.CodeInvalid, "the image %s is not a regular file", path)
	}
	if err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return file, nil
}

// takeImage copies a base OS image into a new file of the engine's own through one open file, replacing one a cut-off
// copy left. The copy keeps the image's holes. A copy the context ends is removed.
func takeImage(ctx context.Context, image, to string) (err error) {
	in, err := openRegular(image)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.Remove(to); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if err = errors.Join(err, out.Close()); err != nil {
			err = errors.Join(err, os.Remove(to))
		}
	}()
	if unix.IoctlFileClone(int(out.Fd()), int(in.Fd())) == nil {
		return nil
	}
	return copyData(ctx, in, out)
}

// copyChunk is how much copyData copies between two looks at its context.
const copyChunk = 16 << 20

// copyData copies a file's data onto an empty file at the same offsets, leaving each hole a hole, and stops when the
// context ends.
func copyData(ctx context.Context, in, out *os.File) error {
	info, err := in.Stat()
	if err != nil {
		return err
	}
	size := info.Size()
	buffer := make([]byte, 1<<20)
	for offset := int64(0); offset < size; {
		data, err := unix.Seek(int(in.Fd()), offset, unix.SEEK_DATA)
		if errors.Is(err, unix.ENXIO) {
			break
		}
		if err != nil {
			return err
		}
		hole, err := unix.Seek(int(in.Fd()), data, unix.SEEK_HOLE)
		if err != nil {
			return err
		}
		for data < hole {
			if err := ctx.Err(); err != nil {
				return err
			}
			n := min(copyChunk, hole-data)
			if _, err := io.CopyBuffer(io.NewOffsetWriter(out, data), io.NewSectionReader(in, data, n), buffer); err != nil {
				return err
			}
			data += n
		}
		offset = hole
	}
	return out.Truncate(size)
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

// start makes the server's namespace's network and its uplink when missing, puts the uplink on the vSwitches the server
// is attached to, and starts its VM when it does not run.
func (e *Engine) start(ctx context.Context, r serverRecord) error {
	states, err := e.serverHost.Machines.States(ctx, []string{unit(r.ID)})
	if err != nil {
		return err
	}
	if s := states[unit(r.ID)]; s == protocol.VMRunning || s == protocol.VMStarting {
		return nil
	}
	network, err := e.ensureNetwork(ctx, r.Spec.Namespace)
	if err != nil {
		return err
	}
	uplink, err := e.networks.CreateUplink(ctx, network, r.Host)
	if err != nil {
		return err
	}
	if err := e.reattach(ctx, network, r); err != nil {
		return err
	}
	vars, err := os.Stat(e.serverHost.vars(r.ID))
	if err != nil {
		return fail(protocol.CodeConflict, "server %s lacks its firmware variables: %v", r.ID, err)
	}
	firmware, err := firmwareFor(e.serverHost.Firmware, vars.Size())
	if err != nil {
		return err
	}
	if err := os.MkdirAll(e.serverHost.Runtime, 0o700); err != nil {
		return err
	}
	machine := vm{
		ID:        r.ID,
		MemoryMiB: r.Spec.MemoryMiB,
		CPUs:      r.Spec.CPUs,
		Firmware:  firmware,
		Vars:      e.serverHost.vars(r.ID),
		Drives:    r.Spec.Drives,
		DrivePath: func(i int) string { return e.serverHost.drive(r.ID, i) },
		Seed:      e.serverHost.seed(r.ID),
		Tap:       uplink.Name,
		MAC:       r.Spec.MAC,
		Console:   e.serverHost.console(r.ID),
		QMP:       e.serverHost.qmp(r.ID),
	}
	return e.serverHost.Machines.Start(ctx, unit(r.ID), machine.args())
}

// stop asks each server's guest to shut down, waits up to the stop limit for them all, then cuts the power of those
// still running. A guest that cannot be asked, as when its QMP socket does not answer, has its power cut at once. It
// leaves each unit forgotten, so a server that failed reads as stopped.
func (e *Engine) stop(ctx context.Context, records []serverRecord) error {
	units := make([]string, len(records))
	for i, r := range records {
		units[i] = unit(r.ID)
	}
	states, err := e.serverHost.Machines.States(ctx, units)
	if err != nil {
		return err
	}
	var asked []serverRecord
	for _, r := range records {
		if s := states[unit(r.ID)]; s != protocol.VMStopped && s != protocol.VMFailed {
			if err := e.serverHost.Machines.Shutdown(ctx, e.serverHost.qmp(r.ID)); err != nil {
				log.Printf("server %s: its guest could not be asked to shut down, so its power is cut: %v", r.ID, err)
				continue
			}
			asked = append(asked, r)
		}
	}
	deadline := time.Now().Add(e.serverHost.StopLimit)
	for len(asked) > 0 && time.Now().Before(deadline) && ctx.Err() == nil {
		select {
		case <-ctx.Done():
		case <-time.After(250 * time.Millisecond):
		}
		if latest, err := e.serverHost.Machines.States(ctx, units); err == nil {
			states = latest
		}
		asked = slices.DeleteFunc(asked, func(r serverRecord) bool {
			s := states[unit(r.ID)]
			return s == protocol.VMStopped || s == protocol.VMFailed
		})
	}
	cut, cancel := context.WithTimeout(context.WithoutCancel(ctx), killTimeout)
	defer cancel()
	for _, u := range units {
		if states[u] != protocol.VMStopped {
			if err := e.serverHost.Machines.Kill(cut, u); err != nil {
				return err
			}
		}
	}
	return nil
}

// killTimeout bounds cutting the power of the VMs a stop names, apart from the request's own time.
const killTimeout = 30 * time.Second

// removeServers marks servers as being removed, stops them together, then removes each one's uplink, files and
// record, in that order: the network daemon refuses to remove a tap a VM holds. Removing an uplink detaches it from
// every vSwitch, and removing a record removes its attachments.
func (e *Engine) removeServers(ctx context.Context, records []serverRecord) error {
	if len(records) == 0 {
		return nil
	}
	err := e.store.inTx(ctx, func(tx storeTx) error {
		for _, r := range records {
			if err := tx.setServerState(ctx, r.ID, protocol.ServerRemoving); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := e.stop(ctx, records); err != nil {
		return err
	}
	for _, r := range records {
		network, present, err := e.liveNetwork(ctx, r.Spec.Namespace)
		if err != nil {
			return err
		}
		if present {
			if err := e.networks.RemoveUplink(ctx, network, r.Host); err != nil {
				return err
			}
		}
		if err := errors.Join(os.RemoveAll(e.serverHost.files(r.ID)), removeIfThere(e.serverHost.qmp(r.ID))); err != nil {
			return err
		}
		if err := e.store.inTx(ctx, func(tx storeTx) error { return tx.removeServer(ctx, r.ID) }); err != nil {
			return err
		}
	}
	return nil
}

func removeIfThere(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Servers lists every server, or one namespace's, with its VM's state now.
func (e *Engine) Servers(ctx context.Context, namespace string) ([]protocol.Server, error) {
	if namespace != "" {
		if _, err := e.recorded(ctx, namespace); err != nil {
			return nil, err
		}
	}
	records, err := e.store.servers(ctx, namespace)
	if err != nil {
		return nil, err
	}
	return e.serverViews(ctx, records)
}

// Server reads one server, with its VM's state now.
func (e *Engine) Server(ctx context.Context, id string) (protocol.Server, error) {
	r, err := e.recordedServer(ctx, id)
	if err != nil {
		return protocol.Server{}, err
	}
	return e.serverView(ctx, r)
}

// StartServer starts a server's VM, finishing its creation first when that was cut off. A server that runs is
// answered as it is.
func (e *Engine) StartServer(ctx context.Context, id string) (protocol.Server, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	r, err := e.recordedServer(ctx, id)
	if err != nil {
		return protocol.Server{}, err
	}
	claimed, err := e.claimCopy(r)
	if err != nil {
		return protocol.Server{}, err
	}
	if claimed {
		e.mu.Unlock()
		copyErr := e.copyDrive(ctx, r.ID, r.Spec.Image, r.Spec.Drives[0].CapacityGiB)
		e.mu.Lock()
		if r, err = e.afterCopy(ctx, r.ID, copyErr); err != nil {
			return protocol.Server{}, err
		}
	}
	if err := e.prepare(ctx, &r); err != nil {
		return protocol.Server{}, err
	}
	if err := e.start(ctx, r); err != nil {
		return protocol.Server{}, err
	}
	return e.serverView(ctx, r)
}

// StopServer asks a server's guest to shut down and cuts its power after the stop limit. A stopped server is
// answered as it is.
func (e *Engine) StopServer(ctx context.Context, id string) (protocol.Server, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	r, err := e.recordedServer(ctx, id)
	if err != nil {
		return protocol.Server{}, err
	}
	if err := e.stop(ctx, []serverRecord{r}); err != nil {
		return protocol.Server{}, err
	}
	return e.serverView(ctx, r)
}

// ResetServer resets a running server's VM without asking its guest, as a provider's hardware reset does: in place
// through its QMP socket, or when that fails, by cutting its power and starting it again. A server that does not run
// is refused.
func (e *Engine) ResetServer(ctx context.Context, id string) (protocol.Server, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	r, err := e.recordedServer(ctx, id)
	if err != nil {
		return protocol.Server{}, err
	}
	switch r.State {
	case protocol.ServerCreating:
		return protocol.Server{}, fail(protocol.CodeConflict, "server %s is still being created: run autark8s-dev server start %s to finish it", r.ID, r.ID)
	case protocol.ServerRemoving:
		return protocol.Server{}, fail(protocol.CodeConflict, "server %s is being removed: remove it again to finish", r.ID)
	}
	states, err := e.serverHost.Machines.States(ctx, []string{unit(r.ID)})
	if err != nil {
		return protocol.Server{}, err
	}
	switch s := states[unit(r.ID)]; s {
	case protocol.VMRunning, protocol.VMStarting:
	case protocol.VMStopping:
		return protocol.Server{}, fail(protocol.CodeConflict, "server %s is stopping, so there is nothing to reset: once it has stopped, start it with autark8s-dev server start %s", r.ID, r.ID)
	default:
		return protocol.Server{}, fail(protocol.CodeConflict, "server %s is %s, so there is nothing to reset: start it with autark8s-dev server start %s", r.ID, s, r.ID)
	}
	if err := e.serverHost.Machines.Reset(ctx, e.serverHost.qmp(r.ID)); err != nil {
		log.Printf("server %s: its VM could not be reset in place, so its power is cut and it is started again: %v", r.ID, err)
		cut, cancel := context.WithTimeout(context.WithoutCancel(ctx), killTimeout)
		defer cancel()
		if err := e.serverHost.Machines.Kill(cut, unit(r.ID)); err != nil {
			return protocol.Server{}, err
		}
		if err := e.start(ctx, r); err != nil {
			return protocol.Server{}, err
		}
	}
	return e.serverView(ctx, r)
}

// RemoveServer stops a server and removes its unit, uplink, files and record. A server not recorded is already
// removed.
func (e *Engine) RemoveServer(ctx context.Context, id string) error {
	if err := checkServerID(id); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	r, found, err := e.store.server(ctx, id)
	if err != nil || !found {
		return err
	}
	return e.removeServers(ctx, []serverRecord{r})
}

func checkServerID(id string) error {
	if !serverID.MatchString(id) {
		return fail(protocol.CodeInvalid, "%q is not a server's ID, such as srv-7f3a", id)
	}
	return nil
}

func (e *Engine) recordedServer(ctx context.Context, id string) (serverRecord, error) {
	if err := checkServerID(id); err != nil {
		return serverRecord{}, err
	}
	r, found, err := e.store.server(ctx, id)
	if err != nil {
		return serverRecord{}, err
	}
	if !found {
		return serverRecord{}, fail(protocol.CodeNotFound, "there is no server %s", id)
	}
	return r, nil
}

func (e *Engine) serverView(ctx context.Context, r serverRecord) (protocol.Server, error) {
	views, err := e.serverViews(ctx, []serverRecord{r})
	if err != nil {
		return protocol.Server{}, err
	}
	return views[0], nil
}

// serverViews are servers as the protocol shows them, with their VMs' states from systemd in one request.
func (e *Engine) serverViews(ctx context.Context, records []serverRecord) ([]protocol.Server, error) {
	units := make([]string, len(records))
	for i, r := range records {
		units[i] = unit(r.ID)
	}
	states, err := e.serverHost.Machines.States(ctx, units)
	if err != nil {
		return nil, err
	}
	namespaces, err := e.store.namespaces(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]protocol.Server, 0, len(records))
	for _, r := range records {
		s := protocol.Server{
			ID:         r.ID,
			ServerSpec: r.Spec,
			State:      r.State,
			VM:         states[unit(r.ID)],
			Unit:       unit(r.ID),
			Files:      e.serverHost.files(r.ID),
		}
		if i := slices.IndexFunc(namespaces, func(ns namespaceRecord) bool { return ns.Name == r.Spec.Namespace }); i >= 0 {
			s.Gateway, _ = gatewayOf(namespaces[i].Gateways, r.Spec.Address)
			s.Uplink = protocol.TapName(namespaces[i].Network, r.Host)
		}
		if s.VM == "" {
			s.VM = protocol.VMStopped
		}
		if s.VSwitches, err = e.store.attachedTo(ctx, r.ID); err != nil {
			return nil, err
		}
		if s.VSwitches == nil {
			s.VSwitches = []string{}
		}
		out = append(out, s)
	}
	return out, nil
}
