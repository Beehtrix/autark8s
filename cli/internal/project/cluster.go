// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package project

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"text/template"

	"github.com/a-h-i/autark8s/cli/internal/topology"
)

//go:embed cluster.yaml.tmpl
var clusterStarter string

var clusterTemplate = template.Must(template.New("cluster").Parse(clusterStarter))

var versionPattern = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)

var hostnamePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)

// The versions a new cluster starts on.
const (
	DefaultTalosVersion      = "v1.14.7"
	DefaultKubernetesVersion = "v1.37.3"
)

// maxClusterID is the highest ID the cluster schema allows.
const maxClusterID = 127

// Cluster is what a cluster's starter topology file is written from.
type Cluster struct {
	Name              string
	ID                int // 0 takes the lowest ID no cluster has.
	Data              string
	TalosVersion      string
	KubernetesVersion string
	APIHostname       string
	Hosts             []string
	StoragePool       string
}

func (c Cluster) validate() error {
	if err := checkName(c.Name); err != nil {
		return err
	}
	switch {
	case c.ID < 0 || c.ID > maxClusterID:
		return fmt.Errorf("id %d: must be 1 to %d", c.ID, maxClusterID)
	case c.Data != "internal" && c.Data != "customer":
		return fmt.Errorf("data %q: must be internal or customer", c.Data)
	case !versionPattern.MatchString(c.TalosVersion):
		return fmt.Errorf("Talos version %q: must look like v1.2.3", c.TalosVersion)
	case !versionPattern.MatchString(c.KubernetesVersion):
		return fmt.Errorf("Kubernetes version %q: must look like v1.2.3", c.KubernetesVersion)
	case !hostnamePattern.MatchString(c.APIHostname):
		return fmt.Errorf("API host name %q is not a host name", c.APIHostname)
	case len(c.Hosts) == 0:
		return errors.New("a cluster needs at least one host")
	case c.StoragePool == "":
		return errors.New("storage pool is empty")
	}
	for i, h := range c.Hosts {
		if checkName(h) != nil {
			return fmt.Errorf("host %q is not a host's name", h)
		}
		if slices.Contains(c.Hosts[:i], h) {
			return fmt.Errorf("host %s is named twice", h)
		}
	}
	return nil
}

// AddClusterTopology writes the cluster's starter topology file into the project at root: one
// control plane node on the first host. It never overwrites a file.
func AddClusterTopology(root string, c Cluster) (string, error) {
	if err := c.validate(); err != nil {
		return "", err
	}
	for _, h := range c.Hosts {
		host, err := topology.ReadHost(root, h)
		if err != nil {
			return "", err
		}
		if h == c.Hosts[0] && !slices.Contains(host.VolumeGroups, c.StoragePool) {
			return "", fmt.Errorf("host %s has no volume group %s (it has: %s)", h, c.StoragePool, orNone(host.VolumeGroups))
		}
	}
	used, err := topology.ClusterIDs(root)
	if err != nil {
		return "", err
	}
	if c.ID == 0 {
		if c.ID = lowestFree(used); c.ID == 0 {
			return "", fmt.Errorf("every cluster ID up to %d is taken", maxClusterID)
		}
	} else if other, taken := used[c.ID]; taken {
		return "", fmt.Errorf("id %d is cluster %s's", c.ID, other)
	}
	var out bytes.Buffer
	if err := clusterTemplate.Execute(&out, c); err != nil {
		return "", err
	}
	path := topology.ClusterFile(root, c.Name)
	return path, writeNew(path, out.Bytes())
}

func lowestFree(used map[int]string) int {
	for id := 1; id <= maxClusterID; id++ {
		if _, taken := used[id]; !taken {
			return id
		}
	}
	return 0
}

func orNone(names []string) string {
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}
