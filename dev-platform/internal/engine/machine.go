// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package engine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

// Machines starts and stops the servers' VMs, each a user unit of systemd that runs QEMU.
type Machines interface {
	// Start runs QEMU with args as a unit; a failed unit of that name is forgotten first.
	Start(ctx context.Context, unit string, args []string) error
	// States reads each unit's state now; a unit systemd does not hold is stopped.
	States(ctx context.Context, units []string) (map[string]protocol.VMState, error)
	// Shutdown asks a VM's guest to shut down through its QMP socket; a VM that does not run is left alone.
	Shutdown(ctx context.Context, qmp string) error
	// Reset resets a running VM in place through its QMP socket, as a hardware reset does; it fails when the socket
	// is missing or does not answer.
	Reset(ctx context.Context, qmp string) error
	// Kill stops a unit at once, as cutting the power does, and forgets it.
	Kill(ctx context.Context, unit string) error
}

// unit is the user unit of systemd that runs a server's VM.
func unit(id string) string { return "autark8s-dev-" + id + ".service" }

// vms runs servers' VMs by server ID over Machines: it names their units and QMP sockets, and holds how a VM is
// stopped and reset.
type vms struct {
	machines Machines
	files    serverFiles
	firmware []Firmware
	// stopLimit is how long a stop waits for the guests to shut down before it cuts the power.
	stopLimit time.Duration
}

// stopPoll is how often a stop reads whether the guests it asked have shut down.
const stopPoll = 250 * time.Millisecond

// killTimeout bounds cutting the power of the VMs a stop or a reset names, apart from the request's own time.
const killTimeout = 30 * time.Second

// States reads each server's VM state now, by ID.
func (v vms) States(ctx context.Context, ids []string) (map[string]protocol.VMState, error) {
	units := make([]string, len(ids))
	for i, id := range ids {
		units[i] = unit(id)
	}
	byUnit, err := v.machines.States(ctx, units)
	if err != nil {
		return nil, err
	}
	states := make(map[string]protocol.VMState, len(ids))
	for _, id := range ids {
		states[id] = byUnit[unit(id)]
	}
	return states, nil
}

// Start starts a server's VM on its files, with the firmware its variables were made from, on its uplink's tap.
func (v vms) Start(ctx context.Context, id string, spec protocol.ServerSpec, tap string) error {
	vars, err := os.Stat(v.files.vars(id))
	if err != nil {
		return fail(protocol.CodeConflict, "server %s lacks its firmware variables: %v", id, err)
	}
	firmware, err := firmwareFor(v.firmware, vars.Size())
	if err != nil {
		return err
	}
	if err := os.MkdirAll(v.files.runtime, 0o700); err != nil {
		return err
	}
	machine := vm{
		ID:        id,
		MemoryMiB: spec.MemoryMiB,
		CPUs:      spec.CPUs,
		Firmware:  firmware,
		Vars:      v.files.vars(id),
		Drives:    spec.Drives,
		DrivePath: func(i int) string { return v.files.drive(id, i) },
		Seed:      v.files.seed(id),
		Tap:       tap,
		MAC:       spec.MAC,
		Console:   v.files.console(id),
		QMP:       v.files.qmp(id),
	}
	return v.machines.Start(ctx, unit(id), machine.args())
}

// Stop asks each server's guest to shut down, waits up to the stop limit for them all, then cuts the power of those
// still running. A guest that cannot be asked, as when its QMP socket does not answer, has its power cut at once. It
// leaves each unit forgotten, so a server that failed reads as stopped, and cuts every unit's power even when one cut
// fails.
func (v vms) Stop(ctx context.Context, ids []string) error {
	states, err := v.States(ctx, ids)
	if err != nil {
		return err
	}
	var asked []string
	for _, id := range ids {
		if s := states[id]; s != protocol.VMStopped && s != protocol.VMFailed {
			if err := v.machines.Shutdown(ctx, v.files.qmp(id)); err != nil {
				log.Printf("server %s: its guest could not be asked to shut down, so its power is cut: %v", id, err)
				continue
			}
			asked = append(asked, id)
		}
	}
	deadline := time.Now().Add(v.stopLimit)
	for len(asked) > 0 && time.Now().Before(deadline) && ctx.Err() == nil {
		select {
		case <-ctx.Done():
		case <-time.After(stopPoll):
		}
		if latest, err := v.States(ctx, ids); err == nil {
			states = latest
		}
		asked = slices.DeleteFunc(asked, func(id string) bool {
			s := states[id]
			return s == protocol.VMStopped || s == protocol.VMFailed
		})
	}
	cut, cancel := context.WithTimeout(context.WithoutCancel(ctx), killTimeout)
	defer cancel()
	var failed []error
	for _, id := range ids {
		if states[id] != protocol.VMStopped {
			if err := v.machines.Kill(cut, unit(id)); err != nil {
				log.Printf("server %s: its power could not be cut: %v", id, err)
				failed = append(failed, err)
			}
		}
	}
	return errors.Join(failed...)
}

// Reset resets a server's running VM without asking its guest, as a hardware reset does: in place through its QMP
// socket, or when that fails, by cutting its power and starting it again with startAgain.
func (v vms) Reset(ctx context.Context, id string, startAgain func(context.Context) error) error {
	err := v.machines.Reset(ctx, v.files.qmp(id))
	if err == nil {
		return nil
	}
	log.Printf("server %s: its VM could not be reset in place, so its power is cut and it is started again: %v", id, err)
	cut, cancel := context.WithTimeout(context.WithoutCancel(ctx), killTimeout)
	defer cancel()
	if err := v.machines.Kill(cut, unit(id)); err != nil {
		return err
	}
	return startAgain(ctx)
}

// Images reads base OS images and copies them onto drives; each call answers its context's error once that has ended.
type Images interface {
	// Inspect reads an image's format, named from its first bytes, and the size its guest sees, from the one file it opens
	// at path with openRegular and no other file.
	Inspect(ctx context.Context, path string) (Image, error)
	// CopyRaw writes an image onto a new sparse raw file, never reading a backing file the image names.
	CopyRaw(ctx context.Context, image Image, to string) error
}

// Image is a base OS image as qemu-img reads it.
type Image struct {
	Path   string
	Format string `json:"format"`
	Size   int64  `json:"virtual-size"`
	// Backing is the image's backing file, which the engine refuses.
	Backing string `json:"backing-filename"`
	// Specific holds a qcow2 image's external data file, which the engine refuses.
	Specific struct {
		Data struct {
			DataFile string `json:"data-file"`
		} `json:"data"`
	} `json:"format-specific"`
}

// Systemd runs VMs as transient units of the user's systemd session, with QEMU from the PATH.
type Systemd struct{}

func (Systemd) Start(ctx context.Context, unit string, args []string) error {
	qemu, err := exec.LookPath("qemu-system-x86_64")
	if err != nil {
		return fail(protocol.CodeUnsupported, "QEMU is not installed: qemu-system-x86_64 is not on the PATH (install the package qemu-system-x86, or qemu-kvm)")
	}
	kvm, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0)
	if err != nil {
		return fail(protocol.CodeUnsupported, "QEMU cannot use KVM: %v", err)
	}
	_ = kvm.Close()
	return runUnit(ctx, unit, append([]string{qemu}, args...))
}

// unitStopLimit bounds systemd's stop of a unit, which cuts its power with SIGKILL.
const unitStopLimit = 5 * time.Second

// runUnit runs a command as a transient user unit, forgetting a failed unit of that name first. Stopping the unit
// kills it at once: the guest is shut down through QMP, so a stop is always a power cut. The unit cannot set up
// io_uring, so QEMU runs its event loop on epoll: on io_uring, QEMU 11.1 can miss a wakeup and stall a boot.
func runUnit(ctx context.Context, unit string, command []string) error {
	_ = systemctl(ctx, "reset-failed", unit)
	args := append([]string{"--user", "--quiet", "--unit=" + unit, "--description=A server of the autark8s dev platform",
		"--property=Type=exec", "--property=NoNewPrivileges=yes",
		"--property=SystemCallFilter=~io_uring_setup", "--property=SystemCallErrorNumber=ENOSYS",
		"--property=KillSignal=SIGKILL", fmt.Sprintf("--property=TimeoutStopSec=%dms", unitStopLimit.Milliseconds()), "--"}, command...)
	if out, err := exec.CommandContext(ctx, "systemd-run", args...).CombinedOutput(); err != nil {
		return fail(protocol.CodeInternal, "systemd-run could not start %s: %v: %s", unit, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (Systemd) States(ctx context.Context, units []string) (map[string]protocol.VMState, error) {
	states := make(map[string]protocol.VMState, len(units))
	if len(units) == 0 {
		return states, nil
	}
	args := append([]string{"--user", "show", "--property=Id,LoadState,ActiveState", "--"}, units...)
	out, err := exec.CommandContext(ctx, "systemctl", args...).Output()
	if err != nil {
		return nil, fail(protocol.CodeInternal, "systemctl --user show: %v", err)
	}
	for _, block := range strings.Split(strings.TrimSpace(string(out)), "\n\n") {
		fields := map[string]string{}
		scanner := bufio.NewScanner(strings.NewReader(block))
		for scanner.Scan() {
			if key, value, ok := strings.Cut(scanner.Text(), "="); ok {
				fields[key] = value
			}
		}
		states[fields["Id"]] = vmState(fields["LoadState"], fields["ActiveState"])
	}
	return states, nil
}

// vmState maps systemd's load and active states onto a VM's.
func vmState(load, active string) protocol.VMState {
	switch {
	case load != "loaded":
		return protocol.VMStopped
	case active == "active" || active == "reloading":
		return protocol.VMRunning
	case active == "activating":
		return protocol.VMStarting
	case active == "deactivating":
		return protocol.VMStopping
	case active == "failed":
		return protocol.VMFailed
	default:
		return protocol.VMStopped
	}
}

// qmpTimeout bounds one QMP exchange: QEMU answers one client at a time, and a hung QEMU answers none.
var qmpTimeout = 5 * time.Second

func (Systemd) Shutdown(ctx context.Context, qmp string) error {
	err := qmpCommand(ctx, qmp, "system_powerdown")
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) {
		return nil
	}
	return err
}

func (Systemd) Reset(ctx context.Context, qmp string) error {
	return qmpCommand(ctx, qmp, "system_reset")
}

// qmpCommand sends one command to a VM's QMP socket within qmpTimeout.
func qmpCommand(ctx context.Context, qmp, command string) error {
	ctx, cancel := context.WithTimeout(ctx, qmpTimeout)
	defer cancel()
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unix", qmp)
	if err != nil {
		return fmt.Errorf("the VM's QMP socket %s: %w", qmp, err)
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	_ = conn.SetDeadline(deadline)
	reader := bufio.NewReader(conn)
	if _, err := reader.ReadBytes('\n'); err != nil {
		return fail(protocol.CodeInternal, "the VM's QMP socket %s sent no greeting: %v", qmp, err)
	}
	for _, command := range []string{"qmp_capabilities", command} {
		if err := qmpExecute(conn, reader, command); err != nil {
			return fail(protocol.CodeInternal, "the VM's QMP socket %s: %s: %v", qmp, command, err)
		}
	}
	return nil
}

// qmpExecute sends one QMP command and reads up to its answer, past any event.
func qmpExecute(conn net.Conn, reader *bufio.Reader, command string) error {
	if _, err := fmt.Fprintf(conn, `{"execute": %q}`+"\n", command); err != nil {
		return err
	}
	for {
		line, err := reader.ReadBytes('\n')
		if err != nil {
			return err
		}
		var answer struct {
			Return json.RawMessage `json:"return"`
			Error  *struct {
				Desc string `json:"desc"`
			} `json:"error"`
		}
		if err := json.Unmarshal(line, &answer); err != nil {
			return err
		}
		switch {
		case answer.Error != nil:
			return errors.New(answer.Error.Desc)
		case answer.Return != nil:
			return nil
		}
	}
}

func (s Systemd) Kill(ctx context.Context, unit string) error {
	err := systemctl(ctx, "stop", unit)
	_ = systemctl(ctx, "reset-failed", unit)
	if err == nil {
		return nil
	}
	states, statesErr := s.States(ctx, []string{unit})
	if statesErr == nil && states[unit] == protocol.VMStopped {
		return nil
	}
	return fail(protocol.CodeInternal, "systemctl --user stop %s: %v", unit, err)
}

func systemctl(ctx context.Context, verb, unit string) error {
	out, err := exec.CommandContext(ctx, "systemctl", "--user", verb, "--", unit).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// QemuImg reads and copies images with qemu-img.
type QemuImg struct{}

// Inspect reads the file it opened and found regular, through a descriptor qemu-img inherits, so a file put in the
// path's place meanwhile, such as a FIFO that never answers, is never read. It gives qemu-img the format, raw for any
// but qcow2, so that qemu-img never probes one and opens the files a format such as a VMDK descriptor names.
func (QemuImg) Inspect(ctx context.Context, path string) (Image, error) {
	file, err := openRegular(path)
	if err != nil {
		return Image{}, err
	}
	defer file.Close()
	head := make([]byte, probeBytes)
	n, err := file.ReadAt(head, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return Image{}, err
	}
	format, given := imageFormat(head[:n]), "raw"
	if format == "qcow2" {
		given = format
	}
	command := exec.CommandContext(ctx, "qemu-img", "info", "-f", given, "--output=json", "/dev/fd/3")
	command.ExtraFiles = []*os.File{file}
	out, err := command.Output()
	var exit *exec.ExitError
	switch {
	case errors.Is(err, exec.ErrNotFound):
		return Image{}, fail(protocol.CodeUnsupported, "qemu-img is not installed (install the package qemu-img)")
	case err != nil && ctx.Err() != nil:
		return Image{}, ctx.Err()
	case errors.As(err, &exit):
		return Image{}, fail(protocol.CodeInvalid, "qemu-img cannot read the image %s: %s", path, strings.TrimSpace(string(exit.Stderr)))
	case err != nil:
		return Image{}, err
	}
	image := Image{Path: path}
	if err := json.Unmarshal(out, &image); err != nil {
		return Image{}, fmt.Errorf("qemu-img info %s: %w", path, err)
	}
	image.Format = format
	return image, nil
}

// CopyRaw never reads a qcow2 image's backing file, even one the image names.
func (QemuImg) CopyRaw(ctx context.Context, image Image, to string) error {
	source := map[string]any{"driver": image.Format, "file": map[string]string{"driver": "file", "filename": image.Path}}
	if image.Format == "qcow2" {
		source["backing"] = nil
	}
	options, err := json.Marshal(source)
	if err != nil {
		return err
	}
	out, err := exec.CommandContext(ctx, "qemu-img", "convert", "-q", "-O", "raw", "json:"+string(options), to).CombinedOutput()
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return fail(protocol.CodeInternal, "qemu-img could not copy %s onto %s: %v: %s", image.Path, to, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Firmware is UEFI firmware's code and the template of its variables, as a distribution packages them.
type Firmware struct {
	Code string
	Vars string
}

// DefaultFirmware is OVMF as Fedora, and as Debian and Ubuntu, package it.
var DefaultFirmware = []Firmware{
	{Code: "/usr/share/edk2/ovmf/OVMF_CODE.fd", Vars: "/usr/share/edk2/ovmf/OVMF_VARS.fd"},
	{Code: "/usr/share/OVMF/OVMF_CODE_4M.fd", Vars: "/usr/share/OVMF/OVMF_VARS_4M.fd"},
}

const noFirmware = "no UEFI firmware for QEMU: install OVMF (the package edk2-ovmf, or ovmf)"

// firmwareFor finds the installed firmware whose variables' template has a size, as a server's variables have.
func firmwareFor(candidates []Firmware, size int64) (Firmware, error) {
	for _, f := range candidates {
		vars, err := os.Stat(f.Vars)
		if err != nil || (size >= 0 && vars.Size() != size) {
			continue
		}
		if _, err := os.Stat(f.Code); err == nil {
			return f, nil
		}
	}
	if size < 0 {
		return Firmware{}, fail(protocol.CodeUnsupported, noFirmware)
	}
	return Firmware{}, fail(protocol.CodeUnsupported, "%s whose variables are %d bytes, as this server's are", noFirmware, size)
}

// vm is what a server's QEMU command line is made from.
type vm struct {
	ID        string
	MemoryMiB int
	CPUs      int
	Firmware  Firmware
	Vars      string
	Drives    []protocol.Drive
	DrivePath func(i int) string
	Seed      string
	Tap       string
	MAC       string
	Console   string
	QMP       string
}

// sataPorts is how many drives each AHCI controller takes; q35 has one built in, on the bus "ide".
const sataPorts = 6

// args is QEMU's command line for a VM. No drive has a boot index: the firmware falls back to the first drive that
// boots, and keeps the boot order an install leaves in its variables.
func (v vm) args() []string {
	args := []string{
		"-name", option(v.ID), "-machine", "q35,accel=kvm", "-cpu", "host",
		"-smp", fmt.Sprint(v.CPUs), "-m", fmt.Sprintf("%dM", v.MemoryMiB),
		"-display", "none", "-nodefaults", "-no-user-config",
		"-drive", "if=pflash,format=raw,unit=0,readonly=on,file=" + option(v.Firmware.Code),
		"-drive", "if=pflash,format=raw,unit=1,file=" + option(v.Vars),
	}
	port := 0
	sata := func() string {
		controller, n := port/sataPorts, port%sataPorts
		port++
		if controller == 0 {
			return fmt.Sprintf("ide.%d", n)
		}
		if n == 0 {
			args = append(args, "-device", fmt.Sprintf("ahci,id=sata%d", controller))
		}
		return fmt.Sprintf("sata%d.%d", controller, n)
	}
	for i, d := range v.Drives {
		id := fmt.Sprintf("drive%d", i)
		args = append(args, "-drive", fmt.Sprintf("file=%s,if=none,id=%s,format=raw,discard=unmap", option(v.DrivePath(i)), id))
		device := "nvme,drive=" + id
		if d.Type != protocol.DriveNVMe {
			rotation := 7200
			if d.Type == protocol.DriveSSD {
				rotation = 1
			}
			device = fmt.Sprintf("ide-hd,drive=%s,bus=%s,rotation_rate=%d", id, sata(), rotation)
		}
		device += ",serial=" + option(d.Serial)
		if d.Model != "" {
			device += ",model=" + option(d.Model)
		}
		args = append(args, "-device", device)
	}
	return append(args,
		"-drive", "file="+option(v.Seed)+",if=none,id=seed,format=raw,readonly=on,media=cdrom",
		"-device", "ide-cd,drive=seed,bus="+sata(),
		"-netdev", "tap,id=uplink,ifname="+option(v.Tap)+",script=no,downscript=no",
		"-device", "virtio-net-pci,netdev=uplink,mac="+v.MAC,
		"-chardev", "file,id=console,path="+option(v.Console)+",append=on", "-serial", "chardev:console",
		"-qmp", "unix:"+option(v.QMP)+",server=on,wait=off",
	)
}

// option escapes a value inside one of QEMU's comma-separated options.
func option(value string) string {
	return strings.ReplaceAll(value, ",", ",,")
}

// memTotalMiB reads the workstation's memory from /proc/meminfo.
func memTotalMiB() (int, error) {
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, err
	}
	for line := range bytes.Lines(raw) {
		var kib int
		if _, err := fmt.Sscanf(string(line), "MemTotal: %d kB", &kib); err == nil {
			return kib / 1024, nil
		}
	}
	return 0, errors.New("/proc/meminfo has no MemTotal")
}
