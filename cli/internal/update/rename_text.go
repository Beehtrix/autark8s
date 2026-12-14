// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// rename_text.go holds the step that rewrites the command names a project's own files carry.

package update

import (
	"os"
	"path/filepath"
	"strings"
)

// RenameText replaces each Old with its New in the file at Path, which a project may lack. The pairs are the
// command names as text, so a file that already holds the new names, or never held the old, is left alone.
type RenameText struct {
	Path  string
	Pairs [][2]string
}

// Apply rewrites the file and returns it, or returns nothing when no old name is in it.
func (r RenameText) Apply(env Env) ([]string, error) {
	path := filepath.Join(env.Root, r.Path)
	doc, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	out := string(doc)
	for _, pair := range r.Pairs {
		out = strings.ReplaceAll(out, pair[0], pair[1])
	}
	if out == string(doc) {
		return nil, nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, []byte(out), info.Mode().Perm()); err != nil {
		return nil, err
	}
	return []string{r.Path}, nil
}
