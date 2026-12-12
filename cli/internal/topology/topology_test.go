// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package topology

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestReadClusterGivesIDPoolsAndDataDisks(t *testing.T) {
	root := t.TempDir()
	write(t, ClusterFile(root, "a"), "name: a\nid: 3\nnode_pools:\n  workers:\n    nodes:\n      n1: {}\n  control:\n    nodes:\n      n2:\n        data_disks: { d: {} }\n")
	write(t, ClusterFile(root, "b"), "name: b\nid: 4\nnode_pools:\n  control:\n    nodes:\n      n1: {}\n")
	a, err := ReadCluster(root, "a")
	if err != nil {
		t.Fatal(err)
	}
	if a.ID != 3 || !slices.Equal(a.Pools, []string{"control", "workers"}) || !a.HasDataDisks {
		t.Errorf("a: %+v", a)
	}
	if b, _ := ReadCluster(root, "b"); b.HasDataDisks {
		t.Errorf("b has no data disk: %+v", b)
	}
	ids, err := ClusterIDs(root)
	if err != nil || ids[3] != "a" || ids[4] != "b" || len(ids) != 2 {
		t.Errorf("ids %v, %v", ids, err)
	}
}

func TestReadClusterNamesTheMissingClusterAndFile(t *testing.T) {
	root := t.TempDir()
	_, err := ReadCluster(root, "none")
	if err == nil || !strings.Contains(err.Error(), "the project has no cluster none ("+ClusterFile(root, "none")+")") {
		t.Errorf("%v", err)
	}
}

func TestReadClusterNamesAFileThatIsNotYAML(t *testing.T) {
	root := t.TempDir()
	write(t, ClusterFile(root, "a"), "id: [")
	if _, err := ReadCluster(root, "a"); err == nil || !strings.Contains(err.Error(), ClusterFile(root, "a")) {
		t.Errorf("%v", err)
	}
}

func TestReadHostGivesSortedVolumeGroups(t *testing.T) {
	root := t.TempDir()
	write(t, HostFile(root, "h"), "storage:\n  volume_groups:\n    vms: { on: a }\n    data: { on: b }\n")
	h, err := ReadHost(root, "h")
	if err != nil || !slices.Equal(h.VolumeGroups, []string{"data", "vms"}) {
		t.Errorf("%+v, %v", h, err)
	}
	if _, err := ReadHost(root, "none"); err == nil || !strings.Contains(err.Error(), "the project has no host none") {
		t.Errorf("%v", err)
	}
}

func TestVSwitchesGiveVLANAndClusters(t *testing.T) {
	root := t.TempDir()
	write(t, VSwitchFile(root, "ingress"), "name: ingress\nvlan: 4000\nclusters:\n  a: {}\n  b: {}\n")
	got, err := VSwitches(root)
	if err != nil || len(got) != 1 || got[0].Name != "ingress" || got[0].VLAN != 4000 || !got[0].Clusters["a"] || !got[0].Clusters["b"] {
		t.Errorf("%+v, %v", got, err)
	}
}

func TestClustersAreSortedByFileName(t *testing.T) {
	root := t.TempDir()
	write(t, ClusterFile(root, "b"), "id: 1\n")
	write(t, ClusterFile(root, "a"), "id: 2\n")
	if got, err := Clusters(root); err != nil || !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("%v, %v", got, err)
	}
}

func TestEntryFilesListsTheFilesNamedAfterTheirFolder(t *testing.T) {
	root := t.TempDir()
	write(t, EntryFile(root, "b"), "")
	write(t, EntryFile(root, "a"), "")
	write(t, filepath.Join(root, "kubernetes", "c", "other.autark8s.yaml"), "")
	write(t, filepath.Join(root, "kubernetes", "a", "extra.autark8s.yaml"), "")
	write(t, filepath.Join(root, "kubernetes", "d", "d.yaml"), "")
	got, err := EntryFiles(root)
	if err != nil {
		t.Fatal(err)
	}
	want := []Entry{{"a", "kubernetes/a/a.autark8s.yaml"}, {"b", "kubernetes/b/b.autark8s.yaml"}}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
