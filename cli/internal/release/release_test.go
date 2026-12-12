// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package release_test

import (
	"regexp"
	"testing"

	"github.com/a-h-i/autark8s/cli/internal/release"
)

func TestCollectionURLIsParsedBackAndMovedToAnotherRelease(t *testing.T) {
	for _, tag := range []string{"v0.1.0", "v0.1.0-rc.1", "v12.3.45"} {
		url := release.CollectionURL(tag)
		got, ok := release.CollectionTag(url)
		if !ok || got != tag {
			t.Errorf("CollectionTag(%q) = %q, %v; want %q", url, got, ok, tag)
		}
		moved, err := release.WithCollectionTag(url, "v0.2.0")
		if err != nil || moved != release.CollectionURL("v0.2.0") {
			t.Errorf("WithCollectionTag(%q) = %q, %v; want %q", url, moved, err, release.CollectionURL("v0.2.0"))
		}
		if !release.NamesCollection(url) {
			t.Errorf("NamesCollection(%q) = false", url)
		}
	}
}

func TestCollectionURLIsTheReleaseAsset(t *testing.T) {
	want := "https://github.com/a-h-i/autark8s/releases/download/v0.1.0/autark8s-host-0.1.0.tar.gz"
	if got := release.CollectionURL("v0.1.0"); got != want {
		t.Errorf("CollectionURL = %q, want %q", got, want)
	}
	if got := release.AssetURL(release.WebBase, "v0.1.0", release.CollectionAsset("v0.1.0")); got != want {
		t.Errorf("AssetURL = %q, want %q", got, want)
	}
}

func TestWithCollectionTagRefusesAnotherURL(t *testing.T) {
	if _, err := release.WithCollectionTag("https://example.com/host.tar.gz", "v0.2.0"); err == nil {
		t.Error("a URL that is not a release asset was accepted")
	}
	if _, ok := release.CollectionTag("../dist/autark8s-host-0.0.0.tar.gz"); ok {
		t.Error("a folder's tarball was read as a release's")
	}
}

func TestDocsURL(t *testing.T) {
	for tag, want := range map[string]string{
		"v0.1.0":      "https://autark8s.org/docs/v0.1",
		"v0.1.0-rc.1": "https://autark8s.org/docs/v0.1",
		"0.2.7":       "https://autark8s.org/docs/v0.2",
		"":            "https://autark8s.org/docs/latest",
		"dev":         "https://autark8s.org/docs/latest",
	} {
		if got := release.DocsURL(tag); got != want {
			t.Errorf("DocsURL(%q) = %q, want %q", tag, got, want)
		}
	}
}

func flag(args []string, name string) string {
	for i, a := range args {
		if a == name {
			return args[i+1]
		}
	}
	return ""
}

func TestFluxAcceptsTheIdentityCosignChecks(t *testing.T) {
	signer := release.FluxSigner(release.PlatformArtifact)
	if signer == nil {
		t.Fatal("no signer for the platform's artifact")
	}
	issuer, subject := regexp.MustCompile(signer.Issuer), regexp.MustCompile(signer.Subject)
	for _, tag := range []string{"v0.1.0", "v0.1.0-rc.1"} {
		args := release.CosignIdentity(tag, "abc")
		if !issuer.MatchString(flag(args, "--certificate-oidc-issuer")) || !subject.MatchString(flag(args, "--certificate-identity")) {
			t.Errorf("Flux's regexps %+v do not match cosign's identity %v", signer, args)
		}
	}
	if subject.MatchString(flag(release.CosignIdentity("main", "abc"), "--certificate-identity")) {
		t.Error("Flux accepts a branch")
	}
}

func TestOnlyAGhcrArtifactHasASigner(t *testing.T) {
	if release.FluxSigner("oci://registry.example.com/x/kubernetes") != nil {
		t.Error("a mirror has a signer")
	}
	if owner, repo, ok := release.ParseArtifact("oci://ghcr.io/some-owner/re.po/kubernetes"); !ok || owner != "some-owner" || repo != "re.po" {
		t.Errorf("ParseArtifact = %q, %q, %v", owner, repo, ok)
	}
}

func TestModulesAreFetchedByTheDigestVerifiedForATag(t *testing.T) {
	tag, ok := release.ModuleTag(release.ModuleArtifact + "?tag=v0.1.0")
	if !ok || tag != "v0.1.0" {
		t.Errorf("ModuleTag = %q, %v", tag, ok)
	}
	for _, other := range []string{release.ModuleArtifact, release.ModuleArtifact + "?digest=sha256:aa", "oci://registry.example.com/tofu?tag=v0.1.0", "../tofu"} {
		if _, ok := release.ModuleTag(other); ok {
			t.Errorf("ModuleTag(%q) names a release", other)
		}
	}
	if got, want := release.ModuleByDigest("sha256:aa"), "oci://ghcr.io/a-h-i/autark8s/tofu?digest=sha256:aa"; got != want {
		t.Errorf("ModuleByDigest = %q, want %q", got, want)
	}
}
