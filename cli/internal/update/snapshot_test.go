// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package update

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestEveryMergeHasABaseForEachReleaseBeforeItsVersion holds every registered merge to a base for a project that
// comes from any release before its version: each a notes file in docs/releases, and each version the registry
// has a snapshot for, so a release whose notes are not written yet is held to it too.
func TestEveryMergeHasABaseForEachReleaseBeforeItsVersion(t *testing.T) {
	notes, err := filepath.Glob(filepath.Join("..", "..", "..", "docs", "releases", "v*.md"))
	if err != nil || len(notes) == 0 {
		t.Fatalf("no release notes in docs/releases (%v)", err)
	}
	var released []version
	for _, n := range notes {
		v, err := parseVersion(strings.TrimSuffix(filepath.Base(n), ".md"))
		if err != nil {
			t.Fatalf("%s: %v", n, err)
		}
		released = append(released, v)
	}
	for tag := range Registered() {
		v, err := parseVersion(tag)
		if err != nil {
			t.Fatalf("snapshot %s: %v", tag, err)
		}
		released = append(released, v)
	}
	for tag, snap := range Registered() {
		at, err := parseVersion(tag)
		if err != nil {
			t.Fatalf("snapshot %s: %v", tag, err)
		}
		for _, step := range snap.Steps {
			m, ok := step.(Merge)
			if !ok {
				continue
			}
			for _, r := range released {
				if r.compare(at) < 0 {
					if _, _, err := m.base(r.tag, tag); err != nil {
						t.Errorf("snapshot %s: %v", tag, err)
					}
				}
			}
		}
	}
}
