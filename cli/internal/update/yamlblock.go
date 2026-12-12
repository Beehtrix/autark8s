// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// yamlblock.go holds the step that writes the signature check into each cluster's OCIRepository, and the
// edit that appends a block to a mapping of a YAML file without touching anything else.

package update

import (
	"bytes"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/a-h-i/autark8s/cli/internal/release"
	"gopkg.in/yaml.v3"

	"github.com/a-h-i/autark8s/cli/internal/yamledit"
)

// SignatureCheck writes the cosign `verify` block into the OCIRepository of each cluster whose artifact is
// at oci://ghcr.io/<owner>/<repo>/kubernetes and that has none. A mirror, and a cluster that has a verify
// block, are left as they are. The block is the one the release that introduced it writes.
type SignatureCheck struct{}

// verifyBlockV010 is the block as v0.1.0 writes it, for <owner>/<repo>.
//
//go:embed snapshots/v0.1.0/verify.yaml
var verifyBlockV010 string

// verifyBlock is v0.1.0's check for <owner>/<repo>'s release workflow, with the comment and the lines of the block.
func verifyBlock(owner, repo string) []string {
	block := strings.NewReplacer("<owner>", regexp.QuoteMeta(owner), "<repo>", regexp.QuoteMeta(repo)).Replace(verifyBlockV010)
	return strings.Split(strings.TrimSuffix(block, "\n"), "\n")
}

// Apply writes the block where it is missing and returns the files it changed.
func (SignatureCheck) Apply(env Env) ([]string, error) {
	files, err := filepath.Glob(filepath.Join(env.Root, "kubernetes", "*", "*.autark8s.yaml"))
	if err != nil {
		return nil, err
	}
	var changed []string
	for _, f := range files {
		cluster := filepath.Base(filepath.Dir(f))
		if filepath.Base(f) != cluster+".autark8s.yaml" {
			continue
		}
		rel := "kubernetes/" + cluster + "/" + cluster + ".autark8s.yaml"
		doc, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		out, err := withSignatureCheck(doc)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", rel, err)
		}
		if bytes.Equal(out, doc) {
			continue
		}
		info, err := os.Stat(f)
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(f, out, info.Mode().Perm()); err != nil {
			return nil, err
		}
		changed = append(changed, rel)
	}
	sort.Strings(changed)
	return changed, nil
}

// withSignatureCheck returns doc with the block added to each OCIRepository that needs it.
func withSignatureCheck(doc []byte) ([]byte, error) {
	docs, err := yamlDocuments(doc)
	if err != nil {
		return nil, err
	}
	type edit struct {
		at    int
		block string
	}
	var edits []edit
	for _, d := range docs {
		if kind := yamledit.Get(d, "kind"); kind == nil || kind.Value != "OCIRepository" {
			continue
		}
		spec := yamledit.Get(d, "spec")
		url := yamledit.Get(spec, "url")
		if url == nil || yamledit.Get(spec, "verify") != nil {
			continue
		}
		owner, repo, ok := release.ParseArtifact(url.Value)
		if !ok {
			continue
		}
		at, indent, err := endOfMapping(doc, spec)
		if err != nil {
			return nil, err
		}
		lines := verifyBlock(owner, repo)
		for i := range lines {
			lines[i] = strings.Repeat(" ", indent) + lines[i]
		}
		edits = append(edits, edit{at, "\n" + strings.Join(lines, "\n")})
	}
	out := append([]byte(nil), doc...)
	for i := len(edits) - 1; i >= 0; i-- {
		e := edits[i]
		out = append(out[:e.at:e.at], append([]byte(e.block), out[e.at:]...)...)
	}
	return out, nil
}

// endOfMapping returns the byte offset of the end of the last line a block mapping holds, and the column
// its keys start at. It fails for a mapping written in flow style or ending in a multi-line value.
func endOfMapping(doc []byte, m *yaml.Node) (offset, indent int, err error) {
	if m.Kind != yaml.MappingNode || m.Style&yaml.FlowStyle != 0 || len(m.Content) == 0 {
		return 0, 0, fmt.Errorf("line %d: expected a block mapping", m.Line)
	}
	last := lastNode(m)
	if last.Kind != yaml.ScalarNode || last.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0 || strings.Contains(last.Value, "\n") || last.Style&yaml.FlowStyle != 0 {
		return 0, 0, fmt.Errorf("line %d: the mapping ends in a value that is not one line", last.Line)
	}
	offset = 0
	for line := 1; line <= last.Line; line++ {
		i := bytes.IndexByte(doc[offset:], '\n')
		if i < 0 {
			if line != last.Line {
				return 0, 0, fmt.Errorf("line %d is not in the file", last.Line)
			}
			return len(doc), m.Content[0].Column - 1, nil
		}
		if line == last.Line {
			return offset + i, m.Content[0].Column - 1, nil
		}
		offset += i + 1
	}
	return offset, m.Content[0].Column - 1, nil
}

// lastNode returns the last node of n in the file: the deepest last child.
func lastNode(n *yaml.Node) *yaml.Node {
	for len(n.Content) > 0 {
		n = n.Content[len(n.Content)-1]
	}
	return n
}
