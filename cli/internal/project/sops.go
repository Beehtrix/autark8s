// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.
package project

import (
	"bytes"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"text/template"

	"gopkg.in/yaml.v3"
)

// SOPSFile is the name of the file that says who can decrypt what.
const SOPSFile = ".sops.yaml"

//go:embed sops.yaml.tmpl
var sopsTemplate string

type recipient struct{ Name, Key string }

// sopsConfig returns the SOPS configuration the project file of the project at root gives: a rule
// per cluster that has an age key, and one for what only admins read.
func sopsConfig(root string) ([]byte, error) {
	have, err := ReadSettings(root)
	if err != nil {
		return nil, err
	}
	var admins, clusters []recipient
	for name, a := range have.Admins {
		if a.AgeKey != "" {
			admins = append(admins, recipient{name, a.AgeKey})
		}
	}
	if len(admins) == 0 {
		return nil, fmt.Errorf("no admin has an age key in %s: add one with `autark8s admin add --age`", File)
	}
	for name, c := range have.Clusters {
		if c.AgeKey != "" {
			clusters = append(clusters, recipient{name, c.AgeKey})
		}
	}
	sort.Slice(admins, func(i, j int) bool { return admins[i].Name < admins[j].Name })
	sort.Slice(clusters, func(i, j int) bool { return clusters[i].Name < clusters[j].Name })
	var out bytes.Buffer
	err = template.Must(template.New(SOPSFile).Parse(sopsTemplate)).Execute(&out, struct{ Admins, Clusters []recipient }{admins, clusters})
	return out.Bytes(), err
}

// SOPSChange is what a render did to the SOPS configuration.
type SOPSChange int

const (
	// SOPSUnchanged: the file was already what the project file gives.
	SOPSUnchanged SOPSChange = iota
	// SOPSRewritten: the file's text changed, and every path keeps its recipients.
	SOPSRewritten
	// SOPSRecipientsChanged: some path has other recipients than before, so secrets need re-encrypting.
	SOPSRecipientsChanged
)

// RenderSOPS writes the SOPS configuration of the project at root from its project file, and says
// what changed.
func RenderSOPS(root string) (SOPSChange, error) {
	want, err := sopsConfig(root)
	if err != nil {
		return SOPSUnchanged, err
	}
	path := filepath.Join(root, SOPSFile)
	have, err := os.ReadFile(path)
	if err == nil && bytes.Equal(have, want) {
		return SOPSUnchanged, nil
	}
	change := SOPSRecipientsChanged
	if before, ok := sopsRecipients(have); err == nil && ok {
		if after, ok := sopsRecipients(want); ok && reflect.DeepEqual(before, after) {
			change = SOPSRewritten
		}
	}
	return change, os.WriteFile(path, want, 0o644)
}

// sopsRecipients reads a SOPS configuration's rules in order, each as its path pattern followed by its
// age recipients, sorted. It says false for a file it can't read that way.
func sopsRecipients(config []byte) ([][]string, bool) {
	var file struct {
		Rules []struct {
			Path string `yaml:"path_regex"`
			Age  any    `yaml:"age"`
		} `yaml:"creation_rules"`
	}
	if yaml.Unmarshal(config, &file) != nil || len(file.Rules) == 0 {
		return nil, false
	}
	var rules [][]string
	for _, r := range file.Rules {
		var keys []string
		switch age := r.Age.(type) {
		case string:
			for _, k := range strings.Split(age, ",") {
				keys = append(keys, strings.TrimSpace(k))
			}
		case []any:
			for _, k := range age {
				s, ok := k.(string)
				if !ok {
					return nil, false
				}
				keys = append(keys, s)
			}
		default:
			return nil, false
		}
		sort.Strings(keys)
		rules = append(rules, append([]string{r.Path}, keys...))
	}
	return rules, true
}

// SOPSIsCurrent says whether the SOPS configuration of the project at root is what its project file gives.
func SOPSIsCurrent(root string) (bool, error) {
	want, err := sopsConfig(root)
	if err != nil {
		return false, err
	}
	have, err := os.ReadFile(filepath.Join(root, SOPSFile))
	if err != nil && !os.IsNotExist(err) {
		return false, err
	}
	return bytes.Equal(have, want), nil
}
