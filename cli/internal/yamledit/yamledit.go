// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Package yamledit changes YAML files through their node tree, keeping their comments.
package yamledit

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

// Edit decodes every document of the file at path and calls change with them. When change says it
// changed something, Edit writes the documents back at indent 2 and keeps the file's mode. An empty
// file is passed as one document without content.
func Edit(path string, change func(docs []*yaml.Node) (changed bool, err error)) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	docs, err := Read(path)
	if err != nil {
		return err
	}
	if changed, err := change(docs); err != nil || !changed {
		return err
	}
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	for _, doc := range docs {
		if err := enc.Encode(doc); err != nil {
			return err
		}
	}
	if err := enc.Close(); err != nil {
		return err
	}
	return os.WriteFile(path, out.Bytes(), info.Mode().Perm())
}

// Read decodes every document of the file at path. An empty file is one document without content.
func Read(path string) ([]*yaml.Node, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	docs, err := Decode(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if len(docs) == 0 {
		docs = []*yaml.Node{{Kind: yaml.DocumentNode}}
	}
	return docs, nil
}

// Decode decodes every document of raw.
func Decode(raw []byte) ([]*yaml.Node, error) {
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	var docs []*yaml.Node
	for {
		var doc yaml.Node
		if err := dec.Decode(&doc); errors.Is(err, io.EOF) {
			return docs, nil
		} else if err != nil {
			return nil, err
		}
		docs = append(docs, &doc)
	}
}

// Get is the value of key in the mapping m, or nil when m is not a mapping or lacks the key.
func Get(m *yaml.Node, key string) *yaml.Node {
	_, v := entry(m, key)
	return v
}

// Scalar is the text of the value of key in the mapping m, or empty.
func Scalar(m *yaml.Node, key string) string {
	if v := Get(m, key); v != nil {
		return v.Value
	}
	return ""
}

// Key is the node of the key itself in the mapping m, or nil.
func Key(m *yaml.Node, key string) *yaml.Node {
	k, _ := entry(m, key)
	return k
}

func entry(m *yaml.Node, key string) (k, v *yaml.Node) {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil, nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i], m.Content[i+1]
		}
	}
	return nil, nil
}

// EnsureMap is the mapping under key in m, added empty when m lacks the key.
func EnsureMap(m *yaml.Node, key string) (*yaml.Node, error) {
	return ensure(m, key, yaml.MappingNode, "a mapping")
}

// EnsureSeq is the sequence under key in m, added empty when m lacks the key.
func EnsureSeq(m *yaml.Node, key string) (*yaml.Node, error) {
	return ensure(m, key, yaml.SequenceNode, "a list")
}

func ensure(m *yaml.Node, key string, kind yaml.Kind, what string) (*yaml.Node, error) {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("cannot add %s: not inside a mapping", key)
	}
	if v := Get(m, key); v != nil {
		if v.Kind != kind {
			return nil, fmt.Errorf("%s is not %s", key, what)
		}
		return v, nil
	}
	v := &yaml.Node{Kind: kind}
	m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: key}, v)
	return v, nil
}

// EndOfMapping returns the byte offset of the end of the last line a block mapping holds, and the column
// its keys start at. It fails for a mapping written in flow style or ending in a multi-line value.
func EndOfMapping(doc []byte, m *yaml.Node) (offset, indent int, err error) {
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
