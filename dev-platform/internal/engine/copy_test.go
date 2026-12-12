// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package engine

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/a-h-i/autark8s/dev-platform/internal/serve"
	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

// stallCopies makes each image copy stop part-way until release is closed.
func (w *world) stallCopies() {
	w.images.stall, w.images.release, w.images.stalled = true, make(chan struct{}), make(chan string, 4)
}

// awaitCopy waits until a copy has stopped part-way, and returns the file it is writing.
func (w *world) awaitCopy() string {
	w.t.Helper()
	select {
	case to := <-w.images.stalled:
		return to
	case <-time.After(5 * time.Second):
		w.t.Fatal("no image copy began")
		return ""
	}
}

// copying sends a create on its way through client, and returns once its image copy has stopped part-way: the
// server's ID, and the create's answer to come.
func (w *world) copying(client *protocol.EngineClient, ctx context.Context, spec protocol.ServerSpec) (string, <-chan error) {
	w.t.Helper()
	done := make(chan error, 1)
	go func() {
		_, err := client.CreateServer(ctx, spec)
		done <- err
	}()
	part := w.awaitCopy()
	return filepath.Base(filepath.Dir(part)), done
}

// answer waits for a request's answer.
func (w *world) answer(done <-chan error) error {
	w.t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		w.t.Fatal("no answer")
		return nil
	}
}

// awaitRunning asks a server's VM state until it runs.
func (w *world) awaitRunning(id string) protocol.Server {
	w.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		s, err := w.client.Server(context.Background(), id)
		if err == nil && s.State == protocol.ServerCreated && s.VM == protocol.VMRunning {
			return s
		}
		if time.Now().After(deadline) {
			w.t.Fatalf("server %s does not run: %+v, %v", id, s, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// within bounds a request that must not wait for the copy.
func within() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 3*time.Second)
}

func TestTheSameCreateWhileItsImageIsCopiedIsRefused(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	w.stallCopies()
	spec := w.spec("dev", "slow", "198.51.100.10")
	id, done := w.copying(w.client, context.Background(), spec)
	ctx, cancel := within()
	defer cancel()
	if _, err := w.client.CreateServer(ctx, spec); code(err) != protocol.CodeConflict ||
		!strings.Contains(err.Error(), "server "+id+" is still copying its image for another request: it is listed as creating until then") {
		t.Fatalf("the same create while copying: %v", err)
	}
	other := spec
	other.CPUs = 4
	if _, err := w.client.CreateServer(ctx, other); code(err) != protocol.CodeConflict || !strings.Contains(err.Error(), "made with another request") {
		t.Fatalf("another create of the name while copying: %v", err)
	}
	close(w.images.release)
	if err := w.answer(done); err != nil {
		t.Fatal(err)
	}
	w.awaitRunning(id)
	if w.machines.starts != 1 {
		t.Fatalf("%d starts", w.machines.starts)
	}
}

func TestAStartWhileTheImageIsCopiedIsRefused(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	w.stallCopies()
	id, done := w.copying(w.client, context.Background(), w.spec("dev", "slow", "198.51.100.10"))
	ctx, cancel := within()
	defer cancel()
	if _, err := w.client.StartServer(ctx, id); code(err) != protocol.CodeConflict || !strings.Contains(err.Error(), "still copying its image") {
		t.Fatalf("a start while copying: %v", err)
	}
	close(w.images.release)
	if err := w.answer(done); err != nil {
		t.Fatal(err)
	}
	w.awaitRunning(id)
}

func TestAStopWhileTheImageIsCopiedAnswersAndTheCreateStillStartsTheServer(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	w.stallCopies()
	id, done := w.copying(w.client, context.Background(), w.spec("dev", "slow", "198.51.100.10"))
	ctx, cancel := within()
	defer cancel()
	stopped, err := w.client.StopServer(ctx, id)
	if err != nil || stopped.State != protocol.ServerCreating || stopped.VM != protocol.VMStopped {
		t.Fatalf("a stop while copying: %+v, %v", stopped, err)
	}
	close(w.images.release)
	if err := w.answer(done); err != nil {
		t.Fatal(err)
	}
	w.awaitRunning(id)
}

func TestAResetWhileTheImageIsCopiedIsRefused(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	w.stallCopies()
	id, done := w.copying(w.client, context.Background(), w.spec("dev", "slow", "198.51.100.10"))
	ctx, cancel := within()
	defer cancel()
	if _, err := w.client.ResetServer(ctx, id); code(err) != protocol.CodeConflict || !strings.Contains(err.Error(), "is still being created") {
		t.Fatalf("a reset while copying: %v", err)
	}
	close(w.images.release)
	if err := w.answer(done); err != nil {
		t.Fatal(err)
	}
	w.awaitRunning(id)
}

// assertNothingOf fails when anything of a server is left: its record, folder, VM or uplink.
func (w *world) assertNothingOf(id string) {
	w.t.Helper()
	if _, err := os.Stat(w.engine.files.folder(id)); !errors.Is(err, os.ErrNotExist) {
		w.t.Fatalf("server %s's folder: %v, holding %q", id, err, w.files(id))
	}
	if listed := w.listServers(""); len(listed) != 0 {
		w.t.Fatalf("servers left: %+v", listed)
	}
	if w.machines.starts != 0 || w.netd.uplinkCount() != 0 {
		w.t.Fatalf("%d starts, %d uplinks", w.machines.starts, w.netd.uplinkCount())
	}
}

func TestAServerRemovedWhileItsImageIsCopiedLeavesNothing(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	w.stallCopies()
	id, done := w.copying(w.client, context.Background(), w.spec("dev", "slow", "198.51.100.10"))
	if names := w.files(id); len(names) == 0 {
		t.Fatal("no half-copied drive")
	}
	ctx, cancel := within()
	defer cancel()
	if err := w.client.RemoveServer(ctx, id); err != nil {
		t.Fatal(err)
	}
	close(w.images.release)
	if err := w.answer(done); code(err) != protocol.CodeConflict || !strings.Contains(err.Error(), "server "+id+" was removed while its image was copied") {
		t.Fatalf("the create of a server removed meanwhile: %v", err)
	}
	w.assertNothingOf(id)
}

func TestAServerRemovedBeforeItsCopyMakesItsFolderLeavesNothing(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	w.stallCopies()
	w.images.remakeFolder = true
	id, done := w.copying(w.client, context.Background(), w.spec("dev", "slow", "198.51.100.10"))
	ctx, cancel := within()
	defer cancel()
	if err := w.client.RemoveServer(ctx, id); err != nil {
		t.Fatal(err)
	}
	close(w.images.release)
	if err := w.answer(done); code(err) != protocol.CodeConflict || !strings.Contains(err.Error(), "server "+id+" was removed while its image was copied") {
		t.Fatalf("the create of a server removed meanwhile: %v", err)
	}
	w.assertNothingOf(id)
}

func TestANamespaceRemovedWhileAServersImageIsCopiedLeavesNothing(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	w.stallCopies()
	id, done := w.copying(w.client, context.Background(), w.spec("dev", "slow", "198.51.100.10"))
	ctx, cancel := within()
	defer cancel()
	if err := w.client.RemoveNamespace(ctx, "dev"); err != nil {
		t.Fatal(err)
	}
	close(w.images.release)
	if err := w.answer(done); code(err) != protocol.CodeConflict || !strings.Contains(err.Error(), "was removed while its image was copied") {
		t.Fatalf("the create in a namespace removed meanwhile: %v", err)
	}
	w.assertNothingOf(id)
	if len(w.list()) != 0 || len(w.netd.mine()) != 0 {
		t.Fatalf("namespaces %+v, networks %v", w.list(), w.netd.mine())
	}
}

func TestAServerWhoseNetworkMovedWhileItsImageWasCopiedStartsOnTheNewNetwork(t *testing.T) {
	w := newWorld(t)
	before := w.mustCreate("dev", "198.51.100.1/24").Network
	w.stallCopies()
	id, done := w.copying(w.client, context.Background(), w.spec("dev", "slow", "198.51.100.10"))
	w.netd.reboot()
	w.netd.set(before, fakeNetwork{owner: other})
	ctx, cancel := within()
	defer cancel()
	moved, err := w.client.MakeNetwork(ctx, "dev")
	if err != nil || moved.Network == before {
		t.Fatalf("namespace up while copying: %+v, %v", moved, err)
	}
	close(w.images.release)
	if err := w.answer(done); err != nil {
		t.Fatal(err)
	}
	s := w.awaitRunning(id)
	if want := "a8s" + strconv.Itoa(moved.Network) + "-h0"; s.Uplink != want || !w.machines.holds(want) {
		t.Fatalf("server on %q, want %q", s.Uplink, want)
	}
}

func TestAnotherServerFromTheSameImageIsCopiedAtTheSameTime(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	w.stallCopies()
	first, firstDone := w.copying(w.client, context.Background(), w.spec("dev", "one", "198.51.100.10"))
	second, secondDone := w.copying(w.client, context.Background(), w.spec("dev", "two", "198.51.100.11"))
	if first == second {
		t.Fatalf("both copies are for %s", first)
	}
	close(w.images.release)
	if err := errors.Join(w.answer(firstDone), w.answer(secondDone)); err != nil {
		t.Fatal(err)
	}
	w.awaitRunning(first)
	w.awaitRunning(second)
}

func TestTheEngineDoesNotExitIdleWhileAnImageIsCopied(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	w.stallCopies()
	sock := filepath.Join(w.dir, "idle.sock")
	listener, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	idle := 200 * time.Millisecond
	served := make(chan error, 1)
	go func() {
		served <- serve.Serve(context.Background(), listener, NewHandler(w.engine), serve.Limits{Idle: idle, Read: time.Second, Work: time.Minute}, nil)
	}()
	id, done := w.copying(protocol.NewEngineClient(sock), context.Background(), w.spec("dev", "slow", "198.51.100.10"))
	select {
	case err := <-served:
		t.Fatalf("the engine exited during the copy: %v", err)
	case <-time.After(5 * idle):
	}
	close(w.images.release)
	if err := w.answer(done); err != nil {
		t.Fatal(err)
	}
	w.awaitRunning(id)
	select {
	case err := <-served:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the engine did not exit once idle")
	}
}

func TestACreateWhoseClientLeavesDuringTheCopyStillStartsTheServer(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	w.stallCopies()
	ctx, leave := context.WithCancel(context.Background())
	id, done := w.copying(w.client, ctx, w.spec("dev", "slow", "198.51.100.10"))
	leave()
	if err := w.answer(done); !errors.Is(err, context.Canceled) {
		t.Fatalf("the client's answer: %v", err)
	}
	close(w.images.release)
	w.awaitRunning(id)
}

func TestACopyCutByTheRequestsTimeLeavesTheServerCreatingAndAStartCopiesAgain(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	w.stallCopies()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := w.engine.CreateServer(ctx, w.spec("dev", "slow", "198.51.100.10"))
		done <- err
	}()
	id := filepath.Base(filepath.Dir(w.awaitCopy()))
	if err := w.answer(done); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("the create cut off: %v", err)
	}
	if s := w.showServer(id); s.State != protocol.ServerCreating {
		t.Fatalf("after the cut: %+v", s)
	}
	if names := w.files(id); len(names) != 0 {
		t.Fatalf("the cut copy left %q", names)
	}
	w.images.stall = false
	if _, err := w.client.StartServer(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	w.awaitRunning(id)
}

func TestANewServerNeverTakesTheIDOfOneWhoseImageIsStillCopied(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	w.stallCopies()
	gone, goneDone := w.copying(w.client, context.Background(), w.spec("dev", "gone", "198.51.100.10"))
	ctx, cancel := within()
	defer cancel()
	if err := w.client.RemoveServer(ctx, gone); err != nil {
		t.Fatal(err)
	}
	draw := drawServerID
	t.Cleanup(func() { drawServerID = draw })
	offered := false
	drawServerID = func() string {
		if !offered {
			offered = true
			return gone
		}
		return draw()
	}
	id, done := w.copying(w.client, context.Background(), w.spec("dev", "new", "198.51.100.11"))
	if !offered || id == gone {
		t.Fatalf("the new server is %s, offered %s first: %v", id, gone, offered)
	}
	close(w.images.release)
	if err := w.answer(goneDone); code(err) != protocol.CodeConflict || !strings.Contains(err.Error(), "was removed while its image was copied") {
		t.Fatalf("the create of the removed server: %v", err)
	}
	if err := w.answer(done); err != nil {
		t.Fatal(err)
	}
	w.awaitRunning(id)
	if _, err := os.Stat(w.engine.files.folder(gone)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("server %s's folder: %v", gone, err)
	}
}

// creatingDirectly sends a create to the engine itself with ctx, and returns once its image copy has stopped
// part-way: the server's ID, and the create's answer to come.
func (w *world) creatingDirectly(ctx context.Context, spec protocol.ServerSpec) (string, <-chan error) {
	w.t.Helper()
	done := make(chan error, 1)
	go func() {
		_, err := w.engine.CreateServer(ctx, spec)
		done <- err
	}()
	return filepath.Base(filepath.Dir(w.awaitCopy())), done
}

func TestAServerRemovedDuringACopyThatEndsJustBeforeTheRequestsTimeLeavesNothing(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	w.stallCopies()
	w.images.remakeFolder = true
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	id, done := w.creatingDirectly(ctx, w.spec("dev", "slow", "198.51.100.10"))
	if err := w.engine.RemoveServer(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	w.engine.mu.Lock()
	close(w.images.release)
	drive := w.engine.files.drive(id, 0)
	deadline := time.Now().Add(5 * time.Second)
	for _, err := os.Stat(drive); err != nil && time.Now().Before(deadline); _, err = os.Stat(drive) {
		time.Sleep(10 * time.Millisecond)
	}
	<-ctx.Done()
	w.engine.mu.Unlock()
	if err := w.answer(done); code(err) != protocol.CodeConflict || !strings.Contains(err.Error(), "server "+id+" was removed while its image was copied") {
		t.Fatalf("the create of a server removed meanwhile, past its time: %v", err)
	}
	w.assertNothingOf(id)
}

func TestAServerRemovedDuringACopyCutByTheRequestsTimeLeavesNothing(t *testing.T) {
	w := newWorld(t)
	w.mustCreate("dev", "198.51.100.1/24")
	w.stallCopies()
	w.images.remakeFolder = true
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	id, done := w.creatingDirectly(ctx, w.spec("dev", "slow", "198.51.100.10"))
	if err := w.engine.RemoveServer(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if err := w.answer(done); code(err) != protocol.CodeConflict || !strings.Contains(err.Error(), "server "+id+" was removed while its image was copied") {
		t.Fatalf("the create of a server removed meanwhile, cut by its time: %v", err)
	}
	w.assertNothingOf(id)
}
