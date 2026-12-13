// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.
package project

import (
	"bytes"
	_ "embed"
	"fmt"
	"slices"
	"text/template"

	"github.com/a-h-i/autark8s/cli/internal/topology"
)

//go:embed vswitch.yaml.tmpl
var vswitchStarter string

var vswitchTemplate = template.Must(template.New("vswitch").Parse(vswitchStarter))

// The VLAN IDs the vSwitch schema allows.
const (
	minVLAN = 4000
	maxVLAN = 4091
)

// VSwitch is what a vSwitch's starter topology file is written from.
type VSwitch struct {
	Name     string
	VLAN     int // 0 takes the lowest VLAN no vSwitch has.
	Clusters []string
}

func (v VSwitch) validate() error {
	if err := checkName(v.Name); err != nil {
		return err
	}
	switch {
	case v.VLAN != 0 && (v.VLAN < minVLAN || v.VLAN > maxVLAN):
		return fmt.Errorf("vlan %d: must be %d to %d", v.VLAN, minVLAN, maxVLAN)
	}
	for i, c := range v.Clusters {
		if checkName(c) != nil {
			return fmt.Errorf("cluster %q is not a cluster's name", c)
		}
		if slices.Contains(v.Clusters[:i], c) {
			return fmt.Errorf("cluster %s is named twice", c)
		}
	}
	return nil
}

// AddVSwitch writes the vSwitch's starter topology file into the project at root: its VLAN and the
// clusters on it, with no public addresses. It never overwrites a file.
func AddVSwitch(root string, v VSwitch) (string, error) {
	if err := v.validate(); err != nil {
		return "", err
	}
	for _, c := range v.Clusters {
		if _, err := topology.ReadCluster(root, c); err != nil {
			return "", err
		}
	}
	others, err := topology.VSwitches(root)
	if err != nil {
		return "", err
	}
	vlans := map[int]string{}
	for _, other := range others {
		vlans[other.VLAN] = other.Name
		for _, c := range v.Clusters {
			if other.Clusters[c] {
				return "", fmt.Errorf("cluster %s is on vSwitch %s already", c, other.Name)
			}
		}
	}
	if v.VLAN == 0 {
		for vlan := minVLAN; vlan <= maxVLAN && v.VLAN == 0; vlan++ {
			if _, taken := vlans[vlan]; !taken {
				v.VLAN = vlan
			}
		}
		if v.VLAN == 0 {
			return "", fmt.Errorf("every VLAN from %d to %d is taken", minVLAN, maxVLAN)
		}
	} else if other, taken := vlans[v.VLAN]; taken {
		return "", fmt.Errorf("vlan %d is vSwitch %s's", v.VLAN, other)
	}
	var out bytes.Buffer
	if err := vswitchTemplate.Execute(&out, v); err != nil {
		return "", err
	}
	path := topology.VSwitchFile(root, v.Name)
	return path, writeNew(path, out.Bytes())
}
