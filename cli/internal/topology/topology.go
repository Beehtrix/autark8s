// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Package topology owns where a project's topology files and cluster entry files are, and what the commands read from them.
package topology

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// ClusterFile is the path of the cluster's topology file in the project at root.
func ClusterFile(root, cluster string) string {
	return filepath.Join(root, "topology", "clusters", cluster+".yaml")
}

// HostFile is the path of the host's topology file in the project at root.
func HostFile(root, host string) string {
	return filepath.Join(root, "topology", "hosts", host+".yaml")
}

// VSwitchFile is the path of the vSwitch's topology file in the project at root.
func VSwitchFile(root, vswitch string) string {
	return filepath.Join(root, "topology", "vswitches", vswitch+".yaml")
}

// EntryFile is the path of the cluster's Flux entry file under kubernetes/ in the project at root.
func EntryFile(root, cluster string) string {
	return filepath.Join(root, "kubernetes", cluster, cluster+".autark8s.yaml")
}

// Entry is a cluster's Flux entry file.
type Entry struct {
	Cluster string
	Path    string // slash-separated, relative to the project's root
}

// EntryFiles lists the entry files under kubernetes/ in the project at root, by path; a file not named after its folder is not one.
func EntryFiles(root string) ([]Entry, error) {
	files, err := filepath.Glob(EntryFile(root, "*"))
	if err != nil {
		return nil, err
	}
	var entries []Entry
	for _, f := range files {
		cluster := filepath.Base(filepath.Dir(f))
		if f != EntryFile(root, cluster) {
			continue
		}
		rel, err := filepath.Rel(root, f)
		if err != nil {
			return nil, err
		}
		entries = append(entries, Entry{Cluster: cluster, Path: filepath.ToSlash(rel)})
	}
	return entries, nil
}

// Cluster is what the commands read from a cluster's topology file.
type Cluster struct {
	Name         string
	ID           int
	Pools        []string // sorted
	HasDataDisks bool     // a node of the cluster has a data disk
}

// ReadCluster reads the topology file of the cluster in the project at root.
func ReadCluster(root, cluster string) (Cluster, error) {
	path := ClusterFile(root, cluster)
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Cluster{}, fmt.Errorf("the project has no cluster %s (%s)", cluster, path)
	} else if err != nil {
		return Cluster{}, err
	}
	return ParseCluster(path, raw)
}

// ParseCluster reads a cluster's topology file from raw, the content of the file at path.
func ParseCluster(path string, raw []byte) (Cluster, error) {
	var file struct {
		Name      string `yaml:"name"`
		ID        int    `yaml:"id"`
		NodePools map[string]struct {
			Nodes map[string]struct {
				DataDisks map[string]any `yaml:"data_disks"`
			} `yaml:"nodes"`
		} `yaml:"node_pools"`
	}
	if err := yaml.Unmarshal(raw, &file); err != nil {
		return Cluster{}, fmt.Errorf("%s: %w", path, err)
	}
	c := Cluster{Name: file.Name, ID: file.ID, Pools: make([]string, 0, len(file.NodePools))}
	for pool, p := range file.NodePools {
		c.Pools = append(c.Pools, pool)
		for _, node := range p.Nodes {
			c.HasDataDisks = c.HasDataDisks || len(node.DataDisks) > 0
		}
	}
	sort.Strings(c.Pools)
	return c, nil
}

// Clusters returns the names of the clusters the topology of the project at root has, sorted.
func Clusters(root string) ([]string, error) {
	files, err := filepath.Glob(ClusterFile(root, "*"))
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(files))
	for _, file := range files {
		names = append(names, strings.TrimSuffix(filepath.Base(file), ".yaml"))
	}
	sort.Strings(names)
	return names, nil
}

// ClusterIDs returns the name each cluster file of the project at root gives, by the file's ID.
func ClusterIDs(root string) (map[int]string, error) {
	names, err := Clusters(root)
	if err != nil {
		return nil, err
	}
	ids := map[int]string{}
	for _, name := range names {
		c, err := ReadCluster(root, name)
		if err != nil {
			return nil, err
		}
		ids[c.ID] = c.Name
	}
	return ids, nil
}

// Host is what the commands read from a host's topology file.
type Host struct {
	VolumeGroups []string // sorted
}

// ReadHost reads the topology file of the host in the project at root.
func ReadHost(root, host string) (Host, error) {
	path := HostFile(root, host)
	var file struct {
		Storage struct {
			VolumeGroups map[string]yaml.Node `yaml:"volume_groups"`
		} `yaml:"storage"`
	}
	if err := read(path, &file); errors.Is(err, os.ErrNotExist) {
		return Host{}, fmt.Errorf("the project has no host %s (%s)", host, path)
	} else if err != nil {
		return Host{}, err
	}
	h := Host{VolumeGroups: make([]string, 0, len(file.Storage.VolumeGroups))}
	for name := range file.Storage.VolumeGroups {
		h.VolumeGroups = append(h.VolumeGroups, name)
	}
	sort.Strings(h.VolumeGroups)
	return h, nil
}

// VSwitch is what the commands read from a vSwitch's topology file.
type VSwitch struct {
	Name     string
	VLAN     int
	Clusters map[string]bool // the clusters on it
}

// VSwitches reads the vSwitch files of the project at root, sorted by file name.
func VSwitches(root string) ([]VSwitch, error) {
	paths, err := filepath.Glob(VSwitchFile(root, "*"))
	if err != nil {
		return nil, err
	}
	switches := make([]VSwitch, 0, len(paths))
	for _, path := range paths {
		var file struct {
			Name     string               `yaml:"name"`
			VLAN     int                  `yaml:"vlan"`
			Clusters map[string]yaml.Node `yaml:"clusters"`
		}
		if err := read(path, &file); err != nil {
			return nil, err
		}
		v := VSwitch{Name: file.Name, VLAN: file.VLAN, Clusters: make(map[string]bool, len(file.Clusters))}
		for c := range file.Clusters {
			v.Clusters[c] = true
		}
		switches = append(switches, v)
	}
	return switches, nil
}

// read parses the YAML file at path into out; a missing file's error satisfies errors.Is(err, os.ErrNotExist).
func read(path string, out any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := yaml.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}
