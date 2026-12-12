// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// version.go parses release tags and orders them, for choosing the versions an update takes.

package update

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var versionPattern = regexp.MustCompile(`^v(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?$`)

// version is a release tag, vX.Y.Z with an optional pre-release suffix.
type version struct {
	tag   string
	nums  [3]int
	extra string
}

// parseVersion reads a release tag; it fails for anything that is not vX.Y.Z or vX.Y.Z-suffix.
func parseVersion(tag string) (version, error) {
	m := versionPattern.FindStringSubmatch(tag)
	if m == nil {
		return version{}, fmt.Errorf("%q is not a release tag (vX.Y.Z)", tag)
	}
	v := version{tag: tag, extra: m[4]}
	for i := range v.nums {
		v.nums[i], _ = strconv.Atoi(m[i+1])
	}
	return v, nil
}

// full says the release is not a release candidate or other pre-release.
func (v version) full() bool { return v.extra == "" }

// release is the tag of the full release v is a pre-release of, or v's own.
func (v version) release() string { return fmt.Sprintf("v%d.%d.%d", v.nums[0], v.nums[1], v.nums[2]) }

// compare returns -1, 0 or 1 as v is older than, the same as or newer than w.
func (v version) compare(w version) int {
	if c := slices.Compare(v.nums[:], w.nums[:]); c != 0 {
		return c
	}
	switch {
	case v.extra == w.extra:
		return 0
	case v.extra == "":
		return 1
	case w.extra == "":
		return -1
	}
	return comparePreRelease(v.extra, w.extra)
}

// comparePreRelease orders two pre-release suffixes by their dot-separated parts, numbers before text.
func comparePreRelease(a, b string) int {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(as) && i < len(bs); i++ {
		an, aerr := strconv.Atoi(as[i])
		bn, berr := strconv.Atoi(bs[i])
		switch {
		case aerr == nil && berr == nil && an != bn:
			return cmpInt(an, bn)
		case aerr == nil && berr != nil:
			return -1
		case aerr != nil && berr == nil:
			return 1
		case aerr != nil && berr != nil && as[i] != bs[i]:
			return strings.Compare(as[i], bs[i])
		}
	}
	return cmpInt(len(as), len(bs))
}

func cmpInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}
