// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package project

import (
	"github.com/a-h-i/autark8s/cli/internal/topology"
)

// The helpers below write one part of a cluster, without its secrets, for tests that need it on disk.

func writeFiles(files []file) ([]string, error) {
	var paths []string
	for _, f := range files {
		if err := writeNew(f.path, f.content); err != nil {
			return paths, err
		}
		paths = append(paths, f.path)
	}
	return paths, nil
}

func addTopology(root string, c Cluster) (string, error) {
	f, err := c.topologyFile(root)
	if err != nil {
		return "", err
	}
	return f.path, writeNew(f.path, f.content)
}

func addTalos(root, cluster string) ([]string, error) {
	c, err := topology.ReadCluster(root, cluster)
	if err != nil {
		return nil, err
	}
	return writeFiles(talosFiles(root, c))
}

func addTofu(root string, t TofuRoot) ([]string, error) {
	files, err := t.rootFiles(root)
	if err != nil {
		return nil, err
	}
	return writeFiles(files)
}

func addKubernetes(root string, k KubernetesFolder) ([]string, error) {
	c, err := topology.ReadCluster(root, k.Cluster)
	if err != nil {
		return nil, err
	}
	k.ID = c.ID
	files, err := k.folderFiles(root)
	if err != nil {
		return nil, err
	}
	return writeFiles(files)
}

func setClusterAgeKey(root, cluster, recipient string) (bool, SOPSChange, error) {
	if err := setValue(root, []string{"clusters", cluster, "age_key"}, recipient); err != nil {
		return false, SOPSUnchanged, err
	}
	return renderAfterChange(root)
}
