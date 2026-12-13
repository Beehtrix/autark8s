// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package engine

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/a-h-i/autark8s/dev-platform/protocol"
)

// intakeImage writes the image a user named onto a new raw file, reading the user's file once into a private copy, made
// 0600 beside the file, and checking and copying only that copy.
func (e *Engine) intakeImage(ctx context.Context, image, to string, capacityGiB int) error {
	own := filepath.Join(filepath.Dir(to), "image")
	defer os.Remove(own)
	if err := privateCopy(ctx, image, own); err != nil {
		return err
	}
	read, err := e.images.Inspect(ctx, own)
	if err == nil {
		err = holdImage(image, read, capacityGiB)
	}
	if err == nil {
		err = e.images.CopyRaw(ctx, read, to)
	}
	return asImage(err, own, image)
}

// holdImage holds an image to what a server's first drive takes: qcow2 or raw, standing alone, and no larger.
func holdImage(name string, image Image, capacityGiB int) error {
	switch {
	case image.Format != "qcow2" && image.Format != "raw":
		return fail(protocol.CodeInvalid, "the image %s is %s, not qcow2 or raw", name, image.Format)
	case image.Backing != "":
		return fail(protocol.CodeInvalid, "the image %s has a backing file, %s: give an image that stands alone", name, image.Backing)
	case image.Specific.Data.DataFile != "":
		return fail(protocol.CodeInvalid, "the image %s keeps its data in another file, %s: give an image that stands alone", name, image.Specific.Data.DataFile)
	case image.Size > gib(capacityGiB):
		return fail(protocol.CodeInvalid, "the image %s needs a first drive of %d GiB or more", name, (image.Size+gib(1)-1)>>30)
	}
	return nil
}

// probeBytes is how much of an image qemu-img reads to probe its format.
const probeBytes = 512

// imageFormat names an image's format from its first probeBytes, as qemu-img would probe it: qcow2, raw, or the
// qemu-img name of another format.
func imageFormat(head []byte) string {
	head = head[:min(len(head), probeBytes)]
	switch {
	case bytes.HasPrefix(head, []byte("QFI\xfb")) && len(head) >= 8:
		if binary.BigEndian.Uint32(head[4:]) == 1 {
			return "qcow"
		}
		if binary.BigEndian.Uint32(head[4:]) >= 2 {
			return "qcow2"
		}
	case len(head) >= 0x44 && binary.LittleEndian.Uint32(head[0x40:]) == 0xbeda107f:
		return "vdi"
	case bytes.HasPrefix(head, []byte("KDMV")), bytes.HasPrefix(head, []byte("COWD")), vmdkDescriptor(head):
		return "vmdk"
	case bytes.HasPrefix(head, []byte("conectix")):
		return "vpc"
	case bytes.HasPrefix(head, []byte("vhdxfile")):
		return "vhdx"
	case bytes.HasPrefix(head, []byte("QED\x00")):
		return "qed"
	case (bytes.HasPrefix(head, []byte("WithoutFreeSpace")) || bytes.HasPrefix(head, []byte("WithouFreSpacExt"))) &&
		len(head) >= 20 && binary.LittleEndian.Uint32(head[16:]) == 2:
		return "parallels"
	case bytes.HasPrefix(head, []byte("Bochs Virtual HD Image")):
		return "bochs"
	case bytes.HasPrefix(head, []byte("#!/bin/sh\n#V2.0 Format\nmodprobe cloop file=$0 && mount -r -t iso9660 /dev/cloop $1\n")):
		return "cloop"
	case bytes.HasPrefix(head, []byte("LUKS\xba\xbe")):
		return "luks"
	}
	return "raw"
}

// vmdkDescriptor says whether text is a VMDK descriptor: past comment lines and blank lines, it starts with its version.
func vmdkDescriptor(text []byte) bool {
	for len(text) > 0 {
		switch {
		case text[0] == '#':
			_, text, _ = bytes.Cut(text, []byte("\n"))
		case text[0] == ' ':
			text = bytes.TrimLeft(text, " ")
			text = bytes.TrimPrefix(text, []byte("\r"))
			if !bytes.HasPrefix(text, []byte("\n")) {
				return false
			}
			text = text[1:]
		default:
			for _, version := range []string{"version=1", "version=2", "version=3"} {
				if bytes.HasPrefix(text, []byte(version+"\n")) || bytes.HasPrefix(text, []byte(version+"\r\n")) {
					return true
				}
			}
			return false
		}
	}
	return false
}

// asImage names the user's image, and never the engine's private copy, in an error from taking in the image.
func asImage(err error, own, image string) error {
	for _, ended := range []error{context.Canceled, context.DeadlineExceeded} {
		if errors.Is(err, ended) {
			return requestEnded(image, ended)
		}
	}
	if err == nil || !strings.Contains(err.Error(), own) {
		return err
	}
	named := protocol.Error{Code: protocol.CodeInternal, Message: err.Error(), Source: protocol.SourceEngine}
	var failed *protocol.Error
	if errors.As(err, &failed) {
		named.Code, named.Source = failed.Code, failed.Source
		named.Message = strings.Replace(named.Message, failed.Error(), failed.Message, 1)
	}
	named.Message = strings.ReplaceAll(named.Message, own, image)
	return &named
}

// requestEnded is the error of a request that ended while it read the image a user named.
func requestEnded(image string, ended error) error {
	return fmt.Errorf("the request ended while the image %s was read: %w", image, ended)
}
