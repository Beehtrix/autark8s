// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package update_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/a-h-i/autark8s/cli/internal/update"
)

// candidates lists v0.0.4, v0.1.0's two candidates and v0.1.0.
var candidates = releases("v0.0.4", "v0.1.0-rc.1", "v0.1.0-rc.2", "v0.1.0")

const (
	hostFile    = "topology/hosts/host-1.yaml"
	clusterFile = "kubernetes/a/a.autark8s.yaml"
	modulesFile = "tofu/clusters/a/main.tf"
)

// v004Project is a project as v0.0.4 left it, with what v0.1.0's snapshot changes: a host that locks its memory,
// no release-age excludes, no signature check, the modules by tag and cluster a's lgtm files as v0.0.4 ships them.
func v004Project(t *testing.T) string {
	t.Helper()
	root := newProject(t, "v0.0.4", "a")
	write(t, root, modulesFile, strings.ReplaceAll(read(t, root, modulesFile), "?tag="+pinned, "?tag=v0.0.4"))
	write(t, root, clusterFile, strings.ReplaceAll(strings.ReplaceAll(read(t, root, clusterFile), "tag: "+pinned, "tag: v0.0.4"), digestOf(pinned), digestOf("v0.0.4")))
	beforeTheSignatureCheck(t, root, "a")
	write(t, root, "mise.toml", strings.Replace(read(t, root, "mise.toml"), releaseAgeLines, "", 1))
	write(t, root, hostFile, "name: host-1\nlock_memory: true\nstorage:\n  volume_groups:\n    vms: { on: a }\n")
	autark8s(t, "--project", root, "add", "component", "a", "app:lgtm")
	patch, rules := lgtmMerges(t, "")
	commitFiles(t, root, map[string]string{at(patchFile, "a"): patch.Bases["v0.0.4"], at(rulesFile, "a"): rules.Bases["v0.0.4"]})
	return root
}

// updateTo runs the update to the release with the registered snapshots and fails on an error or a stop.
func updateTo(t *testing.T, root, to string) outcome {
	t.Helper()
	res, err := runUpdate(t, root, update.Options{Releases: candidates, To: to, Snapshots: update.Registered(), Apply: true})
	if err != nil {
		t.Fatalf("update to %s: %v\n%s", to, err, res.out)
	}
	if got := git(t, root, "log", "-1", "--format=%s"); got != "chore(deps): update autark8s to "+to {
		t.Fatalf("update to %s ended with commit %q", to, got)
	}
	return res
}

// changedInHead lists the files the last commit changed.
func changedInHead(t *testing.T, root string) []string {
	t.Helper()
	return strings.Fields(git(t, root, "diff-tree", "--no-commit-id", "--name-only", "-r", "HEAD"))
}

// moved is content with its pins on from moved to to: the tags, the host collection's version and the digests.
func moved(content, from, to string) string {
	return strings.NewReplacer(
		digestOf(from), digestOf(to), moduleDigestOf(from), moduleDigestOf(to),
		from, to, strings.TrimPrefix(from, "v"), strings.TrimPrefix(to, "v"),
	).Replace(content)
}

// onlyPinsMoved fails unless every file the last commit changed differs from its parent only by its pins moving
// from from to to.
func onlyPinsMoved(t *testing.T, root, from, to string) {
	t.Helper()
	changed := changedInHead(t, root)
	if !slices.Contains(changed, "mise.toml") {
		t.Errorf("%s's commit does not move mise.toml: %v", to, changed)
	}
	for _, f := range changed {
		before, after := git(t, root, "show", "HEAD~1:"+f), git(t, root, "show", "HEAD:"+f)
		if want := moved(before, from, to); after != want {
			t.Errorf("%s's commit changes %s beyond its pins:\n%s\nwant:\n%s", to, f, after, want)
		}
	}
}

func TestAProjectMovedToACandidateTakesEveryStepOfItsReleasesSnapshot(t *testing.T) {
	root := v004Project(t)
	patch, rules := lgtmMerges(t, "")

	updateTo(t, root, "v0.1.0-rc.1")

	changed := changedInHead(t, root)
	for _, f := range []string{hostFile, "mise.toml", clusterFile, modulesFile, at(rulesFile, "a")} {
		if !slices.Contains(changed, f) {
			t.Errorf("v0.1.0-rc.1's commit does not change %s: %v", f, changed)
		}
	}
	if got := read(t, root, hostFile); !strings.Contains(got, "preallocate_memory: true") || strings.Contains(got, "lock_memory") {
		t.Errorf("the host's setting is not renamed:\n%s", got)
	}
	if got := read(t, root, "mise.toml"); !strings.Contains(got, releaseAgeLines) {
		t.Errorf("mise.toml has no release-age excludes:\n%s", got)
	}
	if got := read(t, root, clusterFile); !verifyLines.MatchString(got) {
		t.Errorf("the cluster has no signature check:\n%s", got)
	}
	if got := read(t, root, modulesFile); !strings.Contains(got, "?digest="+moduleDigestOf("v0.1.0-rc.1")) || strings.Contains(got, "?tag=") {
		t.Errorf("the modules are not pinned by the candidate's digest:\n%s", got)
	}
	if read(t, root, at(patchFile, "a")) != patch.Theirs || read(t, root, at(rulesFile, "a")) != rules.Theirs {
		t.Error("the lgtm files are not v0.1.0's")
	}
}

func TestFromACandidateEachLaterCandidateAndTheReleaseMoveOnlyThePins(t *testing.T) {
	root := v004Project(t)
	updateTo(t, root, "v0.1.0-rc.1")

	from := "v0.1.0-rc.1"
	for _, to := range []string{"v0.1.0-rc.2", "v0.1.0"} {
		res := updateTo(t, root, to)
		onlyPinsMoved(t, root, from, to)
		if strings.Contains(res.out, "conflict") {
			t.Errorf("the update to %s names a conflict:\n%s", to, res.out)
		}
		from = to
	}
}

func TestAProjectThatTookTheCandidatesEndsAsOneMovedToTheReleaseDirectly(t *testing.T) {
	direct, viaCandidates := v004Project(t), v004Project(t)
	start := git(t, direct, "rev-parse", "HEAD")
	updateTo(t, direct, "v0.1.0")
	for _, to := range []string{"v0.1.0-rc.1", "v0.1.0-rc.2", "v0.1.0"} {
		updateTo(t, viaCandidates, to)
	}

	changed := strings.Fields(git(t, direct, "diff", "--name-only", start, "HEAD"))
	if len(changed) == 0 {
		t.Fatal("the update to v0.1.0 changed nothing")
	}
	for _, f := range changed {
		if got, want := read(t, viaCandidates, f), read(t, direct, f); got != want {
			t.Errorf("%s through the candidates:\n%s\nwant, as moved to v0.1.0 directly:\n%s", f, got, want)
		}
	}
}

func TestAnEditMadeOnACandidateIsKeptByTheNextCandidateAndTheRelease(t *testing.T) {
	root := v004Project(t)
	updateTo(t, root, "v0.1.0-rc.1")
	_, rules := lgtmMerges(t, "")
	alert := rules.Theirs[strings.Index(rules.Theirs, "        - alert: MimirTenantNearSeriesLimit\n"):]
	alert = alert[:strings.Index(alert[1:], "        - alert: ")+1]
	edits := map[string]string{
		at(rulesFile, "a"): strings.Replace(read(t, root, at(rulesFile, "a")), alert, "", 1),
		hostFile:           strings.Replace(read(t, root, hostFile), "preallocate_memory: true", "preallocate_memory: false # mine", 1),
		"mise.toml":        strings.Replace(read(t, root, "mise.toml"), `["autark8s", "autark8s-tools"]`, `["autark8s", "autark8s-tools", "jq"]`, 1),
	}
	commitFiles(t, root, edits)

	from := "v0.1.0-rc.1"
	for _, to := range []string{"v0.1.0-rc.2", "v0.1.0"} {
		updateTo(t, root, to)
		onlyPinsMoved(t, root, from, to)
		for f, edited := range edits {
			if got, want := read(t, root, f), moved(edited, "v0.1.0-rc.1", to); got != want {
				t.Errorf("at %s, %s lost its edit:\n%s\nwant:\n%s", to, f, got, want)
			}
		}
		from = to
	}
}

func TestAReleaseThatDeploysAloneStillEndsTheUpdateFromItsCandidate(t *testing.T) {
	root := newProject(t, pinned, "a")
	list := releases(pinned, "v0.1.0-rc.1", "v0.1.0", "v0.2.0")
	snapshots := update.Snapshots{"v0.1.0": {DeployAlone: true}}
	res, err := runUpdate(t, root, update.Options{Releases: list, To: "v0.1.0-rc.1", Snapshots: snapshots, Apply: true})
	if err != nil || strings.Contains(res.out, "deployed on its own") {
		t.Fatalf("to the candidate, as the target: %v\n%s", err, res.out)
	}

	res, err = runUpdate(t, root, update.Options{Releases: list, Snapshots: snapshots, Apply: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := git(t, root, "log", "--format=%s", "-2"); got != "chore(deps): update autark8s to v0.1.0\nchore(deps): update autark8s to v0.1.0-rc.1" {
		t.Errorf("commits:\n%s", got)
	}
	if !strings.Contains(res.out, "v0.1.0 must be deployed on its own") || !strings.Contains(res.out, "short of v0.2.0") {
		t.Errorf("the update does not end at v0.1.0:\n%s", res.out)
	}
}
