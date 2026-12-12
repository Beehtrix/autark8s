// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Package release owns what a release of the platform is called and where it is: the repository, the
// artifact, the collection's asset, the documentation and the identity that signs it. `autark8s init` and
// `add` write these into a project and `autark8s update` reads them back.
package release

import (
	"fmt"
	"net/url"
	"strings"
)

// Repository is where the platform's releases are.
const Repository = "a-h-i/autark8s"

// PlatformArtifact is where the release workflow publishes and signs the platform's Kubernetes artifact.
const PlatformArtifact = "oci://ghcr.io/" + Repository + "/kubernetes"

// WebBase is GitHub's website, where a release's page and assets are.
const WebBase = "https://github.com"

const docsBase = "https://autark8s.org/docs"

// PageURL is the release's page on GitHub.
func PageURL(tag string) string {
	return WebBase + "/" + Repository + "/releases/tag/" + tag
}

// AssetURL is the download address of a release's asset under base, such as WebBase.
func AssetURL(base, tag, asset string) string {
	return fmt.Sprintf("%s/%s/releases/download/%s/%s", base, Repository, url.PathEscape(tag), url.PathEscape(asset))
}

// DocsURL is the website's documentation for a release: its minor line, or latest for an empty or unparsable tag.
func DocsURL(tag string) string {
	parts := strings.SplitN(strings.TrimPrefix(tag, "v"), ".", 3)
	if len(parts) < 2 {
		return docsBase + "/latest"
	}
	return docsBase + "/v" + parts[0] + "." + parts[1]
}
