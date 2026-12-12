// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

// newVMs is the VM module over the fake of systemd and QEMU, with servers' files in a test's folder, and a running VM
// for each ID given.
func newVMs(t *testing.T, stopLimit time.Duration, running ...string) (vms, *fakeMachines) {
	t.Helper()
	dir := t.TempDir()
	machines := &fakeMachines{vms: map[string]*fakeVM{}}
	for _, id := range running {
		machines.vms[unit(id)] = &fakeVM{state: protocol.VMRunning}
	}
	firmware := Firmware{Code: filepath.Join(dir, "OVMF_CODE.fd"), Vars: filepath.Join(dir, "OVMF_VARS.fd")}
	for path, size := range map[string]int{firmware.Code: 4096, firmware.Vars: 1024} {
		if err := os.WriteFile(path, make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	files := serverFiles{dir: filepath.Join(dir, "servers"), runtime: filepath.Join(dir, "run")}
	return vms{machines: machines, files: files, firmware: []Firmware{firmware}, stopLimit: stopLimit}, machines
}

func TestAStopWithinTheLimitAsksTheGuestAndCutsNoPower(t *testing.T) {
	v, m := newVMs(t, 2*time.Second, "srv-0001")
	began := time.Now()
	if err := v.Stop(context.Background(), []string{"srv-0001"}); err != nil {
		t.Fatal(err)
	}
	if _, running := m.vm(unit("srv-0001")); running || m.shutdowns != 1 || m.kills != 0 || time.Since(began) >= v.stopLimit {
		t.Fatalf("running %v, %d shutdowns, %d kills, after %s", running, m.shutdowns, m.kills, time.Since(began))
	}
}

func TestAStopReturnsOnlyOnceTheGuestHasShutDown(t *testing.T) {
	v, m := newVMs(t, 2*time.Second, "srv-0001")
	m.ignoreShutdown = true
	const shutsDownAfter = 400 * time.Millisecond
	go func() {
		time.Sleep(shutsDownAfter)
		m.mu.Lock()
		defer m.mu.Unlock()
		delete(m.vms, unit("srv-0001"))
	}()
	began := time.Now()
	if err := v.Stop(context.Background(), []string{"srv-0001"}); err != nil {
		t.Fatal(err)
	}
	took := time.Since(began)
	if _, running := m.vm(unit("srv-0001")); running || m.kills != 0 || took < shutsDownAfter || took >= v.stopLimit {
		t.Fatalf("running %v, %d kills, after %s", running, m.kills, took)
	}
}

func TestAStopAtTheLimitCutsThePower(t *testing.T) {
	v, m := newVMs(t, 300*time.Millisecond, "srv-0001", "srv-0002")
	m.ignoreShutdown = true
	began := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), v.stopLimit)
	defer cancel()
	if err := v.Stop(ctx, []string{"srv-0001", "srv-0002"}); err != nil {
		t.Fatal(err)
	}
	took := time.Since(began)
	_, first := m.vm(unit("srv-0001"))
	_, second := m.vm(unit("srv-0002"))
	if first || second || m.shutdowns != 2 || m.kills != 2 || took < v.stopLimit-50*time.Millisecond || took > v.stopLimit+time.Second {
		t.Fatalf("running %v %v, %d shutdowns, %d kills, after %s", first, second, m.shutdowns, m.kills, took)
	}
	if left := m.left["kill"]; left < killTimeout-5*time.Second || left > killTimeout {
		t.Fatalf("the power cut had %s", left)
	}
}

func TestAStopWhoseQMPSocketDoesNotAnswerCutsThePowerAtOnce(t *testing.T) {
	v, m := newVMs(t, 2*time.Second, "srv-0001")
	m.shutdownFailure = errors.New("the VM's QMP socket sent no greeting")
	began := time.Now()
	if err := v.Stop(context.Background(), []string{"srv-0001"}); err != nil {
		t.Fatal(err)
	}
	if _, running := m.vm(unit("srv-0001")); running || m.kills != 1 || time.Since(began) >= v.stopLimit {
		t.Fatalf("running %v, %d kills, after %s", running, m.kills, time.Since(began))
	}
}

func TestAStopOfAUnitThatIsGoneAsksAndCutsNothing(t *testing.T) {
	v, m := newVMs(t, 2*time.Second)
	if err := v.Stop(context.Background(), []string{"srv-0001"}); err != nil {
		t.Fatal(err)
	}
	if m.shutdowns != 0 || m.kills != 0 {
		t.Fatalf("%d shutdowns, %d kills", m.shutdowns, m.kills)
	}
}

func TestAStopForgetsAFailedUnitWithoutAskingItsGuest(t *testing.T) {
	v, m := newVMs(t, 2*time.Second, "srv-0001")
	m.set(unit("srv-0001"), protocol.VMFailed)
	if err := v.Stop(context.Background(), []string{"srv-0001"}); err != nil {
		t.Fatal(err)
	}
	if _, held := m.vm(unit("srv-0001")); held || m.shutdowns != 0 || m.kills != 1 {
		t.Fatalf("held %v, %d shutdowns, %d kills", held, m.shutdowns, m.kills)
	}
}

func TestAStopWhoseRequestEndsCutsThePowerAtOnce(t *testing.T) {
	v, m := newVMs(t, 5*time.Second, "srv-0001")
	m.ignoreShutdown = true
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)
	began := time.Now()
	if err := v.Stop(ctx, []string{"srv-0001"}); err != nil {
		t.Fatal(err)
	}
	if _, running := m.vm(unit("srv-0001")); running || m.kills != 1 || time.Since(began) > 2*time.Second {
		t.Fatalf("running %v, %d kills, after %s", running, m.kills, time.Since(began))
	}
	if left := m.left["kill"]; left < killTimeout-5*time.Second {
		t.Fatalf("the power cut had %s", left)
	}
}

func TestAResetResetsInPlaceAndStartsNothing(t *testing.T) {
	v, m := newVMs(t, time.Second, "srv-0001")
	err := v.Reset(context.Background(), "srv-0001", func(context.Context) error {
		t.Fatal("started again")
		return nil
	})
	vm, running := m.vm(unit("srv-0001"))
	if err != nil || !running || vm.resets != 1 || m.kills != 0 {
		t.Fatalf("%v: running %v, %d resets, %d kills", err, running, vm.resets, m.kills)
	}
}

func TestAResetThatFailsInPlaceCutsThePowerThenStartsAgain(t *testing.T) {
	v, m := newVMs(t, time.Second, "srv-0001")
	m.resetFailure = errors.New("the VM's QMP socket: connect: no such file or directory")
	startErr := errors.New("started again")
	starts := 0
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := v.Reset(ctx, "srv-0001", func(context.Context) error {
		starts++
		if _, running := m.vm(unit("srv-0001")); running || m.kills != 1 {
			t.Fatalf("started again with the VM running %v after %d kills", running, m.kills)
		}
		return startErr
	})
	if !errors.Is(err, startErr) || starts != 1 {
		t.Fatalf("%v after %d starts", err, starts)
	}
	if left := m.left["kill"]; left < killTimeout-5*time.Second {
		t.Fatalf("the power cut had %s", left)
	}
}

func TestAStartRunsTheVMOnTheServersFiles(t *testing.T) {
	v, m := newVMs(t, time.Second)
	spec := protocol.ServerSpec{MemoryMiB: 1024, CPUs: 1, MAC: "02:00:00:00:00:01", Drives: []protocol.Drive{{Type: protocol.DriveNVMe, CapacityGiB: 1}}}
	err := v.Start(context.Background(), "srv-0001", spec, "a8s7h0")
	if code(err) != protocol.CodeConflict || !strings.Contains(err.Error(), "server srv-0001 lacks its firmware variables") {
		t.Fatalf("a start without firmware variables: %v", err)
	}
	if err := os.MkdirAll(v.files.folder("srv-0001"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(v.files.vars("srv-0001"), make([]byte, 1024), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := v.Start(context.Background(), "srv-0001", spec, "a8s7h0"); err != nil {
		t.Fatal(err)
	}
	vm, running := m.vm(unit("srv-0001"))
	qmp := filepath.Join(filepath.Dir(v.files.dir), "run", "srv-0001.qmp")
	if !running || !slices.Contains(vm.args, "unix:"+qmp+",server=on,wait=off") ||
		!slices.Contains(vm.args, "tap,id=uplink,ifname=a8s7h0,script=no,downscript=no") {
		t.Fatalf("running %v with %q", running, vm.args)
	}
	states, err := v.States(context.Background(), []string{"srv-0001", "srv-0002"})
	if err != nil || states["srv-0001"] != protocol.VMRunning || states["srv-0002"] != protocol.VMStopped {
		t.Fatalf("%v: %v", err, states)
	}
}

func TestAStopCutsEveryUnitsPowerThoughOneCutFails(t *testing.T) {
	v, m := newVMs(t, 300*time.Millisecond, "srv-0001", "srv-0002", "srv-0003")
	m.ignoreShutdown = true
	m.killFailure = map[string]error{unit("srv-0002"): fail(protocol.CodeInternal, "systemctl --user stop %s: exit status 1", unit("srv-0002"))}
	err := v.Stop(context.Background(), []string{"srv-0001", "srv-0002", "srv-0003"})
	var failure *protocol.Error
	if !errors.As(err, &failure) || failure.Code != protocol.CodeInternal || failure.Message != "systemctl --user stop autark8s-dev-srv-0002.service: exit status 1" {
		t.Fatalf("the stop answered %v", err)
	}
	_, first := m.vm(unit("srv-0001"))
	_, third := m.vm(unit("srv-0003"))
	if first || third || m.kills != 3 {
		t.Fatalf("running %v %v after %d kills", first, third, m.kills)
	}
}

func TestRemovingAServersFilesRemovesItsFolderAndQMPSocketAndNothingElse(t *testing.T) {
	v, _ := newVMs(t, time.Second)
	kept := []string{v.files.vars("srv-0002"), v.files.qmp("srv-0002"), filepath.Join(v.files.runtime, "engine.sock")}
	for _, path := range append([]string{v.files.vars("srv-0001"), v.files.seed("srv-0001"), v.files.qmp("srv-0001")}, kept...) {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := v.files.remove("srv-0001"); err != nil {
			t.Fatal(err)
		}
	}
	for _, gone := range []string{filepath.Join(v.files.dir, "srv-0001"), filepath.Join(v.files.runtime, "srv-0001.qmp")} {
		if _, err := os.Stat(gone); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s is left: %v", gone, err)
		}
	}
	for _, path := range kept {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("%s was touched: %v", path, err)
		}
	}
}
