// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package update

import (
	"strings"
	"testing"
)

func TestPreflightRefusesWhatCannotBeUpdatedAndReturnsTheVersionOfACleanProject(t *testing.T) {
	release := func(file, r string) pin { return pin{file: file, name: "autark8s", release: r} }
	for name, c := range map[string]struct {
		pins    []pin
		changes []string
		want    string
	}{
		"a folder pin": {
			pins: []pin{release("mise.toml", "v0.0.2"), {file: "ansible/requirements.yml", name: "autark8s.host", folder: true}},
			want: "pins a folder of the platform, not a release; it follows that checkout and cannot be updated:\n  ansible/requirements.yml: autark8s.host",
		},
		"pins on different releases": {
			pins: []pin{release("mise.toml", "v0.0.2"), release("ansible/requirements.yml", "v0.0.3")},
			want: "the pins name different releases",
		},
		"an unparsable pin": {
			pins: []pin{release("mise.toml", "latest")},
			want: "the project's pin:",
		},
		"uncommitted changes": {
			pins:    []pin{release("mise.toml", "v0.0.2")},
			changes: []string{"mise.toml", "AGENTS.md"},
			want:    "commit or stash the uncommitted changes first:\n  mise.toml\n  AGENTS.md",
		},
	} {
		if _, err := preflight(&pinSet{pins: c.pins}, c.changes); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %v, want %q", name, err, c.want)
		}
	}

	current, err := preflight(&pinSet{pins: []pin{release("mise.toml", "v0.0.2"), release("ansible/requirements.yml", "v0.0.2")}}, nil)
	if err != nil || current.tag != "v0.0.2" {
		t.Errorf("a clean project: %+v, %v, want v0.0.2", current, err)
	}
}
