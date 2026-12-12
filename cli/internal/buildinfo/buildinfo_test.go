// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package buildinfo_test

import (
	"testing"

	"github.com/a-h-i/autark8s/cli/internal/buildinfo"
)

func TestAReleaseStampIsItsTagWithOrWithoutTheV(t *testing.T) {
	for stamp, want := range map[string]string{"0.1.0": "v0.1.0", "v0.1.0": "v0.1.0", "1.4.2-rc.3": "v1.4.2-rc.3"} {
		if b := buildinfo.Parse(stamp); b.Tag() != want || b.String() != want {
			t.Errorf("%q: tag %q, called %q, want %q", stamp, b.Tag(), b.String(), want)
		}
	}
}

func TestAnyOtherStampIsNoReleaseAndKeepsItsName(t *testing.T) {
	for stamp, want := range map[string]string{"dev": "dev", "@AUTARK8S_TAG@": "@AUTARK8S_TAG@", "": buildinfo.Dev} {
		if b := buildinfo.Parse(stamp); b.Tag() != "" || b.String() != want {
			t.Errorf("%q: tag %q, called %q, want no tag and %q", stamp, b.Tag(), b.String(), want)
		}
	}
}
