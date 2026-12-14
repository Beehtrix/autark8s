// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package project

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"text/template"

	"github.com/a-h-i/autark8s/cli/internal/topology"
)

//go:embed host.yaml.tmpl
var hostStarter string

var hostTemplate = template.Must(template.New("host").Funcs(template.FuncMap{"quote": strconv.Quote}).Parse(hostStarter))

var namePattern = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

var driveIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:+-]*$`)

var macPattern = regexp.MustCompile(`^[0-9a-f]{2}(:[0-9a-f]{2}){5}$`)

// Host is what a host's starter file is written from. The starter gives every CPU to the VMs.
type Host struct {
	Name    string
	Region  string
	Address string
	// CPUs are the server's CPU numbers, counting threads.
	CPUs     []int
	Hardware Hardware
}

// CPUsUpTo lists the CPUs 0 to n-1, as a server with n CPUs numbers them.
func CPUsUpTo(n int) []int {
	cpus := make([]int, n)
	for i := range cpus {
		cpus[i] = i
	}
	return cpus
}

func (h Host) validate() error {
	if err := checkName(h.Name); err != nil {
		return err
	}
	if len(h.CPUs) < 1 {
		return errors.New("cpus must be 1 or more")
	}
	if err := checkRegion(h.Region); err != nil {
		return err
	}
	if err := h.Hardware.validate(); err != nil {
		return err
	}
	return checkIPv4(h.Address)
}

func checkName(name string) error {
	if !namePattern.MatchString(name) {
		return fmt.Errorf("name %q: lower-case letters, digits and dashes, starting with a letter", name)
	}
	return nil
}

func (hw Hardware) validate() error {
	switch {
	case hw.MemoryMiB < 1:
		return errors.New("memory must be 1 MiB or more")
	case hw.UplinkMAC != "" && !macPattern.MatchString(hw.UplinkMAC):
		return fmt.Errorf("uplink MAC %q: six lower-case hex pairs split by colons", hw.UplinkMAC)
	}
	for _, d := range hw.Drives {
		if !driveIDPattern.MatchString(d.ID) {
			return fmt.Errorf("drive id %q: letters, digits and . _ : + -, starting with a letter or digit", d.ID)
		}
	}
	return nil
}

func checkIPv4(address string) error {
	if addr, err := netip.ParseAddr(address); err != nil || !addr.Is4() {
		return fmt.Errorf("address %q is not an IPv4 address", address)
	}
	return nil
}

// AddHost writes the host's starter file into the project at root, and never overwrites one. It gives the host its
// LUKS passphrase first, so a host file is never left without one.
func AddHost(root string, h Host) (string, Passphrase, error) {
	if err := h.validate(); err != nil {
		return "", Passphrase{}, err
	}
	var out bytes.Buffer
	if err := hostTemplate.Execute(&out, h); err != nil {
		return "", Passphrase{}, err
	}
	path := topology.HostFile(root, h.Name)
	if _, err := os.Lstat(path); err == nil {
		return path, Passphrase{}, fmt.Errorf("%s: %w", path, ErrExists)
	}
	passphrase, err := HostPassphrase(root, h.Name)
	if err != nil {
		return path, passphrase, err
	}
	return path, passphrase, writeNew(path, out.Bytes())
}

// writeNew writes a file that must not exist yet, creating its folder: to a temporary file beside it, then linked into place, so a file that appears meanwhile is never replaced.
func writeNew(path string, content []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("%s: %w", path, ErrExists)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(content); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Link(tmp.Name(), path); errors.Is(err, os.ErrExist) {
		return fmt.Errorf("%s: %w", path, ErrExists)
	} else if err != nil {
		return err
	}
	return nil
}
