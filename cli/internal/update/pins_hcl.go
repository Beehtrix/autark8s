// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// pins_hcl.go finds the pins in each cluster's tofu/clusters/<cluster>/main.tf: the source of the
// platform's modules.

package update

import (
	"fmt"
	"github.com/a-h-i/autark8s/cli/internal/release"
	"path"
	"path/filepath"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

// scanTofu reads each cluster's modules: the source of the platform's cluster and cluster-host.
func (s *pinSet) scanTofu() error {
	files, err := filepath.Glob(filepath.Join(s.root, "tofu", "clusters", "*", "main.tf"))
	if err != nil {
		return err
	}
	for _, f := range files {
		rel := "tofu/clusters/" + filepath.Base(filepath.Dir(f)) + "/main.tf"
		doc, err := s.read(rel)
		if err != nil {
			return err
		}
		file, diags := hclsyntax.ParseConfig(doc, rel, hcl.InitialPos)
		if diags.HasErrors() {
			return fmt.Errorf("%s: %s", rel, diags.Error())
		}
		body, _ := file.Body.(*hclsyntax.Body)
		for _, block := range body.Blocks {
			if block.Type != "module" || len(block.Labels) != 1 {
				continue
			}
			attr, ok := block.Body.Attributes["source"]
			if !ok {
				continue
			}
			value, diags := attr.Expr.Value(nil)
			if diags.HasErrors() || !value.Type().Equals(cty.String) {
				continue
			}
			if err := s.addModule(rel, "module."+block.Labels[0]+" source", value.AsString(), attr.Expr.Range()); err != nil {
				return err
			}
		}
	}
	return nil
}

// addModule adds the pin of a module's source when it is one of the platform's modules: by tag, which names
// the release, or by digest, which follows the project's release.
func (s *pinSet) addModule(rel, name, source string, r hcl.Range) error {
	address, _, _ := strings.Cut(source, "?")
	module := path.Base(address)
	if i := strings.LastIndex(address, "//"); strings.Contains(source, "://") && i > strings.Index(address, "://")+2 {
		module = address[i+2:]
		address = address[:i]
	}
	if module != "cluster" && module != "cluster-host" {
		return nil
	}
	if !strings.Contains(source, "://") {
		s.add(pin{file: rel, name: name + " " + source, folder: true})
		return nil
	}
	// The range includes the quotes.
	p := pin{file: rel, name: name, artifact: address, upstream: release.ModuleArtifact, start: r.Start.Byte + 1, end: r.End.Byte - 1}
	switch tag, digest := queryValue(source, release.ModuleTagKey), queryValue(source, release.ModuleDigestKey); {
	case tag != "":
		p.release = tag
		p.render = func(tag string, _ Digests) (string, error) { return setQuery(source, release.ModuleTagKey, tag) }
		if address == release.ModuleArtifact {
			p.toDigest = func(tag string, digests Digests) (string, error) { return moduleByDigest(source, tag, digests) }
		}
	case digest != "":
		p.digest = true
		p.render = func(tag string, digests Digests) (string, error) {
			d, err := digests.Digest(release.ModuleArtifact, tag, false)
			if err != nil {
				return "", err
			}
			return setQuery(source, release.ModuleDigestKey, d)
		}
	default:
		return fmt.Errorf("%s: %s %q has no ?tag= or ?digest=", rel, name, source)
	}
	s.add(p)
	return nil
}

// moduleByDigest returns source with its ?tag= replaced by ?digest= and the release's digest: OpenTofu takes one or the other.
func moduleByDigest(source, tag string, digests Digests) (string, error) {
	d, err := digests.Digest(release.ModuleArtifact, tag, false)
	if err != nil {
		return "", err
	}
	return replaceQuery(source, release.ModuleTagKey, release.ModuleDigestKey, d)
}
