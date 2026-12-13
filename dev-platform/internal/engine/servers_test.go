// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

const testKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIGtest test@example"

// image writes a raw base OS image of some bytes, and returns its path.
func (w *world) image(name string, size int) string {
	w.t.Helper()
	path := filepath.Join(w.dir, name)
	if err := os.WriteFile(path, bytes.Repeat([]byte{0x5a}, size), 0o600); err != nil {
		w.t.Fatal(err)
	}
	return path
}

// spec is a server's request in a namespace, with an NVMe drive for the image and an SSD and an HDD beside it.
func (w *world) spec(namespace, name, address string) protocol.ServerSpec {
	return protocol.ServerSpec{
		Namespace: namespace,
		Name:      name,
		Image:     w.image("base.img", 4096),
		MemoryMiB: 2048,
		CPUs:      2,
		Drives: []protocol.Drive{
			{Type: protocol.DriveNVMe, CapacityGiB: 20, Model: "EXAMPLE NVME", Serial: "S0001"},
			{Type: protocol.DriveSSD, CapacityGiB: 100, Model: "EXAMPLE SSD"},
			{Type: protocol.DriveHDD, CapacityGiB: 4000},
		},
		Address: netip.MustParseAddr(address),
		SSHKeys: []string{testKey},
	}
}

func (w *world) mustServer(spec protocol.ServerSpec) protocol.Server {
	w.t.Helper()
	s, err := w.client.CreateServer(context.Background(), spec)
	if err != nil {
		w.t.Fatalf("create server %s: %v", spec.Name, err)
	}
	return s
}

func (w *world) listServers(namespace string) []protocol.Server {
	w.t.Helper()
	servers, err := w.client.Servers(context.Background(), namespace)
	if err != nil {
		w.t.Fatalf("list servers: %v", err)
	}
	return servers
}

// files lists what a server's folder holds.
func (w *world) files(id string) []string {
	entries, _ := os.ReadDir(filepath.Join(w.serverHost.Dir, id))
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// firstBytes reads the start of a file, which may be a large sparse drive.
func firstBytes(t *testing.T, path string, n int) []byte {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	head := make([]byte, n)
	if _, err := file.ReadAt(head, 0); err != nil {
		t.Fatal(err)
	}
	return head
}

func size(t *testing.T, path string) int64 {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Size()
}

func TestServerCreateListStopStartRemove(t *testing.T) {
	w := newWorld(t)
	ns := w.mustCreate("dev", "198.51.100.1/24")
	s := w.mustServer(w.spec("dev", "web-1", "198.51.100.10"))
	if s.State != protocol.ServerCreated || s.VM != protocol.VMRunning || !strings.HasPrefix(s.ID, "srv-") ||
		s.Unit != "autark8s-dev-"+s.ID+".service" || s.Gateway != netip.MustParsePrefix("198.51.100.1/24") || s.Resolver != netip.MustParseAddr("198.51.100.1") {
		t.Fatalf("created: %+v", s)
	}
	if image, _ := os.ReadFile(s.Image); !bytes.Equal(image, bytes.Repeat([]byte{0x5a}, 4096)) {
		t.Fatal("the image was changed")
	}
	dir := filepath.Join(w.serverHost.Dir, s.ID)
	if files := w.files(s.ID); !slices.Equal(files, []string{"drive0.raw", "drive1.raw", "drive2.raw", "efivars.fd", "seed.iso"}) {
		t.Fatalf("the server's folder holds %v", files)
	}
	if head := firstBytes(t, filepath.Join(dir, "drive0.raw"), 8192); size(t, filepath.Join(dir, "drive0.raw")) != 20<<30 ||
		!bytes.Equal(head[:4096], bytes.Repeat([]byte{0x5a}, 4096)) || head[4096] != 0 {
		t.Fatal("drive0 does not have its capacity, or does not start with the image")
	}
	if size(t, filepath.Join(dir, "drive2.raw")) != 4000<<30 {
		t.Fatal("drive2 does not have its capacity")
	}
	if vars, _ := os.ReadFile(filepath.Join(dir, "efivars.fd")); !bytes.Equal(vars, bytes.Repeat([]byte{0xa5}, 1024)) {
		t.Fatal("the firmware variables are not the firmware's template")
	}
	_, meta, _, _, network := readSeed(t, filepath.Join(dir, "seed.iso"))
	uplink := network["ethernets"].(map[string]any)["uplink"].(map[string]any)
	if meta["local-hostname"] != "web-1" || meta["instance-id"] != s.ID || uplink["match"].(map[string]any)["macaddress"] != s.MAC ||
		uplink["addresses"].([]any)[0] != "198.51.100.10/24" {
		t.Fatalf("the seed: %v, %v", meta, uplink)
	}
	vm, _ := w.machines.vm(unit(s.ID))
	tap := "tap,id=uplink,ifname=a8s" + strconv.Itoa(ns.Network) + "-h0,script=no,downscript=no"
	for _, want := range []string{tap, "virtio-net-pci,netdev=uplink,mac=" + s.MAC, "2048M",
		"file=" + filepath.Join(dir, "seed.iso") + ",if=none,id=seed,format=raw,readonly=on,media=cdrom",
		"file," + "id=console,path=" + filepath.Join(dir, "console.log") + ",append=on"} {
		if !slices.Contains(vm.args, want) {
			t.Fatalf("QEMU's arguments lack %q: %q", want, vm.args)
		}
	}
	if w.netd.uplinkCount() != 1 {
		t.Fatalf("the network daemon holds %d uplinks", w.netd.uplinkCount())
	}

	listed := w.listServers("")
	if len(listed) != 1 || listed[0].ID != s.ID || listed[0].Name != "web-1" || listed[0].Namespace != "dev" || listed[0].VM != protocol.VMRunning ||
		listed[0].Drives[1].Serial == "" || listed[0].Drives[0].Serial != "S0001" {
		t.Fatalf("listed: %+v", listed)
	}

	for range 2 {
		stopped, err := w.client.StopServer(context.Background(), s.ID)
		if err != nil || stopped.VM != protocol.VMStopped {
			t.Fatalf("stopped: %+v, %v", stopped, err)
		}
	}
	if w.machines.shutdowns != 1 || w.machines.kills != 0 {
		t.Fatalf("a guest that shut down when asked: %d shutdowns, %d kills", w.machines.shutdowns, w.machines.kills)
	}
	for range 2 {
		started, err := w.client.StartServer(context.Background(), s.ID)
		if err != nil || started.VM != protocol.VMRunning {
			t.Fatalf("started: %+v, %v", started, err)
		}
	}
	if again, _ := w.machines.vm(unit(s.ID)); w.machines.starts != 2 || !slices.Equal(again.args, vm.args) {
		t.Fatalf("started %d times; the second time with %q", w.machines.starts, again.args)
	}

	for range 2 {
		if err := w.client.RemoveServer(context.Background(), s.ID); err != nil {
			t.Fatalf("remove: %v", err)
		}
	}
	if _, running := w.machines.vm(unit(s.ID)); running || w.netd.uplinkCount() != 0 || len(w.listServers("")) != 0 {
		t.Fatalf("left after remove: unit %v, %d uplinks, %+v", running, w.netd.uplinkCount(), w.listServers(""))
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the server's folder is left: %v", err)
	}
	if _, err := w.client.Server(context.Background(), s.ID); code(err) != protocol.CodeNotFound {
		t.Fatalf("reading a removed server: %v", err)
	}
}

func TestStopCutsThePowerAfterTheLimit(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	s := w.mustServer(w.spec("dev", "", "198.51.100.10"))
	w.machines.ignoreShutdown = true
	began := time.Now()
	stopped, err := w.client.StopServer(context.Background(), s.ID)
	if err != nil || stopped.VM != protocol.VMStopped || w.machines.kills != 1 || time.Since(began) < w.serverHost.StopLimit {
		t.Fatalf("stopped %+v, %v, %d kills, after %s", stopped, err, w.machines.kills, time.Since(began))
	}
}

func TestAFailedServerIsListedSoAndStartsAgain(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	s := w.mustServer(w.spec("dev", "", "198.51.100.10"))
	w.machines.set(unit(s.ID), protocol.VMFailed)
	if listed := w.listServers("dev"); listed[0].VM != protocol.VMFailed {
		t.Fatalf("listed: %+v", listed[0])
	}
	started, err := w.client.StartServer(context.Background(), s.ID)
	if err != nil || started.VM != protocol.VMRunning {
		t.Fatalf("started: %+v, %v", started, err)
	}
}

func TestServersOfTwoNamespacesSideBySide(t *testing.T) {
	w := newWorld(t)
	a := w.mustCreate("a", "198.51.100.1/24")
	b := w.mustCreate("b", "203.0.113.1/24")
	sa := w.mustServer(w.spec("a", "web", "198.51.100.10"))
	sb := w.mustServer(w.spec("b", "web", "203.0.113.10"))
	if listed := w.listServers("a"); len(listed) != 1 || listed[0].ID != sa.ID {
		t.Fatalf("a's servers: %+v", listed)
	}
	if _, err := w.client.Servers(context.Background(), "c"); code(err) != protocol.CodeNotFound {
		t.Fatalf("the servers of no namespace: %v", err)
	}
	if err := w.client.RemoveNamespace(context.Background(), "a"); err != nil {
		t.Fatal(err)
	}
	if _, running := w.machines.vm(unit(sa.ID)); running || w.files(sa.ID) != nil {
		t.Fatalf("a's server is left: running %v, files %v", running, w.files(sa.ID))
	}
	if _, ok := w.netd.network(a.Network); ok {
		t.Fatal("a's network is left")
	}
	listed := w.listServers("")
	if len(listed) != 1 || listed[0].ID != sb.ID || listed[0].VM != protocol.VMRunning || len(w.files(sb.ID)) != 5 || w.netd.uplinkCount() != 1 {
		t.Fatalf("b's server after removing a: %+v, files %v, %d uplinks", listed, w.files(sb.ID), w.netd.uplinkCount())
	}
	if _, ok := w.netd.network(b.Network); !ok {
		t.Fatal("b's network is gone")
	}
}

func TestAnAddressMustBeAFreeOneOfTheNamespace(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24", "203.0.113.1/28")
	first := w.mustServer(w.spec("dev", "a", "198.51.100.10"))
	for _, c := range []struct {
		address string
		code    protocol.ErrorCode
		says    string
	}{
		{"192.0.2.10", protocol.CodeRefused, "none of namespace dev's ranges"},
		{"198.51.100.1", protocol.CodeRefused, "gateway"},
		{"203.0.113.15", protocol.CodeRefused, "broadcast"},
		{"198.51.100.10", protocol.CodeConflict, "taken by server " + first.ID},
	} {
		_, err := w.client.CreateServer(context.Background(), w.spec("dev", "", c.address))
		if code(err) != c.code || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v", c.address, err)
		}
	}
	second := w.mustServer(w.spec("dev", "", "203.0.113.2"))
	if second.Gateway != netip.MustParsePrefix("203.0.113.1/28") {
		t.Fatalf("a server in the second range has the gateway %s", second.Gateway)
	}
	if len(w.listServers("dev")) != 2 || w.machines.starts != 2 {
		t.Fatalf("refused servers were made: %+v", w.listServers("dev"))
	}
}

func TestARequestTheWorkstationCannotHoldIsRefused(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	backed := w.image("backed.qcow2", 512)
	big := filepath.Join(w.dir, "big.img")
	if err := os.Truncate(w.image("big.img", 0), 1<<30+1); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(s *protocol.ServerSpec){
		"no namespace":         func(s *protocol.ServerSpec) { s.Namespace = "nope" },
		"more memory":          func(s *protocol.ServerSpec) { s.MemoryMiB = 9000 },
		"more CPUs":            func(s *protocol.ServerSpec) { s.CPUs = 5 },
		"a small first drive":  func(s *protocol.ServerSpec) { s.Image = big; s.Drives[0].CapacityGiB = 1 },
		"a folder as image":    func(s *protocol.ServerSpec) { s.Image = w.dir },
		"a relative image":     func(s *protocol.ServerSpec) { s.Image = "base.img" },
		"a multicast MAC":      func(s *protocol.ServerSpec) { s.MAC = "01:00:5e:00:00:01" },
		"no key":               func(s *protocol.ServerSpec) { s.SSHKeys = nil },
		"a private key":        func(s *protocol.ServerSpec) { s.SSHKeys = []string{"-----BEGIN OPENSSH PRIVATE KEY-----"} },
		"two keys in one":      func(s *protocol.ServerSpec) { s.SSHKeys = []string{testKey + "\n" + testKey} },
		"a model with a tab":   func(s *protocol.ServerSpec) { s.Drives[1].Model = "EXAMPLE\tSSD" },
		"a long serial":        func(s *protocol.ServerSpec) { s.Drives[1].Serial = strings.Repeat("S", 21) },
		"a floppy":             func(s *protocol.ServerSpec) { s.Drives[1].Type = "floppy" },
		"a name with capitals": func(s *protocol.ServerSpec) { s.Name = "Web" },
		"an IPv6 resolver":     func(s *protocol.ServerSpec) { s.Resolver = netip.MustParseAddr("2001:db8::1") },
		"a backing file": func(s *protocol.ServerSpec) {
			s.Image = backed
			w.images.backing = "/home/someone/base.qcow2"
		},
		"a data file": func(s *protocol.ServerSpec) {
			s.Image = backed
			w.images.dataFile = "/home/someone/data.raw"
		},
	} {
		spec := w.spec("dev", "", "198.51.100.10")
		change(&spec)
		_, err := w.client.CreateServer(context.Background(), spec)
		w.images.backing, w.images.dataFile = "", ""
		if err == nil || source(err) != protocol.SourceEngine {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(w.listServers("")) != 0 || w.machines.starts != 0 {
		t.Fatalf("a refused request made a server: %+v", w.listServers(""))
	}
}

func TestAnImageSwappedAfterItsLastCheckIsNotCopied(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	spec := w.spec("dev", "web", "198.51.100.10")
	w.images.inspected = func(reads int) {
		if reads != 2 {
			return
		}
		swapped := filepath.Join(w.dir, "swapped.img")
		if err := os.WriteFile(swapped, bytes.Repeat([]byte{0xee}, 4096), 0o600); err != nil {
			t.Error(err)
		}
		if err := os.Rename(swapped, spec.Image); err != nil {
			t.Error(err)
		}
	}
	s := w.mustServer(spec)
	if head := firstBytes(t, filepath.Join(w.serverHost.Dir, s.ID, "drive0.raw"), 4096); !bytes.Equal(head, bytes.Repeat([]byte{0x5a}, 4096)) {
		t.Fatal("the first drive holds the file put in the image's place after its check")
	}
	if files := w.files(s.ID); slices.ContainsFunc(files, func(f string) bool { return strings.HasPrefix(f, "image") }) {
		t.Fatalf("the engine's copy of the image is left in the server's folder: %v", files)
	}
}

func TestTheImageCheckedIsTheEnginesCopyAndNotTheFileAtThePath(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	spec := w.spec("dev", "web", "198.51.100.10")
	spec.Drives[0].CapacityGiB = 1
	small := w.image("small.img", 4096)
	big := w.image("big.img", 0)
	if err := os.Truncate(big, 1<<30+1); err != nil {
		t.Fatal(err)
	}
	put := func(from string) {
		if err := copyFile(from, spec.Image+".next"); err != nil {
			t.Error(err)
		}
		if err := os.Rename(spec.Image+".next", spec.Image); err != nil {
			t.Error(err)
		}
	}
	firstRead := false
	w.images.inspected = func(reads int) {
		if reads == 1 {
			put(big)
			firstRead = true
		}
	}
	w.images.reading = func(path string) {
		if firstRead && path == spec.Image {
			put(small)
		}
	}
	_, err := w.client.CreateServer(context.Background(), spec)
	if code(err) != protocol.CodeInvalid || !strings.Contains(fmt.Sprint(err), "the image "+spec.Image+" needs a first drive of 2 GiB") {
		t.Fatalf("a create whose image grew past its drive after its first read: %v", err)
	}
	if strings.Contains(fmt.Sprint(err), w.serverHost.Dir) {
		t.Fatalf("the refusal names the engine's copy of the image: %v", err)
	}
	for _, s := range w.listServers("dev") {
		if slices.Contains(w.files(s.ID), "drive0.raw") {
			t.Fatalf("the first drive was written from an image too large for it: %v", w.files(s.ID))
		}
	}
}

func TestNoRefusalNamesTheEnginesCopyOfTheImage(t *testing.T) {
	for name, failure := range map[string]func(path string) error{
		"an engine error": func(path string) error {
			return fail(protocol.CodeInvalid, "qemu-img cannot read the image %s: bad", path)
		},
		"another error": func(path string) error { return fmt.Errorf("qemu-img info %s: %w", path, io.ErrUnexpectedEOF) },
		"a joined error": func(path string) error {
			return errors.Join(fail(protocol.CodeInvalid, "qemu-img cannot read the image %s: bad", path), fmt.Errorf("close %s: bad", path))
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.mustCreate("dev", "198.51.100.1/24")
			spec := w.spec("dev", "web", "198.51.100.10")
			w.images.failRead = func(path string) error {
				if strings.HasPrefix(path, w.serverHost.Dir) {
					return failure(path)
				}
				return nil
			}
			_, err := w.client.CreateServer(context.Background(), spec)
			if err == nil || strings.Contains(err.Error(), w.serverHost.Dir) || !strings.Contains(err.Error(), spec.Image) ||
				(name != "another error") != (code(err) == protocol.CodeInvalid) {
				t.Fatalf("a create whose copy of the image cannot be read: %v", err)
			}
		})
	}
}

func TestACreateCutWhileItsImageIsCopiedNamesTheImage(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	spec := w.spec("dev", "web", "198.51.100.10")
	w.images.stall = true
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, err := w.engine.CreateServer(ctx, spec)
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(fmt.Sprint(err), "the request ended while the image "+spec.Image+" was read") {
		t.Fatalf("a create cut while its image is copied: %v", err)
	}
}

func TestACreateWhoseServerIsMadeWhileItReadsItsImageAnswersThatServer(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	spec := w.spec("dev", "web", "198.51.100.10")
	var meanwhile protocol.Server
	w.images.reading = func(string) {
		w.images.reading = nil
		var err error
		if meanwhile, err = w.engine.CreateServer(context.Background(), spec); err != nil {
			t.Error(err)
		}
	}
	s, err := w.engine.CreateServer(context.Background(), spec)
	if err != nil || s.ID != meanwhile.ID || len(w.listServers("dev")) != 1 {
		t.Fatalf("a create whose server was made while it read its image: %+v, %v, beside %+v; listed %+v", s, err, meanwhile, w.listServers("dev"))
	}
}

func TestAPanicWhileTheLockIsReleasedLeavesTheEngineAnsweringTheNextRequest(t *testing.T) {
	for name, during := range map[string]func(w *world, spec protocol.ServerSpec, path string) bool{
		"the first read": func(_ *world, spec protocol.ServerSpec, path string) bool { return path == spec.Image },
		"the copy": func(w *world, _ protocol.ServerSpec, path string) bool {
			return strings.HasPrefix(path, w.serverHost.Dir)
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.mustCreate("dev", "198.51.100.1/24")
			spec := w.spec("dev", "web", "198.51.100.10")
			w.images.reading = func(path string) {
				if during(w, spec, path) {
					w.images.reading = nil
					panic("the image could not be read")
				}
			}
			if _, err := w.client.CreateServer(context.Background(), spec); err == nil {
				t.Fatal("the create whose read panicked answered success")
			}
			if s := w.mustServer(spec); s.State != protocol.ServerCreated {
				t.Fatalf("the create after the panic: %+v", s)
			}
		})
	}
}

func TestARepeatedCreateAnswersTheServer(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	spec := w.spec("dev", "web", "198.51.100.10")
	first := w.mustServer(spec)
	again := w.mustServer(spec)
	if again.ID != first.ID || again.MAC != first.MAC || len(w.listServers("dev")) != 1 || w.machines.starts != 1 {
		t.Fatalf("the repeat made %+v beside %+v", again, first)
	}
	spec.MemoryMiB = 4096
	if _, err := w.client.CreateServer(context.Background(), spec); code(err) != protocol.CodeConflict || !strings.Contains(err.Error(), first.ID) {
		t.Fatalf("a create with other memory under the same name: %v", err)
	}
	unnamed := w.spec("dev", "", "198.51.100.11")
	if a, b := w.mustServer(unnamed), w.mustServer(w.spec("dev", "", "198.51.100.12")); a.ID == b.ID || a.MAC == b.MAC {
		t.Fatalf("two servers share an ID or a MAC: %+v, %+v", a, b)
	}
}

func TestARepeatedCreateAnswersAtOnceWithoutReadingItsImage(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	spec := w.spec("dev", "web", "198.51.100.10")
	first := w.mustServer(spec)
	reads := 0
	w.images.reading = func(string) { reads++ }
	for _, spoil := range []struct {
		name string
		do   func() error
	}{
		{"too large", func() error { return os.Truncate(spec.Image, 21<<30) }},
		{"hung", func() error { w.images.hang = spec.Image; return nil }},
		{"missing", func() error { return os.Remove(spec.Image) }},
	} {
		name := spoil.name
		if err := spoil.do(); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		again, err := w.client.CreateServer(ctx, spec)
		cancel()
		if err != nil || again.ID != first.ID || reads != 0 {
			t.Fatalf("a repeat whose image is %s: %+v, %v, after %d reads of the image", name, again, err, reads)
		}
	}
	if len(w.listServers("dev")) != 1 {
		t.Fatalf("listed: %+v", w.listServers("dev"))
	}
}

func TestMadeMACsAreLocallyAdministered(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	s := w.mustServer(w.spec("dev", "", "198.51.100.10"))
	if !strings.HasPrefix(s.MAC, "02:") || len(s.MAC) != 17 {
		t.Fatalf("made the MAC %s", s.MAC)
	}
	spec := w.spec("dev", "", "198.51.100.11")
	spec.MAC = strings.ToUpper(s.MAC)
	if _, err := w.client.CreateServer(context.Background(), spec); code(err) != protocol.CodeConflict {
		t.Fatalf("a MAC another server holds: %v", err)
	}
}

func TestNextRequestFinishesACutOffCreate(t *testing.T) {
	for _, cut := range []string{"copy", "uplink"} {
		t.Run(cut, func(t *testing.T) {
			w := newWorld(t)
			w.mustCreate("dev", "198.51.100.1/24")
			spec := w.spec("dev", "web", "198.51.100.10")
			w.images.stall, w.netd.uplinkStall = cut == "copy", cut == "uplink"
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()
			if _, err := w.engine.CreateServer(ctx, spec); err == nil {
				t.Fatal("a cut-off create succeeded")
			}
			w.restart()
			w.images.stall = false
			w.netd.mu.Lock()
			w.netd.uplinkStall = false
			w.netd.mu.Unlock()
			listed := w.listServers("dev")
			if len(listed) != 1 || listed[0].VM != protocol.VMStopped {
				t.Fatalf("listed after the cut: %+v", listed)
			}
			if cut == "copy" && listed[0].State != protocol.ServerCreating {
				t.Fatalf("a create cut in its copy is listed as %s", listed[0].State)
			}
			s := w.mustServer(spec)
			if s.ID != listed[0].ID || s.State != protocol.ServerCreated || s.VM != protocol.VMRunning ||
				slices.Contains(w.files(s.ID), "drive0.raw.part") || size(t, filepath.Join(w.serverHost.Dir, s.ID, "drive0.raw")) != 20<<30 {
				t.Fatalf("finished: %+v, files %v", s, w.files(s.ID))
			}
		})
	}
}

func TestStartFinishesACutOffCreateOfAServerWithoutAName(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	w.images.stall = true
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := w.engine.CreateServer(ctx, w.spec("dev", "", "198.51.100.10")); err == nil {
		t.Fatal("a cut-off create succeeded")
	}
	w.images.stall = false
	id := w.listServers("dev")[0].ID
	s, err := w.client.StartServer(context.Background(), id)
	if err != nil || s.State != protocol.ServerCreated || s.VM != protocol.VMRunning {
		t.Fatalf("started: %+v, %v", s, err)
	}
}

func TestNextRemoveFinishesACutOffRemove(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	spec := w.spec("dev", "web", "198.51.100.10")
	s := w.mustServer(spec)
	w.netd.uplinkRemoveFailure = &protocol.Error{Code: protocol.CodeInternal, Message: "ip: failed"}
	err := w.client.RemoveServer(context.Background(), s.ID)
	if source(err) != protocol.SourceNetd {
		t.Fatalf("a remove the network daemon failed: %v", err)
	}
	w.restart()
	listed := w.listServers("")
	if len(listed) != 1 || listed[0].State != protocol.ServerRemoving || listed[0].VM != protocol.VMStopped {
		t.Fatalf("listed after the cut: %+v", listed)
	}
	if _, err := w.client.CreateServer(context.Background(), spec); code(err) != protocol.CodeConflict {
		t.Fatalf("a create of a server being removed: %v", err)
	}
	if _, err := w.client.StartServer(context.Background(), s.ID); code(err) != protocol.CodeConflict {
		t.Fatalf("a start of a server being removed: %v", err)
	}
	if err := w.client.RemoveServer(context.Background(), s.ID); err != nil {
		t.Fatal(err)
	}
	if len(w.listServers("")) != 0 || w.netd.uplinkCount() != 0 || w.files(s.ID) != nil {
		t.Fatalf("left: %+v, %d uplinks, files %v", w.listServers(""), w.netd.uplinkCount(), w.files(s.ID))
	}
}

func TestANewEngineSeesTheServersRunning(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	s := w.mustServer(w.spec("dev", "web", "198.51.100.10"))
	w.restart()
	listed := w.listServers("dev")
	if len(listed) != 1 || listed[0].ID != s.ID || listed[0].VM != protocol.VMRunning || listed[0].MAC != s.MAC ||
		!slices.Equal(listed[0].Drives, s.Drives) || !slices.Equal(listed[0].SSHKeys, s.SSHKeys) {
		t.Fatalf("the new engine lists %+v", listed)
	}
}

func TestStartAfterARebootMakesTheNetworkAgain(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	s := w.mustServer(w.spec("dev", "web", "198.51.100.10"))
	w.netd.reboot()
	w.machines.reboot()
	w.restart()
	if listed := w.listServers("dev"); listed[0].VM != protocol.VMStopped {
		t.Fatalf("listed after a reboot: %+v", listed[0])
	}
	started, err := w.client.StartServer(context.Background(), s.ID)
	if err != nil || started.VM != protocol.VMRunning || len(w.netd.mine()) != 1 || w.netd.uplinkCount() != 1 {
		t.Fatalf("started: %+v, %v; networks %v, %d uplinks", started, err, w.netd.mine(), w.netd.uplinkCount())
	}
}

func TestRemovingANamespaceWhoseServerCannotBeRemovedKeepsIt(t *testing.T) {
	w := newWorld(t)
	ns := w.mustCreate("dev", "198.51.100.1/24")
	w.mustServer(w.spec("dev", "web", "198.51.100.10"))
	w.netd.uplinkRemoveFailure = &protocol.Error{Code: protocol.CodeInternal, Message: "ip: failed"}
	if err := w.client.RemoveNamespace(context.Background(), "dev"); err == nil {
		t.Fatal("the namespace was removed")
	}
	if _, ok := w.netd.network(ns.Network); !ok || len(w.list()) != 1 {
		t.Fatal("the network or the namespace went before its server")
	}
	if err := w.client.RemoveNamespace(context.Background(), "dev"); err != nil || len(w.list()) != 0 || len(w.listServers("")) != 0 {
		t.Fatalf("removed again: %v", err)
	}
}

func TestAGuestThatCannotBeAskedHasItsPowerCut(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	a := w.mustServer(w.spec("dev", "", "198.51.100.10"))
	b := w.mustServer(w.spec("dev", "", "198.51.100.11"))
	w.machines.shutdownFailure = errors.New("the VM's QMP socket sent no greeting")
	stopped, err := w.client.StopServer(context.Background(), a.ID)
	if err != nil || stopped.VM != protocol.VMStopped || w.machines.kills != 1 {
		t.Fatalf("stopped %+v, %v, %d kills", stopped, err, w.machines.kills)
	}
	if err := w.client.RemoveNamespace(context.Background(), "dev"); err != nil || len(w.listServers("")) != 0 {
		t.Fatalf("removing the namespace: %v", err)
	}
	if _, running := w.machines.vm(unit(b.ID)); running {
		t.Fatal("b's VM is left")
	}
}

func TestTheSameRequestAgainAnswersTheServer(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	unnamed := w.spec("dev", "", "198.51.100.10")
	first := w.mustServer(unnamed)
	if err := os.Remove(unnamed.Image); err != nil {
		t.Fatal(err)
	}
	again := w.mustServer(unnamed)
	if again.ID != first.ID || len(w.listServers("dev")) != 1 {
		t.Fatalf("the same unnamed request again made %+v beside %+v", again, first)
	}
	other := w.spec("dev", "", "198.51.100.10")
	other.CPUs = 1
	if _, err := w.client.CreateServer(context.Background(), other); code(err) != protocol.CodeConflict || !strings.Contains(err.Error(), "taken by server "+first.ID) {
		t.Fatalf("another request for the address: %v", err)
	}
	named := other
	named.Name, named.CPUs = "web", 2
	if _, err := w.client.CreateServer(context.Background(), named); code(err) != protocol.CodeConflict || !strings.Contains(err.Error(), first.ID) {
		t.Fatalf("a named request for the address: %v", err)
	}
}

func TestNoServerInANamespaceStillBeingCreated(t *testing.T) {
	w := newWorld(t)
	w.netd.stall = true
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := w.engine.Create(ctx, "dev", protocol.NamespaceSpec{Gateways: prefixes("198.51.100.1/24")}); err == nil {
		t.Fatal("a create the network daemon never answered succeeded")
	}
	w.restart()
	w.netd.mu.Lock()
	w.netd.stall = false
	w.netd.mu.Unlock()
	_, err := w.client.CreateServer(context.Background(), w.spec("dev", "", "198.51.100.10"))
	if code(err) != protocol.CodeConflict || !strings.Contains(err.Error(), "namespace up dev") {
		t.Fatalf("a server in a namespace being created: %v", err)
	}
	if _, err := w.client.MakeNetwork(context.Background(), "dev"); err != nil {
		t.Fatal(err)
	}
	w.mustServer(w.spec("dev", "", "198.51.100.10"))
}

func TestAfterARebootOnANumberAnotherUserTookTheServerMoves(t *testing.T) {
	w := newWorld(t)
	ns := w.mustCreate("dev", "198.51.100.1/24")
	moving := w.mustServer(w.spec("dev", "moving", "198.51.100.10"))
	removed := w.mustServer(w.spec("dev", "removed", "198.51.100.11"))
	w.netd.reboot()
	w.machines.reboot()
	w.netd.set(ns.Network, fakeNetwork{owner: other})
	w.restart()
	if err := w.client.RemoveServer(context.Background(), removed.ID); err != nil {
		t.Fatalf("removing a server whose network number another user holds: %v", err)
	}
	started, err := w.client.StartServer(context.Background(), moving.ID)
	if err != nil {
		t.Fatal(err)
	}
	moved := w.list()[0].Network
	tap := "a8s" + strconv.Itoa(moved) + "-h0"
	vm, _ := w.machines.vm(unit(moving.ID))
	if moved == ns.Network || started.Uplink != tap || !w.machines.holds(tap) || !slices.Contains(vm.args, "tap,id=uplink,ifname="+tap+",script=no,downscript=no") {
		t.Fatalf("after the move from network %d: %+v on network %d, QEMU's arguments %q", ns.Network, started, moved, vm.args)
	}
}

func TestOtherRequestsGoOnWhileAnImageIsCopied(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	w.images.stall, w.images.release = true, make(chan struct{})
	slow := w.spec("dev", "slow", "198.51.100.10")
	done := make(chan error, 1)
	go func() {
		_, err := w.client.CreateServer(context.Background(), slow)
		done <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for len(w.listServers("dev")) == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if listed := w.listServers("dev"); len(listed) != 1 || listed[0].State != protocol.ServerCreating {
		t.Fatalf("listed while copying: %+v", listed)
	}
	ctx, cancel := within()
	defer cancel()
	if _, err := w.client.CreateServer(ctx, slow); code(err) != protocol.CodeConflict || !strings.Contains(err.Error(), "still copying") {
		t.Fatalf("the same create while copying: %v", err)
	}
	if _, err := w.client.Namespaces(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := w.client.RemoveNamespace(context.Background(), "nope"); err != nil {
		t.Fatalf("a change while copying: %v", err)
	}
	close(w.images.release)
	if err := <-done; err != nil {
		t.Fatalf("the create after its copy: %v", err)
	}
	if listed := w.listServers("dev"); listed[0].State != protocol.ServerCreated || listed[0].VM != protocol.VMRunning {
		t.Fatalf("listed after the copy: %+v", listed)
	}
}

func TestResetResetsTheVMInPlaceWithoutAskingTheGuest(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	a := w.mustServer(w.spec("dev", "", "198.51.100.10"))
	b := w.mustServer(w.spec("dev", "", "198.51.100.11"))
	before, _ := w.machines.vm(unit(a.ID))
	for range 2 {
		reset, err := w.client.ResetServer(context.Background(), a.ID)
		if err != nil || reset.VM != protocol.VMRunning {
			t.Fatalf("reset: %+v, %v", reset, err)
		}
	}
	after, _ := w.machines.vm(unit(a.ID))
	if after.resets != 2 || w.machines.shutdowns != 0 || w.machines.kills != 0 || w.machines.starts != 2 || !slices.Equal(after.args, before.args) {
		t.Fatalf("a: %d resets, %d shutdowns, %d kills, %d starts", after.resets, w.machines.shutdowns, w.machines.kills, w.machines.starts)
	}
	if other, running := w.machines.vm(unit(b.ID)); !running || other.resets != 0 {
		t.Fatalf("b: running %v, %d resets", running, other.resets)
	}
}

func TestAResetWhoseQMPSocketDoesNotAnswerCutsThePowerAndStartsAgain(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	a := w.mustServer(w.spec("dev", "", "198.51.100.10"))
	b := w.mustServer(w.spec("dev", "", "198.51.100.11"))
	before, _ := w.machines.vm(unit(a.ID))
	w.machines.resetFailure = errors.New("the VM's QMP socket sent no greeting")
	reset, err := w.client.ResetServer(context.Background(), a.ID)
	if err != nil || reset.VM != protocol.VMRunning {
		t.Fatalf("reset: %+v, %v", reset, err)
	}
	after, _ := w.machines.vm(unit(a.ID))
	if w.machines.shutdowns != 0 || w.machines.kills != 1 || w.machines.starts != 3 || !slices.Equal(after.args, before.args) || w.netd.uplinkCount() != 2 {
		t.Fatalf("%d shutdowns, %d kills, %d starts, %d uplinks; args %q", w.machines.shutdowns, w.machines.kills, w.machines.starts, w.netd.uplinkCount(), after.args)
	}
	if _, running := w.machines.vm(unit(b.ID)); !running {
		t.Fatal("b stopped")
	}
}

func TestAResetOfAServerThatDoesNotRunIsRefused(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	stopped := w.mustServer(w.spec("dev", "", "198.51.100.10"))
	failed := w.mustServer(w.spec("dev", "", "198.51.100.11"))
	if _, err := w.client.StopServer(context.Background(), stopped.ID); err != nil {
		t.Fatal(err)
	}
	w.machines.set(unit(failed.ID), protocol.VMFailed)
	for _, s := range []protocol.Server{stopped, failed} {
		_, err := w.client.ResetServer(context.Background(), s.ID)
		if code(err) != protocol.CodeConflict || !strings.Contains(err.Error(), "start it with autark8s-dev server start "+s.ID) {
			t.Fatalf("a reset of %s: %v", s.ID, err)
		}
	}
	if after, _ := w.client.Server(context.Background(), stopped.ID); w.machines.starts != 2 || w.machines.kills != 0 || after.VM != protocol.VMStopped {
		t.Fatalf("%d starts, %d kills, %s", w.machines.starts, w.machines.kills, after.VM)
	}
	if _, err := w.client.ResetServer(context.Background(), "srv-0000"); code(err) != protocol.CodeNotFound {
		t.Fatalf("a reset of a server not recorded: %v", err)
	}
}

func TestAResetOfAServerBeingCreatedOrRemovedIsRefused(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	w.images.stall = true
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := w.engine.CreateServer(ctx, w.spec("dev", "", "198.51.100.10")); err == nil {
		t.Fatal("a cut-off create succeeded")
	}
	w.images.stall = false
	creating := w.listServers("dev")[0].ID
	if _, err := w.client.ResetServer(context.Background(), creating); code(err) != protocol.CodeConflict ||
		!strings.Contains(err.Error(), "run autark8s-dev server start "+creating+" to finish it") {
		t.Fatalf("a reset of a server being created: %v", err)
	}
	removing := w.mustServer(w.spec("dev", "", "198.51.100.11"))
	w.netd.uplinkRemoveFailure = &protocol.Error{Code: protocol.CodeInternal, Message: "ip: failed"}
	if err := w.client.RemoveServer(context.Background(), removing.ID); err == nil {
		t.Fatal("a remove the network daemon failed succeeded")
	}
	if _, err := w.client.ResetServer(context.Background(), removing.ID); code(err) != protocol.CodeConflict ||
		!strings.Contains(err.Error(), "remove it again to finish") {
		t.Fatalf("a reset of a server being removed: %v", err)
	}
}

func TestAResetOfAStartingServerResetsIt(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	s := w.mustServer(w.spec("dev", "", "198.51.100.10"))
	w.machines.set(unit(s.ID), protocol.VMStarting)
	reset, err := w.client.ResetServer(context.Background(), s.ID)
	if err != nil || reset.VM != protocol.VMRunning || w.machines.kills != 1 || w.machines.starts != 2 {
		t.Fatalf("reset: %+v, %v, %d kills, %d starts", reset, err, w.machines.kills, w.machines.starts)
	}
}

func TestAResetOfAStoppingServerSaysToWaitForTheStop(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	s := w.mustServer(w.spec("dev", "", "198.51.100.10"))
	w.machines.set(unit(s.ID), protocol.VMStopping)
	_, err := w.client.ResetServer(context.Background(), s.ID)
	if code(err) != protocol.CodeConflict || !strings.Contains(err.Error(), "once it has stopped, start it with autark8s-dev server start "+s.ID) {
		t.Fatalf("a reset of a stopping server: %v", err)
	}
	if w.machines.kills != 0 || w.machines.starts != 1 {
		t.Fatalf("%d kills, %d starts", w.machines.kills, w.machines.starts)
	}
}

// notRegular makes a FIFO, a link to it and a socket, and names a device and a folder: paths that are not a regular file.
func notRegular(t *testing.T) map[string]string {
	t.Helper()
	fifo := filepath.Join(t.TempDir(), "image.fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "image.link")
	if err := os.Symlink(fifo, link); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(socketDir(t), "image.sock")
	listener, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	return map[string]string{"a FIFO": fifo, "a link to a FIFO": link, "a socket": sock, "a device": "/dev/null", "a folder": t.TempDir()}
}

func TestACreateRefusesAnImageThatIsNotARegularFileBeforeReadingIt(t *testing.T) {
	for kind, path := range notRegular(t) {
		t.Run(kind, func(t *testing.T) {
			w := newWorld(t)
			w.mustCreate("dev", "198.51.100.1/24")
			w.images.inspected = func(int) {}
			spec := w.spec("dev", "web", "198.51.100.10")
			spec.Image = path
			if _, err := w.client.CreateServer(context.Background(), spec); code(err) != protocol.CodeInvalid {
				t.Fatalf("a create from %s: %v", kind, err)
			}
			if w.images.reads != 0 {
				t.Fatalf("the image was read %d times", w.images.reads)
			}
		})
	}
}

func TestACreateWhoseImageIsNeverReadHoldsUpOnlyItself(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	slow := w.spec("dev", "slow", "198.51.100.10")
	slow.Image = w.image("slow.img", 4096)
	w.images.hang, w.images.hung = slow.Image, make(chan string, 1)
	ctx, leave := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := w.engine.CreateServer(ctx, slow)
		done <- err
	}()
	defer leave()
	<-w.images.hung
	beside := make(chan error, 1)
	go func() {
		_, err := w.engine.CreateServer(context.Background(), w.spec("dev", "web", "198.51.100.11"))
		beside <- err
	}()
	select {
	case err := <-beside:
		if err != nil {
			t.Fatalf("a create beside one whose image is never read: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a create waited on one whose image is never read")
	}
	repeated, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := w.engine.CreateServer(repeated, w.spec("dev", "web", "198.51.100.11")); err != nil {
		t.Fatalf("a repeated create beside one whose image is never read: %v", err)
	}
	leave()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || !strings.Contains(fmt.Sprint(err), slow.Image) {
			t.Fatalf("the create whose image is never read, once its request ended: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the create whose image is never read did not end with its request")
	}
	if listed := w.listServers(""); len(listed) != 1 || listed[0].Name != "web" {
		t.Fatalf("listed: %+v", listed)
	}
}

func TestTheRequestsThatMayCopyAnImageWorkLongest(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	ctx := context.Background()
	near := func(call string, want time.Duration) {
		t.Helper()
		if left := w.machines.left[call]; left > want || left < want-time.Minute {
			t.Errorf("the %s had %v left, want about %v", call, left, want)
		}
	}
	s := w.mustServer(w.spec("dev", "web-1", "198.51.100.10"))
	near("start", copyTimeout)
	if _, err := w.client.StopServer(ctx, s.ID); err != nil {
		t.Fatal(err)
	}
	near("shutdown", requestTimeout)
	w.machines.left = nil
	if _, err := w.client.StartServer(ctx, s.ID); err != nil {
		t.Fatal(err)
	}
	near("start", copyTimeout)
}
