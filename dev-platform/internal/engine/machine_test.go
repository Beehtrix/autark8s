// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/a-h-i/autark8s/dev-platform/protocol"
	"golang.org/x/sys/unix"
)

// devices are the values of QEMU's -device options.
func devices(args []string) []string {
	var out []string
	for i, arg := range args[:len(args)-1] {
		if arg == "-device" {
			out = append(out, args[i+1])
		}
	}
	return out
}

func TestTheVMShowsEachDriveAsAsked(t *testing.T) {
	drives := []protocol.Drive{
		{Type: protocol.DriveNVMe, CapacityGiB: 20, Model: "EXAMPLE NVME, 960GB", Serial: "S1"},
		{Type: protocol.DriveSSD, CapacityGiB: 20, Model: "EXAMPLE SSD", Serial: "S2"},
		{Type: protocol.DriveHDD, CapacityGiB: 20, Serial: "S3"},
	}
	for i := range 5 {
		drives = append(drives, protocol.Drive{Type: protocol.DriveHDD, CapacityGiB: 1, Serial: fmt.Sprintf("H%d", i)})
	}
	v := vm{ID: "srv-7f3a", MemoryMiB: 1024, CPUs: 2, Drives: drives, DrivePath: func(i int) string { return fmt.Sprintf("/d/drive%d.raw", i) },
		Firmware: Firmware{Code: "/fw/code.fd"}, Vars: "/s/efivars.fd", Seed: "/s/seed.iso", Tap: "a8s3-h0", MAC: "02:00:00:00:00:01",
		Console: "/s/console.log", QMP: "/r/srv-7f3a.qmp"}
	args := v.args()
	got := devices(args)
	want := []string{
		"nvme,drive=drive0,serial=S1,model=EXAMPLE NVME,, 960GB",
		"ide-hd,drive=drive1,bus=ide.0,rotation_rate=1,serial=S2,model=EXAMPLE SSD",
		"ide-hd,drive=drive2,bus=ide.1,rotation_rate=7200,serial=S3",
		"ide-hd,drive=drive3,bus=ide.2,rotation_rate=7200,serial=H0",
		"ide-hd,drive=drive4,bus=ide.3,rotation_rate=7200,serial=H1",
		"ide-hd,drive=drive5,bus=ide.4,rotation_rate=7200,serial=H2",
		"ide-hd,drive=drive6,bus=ide.5,rotation_rate=7200,serial=H3",
		"ahci,id=sata1",
		"ide-hd,drive=drive7,bus=sata1.0,rotation_rate=7200,serial=H4",
		"ide-cd,drive=seed,bus=sata1.1",
		"virtio-net-pci,netdev=uplink,mac=02:00:00:00:00:01",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("devices:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if joined := strings.Join(args, " "); strings.Contains(joined, "bootindex") || !strings.Contains(joined, "if=pflash,format=raw,unit=1,file=/s/efivars.fd") {
		t.Fatalf("arguments: %s", joined)
	}
}

func TestTheVMStateIsSystemds(t *testing.T) {
	for _, c := range []struct {
		load, active string
		want         protocol.VMState
	}{
		{"loaded", "active", protocol.VMRunning},
		{"loaded", "activating", protocol.VMStarting},
		{"loaded", "deactivating", protocol.VMStopping},
		{"loaded", "failed", protocol.VMFailed},
		{"loaded", "inactive", protocol.VMStopped},
		{"not-found", "inactive", protocol.VMStopped},
	} {
		if got := vmState(c.load, c.active); got != c.want {
			t.Errorf("%s %s: %s, not %s", c.load, c.active, got, c.want)
		}
	}
}

func TestAQMPSocketThatDoesNotAnswerFailsSoon(t *testing.T) {
	defer func(was time.Duration) { qmpTimeout = was }(qmpTimeout)
	qmpTimeout = 200 * time.Millisecond
	for name, serve := range map[string]func(net.Listener){
		"accepts and says nothing": func(l net.Listener) {
			for {
				conn, err := l.Accept()
				if err != nil {
					return
				}
				defer conn.Close()
			}
		},
		"held by another client": func(net.Listener) {},
	} {
		t.Run(name, func(t *testing.T) {
			dir, err := os.MkdirTemp("", "qmp") // a socket's path is short
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(dir) })
			path := filepath.Join(dir, "srv-0001.qmp")
			listener, err := net.Listen("unix", path)
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			go serve(listener)
			for verb, send := range map[string]func(context.Context, string) error{"shutdown": Systemd{}.Shutdown, "reset": Systemd{}.Reset} {
				began := time.Now()
				if err := send(context.Background(), path); err == nil || time.Since(began) > 2*time.Second {
					t.Fatalf("%s after %s: %v", verb, time.Since(began), err)
				}
			}
		})
	}
}

// qmpServer answers QMP on a socket as QEMU does, and sends each command it reads to commands.
func qmpServer(t *testing.T) (string, chan string) {
	t.Helper()
	dir, err := os.MkdirTemp("", "qmp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "srv-0001.qmp")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	commands := make(chan string, 16)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			fmt.Fprintln(conn, `{"QMP": {"version": {}, "capabilities": []}}`)
			decoder := json.NewDecoder(conn)
			for {
				var command struct {
					Execute string `json:"execute"`
				}
				if decoder.Decode(&command) != nil {
					break
				}
				commands <- command.Execute
				fmt.Fprintln(conn, `{"return": {}}`)
			}
			_ = conn.Close()
		}
	}()
	return path, commands
}

func TestResetAsksQEMUForAResetAndNotTheGuest(t *testing.T) {
	path, commands := qmpServer(t)
	if err := (Systemd{}).Reset(context.Background(), path); err != nil {
		t.Fatal(err)
	}
	if got := []string{<-commands, <-commands}; !slices.Equal(got, []string{"qmp_capabilities", "system_reset"}) {
		t.Fatalf("sent %v", got)
	}
}

func TestResetFailsWithoutAQMPSocketWhereShutdownHasNothingToDo(t *testing.T) {
	dir, err := os.MkdirTemp("", "qmp") // a socket's path is short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "srv-0001.qmp")
	if err := (Systemd{}).Shutdown(context.Background(), path); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	if err := (Systemd{}).Reset(context.Background(), path); err == nil {
		t.Fatal("a reset without a QMP socket succeeded")
	}
}

func TestKillCutsAUnitAtOnceThoughItIgnoresSIGTERMAndSIGABRT(t *testing.T) {
	if exec.Command("systemctl", "--user", "show-environment").Run() != nil {
		t.Skip("no systemd user session")
	}
	ctx := context.Background()
	u := fmt.Sprintf("autark8s-dev-test-%d.service", os.Getpid())
	t.Cleanup(func() {
		_ = exec.Command("systemctl", "--user", "kill", "--signal=SIGKILL", "--", u).Run()
		_ = systemctl(ctx, "stop", u)
		_ = systemctl(ctx, "reset-failed", u)
	})
	if err := runUnit(ctx, u, []string{"/bin/sh", "-c", `trap "" TERM ABRT; exec sleep 300`}); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if states, _ := (Systemd{}).States(ctx, []string{u}); states[u] == protocol.VMRunning {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the unit did not start")
		}
	}
	began := time.Now()
	err := Systemd{}.Kill(ctx, u)
	states, _ := Systemd{}.States(ctx, []string{u})
	if err != nil || states[u] != protocol.VMStopped || time.Since(began) > 2*time.Second {
		t.Fatalf("after %s: %v, %s", time.Since(began), err, states[u])
	}
}

func TestAProgramInAServersUnitCannotSetUpIoUring(t *testing.T) {
	if exec.Command("systemctl", "--user", "show-environment").Run() != nil {
		t.Skip("no systemd user session")
	}
	ctx := context.Background()
	u := fmt.Sprintf("autark8s-dev-test-uring-%d.service", os.Getpid())
	t.Cleanup(func() {
		_ = systemctl(ctx, "stop", u)
		_ = systemctl(ctx, "reset-failed", u)
	})
	out := filepath.Join(t.TempDir(), "errno")
	probe := fmt.Sprintf("IO_URING_PROBE=%s exec %s -test.run='^TestIoUringSetupProbe$'", out, os.Args[0])
	if err := runUnit(ctx, u, []string{"/bin/sh", "-c", probe}); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if got, err := os.ReadFile(out); err == nil && len(got) > 0 {
			if string(got) != syscall.ENOSYS.Error() {
				t.Fatalf("io_uring_setup in the unit: %s", got)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the probe in the unit wrote nothing")
		}
	}
}

// TestIoUringSetupProbe writes what io_uring_setup answers to the file IO_URING_PROBE names; it runs only inside a unit.
func TestIoUringSetupProbe(t *testing.T) {
	out := os.Getenv("IO_URING_PROBE")
	if out == "" {
		t.Skip("run by TestAProgramInAServersUnitCannotSetUpIoUring")
	}
	var params [120]byte
	fd, _, errno := syscall.Syscall(unix.SYS_IO_URING_SETUP, 1, uintptr(unsafe.Pointer(&params[0])), 0)
	answer := "ok"
	if errno != 0 {
		answer = errno.Error()
	} else {
		_ = syscall.Close(int(fd))
	}
	if err := os.WriteFile(out+".tmp", []byte(answer), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(out+".tmp", out); err != nil {
		t.Fatal(err)
	}
}

func TestACopyNeverReadsTheBackingFileAQcow2ImageNames(t *testing.T) {
	if _, err := exec.LookPath("qemu-img"); err != nil {
		t.Skip("qemu-img is not installed")
	}
	ctx := context.Background()
	dir := t.TempDir()
	private := filepath.Join(dir, "private")
	if err := os.WriteFile(private, bytes.Repeat([]byte("PRIVATE\n"), 1<<17), 0o600); err != nil {
		t.Fatal(err)
	}
	image := filepath.Join(dir, "image.qcow2")
	if out, err := exec.Command("qemu-img", "create", "-q", "-f", "qcow2", "-b", private, "-F", "raw", image, "1M").CombinedOutput(); err != nil {
		t.Fatalf("qemu-img create: %v: %s", err, out)
	}
	drive := filepath.Join(dir, "drive.raw")
	if err := (QemuImg{}).CopyRaw(ctx, Image{Path: image, Format: "qcow2"}, drive); err != nil {
		t.Fatal(err)
	}
	if copied, _ := os.ReadFile(drive); len(copied) != 1<<20 || bytes.Contains(copied, []byte("PRIVATE")) {
		t.Fatal("the copy read the image's backing file")
	}
	raw := filepath.Join(dir, "raw.raw")
	if err := (QemuImg{}).CopyRaw(ctx, Image{Path: private, Format: "raw"}, raw); err != nil {
		t.Fatal(err)
	}
	if copied, _ := os.ReadFile(raw); !bytes.Equal(copied, bytes.Repeat([]byte("PRIVATE\n"), 1<<17)) {
		t.Fatal("a raw image was not copied as it is")
	}
}

func TestInspectReadsTheFileItOpened(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "image.fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := (QemuImg{}).Inspect(ctx, fifo); code(err) != protocol.CodeInvalid {
		t.Fatalf("inspecting a FIFO: %v", err)
	}
	if _, err := exec.LookPath("qemu-img"); err != nil {
		t.Skip("qemu-img is not installed")
	}
	image := filepath.Join(t.TempDir(), "image.qcow2")
	if out, err := exec.Command("qemu-img", "create", "-q", "-f", "qcow2", image, "1M").CombinedOutput(); err != nil {
		t.Fatalf("qemu-img create: %v: %s", err, out)
	}
	read, err := (QemuImg{}).Inspect(ctx, image)
	if err != nil || read.Path != image || read.Format != "qcow2" || read.Size != 1<<20 {
		t.Fatalf("inspecting a qcow2 image: %+v, %v", read, err)
	}
}

func TestADriveIsNeverWrittenFromAQcow2ImagesExternalDataFile(t *testing.T) {
	if _, err := exec.LookPath("qemu-img"); err != nil {
		t.Skip("qemu-img is not installed")
	}
	dir := t.TempDir()
	private := filepath.Join(dir, "private")
	image := filepath.Join(dir, "image.qcow2")
	if out, err := exec.Command("qemu-img", "create", "-q", "-f", "qcow2", "-o", "data_file="+private+",data_file_raw=on", image, "1M").CombinedOutput(); err != nil {
		t.Fatalf("qemu-img create: %v: %s", err, out)
	}
	if err := os.WriteFile(private, bytes.Repeat([]byte("PRIVATE\n"), 1<<17), 0o600); err != nil {
		t.Fatal(err)
	}
	e := &Engine{serverHost: ServerHost{Images: QemuImg{}, Dir: filepath.Join(dir, "servers")}}
	err := e.copyDrive(context.Background(), "srv-0001", image, 1)
	if code(err) != protocol.CodeInvalid || !strings.Contains(fmt.Sprint(err), "keeps its data in another file") {
		t.Fatalf("a drive from an image with an external data file: %v", err)
	}
	if _, err := os.Stat(e.serverHost.drive("srv-0001", 0)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the drive was written: %v", err)
	}
}
