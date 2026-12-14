// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package project

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// projectWithHost returns a project whose host-1 has the volume groups vms and data.
func projectWithHost(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	host := "name: host-1\nstorage:\n  volume_groups:\n    vms: { on: a }\n    data: { on: b }\n"
	if err := writeNew(filepath.Join(root, "topology", "hosts", "host-1.yaml"), []byte(host)); err != nil {
		t.Fatal(err)
	}
	return root
}

func goodCluster() Cluster {
	return Cluster{
		Name: "ci", Data: "internal", TalosVersion: DefaultTalosVersion, KubernetesVersion: DefaultKubernetesVersion,
		APIHostname: "k8s.ci.infra.example.com", Hosts: []string{"host-1"}, StoragePool: "vms",
	}
}

func TestAClustersTopologyFileWritesOneControlPlaneOnTheFirstHost(t *testing.T) {
	root := projectWithHost(t)
	path, err := addTopology(root, goodCluster())
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Name      string   `yaml:"name"`
		ID        int      `yaml:"id"`
		Hosts     []string `yaml:"hosts"`
		NodePools map[string]struct {
			Role  string `yaml:"role"`
			Nodes map[string]struct {
				Host        string `yaml:"host"`
				StoragePool string `yaml:"storage_pool"`
			} `yaml:"nodes"`
		} `yaml:"node_pools"`
	}
	if err := yaml.Unmarshal(raw, &got); err != nil {
		t.Fatalf("not YAML: %v\n%s", err, raw)
	}
	node := got.NodePools["controlplane"].Nodes["ci-cp-1"]
	if got.Name != "ci" || got.ID != 1 || len(got.Hosts) != 1 || got.NodePools["controlplane"].Role != "controlplane" ||
		node.Host != "host-1" || node.StoragePool != "vms" {
		t.Errorf("unexpected file:\n%s", raw)
	}
}

func TestAClustersTopologyFileTakesTheLowestFreeID(t *testing.T) {
	root := projectWithHost(t)
	for _, c := range []struct {
		name string
		id   int
	}{{"a", 1}, {"b", 3}} {
		cluster := goodCluster()
		cluster.Name, cluster.ID = c.name, c.id
		if _, err := addTopology(root, cluster); err != nil {
			t.Fatal(err)
		}
	}
	path, err := addTopology(root, goodCluster())
	if err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(path); !strings.Contains(string(raw), "\nid: 2\n") {
		t.Errorf("want id 2 in:\n%s", raw)
	}
}

func TestAClustersTopologyFileRefusesWhatWouldNotWork(t *testing.T) {
	for name, change := range map[string]func(*Cluster){
		"a host the project lacks":      func(c *Cluster) { c.Hosts = []string{"host-9"} },
		"a second host it lacks":        func(c *Cluster) { c.Hosts = []string{"host-1", "host-9"} },
		"a host named twice":            func(c *Cluster) { c.Hosts = []string{"host-1", "host-1"} },
		"no host":                       func(c *Cluster) { c.Hosts = nil },
		"a volume group the host lacks": func(c *Cluster) { c.StoragePool = "fast" },
		"an ID another cluster has":     func(c *Cluster) { c.ID = 5 },
		"an ID above the range":         func(c *Cluster) { c.ID = 128 },
		"a data class nobody defined":   func(c *Cluster) { c.Data = "secret" },
		"a version without the v":       func(c *Cluster) { c.TalosVersion = "1.14.7" },
		"an API name that is no name":   func(c *Cluster) { c.APIHostname = "not a name" },
		"a name with a capital":         func(c *Cluster) { c.Name = "CI" },
	} {
		root := projectWithHost(t)
		other := goodCluster()
		other.Name, other.ID = "other", 5
		if _, err := addTopology(root, other); err != nil {
			t.Fatal(err)
		}
		c := goodCluster()
		change(&c)
		if _, err := addTopology(root, c); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if entries, _ := os.ReadDir(filepath.Join(root, "topology", "clusters")); len(entries) != 1 {
			t.Errorf("%s: wrote a file", name)
		}
	}
}

func TestAClustersTopologyFileIsNotWrittenOverAnExistingOne(t *testing.T) {
	root := projectWithHost(t)
	if _, err := addTopology(root, goodCluster()); err != nil {
		t.Fatal(err)
	}
	second := goodCluster()
	second.ID = 9
	if _, err := addTopology(root, second); !errors.Is(err, ErrExists) {
		t.Fatalf("got %v, want ErrExists", err)
	}
}
