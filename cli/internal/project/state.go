// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package project

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

var (
	bucketPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
	regionPattern = regexp.MustCompile(`^[a-z][a-z0-9-.]*$`)
)

// checkRegion refuses a region's name that is not lower-case letters, digits, dashes and dots.
func checkRegion(region string) error {
	if !regionPattern.MatchString(region) {
		return fmt.Errorf("region %q: lower-case letters, digits, dashes and dots, starting with a letter", region)
	}
	return nil
}

// Backends names the OpenTofu state backends a cluster's state can be kept in.
var Backends = []string{"s3"}

// S3State is state kept in an S3-compatible bucket: its name, its endpoint's https URL and its region.
type S3State struct {
	Bucket   string `yaml:"bucket"`
	Endpoint string `yaml:"endpoint"`
	Region   string `yaml:"region"`
}

func (s S3State) validate() error {
	if !bucketPattern.MatchString(s.Bucket) {
		return fmt.Errorf("bucket %q: 3 to 63 lower-case letters, digits, dots and hyphens, starting and ending with a letter or digit", s.Bucket)
	}
	if err := checkRegion(s.Region); err != nil {
		return err
	}
	if u, err := url.Parse(s.Endpoint); err != nil || u.Scheme != "https" || u.Host == "" || strings.ContainsAny(s.Endpoint, "\"$") {
		return fmt.Errorf("endpoint %q: an https URL, without quotes or dollar signs", s.Endpoint)
	}
	return nil
}

// StateBackend is where one cluster's OpenTofu state is kept: exactly one backend, named by its key.
type StateBackend struct {
	S3 *S3State `yaml:"s3"`
}

// Empty says no backend is named.
func (b StateBackend) Empty() bool { return b.S3 == nil }

func (b StateBackend) validate() error {
	if b.S3 == nil {
		return fmt.Errorf("no state backend: one of %s", strings.Join(Backends, ", "))
	}
	return b.S3.validate()
}

// UnmarshalYAML reads a backend: a mapping of exactly one key, the backend's name.
func (b *StateBackend) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.MappingNode || len(node.Content) != 2 {
		return fmt.Errorf("line %d: a state backend is one key, its name: one of %s", node.Line, strings.Join(Backends, ", "))
	}
	switch key := node.Content[0].Value; key {
	case "s3":
		b.S3 = &S3State{}
		return node.Content[1].Decode(b.S3)
	default:
		return fmt.Errorf("line %d: %s is not a state backend: one of %s", node.Line, key, strings.Join(Backends, ", "))
	}
}

// StateSettings is the project file's state block: the backend a new cluster takes when it is given none.
type StateSettings struct {
	Default *StateBackend `yaml:"default"`
}

// UnmarshalYAML reads the state block, and refuses the flat block of v0.1.0, which autark8s update moves.
func (s *StateSettings) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: state is a mapping", node.Line)
	}
	for i := 0; i < len(node.Content); i += 2 {
		if key := node.Content[i].Value; key != "default" {
			return fmt.Errorf("state.%s: the state's settings are under state.default.s3; run autark8s update, which moves them", key)
		}
	}
	type plain StateSettings
	return node.Decode((*plain)(s))
}

// setStateDefault sets the project's default state backend in the project file.
func setStateDefault(file *yaml.Node, s S3State) error {
	for _, kv := range [][2]string{{"bucket", s.Bucket}, {"endpoint", s.Endpoint}, {"region", s.Region}} {
		if err := setIn(file, []string{"state", "default", "s3", kv[0]}, kv[1]); err != nil {
			return err
		}
	}
	return nil
}
