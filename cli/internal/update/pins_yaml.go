// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// pins_yaml.go finds the pins in YAML files: the platform's collection in ansible/requirements.yml and
// each cluster's OCIRepository.

package update

import (
	"bytes"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/a-h-i/autark8s/cli/internal/release"
	"gopkg.in/yaml.v3"

	"github.com/a-h-i/autark8s/cli/internal/yamledit"
)

const ansibleFile = "ansible/requirements.yml"

// scalarSpan returns the byte range of a YAML scalar's text in doc, without its quotes.
func scalarSpan(doc []byte, n *yaml.Node) (int, int, error) {
	if n.Kind != yaml.ScalarNode || n.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0 || strings.Contains(n.Value, "\n") {
		return 0, 0, fmt.Errorf("line %d: expected a one-line scalar", n.Line)
	}
	offset := 0
	for line := 1; line < n.Line; line++ {
		i := bytes.IndexByte(doc[offset:], '\n')
		if i < 0 {
			return 0, 0, fmt.Errorf("line %d is not in the file", n.Line)
		}
		offset += i + 1
	}
	rest := doc[offset:]
	if i := bytes.IndexByte(rest, '\n'); i >= 0 {
		rest = rest[:i]
	}
	offset += len(string([]rune(string(rest))[:n.Column-1]))
	if n.Style&(yaml.DoubleQuotedStyle|yaml.SingleQuotedStyle) != 0 {
		offset++
	}
	end := offset + len(n.Value)
	if end > len(doc) || string(doc[offset:end]) != n.Value {
		return 0, 0, fmt.Errorf("line %d: %q is not written as it is read", n.Line, n.Value)
	}
	return offset, end, nil
}

// yamlDocuments parses every document of a file; node positions are lines of the whole file.
func yamlDocuments(doc []byte) ([]*yaml.Node, error) {
	decoded, err := yamledit.Decode(doc)
	if err != nil {
		return nil, err
	}
	var docs []*yaml.Node
	for _, n := range decoded {
		if len(n.Content) > 0 {
			docs = append(docs, n.Content[0])
		}
	}
	return docs, nil
}

// scanAnsible reads the platform's entry under collections in ansible/requirements.yml.
func (s *pinSet) scanAnsible() error {
	doc, err := s.read(ansibleFile)
	if err != nil {
		return err
	}
	docs, err := yamlDocuments(doc)
	if err != nil {
		return fmt.Errorf("%s: %w", ansibleFile, err)
	}
	for _, d := range docs {
		collections := yamledit.Get(d, "collections")
		if collections == nil {
			continue
		}
		for _, item := range collections.Content {
			name := yamledit.Get(item, "name")
			if name == nil || !release.NamesCollection(name.Value) {
				continue
			}
			tag, ok := release.CollectionTag(name.Value)
			if !ok {
				s.add(pin{file: ansibleFile, name: "the platform's collection " + name.Value, folder: true})
				return nil
			}
			start, end, err := scalarSpan(doc, name)
			if err != nil {
				return fmt.Errorf("%s: %w", ansibleFile, err)
			}
			s.add(pin{file: ansibleFile, name: "the platform's collection", release: tag, start: start, end: end,
				render: func(tag string, _ Digests) (string, error) { return release.WithCollectionTag(name.Value, tag) }})
			return nil
		}
	}
	return fmt.Errorf("%s has no entry for the platform's host collection", ansibleFile)
}

// scanKubernetes reads each cluster's OCIRepository: its tag, and its digest where it has one.
func (s *pinSet) scanKubernetes() error {
	files, err := filepath.Glob(filepath.Join(s.root, "kubernetes", "*", "*.autark8s.yaml"))
	if err != nil {
		return err
	}
	for _, f := range files {
		cluster := filepath.Base(filepath.Dir(f))
		if filepath.Base(f) != cluster+".autark8s.yaml" {
			continue
		}
		rel := "kubernetes/" + cluster + "/" + cluster + ".autark8s.yaml"
		doc, err := s.read(rel)
		if err != nil {
			return err
		}
		docs, err := yamlDocuments(doc)
		if err != nil {
			return fmt.Errorf("%s: %w", rel, err)
		}
		found := false
		for _, d := range docs {
			if yamledit.Get(d, "kind") == nil || yamledit.Get(d, "kind").Value != "OCIRepository" {
				continue
			}
			found = true
			if err := s.scanOCIRepository(rel, doc, d); err != nil {
				return err
			}
		}
		if !found {
			return fmt.Errorf("%s has no OCIRepository", rel)
		}
	}
	return nil
}

// scanOCIRepository adds the pins of one OCIRepository: spec.ref.tag, and spec.ref.digest where it has one,
// which is read from the registry, over plain HTTP when spec.insecure is true.
func (s *pinSet) scanOCIRepository(rel string, doc []byte, d *yaml.Node) error {
	spec := yamledit.Get(d, "spec")
	url, ref := yamledit.Get(spec, "url"), yamledit.Get(yamledit.Get(spec, "ref"), "tag")
	if url == nil || ref == nil {
		return fmt.Errorf("%s: the OCIRepository has no spec.url or spec.ref.tag", rel)
	}
	start, end, err := scalarSpan(doc, ref)
	if err != nil {
		return fmt.Errorf("%s: %w", rel, err)
	}
	insecure := yamledit.Get(spec, "insecure")
	plainHTTP := insecure != nil && insecure.Value == "true"
	s.add(pin{file: rel, name: "OCIRepository spec.ref.tag", release: ref.Value, artifact: url.Value, upstream: release.PlatformArtifact, insecure: plainHTTP, start: start, end: end,
		render: func(release string, _ Digests) (string, error) { return release, nil }})
	if digest := yamledit.Get(yamledit.Get(spec, "ref"), "digest"); digest != nil {
		start, end, err := scalarSpan(doc, digest)
		if err != nil {
			return fmt.Errorf("%s: %w", rel, err)
		}
		s.add(pin{file: rel, name: "OCIRepository spec.ref.digest", artifact: url.Value, upstream: release.PlatformArtifact, insecure: plainHTTP, digest: true, start: start, end: end,
			render: func(tag string, digests Digests) (string, error) {
				return digests.Digest(release.PlatformArtifact, tag, false)
			}})
	}
	return nil
}
