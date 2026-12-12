package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// platformKinds are the parts of the platform a cluster takes, each a folder of the cluster directory.
var platformKinds = []string{"controllers", "configs", "apps"}

var platformPath = regexp.MustCompile(`(?:^|/)autark8s/(?:` + strings.Join(platformKinds, "|") + `)/([^/]+)`)

// checkID rejects an id that is empty, a dot segment, or holds a character no component name has.
func checkID(id, entry string) (string, error) {
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, ":?") {
		return "", fmt.Errorf("cannot derive a component id from %s", entry)
	}
	return id, nil
}

// idOf is the component id of a kustomization entry, or "" for a file.
func idOf(entry string) (string, error) {
	if strings.HasSuffix(entry, ".yaml") || strings.HasSuffix(entry, ".yml") {
		return "", nil
	}
	if m := platformPath.FindStringSubmatch(entry); m != nil {
		return checkID(m[1], entry)
	}
	return checkID(strings.SplitN(strings.TrimPrefix(entry, "./"), "/", 2)[0], entry)
}

type kustomizationFile struct {
	Resources  []string       `yaml:"resources"`
	Components []string       `yaml:"components"`
	Other      map[string]any `yaml:",inline"`
}

// clusterIDs is the set of component ids a cluster directory deploys, sorted.
func clusterIDs(dir, name string) ([]string, error) {
	set := map[string]bool{}
	for _, kind := range platformKinds {
		var k kustomizationFile
		if err := readYAML(filepath.Join(dir, kind, "kustomization.yaml"), &k); err != nil {
			return nil, err
		}
		for _, e := range append(k.Resources, k.Components...) {
			id, err := idOf(e)
			if err != nil {
				return nil, fmt.Errorf("%s/%s/kustomization.yaml: %w", dir, kind, err)
			}
			if id != "" {
				set[id] = true
			}
		}
	}
	fluxFile := filepath.Join(dir, name+".autark8s.yaml")
	data, err := os.ReadFile(fluxFile)
	if err != nil {
		return nil, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	for {
		var doc struct {
			Kind string `yaml:"kind"`
			Spec struct {
				Components []string `yaml:"components"`
			} `yaml:"spec"`
		}
		if err := dec.Decode(&doc); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, fmt.Errorf("%s: %w", fluxFile, err)
		}
		if doc.Kind != "Kustomization" {
			continue
		}
		for _, c := range doc.Spec.Components {
			id, err := checkID(c[strings.LastIndex(c, "/")+1:], c)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", fluxFile, err)
			}
			set[id] = true
		}
	}
	ids := make([]string, 0, len(set))
	for id := range set {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids, nil
}

// deployedIDs is each cluster's ids, by cluster name, for the clusters under kubernetes/.
func deployedIDs(kubernetes string) (map[string][]string, error) {
	files, err := filepath.Glob(filepath.Join(kubernetes, "*", "*.autark8s.yaml"))
	if err != nil {
		return nil, err
	}
	out := map[string][]string{}
	for _, f := range files {
		dir := filepath.Dir(f)
		name := filepath.Base(dir)
		if out[name], err = clusterIDs(dir, name); err != nil {
			return nil, err
		}
	}
	return out, nil
}
