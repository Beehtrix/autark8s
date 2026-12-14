// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package update_test

import (
	"github.com/a-h-i/autark8s/cli/internal/release"
	"strings"
	"testing"

	"github.com/a-h-i/autark8s/cli/internal/update"
)

const moduleMirror = "oci://registry.example.com/mirror/tofu"

// moduleMirrorDigests answers moduleDigestOf for moduleMirror, or wrong when it is set, and digestOf for every other artifact.
type moduleMirrorDigests struct{ wrong string }

func (m moduleMirrorDigests) Digest(artifact, tag string, _ bool) (string, error) {
	if artifact == moduleMirror {
		if m.wrong != "" {
			return m.wrong, nil
		}
		return moduleDigestOf(tag), nil
	}
	return digestOf(tag), nil
}

func mainTF(cluster string) string { return "tofu/clusters/" + cluster + "/main.tf" }

// modulesOn rewrites the cluster's module sources from ghcr.io by tag to what by gives, and commits it.
func modulesOn(t *testing.T, root, cluster string, by func(string) string) string {
	t.Helper()
	f := mainTF(cluster)
	before := read(t, root, f)
	ghcr := release.ModuleArtifact + "//"
	after := strings.ReplaceAll(before, ghcr+"cluster?tag="+pinned, by("cluster"))
	after = strings.ReplaceAll(after, ghcr+"cluster-host?tag="+pinned, by("cluster-host"))
	if after == before {
		t.Fatalf("%s takes no module from ghcr.io by tag:\n%s", f, before)
	}
	write(t, root, f, after)
	git(t, root, "commit", "-qam", "modules of "+cluster)
	return after
}

func byDigest(digest string) func(string) string {
	return func(m string) string { return release.ModuleArtifact + "//" + m + "?digest=" + digest }
}

func onModuleMirror(m string) string { return moduleMirror + "//" + m + "?tag=" + pinned }

func TestAV00xProjectsModulesOnGhcrGainTheVerifiedDigestInV010sCommitAndAMirrorKeepsItsTag(t *testing.T) {
	root := newProject(t, pinned, "a", "b", "mirrored")
	before := map[string]string{"a": read(t, root, mainTF("a")), "b": read(t, root, mainTF("b"))}
	mirrored := modulesOn(t, root, "mirrored", onModuleMirror)

	res, err := runUpdate(t, root, update.Options{
		Releases: releases(pinned, "v0.0.3", "v0.1.0"), Snapshots: update.Registered(), Digests: moduleMirrorDigests{}, Apply: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	for c, b := range before {
		want := strings.ReplaceAll(b, "?tag="+pinned, "?digest="+moduleDigestOf("v0.1.0"))
		if got := read(t, root, mainTF(c)); got != want {
			t.Errorf("%s:\n%s\nwant:\n%s", c, got, want)
		}
		if got := git(t, root, "show", "HEAD~1:"+mainTF(c)); got+"\n" != bump(b, "v0.0.3") {
			t.Errorf("%s at v0.0.3:\n%s", c, got)
		}
	}
	if got := read(t, root, mainTF("mirrored")); got != bump(mirrored, "v0.1.0") {
		t.Errorf("the mirror's main.tf:\n%s", got)
	}
	warning := "warning: cluster mirrored takes the platform's OpenTofu modules from " + moduleMirror
	if first, last := strings.Index(res.out, warning), strings.LastIndex(res.out, warning); first < 0 || first > strings.Index(res.out, "updating ") || last < strings.Index(res.out, "release notes:") {
		t.Errorf("want the warning before the update and after the notes:\n%s", res.out)
	}
	if strings.Contains(res.out, "cluster a ") || strings.Contains(res.out, "cluster b ") {
		t.Errorf("a cluster on ghcr.io was warned about:\n%s", res.out)
	}
}

func TestModulesByDigestMoveToEachVersionsVerifiedDigest(t *testing.T) {
	root := newProject(t, pinned, "a")
	before := modulesOn(t, root, "a", byDigest(moduleDigestOf(pinned)))

	if _, err := runUpdate(t, root, update.Options{Releases: releases(pinned, "v0.0.3", "v0.0.4"), Apply: true}); err != nil {
		t.Fatal(err)
	}

	if got, want := read(t, root, mainTF("a")), strings.ReplaceAll(before, moduleDigestOf(pinned), moduleDigestOf("v0.0.4")); got != want {
		t.Errorf("main.tf:\n%s\nwant:\n%s", got, want)
	}
	if got := git(t, root, "show", "HEAD~1:"+mainTF("a")); !strings.Contains(got, moduleDigestOf("v0.0.3")) {
		t.Errorf("main.tf at v0.0.3:\n%s", got)
	}
}

func TestAModuleDigestThatIsNotThePinnedReleasesIsRefusedBeforeAnyChange(t *testing.T) {
	root := newProject(t, pinned, "a")
	modulesOn(t, root, "a", byDigest(moduleDigestOf("v0.0.1")))
	start := git(t, root, "rev-parse", "HEAD")

	_, err := runUpdate(t, root, update.Options{Releases: releases(pinned, "v0.0.3"), Apply: true})
	if err == nil || !strings.Contains(err.Error(), mainTF("a")+": module.cluster source: "+moduleDigestOf("v0.0.1")) || !strings.Contains(err.Error(), pinned) {
		t.Errorf("error %v, want one listing each source with its digest and naming %s", err, pinned)
	}
	unchanged(t, root, start)
}

func TestModulesWhoseSignatureFailsStopTheUpdateBeforeAnyChange(t *testing.T) {
	for name, c := range map[string]struct {
		version string
		digest  bool
	}{
		"a version taken":               {"v0.0.4", false},
		"the pinned release, by digest": {pinned, true},
	} {
		root := newProject(t, pinned, "a")
		if c.digest {
			modulesOn(t, root, "a", byDigest(moduleDigestOf(pinned)))
		}
		start := git(t, root, "rev-parse", "HEAD")
		_, err := runUpdate(t, root, update.Options{
			Releases: releases(pinned, "v0.0.3", "v0.0.4"), Apply: true,
			Verify: fakeVerifier{refuseModules: map[string]string{c.version: "no matching signatures"}},
		})
		if err == nil || !strings.Contains(err.Error(), c.version) || !strings.Contains(err.Error(), "OpenTofu modules") || !strings.Contains(err.Error(), "no matching signatures") {
			t.Errorf("%s: error %v, want one naming %s, the modules and what cosign said", name, err, c.version)
		}
		unchanged(t, root, start)
	}
}

func TestAModuleMirrorWhoseTagNamesAnotherDigestStopsTheUpdateBeforeAnyChange(t *testing.T) {
	root := newProject(t, pinned, "a")
	modulesOn(t, root, "a", onModuleMirror)
	start := git(t, root, "rev-parse", "HEAD")

	_, err := runUpdate(t, root, update.Options{
		Releases: releases(pinned, "v0.0.3"), Digests: moduleMirrorDigests{wrong: digestOf("another")}, Apply: true,
	})
	if err == nil || !strings.Contains(err.Error(), "v0.0.3") || !strings.Contains(err.Error(), mainTF("a")) || !strings.Contains(err.Error(), moduleDigestOf("v0.0.3")) {
		t.Errorf("error %v, want one naming v0.0.3, the cluster's main.tf and the verified digest", err)
	}
	unchanged(t, root, start)
}
