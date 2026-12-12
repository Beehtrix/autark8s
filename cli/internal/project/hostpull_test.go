// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package project

import (
	"context"
	_ "embed"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// A host file as a person keeps it: comments, a storage block after the hardware, and one drive less than the server has.
//
//go:embed testdata/host-kept.yaml
var keptHostFile string

func writeHostFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "topology", "hosts", "host-1.yaml")
	if err := writeNew(path, []byte(content)); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestReplaceHardwareReplacesOnlyTheHardwareBlock(t *testing.T) {
	path := writeHostFile(t, keptHostFile)
	hw, _, err := parseHardware(dedicatedServer)
	if err != nil {
		t.Fatal(err)
	}
	changes, err := replaceHardware(path, hw)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"+     - id: ata-EXAMPLE_HDD_2TB_S0000001",
		"+       capacity_gib: 1863",
		"+       type: hdd",
		"+       model: \"EXAMPLE HDD 2TB\"",
		"+     - id: ata-EXAMPLE_HDD_2TB_S0000002",
		"+       capacity_gib: 1863",
		"+       type: hdd",
		"+       model: \"EXAMPLE HDD 2TB B\"",
		"-     # The drive the system is on.",
	}
	if !reflect.DeepEqual(changes, want) {
		t.Errorf("changes:\n%s\nwant:\n%s", strings.Join(changes, "\n"), strings.Join(want, "\n"))
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	head := keptHostFile[:strings.Index(keptHostFile, "hardware:")]
	tail := keptHostFile[strings.Index(keptHostFile, "\nstorage:"):]
	if !strings.HasPrefix(string(got), head) || !strings.HasSuffix(string(got), tail) {
		t.Errorf("the lines around the hardware block changed:\n%s", got)
	}
	if !strings.Contains(string(got), "      model: \"EXAMPLE HDD 2TB B\"\n") {
		t.Errorf("the new drives are missing:\n%s", got)
	}
}

func TestReplaceHardwareWritesNothingWhenTheBlockMatches(t *testing.T) {
	hw, _, err := parseHardware(dedicatedServer)
	if err != nil {
		t.Fatal(err)
	}
	path := writeHostFile(t, keptHostFile)
	if _, err := replaceHardware(path, hw); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)
	changes, err := replaceHardware(path, hw)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 0 {
		t.Errorf("changes on the second pull: %v", changes)
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Error("the file changed on the second pull")
	}
}

func TestReplaceHardwareRefusesAFileWithoutAHardwareBlock(t *testing.T) {
	content := strings.Replace(keptHostFile, "hardware:", "machine:", 1)
	path := writeHostFile(t, content)
	hw, _, _ := parseHardware(dedicatedServer)
	if _, err := replaceHardware(path, hw); err == nil {
		t.Error("accepted a file without a hardware block")
	}
	if got, _ := os.ReadFile(path); string(got) != content {
		t.Error("the file changed")
	}
}

// fakeSSH puts an ssh on PATH that prints the dedicated server's hardware for root@198.51.100.10 only.
func fakeSSH(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	server := filepath.Join(dir, "server.txt")
	if err := os.WriteFile(server, dedicatedServer, 0o644); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n[ \"$1\" = root@198.51.100.10 ] || { echo \"no server $1\" >&2; exit 255; }\ncat >/dev/null\ncat " + server + "\n"
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestPullHardwareWritesTheBlockAndReportsCPUsNoPoolHolds(t *testing.T) {
	fakeSSH(t)
	content := strings.Replace(keptHostFile, "cpus: { exclusive: [6, 7],", "cpus: { exclusive: [],", 1)
	path := writeHostFile(t, content)
	root := filepath.Dir(filepath.Dir(filepath.Dir(path)))
	got, changes, err := PullHardware(context.Background(), root, "host-1", io.Discard)
	if !errors.Is(err, ErrCPUPools) || !strings.Contains(err.Error(), "the server's 6-7 are in no pool") {
		t.Errorf("err = %v, want the CPUs 6-7 in no pool", err)
	}
	if got != path || len(changes) == 0 {
		t.Errorf("path %s, changes %v", got, changes)
	}
	raw, _ := os.ReadFile(path)
	if hw, _ := hardwareOf(raw); len(hw.Drives) != 3 {
		t.Errorf("the hardware block was not written:\n%s", raw)
	}
	if !strings.Contains(string(raw), "cpus: { exclusive: [], shared: [0, 1, 2, 3, 4, 5] }") {
		t.Errorf("the pools changed:\n%s", raw)
	}
}

func TestPullHardwareRefusesAHostWithoutAFile(t *testing.T) {
	fakeSSH(t)
	path := writeHostFile(t, keptHostFile)
	root := filepath.Dir(filepath.Dir(filepath.Dir(path)))
	_, _, err := PullHardware(context.Background(), root, "host-2", io.Discard)
	if err == nil || !strings.Contains(err.Error(), "no host file named host-2") {
		t.Errorf("err = %v, want no host file", err)
	}
}

func TestReplaceHardwareReplacesTheWholeBlockPastAColumnZeroComment(t *testing.T) {
	content := strings.Replace(keptHostFile, "    # The drive the system is on.\n",
		"# - id: ata-EXAMPLE_HDD_1TB_S0000009\n#   capacity_gib: 931\n", 1)
	path := writeHostFile(t, content)
	hw, _, err := parseHardware(dedicatedServer)
	if err != nil {
		t.Fatal(err)
	}
	for pull := 1; pull <= 2; pull++ {
		changes, err := replaceHardware(path, hw)
		if err != nil {
			t.Fatal(err)
		}
		if pull == 2 && len(changes) != 0 {
			t.Errorf("changes on the second pull: %v", changes)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		got, err := hardwareOf(raw)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got.Drives, hw.Drives) {
			t.Errorf("pull %d: the file's drives are %+v, want %+v", pull, got.Drives, hw.Drives)
		}
	}
}

func TestReplaceHardwareKeepsTheFilesMode(t *testing.T) {
	path := writeHostFile(t, keptHostFile)
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	hw, _, _ := parseHardware(dedicatedServer)
	if _, err := replaceHardware(path, hw); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, want 0600", info.Mode().Perm())
	}
}

func TestReplaceHardwareRefusesAFileWithTwoHardwareBlocks(t *testing.T) {
	content := keptHostFile + "hardware:\n  memory_mib: 1\n"
	path := writeHostFile(t, content)
	hw, _, _ := parseHardware(dedicatedServer)
	_, err := replaceHardware(path, hw)
	if err == nil || !strings.Contains(err.Error(), "hardware") {
		t.Errorf("err = %v, want a refusal naming the hardware block", err)
	}
	if got, _ := os.ReadFile(path); string(got) != content {
		t.Error("the file changed")
	}
}

func TestCheckCPUsComparesTheServersCPUsWithThePools(t *testing.T) {
	path := writeHostFile(t, keptHostFile)
	for name, c := range map[string]struct {
		cpus []int
		want []string
	}{
		"the same CPUs":       {CPUsUpTo(8), nil},
		"fewer on the server": {CPUsUpTo(6), []string{"the pools name 6-7, which the server lacks"}},
		"more on the server":  {CPUsUpTo(11), []string{"the server's 8-10 are in no pool"}},
		"both":                {[]int{0, 1, 2, 3, 4, 5, 6, 9}, []string{"the pools name 7, which", "the server's 9 are in no pool"}},
	} {
		err := checkCPUs(path, c.cpus)
		if c.want == nil {
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		if err == nil {
			t.Errorf("%s: no error", name)
			continue
		}
		for _, w := range c.want {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("%s: %q does not say %q", name, err, w)
			}
		}
	}
	if got, _ := os.ReadFile(path); string(got) != keptHostFile {
		t.Error("the file changed")
	}
}

func TestReplaceHardwareKeepsTheKeysAfterTheBlock(t *testing.T) {
	content := strings.Replace(keptHostFile, "\nstorage:", "\n# How the drives are used.\nstorage:", 1) + "notes: kept\n"
	path := writeHostFile(t, content)
	hw, _, _ := parseHardware(dedicatedServer)
	if _, err := replaceHardware(path, hw); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	if err := sameOutsideHardware([]byte(content), got); err != nil {
		t.Error(err)
	}
	if !strings.HasSuffix(string(got), content[strings.Index(content, "\n# How the drives"):]) {
		t.Errorf("the lines after the hardware block changed:\n%s", got)
	}
}

func TestSameOutsideHardwareRefusesAKeyTheBlockSwallowed(t *testing.T) {
	before := "name: host-1\nhardware:\n  memory_mib: 1\nstorage:\n  system: { on: a }\n"
	for name, after := range map[string]string{
		"re-nested": "name: host-1\nhardware:\n  memory_mib: 2\n  storage:\n    system: { on: a }\n",
		"dropped":   "name: host-1\nhardware:\n  memory_mib: 2\n",
		"changed":   "name: host-1\nhardware:\n  memory_mib: 2\nstorage:\n  system: { on: b }\n",
	} {
		err := sameOutsideHardware([]byte(before), []byte(after))
		if err == nil || !strings.Contains(err.Error(), "storage") {
			t.Errorf("%s: err = %v, want one naming storage", name, err)
		}
	}
	if err := sameOutsideHardware([]byte(before), []byte("name: host-1\n# a comment\nhardware:\n  memory_mib: 2\nstorage:\n  system: {on: a}\n")); err != nil {
		t.Errorf("refused a change only to the hardware block and layout: %v", err)
	}
}
