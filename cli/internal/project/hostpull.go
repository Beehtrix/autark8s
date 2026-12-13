// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package project

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/a-h-i/autark8s/cli/internal/topology"
	"github.com/a-h-i/autark8s/cli/internal/yamledit"
)

// ErrCPUPools is the error PullHardware wraps when the host file's CPU pools don't match the server.
var ErrCPUPools = errors.New("the CPU pools don't match the server")

// PullHardware reads the hardware of host name of the project at root from the server at the address its
// file gives, replaces the file's hardware block with it, and compares the server's CPUs with the file's
// pools. It returns the file's path and the lines that changed, as replaceHardware does; with an error
// that wraps ErrCPUPools, the block has still been written.
func PullHardware(ctx context.Context, root, name string, stderr io.Writer) (path string, changes []string, err error) {
	path, address, err := hostFile(root, name)
	if err != nil {
		return "", nil, err
	}
	hw, cpus, err := ReadHardware(ctx, address, stderr)
	if err != nil {
		return "", nil, err
	}
	if changes, err = replaceHardware(path, hw); err != nil {
		return "", nil, err
	}
	return path, changes, checkCPUs(path, cpus)
}

// hostFile is the path of the host file of host name in the project at root, and the address it gives.
func hostFile(root, name string) (path, address string, err error) {
	if err := checkHostName(name); err != nil {
		return "", "", err
	}
	path = topology.HostFile(root, name)
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", "", fmt.Errorf("no host file named %s: %s", name, path)
	}
	if err != nil {
		return "", "", err
	}
	var host struct{ Address string }
	if err := yaml.Unmarshal(raw, &host); err != nil {
		return "", "", fmt.Errorf("%s: %w", path, err)
	}
	if err := checkIPv4(host.Address); err != nil {
		return "", "", fmt.Errorf("%s: %w", path, err)
	}
	return path, host.Address, nil
}

// replaceHardware replaces the hardware block of the host file at path with hw and keeps every other line.
// It returns the lines that changed, as `- ` for the file's and `+ ` for the new, and writes nothing when none did.
func replaceHardware(path string, hw Hardware) ([]string, error) {
	if err := hw.validate(); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var block bytes.Buffer
	if err := hostTemplate.ExecuteTemplate(&block, "hardware", hw); err != nil {
		return nil, err
	}
	start, end, err := hardwareSpan(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	changes := lineChanges(strings.SplitAfter(string(raw[start:end]), "\n"), strings.SplitAfter(block.String(), "\n"))
	if len(changes) == 0 {
		return nil, nil
	}
	out := append(append(append([]byte(nil), raw[:start]...), block.Bytes()...), raw[end:]...)
	written, err := hardwareOf(out)
	if err != nil {
		return nil, fmt.Errorf("%s: the file with the new hardware block does not read back: %w", path, err)
	}
	if !reflect.DeepEqual(written, hw) {
		return nil, fmt.Errorf("%s: the file with the new hardware block reads back as %+v, not %+v; nothing was written", path, written, hw)
	}
	if err := sameOutsideHardware(raw, out); err != nil {
		return nil, fmt.Errorf("%s: %w; nothing was written", path, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	return changes, os.WriteFile(path, out, info.Mode().Perm())
}

// hardwareSpan is the byte range of the top-level hardware key in raw, from its line's start to the end
// of the line of its last value, line end included.
func hardwareSpan(raw []byte) (start, end int, err error) {
	docs, err := yamledit.Decode(raw)
	if err != nil {
		return 0, 0, err
	}
	if len(docs) == 0 || len(docs[0].Content) == 0 || yamledit.Key(docs[0].Content[0], "hardware") == nil {
		return 0, 0, errors.New("no hardware block")
	}
	top := docs[0].Content[0]
	end, _, err = yamledit.EndOfMapping(raw, yamledit.Get(top, "hardware"))
	if err != nil {
		return 0, 0, fmt.Errorf("the hardware block: %w", err)
	}
	if end < len(raw) {
		end++
	}
	return offsetOfLine(raw, yamledit.Key(top, "hardware").Line), end, nil
}

// sameOutsideHardware fails when a top-level key other than hardware decodes differently in before and after.
func sameOutsideHardware(before, after []byte) error {
	var a, b map[string]any
	if err := yaml.Unmarshal(before, &a); err != nil {
		return err
	}
	if err := yaml.Unmarshal(after, &b); err != nil {
		return err
	}
	keys := map[string]bool{}
	for k := range a {
		keys[k] = true
	}
	for k := range b {
		keys[k] = true
	}
	var differ []string
	for k := range keys {
		if k != "hardware" && !reflect.DeepEqual(a[k], b[k]) {
			differ = append(differ, k)
		}
	}
	if len(differ) > 0 {
		sort.Strings(differ)
		return fmt.Errorf("the new hardware block would change %s", strings.Join(differ, ", "))
	}
	return nil
}

// offsetOfLine is the byte offset in raw of the start of line n, counted from 1.
func offsetOfLine(raw []byte, n int) int {
	offset := 0
	for ; n > 1; n-- {
		offset += bytes.IndexByte(raw[offset:], '\n') + 1
	}
	return offset
}

// hardwareOf is the hardware block of the host file raw.
func hardwareOf(raw []byte) (Hardware, error) {
	var file struct {
		Hardware struct {
			MemoryMiB int `yaml:"memory_mib"`
			Uplink    struct{ MAC string }
			Drives    []struct {
				ID          string
				CapacityGiB int `yaml:"capacity_gib"`
				Type, Model string
			}
		}
	}
	if err := yaml.Unmarshal(raw, &file); err != nil {
		return Hardware{}, err
	}
	hw := Hardware{MemoryMiB: file.Hardware.MemoryMiB, UplinkMAC: file.Hardware.Uplink.MAC}
	for _, d := range file.Hardware.Drives {
		hw.Drives = append(hw.Drives, Drive{ID: d.ID, CapacityGiB: d.CapacityGiB, Type: d.Type, Model: d.Model})
	}
	return hw, nil
}

// lineChanges is the shortest edit from a to b, as `- ` and `+ ` lines without their line ends.
func lineChanges(a, b []string) []string {
	a, b = nonEmpty(a), nonEmpty(b)
	common := make([][]int, len(a)+1)
	for i := range common {
		common[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				common[i][j] = common[i+1][j+1] + 1
			} else {
				common[i][j] = max(common[i+1][j], common[i][j+1])
			}
		}
	}
	var changes []string
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		switch {
		case i < len(a) && j < len(b) && a[i] == b[j]:
			i, j = i+1, j+1
		case j < len(b) && (i == len(a) || common[i][j+1] >= common[i+1][j]):
			changes = append(changes, "+ "+b[j])
			j++
		default:
			changes = append(changes, "- "+a[i])
			i++
		}
	}
	return changes
}

func nonEmpty(lines []string) []string {
	var kept []string
	for _, l := range lines {
		if l = strings.TrimRight(l, "\n"); strings.TrimSpace(l) != "" {
			kept = append(kept, l)
		}
	}
	return kept
}

// checkCPUs compares cpus, a server's CPU numbers, with the cpus.exclusive and cpus.shared pools of the
// host file at path, and fails naming the CPUs a pool holds that the server lacks and those no pool holds.
func checkCPUs(path string, cpus []int) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var file struct {
		CPUs struct{ Exclusive, Shared []int }
	}
	if err := yaml.Unmarshal(raw, &file); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	pooled := map[int]bool{}
	for _, cpu := range append(file.CPUs.Exclusive, file.CPUs.Shared...) {
		pooled[cpu] = true
	}
	onServer := map[int]bool{}
	var unpooled []int
	for _, cpu := range cpus {
		onServer[cpu] = true
		if !pooled[cpu] {
			unpooled = append(unpooled, cpu)
		}
	}
	var lacking []int
	for cpu := range pooled {
		if !onServer[cpu] {
			lacking = append(lacking, cpu)
		}
	}
	sort.Ints(lacking)
	sort.Ints(unpooled)
	var problems []string
	if len(lacking) > 0 {
		problems = append(problems, fmt.Sprintf("the pools name %s, which the server lacks", cpuRanges(lacking)))
	}
	if len(unpooled) > 0 {
		problems = append(problems, fmt.Sprintf("the server's %s are in no pool", cpuRanges(unpooled)))
	}
	if len(problems) == 0 {
		return nil
	}
	return fmt.Errorf("%s: %w: %s; edit cpus.exclusive and cpus.shared", path, ErrCPUPools, strings.Join(problems, "; "))
}

// cpuRanges writes sorted CPU numbers as runs, such as `0-3, 8, 10-11`.
func cpuRanges(cpus []int) string {
	var runs []string
	for i := 0; i < len(cpus); {
		j := i
		for j+1 < len(cpus) && cpus[j+1] == cpus[j]+1 {
			j++
		}
		if i == j {
			runs = append(runs, strconv.Itoa(cpus[i]))
		} else {
			runs = append(runs, fmt.Sprintf("%d-%d", cpus[i], cpus[j]))
		}
		i = j + 1
	}
	return strings.Join(runs, ", ")
}
