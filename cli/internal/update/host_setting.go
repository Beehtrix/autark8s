// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// host_setting.go holds the step that renames a setting of the host files.

package update

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/a-h-i/autark8s/cli/internal/topology"
	"github.com/a-h-i/autark8s/cli/internal/yamledit"
)

// RenameHostSetting renames a top-level key in every topology/hosts/*.yaml, keeping its value and the rest of the file.
type RenameHostSetting struct{ From, To string }

// Apply edits each host file that has the key, and refuses one that has both keys.
func (s RenameHostSetting) Apply(env Env) ([]string, error) {
	files, err := filepath.Glob(topology.HostFile(env.Root, "*"))
	if err != nil {
		return nil, err
	}
	var changed []string
	for _, f := range files {
		rel := "topology/hosts/" + filepath.Base(f)
		doc, err := os.ReadFile(f)
		if err != nil {
			return changed, err
		}
		docs, err := yamlDocuments(doc)
		if err != nil {
			return changed, fmt.Errorf("%s: %w", rel, err)
		}
		if len(docs) == 0 {
			continue
		}
		key := yamledit.Key(docs[0], s.From)
		if key == nil {
			continue
		}
		if yamledit.Key(docs[0], s.To) != nil {
			return changed, fmt.Errorf("%s has both %s and %s; remove %s", rel, s.From, s.To, s.From)
		}
		start, end, err := scalarSpan(doc, key)
		if err != nil {
			return changed, fmt.Errorf("%s: %w", rel, err)
		}
		out := append(append(append([]byte{}, doc[:start]...), s.To...), doc[end:]...)
		if err := os.WriteFile(f, out, 0o644); err != nil {
			return changed, err
		}
		changed = append(changed, rel)
	}
	return changed, nil
}
