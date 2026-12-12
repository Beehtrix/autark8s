// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package release

import "strings"

// ModuleArtifact is where the release workflow publishes and signs the platform's OpenTofu modules.
const ModuleArtifact = "oci://ghcr.io/" + Repository + "/tofu"

// The query keys of a module source on ModuleArtifact: a release by tag, or by the digest verified for it.
const (
	ModuleTagKey    = "tag"
	ModuleDigestKey = "digest"
)

// ModuleByDigest is the module package's source that OpenTofu fetches by a verified digest.
func ModuleByDigest(digest string) string {
	return ModuleArtifact + "?" + ModuleDigestKey + "=" + digest
}

// ModuleTag returns the release a module package's source names by tag, or false for any other source.
func ModuleTag(modules string) (string, bool) {
	address, query, _ := strings.Cut(modules, "?")
	if strings.TrimRight(address, "/") != ModuleArtifact {
		return "", false
	}
	var tag string
	for _, part := range strings.Split(query, "&") {
		if v, ok := strings.CutPrefix(part, ModuleTagKey+"="); ok {
			tag = v
		}
	}
	return tag, tag != ""
}
