// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package engine

import (
	"context"
	"errors"
	"io"
	"os"
	"syscall"

	"github.com/a-h-i/autark8s/dev-platform/protocol"
	"golang.org/x/sys/unix"
)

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
	if errors.Is(err, syscall.ENXIO) {
		return nil, fail(protocol.CodeInvalid, "the image %s is not a regular file", path)
	}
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

// privateCopy copies a base OS image into a new file of the engine's own, readable by its user alone, through one open
// file, replacing one a cut-off copy left. The copy keeps the image's holes. A copy the context ends is removed.
func privateCopy(ctx context.Context, image, to string) (err error) {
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
