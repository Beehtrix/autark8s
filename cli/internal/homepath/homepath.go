// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Package homepath expands the home folder in a path a person typed.
package homepath

import (
	"os"
	"path/filepath"
	"strings"
)

// Expand returns path with a leading ~ or ~/ replaced by the home folder; ~user and any other path are returned as given.
func Expand(path string) string {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	return filepath.Join(home, path[1:])
}
