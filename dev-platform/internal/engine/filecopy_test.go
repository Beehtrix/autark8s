// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

func TestAPrivateCopyRefusesWhatIsNotARegularFile(t *testing.T) {
	for kind, path := range notRegular(t) {
		t.Run(kind, func(t *testing.T) {
			to := filepath.Join(t.TempDir(), "image")
			err := privateCopy(context.Background(), path, to)
			if code(err) != protocol.CodeInvalid || !strings.Contains(fmt.Sprint(err), "the image "+path+" is not a regular file") {
				t.Fatalf("copying %s: %v", kind, err)
			}
			if _, err := os.Stat(to); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("copying %s left a copy: %v", kind, err)
			}
		})
	}
}

func TestAPrivateCopyFollowsALinkToARegularImage(t *testing.T) {
	dir := t.TempDir()
	image := filepath.Join(dir, "image.img")
	if err := os.WriteFile(image, bytes.Repeat([]byte{0x5a}, 4096), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "image.link")
	if err := os.Symlink(image, link); err != nil {
		t.Fatal(err)
	}
	to := filepath.Join(dir, "copied")
	if err := privateCopy(context.Background(), link, to); err != nil {
		t.Fatalf("copying through a link: %v", err)
	}
	sameContent(t, image, to)
	if info, err := os.Stat(to); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the private copy: %v, %v", info, err)
	}
}

// sparseImage writes a 64 MiB file holding two 4 KiB runs of data, at its start and its middle, and holes elsewhere.
func sparseImage(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "sparse.img")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	for _, at := range []int64{0, 32 << 20} {
		if _, err := file.WriteAt(bytes.Repeat([]byte{0xa5}, 4096), at); err != nil {
			t.Fatal(err)
		}
	}
	if err := file.Truncate(64 << 20); err != nil {
		t.Fatal(err)
	}
	if allocated(t, path) >= 16<<20 {
		t.Skipf("the file system of %s keeps no holes", dir)
	}
	return path
}

// allocated is how many bytes of the disk a file takes.
func allocated(t *testing.T, path string) int64 {
	t.Helper()
	var stat syscall.Stat_t
	if err := syscall.Stat(path, &stat); err != nil {
		t.Fatal(err)
	}
	return stat.Blocks * 512
}

func sameContent(t *testing.T, a, b string) {
	t.Helper()
	x, errX := os.ReadFile(a)
	y, errY := os.ReadFile(b)
	if errX != nil || errY != nil || !bytes.Equal(x, y) {
		t.Fatalf("the copy differs from the image: %v, %v", errX, errY)
	}
}

func TestAPrivateCopyOfASparseImageKeepsItsHoles(t *testing.T) {
	dir := t.TempDir()
	image := sparseImage(t, dir)
	t.Run("taken", func(t *testing.T) {
		to := filepath.Join(dir, "taken")
		if err := privateCopy(context.Background(), image, to); err != nil {
			t.Fatal(err)
		}
		if got := allocated(t, to); got >= 16<<20 {
			t.Fatalf("the copy takes %d bytes of the disk", got)
		}
		sameContent(t, image, to)
	})
	t.Run("copied by data", func(t *testing.T) {
		to := filepath.Join(dir, "copied")
		in, err := os.Open(image)
		if err != nil {
			t.Fatal(err)
		}
		defer in.Close()
		out, err := os.Create(to)
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(copyData(context.Background(), in, out), out.Close()); err != nil {
			t.Fatal(err)
		}
		if got := allocated(t, to); got >= 16<<20 {
			t.Fatalf("the copy takes %d bytes of the disk", got)
		}
		sameContent(t, image, to)
	})
}

func TestAPrivateCopyStopsWhenItsRequestEndsAndLeavesNoCopy(t *testing.T) {
	dir := t.TempDir()
	image := filepath.Join(dir, "image.img")
	if err := os.WriteFile(image, bytes.Repeat([]byte{0x5a}, 1<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	to := filepath.Join(dir, "taken")
	if err := privateCopy(ctx, image, to); !errors.Is(err, context.Canceled) {
		t.Fatalf("a take whose request ended: %v", err)
	}
	if _, err := os.Stat(to); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the cut-off take left a copy: %v", err)
	}
	in, err := os.Open(image)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.Create(filepath.Join(dir, "copied"))
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	if err := copyData(ctx, in, out); !errors.Is(err, context.Canceled) {
		t.Fatalf("a copy whose request ended: %v", err)
	}
}
