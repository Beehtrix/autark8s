// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// state_default.go holds the step that moves the project file's state bucket under state.default.s3.

package update

import (
	"errors"
	"os"
	"path/filepath"
	"slices"

	"gopkg.in/yaml.v3"

	"github.com/a-h-i/autark8s/cli/internal/yamledit"
)

// projectFile is the project's settings file.
const projectFile = "autark8s.yaml"

// StateDefault moves the bucket, endpoint and region of autark8s.yaml's state block, as v0.1.0 writes them, under
// state.default.s3, with their values and comments. A file without them is left alone.
type StateDefault struct{}

// Apply moves the block and returns autark8s.yaml, or returns nothing when there is nothing to move.
func (StateDefault) Apply(env Env) ([]string, error) {
	path := filepath.Join(env.Root, projectFile)
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return nil, nil
	}
	moved := false
	err := yamledit.Edit(path, func(docs []*yaml.Node) (bool, error) {
		if len(docs) == 0 || len(docs[0].Content) == 0 {
			return false, nil
		}
		state := yamledit.Get(docs[0].Content[0], "state")
		if state == nil || state.Kind != yaml.MappingNode {
			return false, nil
		}
		s3 := &yaml.Node{Kind: yaml.MappingNode}
		var rest []*yaml.Node
		for i := 0; i < len(state.Content); i += 2 {
			if slices.Contains([]string{"bucket", "endpoint", "region"}, state.Content[i].Value) {
				s3.Content = append(s3.Content, state.Content[i], state.Content[i+1])
			} else {
				rest = append(rest, state.Content[i], state.Content[i+1])
			}
		}
		if len(s3.Content) == 0 {
			return false, nil
		}
		if yamledit.Get(state, "default") != nil {
			return false, errors.New(projectFile + " has state.default and the state's bucket beside it: keep one")
		}
		def := &yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{{Kind: yaml.ScalarNode, Value: "s3"}, s3}}
		state.Content = append([]*yaml.Node{{Kind: yaml.ScalarNode, Value: "default"}, def}, rest...)
		moved = true
		return true, nil
	})
	if err != nil || !moved {
		return nil, err
	}
	return []string{projectFile}, nil
}
