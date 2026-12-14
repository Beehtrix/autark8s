// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.
package project

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"gopkg.in/yaml.v3"
)

// projectWithClusters returns a project that has the clusters a and b.
func projectWithClusters(t *testing.T) string {
	t.Helper()
	root := projectWithHost(t)
	for _, name := range []string{"a", "b"} {
		c := goodCluster()
		c.Name = name
		if _, err := addTopology(root, c); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// vswitchFile is what the tests read back from a written vSwitch file.
type vswitchFile struct {
	Name     string               `yaml:"name"`
	VLAN     int                  `yaml:"vlan"`
	Clusters map[string]yaml.Node `yaml:"clusters"`
}

func readVSwitch(t *testing.T, path string) vswitchFile {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var file vswitchFile
	if err := yaml.Unmarshal(raw, &file); err != nil {
		t.Fatalf("not YAML: %v\n%s", err, raw)
	}
	return file
}

func TestAddVSwitchListsItsClustersAndTakesTheLowestFreeVLAN(t *testing.T) {
	root := projectWithClusters(t)
	first, err := AddVSwitch(root, VSwitch{Name: "ingress", Clusters: []string{"a"}})
	if err != nil {
		t.Fatal(err)
	}
	second, err := AddVSwitch(root, VSwitch{Name: "storage", Clusters: []string{"b"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := readVSwitch(t, first); got.Name != "ingress" || got.VLAN != 4000 || len(got.Clusters) != 1 {
		t.Errorf("first: %+v", got)
	}
	if got := readVSwitch(t, second); got.VLAN != 4001 {
		t.Errorf("second took vlan %d, want 4001", got.VLAN)
	}
	if _, on := readVSwitch(t, second).Clusters["b"]; !on {
		t.Error("cluster b is not on the second vSwitch")
	}
}

func TestAddVSwitchWithoutClustersIsStillAMap(t *testing.T) {
	root := projectWithClusters(t)
	path, err := AddVSwitch(root, VSwitch{Name: "spare"})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	var file struct {
		Clusters map[string]any `yaml:"clusters"`
	}
	if err := yaml.Unmarshal(raw, &file); err != nil || file.Clusters == nil {
		t.Errorf("clusters is not an empty map (%v):\n%s", err, raw)
	}
}

func TestAddVSwitchRefusesWhatWouldNotWork(t *testing.T) {
	for name, v := range map[string]VSwitch{
		"a cluster the project lacks":  {Name: "x", Clusters: []string{"c"}},
		"a cluster on another vSwitch": {Name: "x", Clusters: []string{"a"}},
		"a cluster named twice":        {Name: "x", Clusters: []string{"b", "b"}},
		"a VLAN another vSwitch has":   {Name: "x", VLAN: 4000},
		"a VLAN below the range":       {Name: "x", VLAN: 100},
		"a name with a capital":        {Name: "X"},
	} {
		root := projectWithClusters(t)
		if _, err := AddVSwitch(root, VSwitch{Name: "ingress", Clusters: []string{"a"}}); err != nil {
			t.Fatal(err)
		}
		if _, err := AddVSwitch(root, v); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if entries, _ := os.ReadDir(filepath.Join(root, "topology", "vswitches")); len(entries) != 1 {
			t.Errorf("%s: wrote a file", name)
		}
	}
}

func TestAddVSwitchKeepsAnExistingFile(t *testing.T) {
	root := projectWithClusters(t)
	if _, err := AddVSwitch(root, VSwitch{Name: "ingress"}); err != nil {
		t.Fatal(err)
	}
	if _, err := AddVSwitch(root, VSwitch{Name: "ingress", VLAN: 4050}); !errors.Is(err, ErrExists) {
		t.Fatalf("got %v, want ErrExists", err)
	}
}
