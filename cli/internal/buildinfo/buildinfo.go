// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Package buildinfo reads the release a build of the CLI was stamped with.
package buildinfo

import (
	"strings"
	"unicode"
)

// Dev is what a build that is not a release calls itself.
const Dev = "dev"

// Build is the running CLI's release, or the stamp of a build that is not one.
type Build struct{ tag, stamp string }

// Parse reads the stamp a build was given: a release's version, with or without the leading v; any other stamp is not a release.
func Parse(stamp string) Build {
	v := strings.TrimPrefix(stamp, "v")
	if v == "" || !unicode.IsDigit(rune(v[0])) {
		return Build{stamp: stamp}
	}
	return Build{tag: "v" + v}
}

// Tag is the release's tag, or "" for a build that is not a release.
func (b Build) Tag() string { return b.tag }

// String is the release's tag, or the stamp of a build that is not a release, Dev when it has none.
func (b Build) String() string {
	switch {
	case b.tag != "":
		return b.tag
	case b.stamp != "":
		return b.stamp
	}
	return Dev
}
