// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package update_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/a-h-i/autark8s/cli/internal/update"
)

const (
	patchFile = "kubernetes/%s/apps/lgtm/alertmanager-patch.yaml"
	rulesFile = "kubernetes/%s/configs/platform-monitoring/lgtm/mimir.yaml"
)

// lgtmMerges returns the registered merges of v0.1.0's snapshot by path, with the cluster's name in place of the
// token.
func lgtmMerges(t *testing.T, cluster string) (patch, rules update.Merge) {
	t.Helper()
	for _, step := range update.Registered()["v0.1.0"].Steps {
		m, ok := step.(update.Merge)
		if !ok {
			continue
		}
		switch strings.ReplaceAll(m.Path, "<cluster>", "%s") {
		case patchFile:
			patch = m
		case rulesFile:
			rules = m
		}
	}
	if patch.Theirs == "" || rules.Theirs == "" {
		t.Fatalf("v0.1.0 does not merge both lgtm files: %q, %q", patch.Path, rules.Path)
	}
	return patch, rules
}

// lgtmProject is a project made at v0.0.2 whose clusters each have the lgtm files as v0.0.3 ships them, for those
// named in withLGTM; the others have no lgtm. It returns the root, a commit of those files, and the merges.
func lgtmProject(t *testing.T, withLGTM []string, others ...string) (string, update.Merge, update.Merge) {
	t.Helper()
	root := newProject(t, pinned, append(append([]string{}, withLGTM...), others...)...)
	patch, rules := lgtmMerges(t, "")
	files := map[string]string{}
	for _, c := range withLGTM {
		autark8s(t, "--project", root, "add", "component", c, "app:lgtm")
		if got := read(t, root, at(patchFile, c)); got != patch.Theirs {
			t.Errorf("v0.1.0 carries alertmanager-patch.yaml as it is not what `add component` writes:\n%s", got)
		}
		if got := read(t, root, at(rulesFile, c)); got != rules.Theirs {
			t.Errorf("v0.1.0 carries mimir.yaml as it is not what `add component` writes:\n%s", got)
		}
		files[strings.ReplaceAll(patchFile, "%s", c)] = patch.Bases["v0.0.1"]
		files[strings.ReplaceAll(rulesFile, "%s", c)] = rules.Bases["v0.0.1"]
	}
	if len(files) > 0 {
		commitFiles(t, root, files)
	}
	return root, patch, rules
}

// toV010 updates the project from v0.0.2 with v0.1.0's two lgtm merges.
func toV010(t *testing.T, root string, patch, rules update.Merge) (outcome, error) {
	t.Helper()
	snapshots := update.Snapshots{"v0.1.0": {Steps: []update.Step{update.PinStep{}, patch, rules}}}
	return runUpdate(t, root, update.Options{Releases: releases(pinned, "v0.1.0"), Snapshots: snapshots, Yes: true})
}

// replaceOnce returns content with old replaced by new, failing when old is not there.
func replaceOnce(t *testing.T, content, old, new string) string {
	t.Helper()
	if !strings.Contains(content, old) {
		t.Fatalf("no %q to replace", old)
	}
	return strings.Replace(content, old, new, 1)
}

func at(file, cluster string) string { return strings.ReplaceAll(file, "%s", cluster) }

func TestAnUntouchedLGTMClusterGetsTheFixedFilesAndAClusterWithoutLGTMGetsNone(t *testing.T) {
	root, patch, rules := lgtmProject(t, []string{"a"}, "b")
	start := git(t, root, "rev-parse", "HEAD")

	res, err := toV010(t, root, patch, rules)
	if err != nil {
		t.Fatalf("%v\n%s", err, res.out)
	}

	if got := read(t, root, at(patchFile, "a")); got != patch.Theirs {
		t.Errorf("alertmanager-patch.yaml is not the fixed file:\n%s", got)
	}
	if got := read(t, root, at(rulesFile, "a")); got != rules.Theirs {
		t.Errorf("mimir.yaml is not the fixed file:\n%s", got)
	}
	if got := git(t, root, "diff", "--name-only", start, "HEAD", "--", "kubernetes/a/apps/lgtm", "kubernetes/a/configs/platform-monitoring/lgtm"); got != at(patchFile, "a")+"\n"+at(rulesFile, "a") {
		t.Errorf("the lgtm files in v0.1.0's commit:\n%s", got)
	}
	for _, f := range []string{at(patchFile, "b"), at(rulesFile, "b")} {
		if _, err := os.Stat(filepath.Join(root, f)); !os.IsNotExist(err) {
			t.Errorf("%s was written for a cluster without lgtm", f)
		}
	}
}

func TestAProjectWithoutLGTMIsChangedByThePinsAlone(t *testing.T) {
	root, patch, rules := lgtmProject(t, nil, "a")
	start := git(t, root, "rev-parse", "HEAD")

	res, err := toV010(t, root, patch, rules)
	if err != nil {
		t.Fatalf("%v\n%s", err, res.out)
	}

	if got := git(t, root, "diff", "--name-only", start, "HEAD"); strings.Contains(got, "lgtm") {
		t.Errorf("v0.1.0's commit changed lgtm files in a project without lgtm:\n%s", got)
	}
}

func TestEachOfTwoClustersWithLGTMGetsTheFixedFiles(t *testing.T) {
	root, patch, rules := lgtmProject(t, []string{"a", "b"})

	res, err := toV010(t, root, patch, rules)
	if err != nil {
		t.Fatalf("%v\n%s", err, res.out)
	}

	for _, c := range []string{"a", "b"} {
		if got := read(t, root, at(patchFile, c)); got != patch.Theirs {
			t.Errorf("cluster %s: alertmanager-patch.yaml is not the fixed file", c)
		}
		if got := read(t, root, at(rulesFile, c)); got != rules.Theirs {
			t.Errorf("cluster %s: mimir.yaml is not the fixed file", c)
		}
	}
}

func TestAnUnrelatedEditToMimirRulesIsKeptAndTheNewAlertsComeIn(t *testing.T) {
	root, patch, rules := lgtmProject(t, []string{"a"})
	own := "        - alert: AdoptersOwnAlert\n          expr: vector(1)\n"
	commitFiles(t, root, map[string]string{at(rulesFile, "a"): rules.Bases["v0.0.1"] + own})

	res, err := toV010(t, root, patch, rules)
	if err != nil {
		t.Fatalf("%v\n%s", err, res.out)
	}

	if got := read(t, root, at(rulesFile, "a")); got != rules.Theirs+own {
		t.Errorf("mimir.yaml:\n%s", got)
	}
}

func TestTheFlagWorkaroundOfTheAlertmanagerPatchMergesWithTheFix(t *testing.T) {
	root, patch, rules := lgtmProject(t, []string{"a"})
	workaround := "      extraArgs:\n        alertmanager.tenants-exempt-from-config-validation-for-existing-config: a,hosts\n"
	ours := replaceOnce(t, patch.Bases["v0.0.1"], "\n    alertmanager:\n", "\n    alertmanager:\n"+workaround)
	commitFiles(t, root, map[string]string{at(patchFile, "a"): ours})

	res, err := toV010(t, root, patch, rules)
	if err != nil {
		t.Fatalf("%v\n%s", err, res.out)
	}

	if want := replaceOnce(t, patch.Theirs, "\n    alertmanager:\n", "\n    alertmanager:\n"+workaround); read(t, root, at(patchFile, "a")) != want {
		t.Errorf("alertmanager-patch.yaml:\n%s\nwant:\n%s", read(t, root, at(patchFile, "a")), want)
	}
}

func TestAWorkaroundAppendedWhereTheFixRewritesTheMountsStopsWithGitsMarkers(t *testing.T) {
	root, patch, rules := lgtmProject(t, []string{"a"})
	ours := patch.Bases["v0.0.1"] + "      extraArgs:\n        alertmanager.tenants-exempt-from-config-validation-for-existing-config: a,hosts\n"
	commitFiles(t, root, map[string]string{at(patchFile, "a"): ours})

	res, err := toV010(t, root, patch, rules)

	if !errors.Is(err, update.ErrStopped) {
		t.Fatalf("error %v, want the stop\n%s", err, res.out)
	}
	if want := "  " + at(patchFile, "a") + ": conflict\n"; !strings.Contains(res.out, want) {
		t.Errorf("the stop does not say %q:\n%s", want, res.out)
	}
	if got := read(t, root, at(patchFile, "a")); !strings.Contains(got, "<<<<<<< ours\n") || !strings.Contains(got, "alertmanager.tenants-exempt-from-config-validation-for-existing-config: a,hosts") || !strings.Contains(got, ">>>>>>> v0.1.0\n") {
		t.Errorf("the file has no markers around the workaround:\n%s", got)
	}
	if got := read(t, root, at(rulesFile, "a")); got != rules.Theirs {
		t.Error("mimir.yaml, which merges cleanly, was not merged after the other file stopped")
	}
}

func TestAConflictOnOneClusterStopsOnlyAfterTheOtherClustersAreMerged(t *testing.T) {
	root, patch, rules := lgtmProject(t, []string{"a", "b"})
	ours := patch.Bases["v0.0.1"] + "      extraArgs:\n        alertmanager.tenants-exempt-from-config-validation-for-existing-config: a,hosts\n"
	commitFiles(t, root, map[string]string{at(patchFile, "a"): ours})

	res, err := toV010(t, root, patch, rules)

	if !errors.Is(err, update.ErrStopped) {
		t.Fatalf("error %v, want the stop\n%s", err, res.out)
	}
	if !strings.Contains(res.out, "  "+at(patchFile, "a")+": conflict\n") || strings.Contains(res.out, at(patchFile, "b")) {
		t.Errorf("the stop does not name cluster a's file alone:\n%s", res.out)
	}
	if !strings.Contains(res.out, "how to settle a conflict: https://autark8s.org/docs/latest/runbooks/update-a-project/\n") {
		t.Errorf("the stop does not point at the runbook:\n%s", res.out)
	}
	if got := read(t, root, at(patchFile, "b")); got != patch.Theirs {
		t.Error("cluster b's alertmanager-patch.yaml was not merged after cluster a's stopped")
	}
}

func TestAnOlderLinesPatchIsNotAStepToANewerLineAndItsMergesStillBringTheFix(t *testing.T) {
	root, patch, rules := lgtmProject(t, []string{"a"})
	start := git(t, root, "rev-parse", "HEAD")
	list := branched{fakeReleases: releases(pinned, "v0.0.3", "v0.0.4", "v0.1.0"), on: map[string]string{"v0.0.4": "release/v0.0"}}
	snapshots := update.Snapshots{"v0.1.0": {Steps: []update.Step{update.PinStep{}, patch, rules}}}
	verify := fakeVerifier{refuse: map[string]string{"v0.0.4": "v0.0.4 was verified"}}

	res, err := runUpdate(t, root, update.Options{Releases: list, Snapshots: snapshots, Verify: verify, Yes: true})
	if err != nil {
		t.Fatalf("%v\n%s", err, res.out)
	}

	if got := git(t, root, "log", "--format=%s", start+"..HEAD"); got != "chore(deps): update autark8s to v0.1.0\nchore(deps): update autark8s to v0.0.3" {
		t.Errorf("commits:\n%s", got)
	}
	if got := read(t, root, at(patchFile, "a")); got != patch.Theirs {
		t.Errorf("alertmanager-patch.yaml is not the fixed file:\n%s", got)
	}
	if got := read(t, root, at(rulesFile, "a")); got != rules.Theirs {
		t.Errorf("mimir.yaml is not the fixed file:\n%s", got)
	}
}

func TestAnEditToAV004ProjectsMimirRulesMergesAgainstWhatV004Shipped(t *testing.T) {
	root := newProject(t, "v0.0.4", "a")
	main, repo := "tofu/clusters/a/main.tf", "kubernetes/a/a.autark8s.yaml"
	write(t, root, main, strings.ReplaceAll(read(t, root, main), "?tag="+pinned, "?tag=v0.0.4"))
	write(t, root, repo, strings.ReplaceAll(strings.ReplaceAll(read(t, root, repo), "tag: "+pinned, "tag: v0.0.4"), digestOf(pinned), digestOf("v0.0.4")))
	autark8s(t, "--project", root, "add", "component", "a", "app:lgtm")
	patch, rules := lgtmMerges(t, "")
	ours := replaceOnce(t, rules.Bases["v0.0.4"], "          for: 5m\n          labels:\n            severity: critical\n          annotations:\n            summary: A tenant has no Alertmanager", "          for: 10m\n          labels:\n            severity: critical\n          annotations:\n            summary: A tenant has no Alertmanager")
	commitFiles(t, root, map[string]string{at(patchFile, "a"): patch.Bases["v0.0.4"], at(rulesFile, "a"): ours})
	snapshots := update.Snapshots{"v0.1.0": {Steps: []update.Step{update.PinStep{}, patch, rules}}}

	res, err := runUpdate(t, root, update.Options{Releases: releases("v0.0.4", "v0.1.0"), Snapshots: snapshots, Yes: true})
	if err != nil {
		t.Fatalf("%v\n%s", err, res.out)
	}

	want := replaceOnce(t, rules.Theirs, "          for: 5m\n          labels:\n            severity: critical\n          annotations:\n            summary: A tenant has no Alertmanager", "          for: 10m\n          labels:\n            severity: critical\n          annotations:\n            summary: A tenant has no Alertmanager")
	if got := read(t, root, at(rulesFile, "a")); got != want {
		t.Errorf("mimir.yaml:\n%s", got)
	}
	if got := read(t, root, at(patchFile, "a")); got != patch.Theirs {
		t.Errorf("alertmanager-patch.yaml:\n%s", got)
	}
}
