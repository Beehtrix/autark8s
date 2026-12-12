// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package release

import (
	"regexp"
)

const (
	oidcIssuer = "https://token.actions.githubusercontent.com"
	workflow   = ".github/workflows/release.yaml"
)

// CosignVersion is the cosign that verifies a release, stamped at build time from the release's autark8s-tools/mise.toml.
var CosignVersion string

var ghcrArtifact = regexp.MustCompile(`^oci://ghcr\.io/([a-z0-9._-]+)/([a-z0-9._-]+)/kubernetes$`)

// ParseArtifact returns the owner and repository of an artifact at oci://ghcr.io/<owner>/<repo>/kubernetes.
func ParseArtifact(artifact string) (owner, repo string, ok bool) {
	m := ghcrArtifact.FindStringSubmatch(artifact)
	if m == nil {
		return "", "", false
	}
	return m[1], m[2], true
}

// Signer holds Go regexps over the issuer and subject of the artifact's keyless cosign certificate.
type Signer struct {
	Issuer  string
	Subject string
}

// FluxSigner is the release workflow of <owner>/<repo> for oci://ghcr.io/<owner>/<repo>/kubernetes, else nil.
func FluxSigner(artifact string) *Signer {
	owner, repo, ok := ParseArtifact(artifact)
	if !ok {
		return nil
	}
	return &Signer{
		Issuer:  "^" + regexp.QuoteMeta(oidcIssuer) + "$",
		Subject: "^" + regexp.QuoteMeta("https://github.com/"+owner+"/"+repo+"/"+workflow+"@refs/tags/") + `v[0-9]+\.[0-9]+\.[0-9]+(-rc\.[0-9]+)?$`,
	}
}

// CosignIdentity is cosign's flags for the release workflow of Repository, run on the tag at commit.
func CosignIdentity(tag, commit string) []string {
	return []string{
		"--certificate-oidc-issuer", oidcIssuer,
		"--certificate-identity", "https://github.com/" + Repository + "/" + workflow + "@refs/tags/" + tag,
		"--certificate-github-workflow-repository", Repository,
		"--certificate-github-workflow-ref", "refs/tags/" + tag,
		"--certificate-github-workflow-sha", commit,
	}
}
