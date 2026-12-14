// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package homepath

import "testing"

func TestExpandReplacesOnlyTheHomeFolder(t *testing.T) {
	t.Setenv("HOME", "/home/ada")
	for in, want := range map[string]string{
		"~":             "/home/ada",
		"~/.ssh/id.pub": "/home/ada/.ssh/id.pub",
		"~bob/.ssh":     "~bob/.ssh",
		"/abs/~/x":      "/abs/~/x",
		"rel/path":      "rel/path",
		"v0.2.0":        "v0.2.0",
		"oci://host/x~": "oci://host/x~",
		"":              "",
	} {
		if got := Expand(in); got != want {
			t.Errorf("Expand(%q) = %q, want %q", in, got, want)
		}
	}
}
