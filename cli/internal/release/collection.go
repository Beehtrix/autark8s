// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package release

import (
	"fmt"
	"regexp"
	"strings"
)

const collectionPrefix = "autark8s-host-"

// collectionURL splits a collection's URL into what comes before the tag, the tag, and what follows the version.
var collectionURL = regexp.MustCompile(`^(.*/releases/download/)([^/]+)/` + collectionPrefix + `(.+)(\.tar\.gz)$`)

// CollectionAsset is the name of the host collection's tarball in a release.
func CollectionAsset(tag string) string {
	return collectionPrefix + strings.TrimPrefix(tag, "v") + ".tar.gz"
}

// CollectionURL is where the host collection of a release is downloaded.
func CollectionURL(tag string) string {
	return WebBase + "/" + Repository + "/releases/download/" + tag + "/" + CollectionAsset(tag)
}

// NamesCollection reports whether a string names a host collection's tarball.
func NamesCollection(s string) bool {
	return strings.Contains(s, collectionPrefix)
}

// CollectionTag returns the release a collection's URL names.
func CollectionTag(url string) (string, bool) {
	m := collectionURL.FindStringSubmatch(url)
	if m == nil {
		return "", false
	}
	return m[2], true
}

// WithCollectionTag writes tag into a collection's URL, which carries it twice.
func WithCollectionTag(url, tag string) (string, error) {
	m := collectionURL.FindStringSubmatch(url)
	if m == nil {
		return "", fmt.Errorf("%q is not a release asset's URL", url)
	}
	return m[1] + tag + "/" + collectionPrefix + strings.TrimPrefix(tag, "v") + m[4], nil
}
