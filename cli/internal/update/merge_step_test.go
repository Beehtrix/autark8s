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
	valuesBase   = "# The values.\nreplicas: 1\nport: 80\nimage: busybox:1.36\n"
	valuesTheirs = "# The values.\nreplicas: 1\nport: 80\nimage: busybox:1.37\n"
)

// valuesMerge is the merge of path to valuesTheirs, from valuesBase as v0.0.2 shipped it.
func valuesMerge(path string) update.Merge {
	return update.Merge{Path: path, Theirs: valuesTheirs, Bases: map[string]string{pinned: valuesBase}}
}

// commitFiles writes each file and commits them.
func commitFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for f, content := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, f)), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, root, f, content)
	}
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "the adopter's files")
}

func TestTheMergeStepCommitsTheFilesItMergedAndLeavesAMissingFileAndOneEqualToTheirs(t *testing.T) {
	root := newProject(t, pinned, "a")
	edited := "# The values.\n# Two, for the adopter's load.\nreplicas: 2\nport: 80\nimage: busybox:1.36\n"
	commitFiles(t, root, map[string]string{"theirs.yaml": valuesTheirs, "base.yaml": valuesBase, "edited.yaml": edited})
	start := git(t, root, "rev-parse", "HEAD")
	var steps []update.Step
	for _, f := range []string{"missing.yaml", "theirs.yaml", "base.yaml", "edited.yaml"} {
		steps = append(steps, valuesMerge(f))
	}

	res, err := runUpdate(t, root, update.Options{Releases: releases(pinned, "v0.0.3"), Snapshots: update.Snapshots{"v0.0.3": {Steps: steps}}, Apply: true})
	if err != nil {
		t.Fatalf("%v\n%s", err, res.out)
	}

	if got := git(t, root, "diff", "--name-only", start, "HEAD", "--", "missing.yaml", "theirs.yaml", "base.yaml", "edited.yaml"); got != "base.yaml\nedited.yaml" {
		t.Errorf("the merged files in v0.0.3's commit:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(root, "missing.yaml")); !os.IsNotExist(err) {
		t.Error("a missing file was written")
	}
	if got := read(t, root, "base.yaml"); got != valuesTheirs {
		t.Errorf("a file equal to the base:\n%s", got)
	}
	if got, want := read(t, root, "edited.yaml"), strings.Replace(edited, "1.36", "1.37", 1); got != want {
		t.Errorf("the adopter's file:\n%s\nwant:\n%s", got, want)
	}
}

func TestAConflictingMergeStopsWithGitsMarkersAndContinueCommitsTheFileTheOperatorResolved(t *testing.T) {
	root := newProject(t, pinned, "a")
	commitFiles(t, root, map[string]string{"values.yaml": strings.Replace(valuesBase, "1.36", "1.36-ours", 1)})
	start := git(t, root, "rev-parse", "HEAD")
	o := update.Options{Releases: releases(pinned, "v0.0.3"), Snapshots: update.Snapshots{"v0.0.3": {Steps: []update.Step{valuesMerge("values.yaml")}}}, Apply: true}

	res, err := runUpdate(t, root, o)
	if !errors.Is(err, update.ErrStopped) {
		t.Fatalf("error %v, want the stop\n%s", err, res.out)
	}
	if !strings.Contains(res.out, "  values.yaml: conflict\n") {
		t.Errorf("the stop does not name the file:\n%s", res.out)
	}
	conflict := "<<<<<<< ours\nimage: busybox:1.36-ours\n||||||| v0.0.2\nimage: busybox:1.36\n=======\nimage: busybox:1.37\n>>>>>>> v0.0.3\n"
	if got := read(t, root, "values.yaml"); !strings.HasSuffix(got, conflict) {
		t.Errorf("the file:\n%s\nwant it to end in:\n%s", got, conflict)
	}
	if _, err := runWith(t, root, o, update.Continue); err == nil || !strings.Contains(err.Error(), "values.yaml: still has conflict markers") {
		t.Errorf("--continue with the markers: error %v", err)
	}

	resolved := "# The values.\nreplicas: 1\nport: 80\nimage: busybox:1.37-ours\n"
	write(t, root, "values.yaml", resolved)
	if res, err := runWith(t, root, o, update.Continue); err != nil {
		t.Fatalf("%v\n%s", err, res.out)
	}
	if got := subjects(t, root, start); got != "chore(deps): update autark8s to v0.0.3" {
		t.Errorf("commits:\n%s", got)
	}
	if got := git(t, root, "show", "HEAD:values.yaml"); got+"\n" != resolved {
		t.Errorf("v0.0.3's commit holds:\n%s", got)
	}
}

func TestAbortAfterAConflictingMergeGivesTheAdopterTheirFileBack(t *testing.T) {
	root := newProject(t, pinned, "a")
	ours := strings.Replace(valuesBase, "1.36", "1.36-ours", 1)
	commitFiles(t, root, map[string]string{"values.yaml": ours})
	start := git(t, root, "rev-parse", "HEAD")
	o := update.Options{Releases: releases(pinned, "v0.0.3"), Snapshots: update.Snapshots{"v0.0.3": {Steps: []update.Step{valuesMerge("values.yaml")}}}}
	if _, err := runUpdate(t, root, o); !errors.Is(err, update.ErrStopped) {
		t.Fatal(err)
	}

	if res, err := runWith(t, root, o, update.Abort); err != nil {
		t.Fatalf("%v\n%s", err, res.out)
	}

	if got := read(t, root, "values.yaml"); got != ours {
		t.Errorf("the adopter's file after --abort:\n%s", got)
	}
	if git(t, root, "rev-parse", "HEAD") != start || git(t, root, "status", "--porcelain") != "" {
		t.Error("HEAD or the tree is not as before the update")
	}
}

func TestEachMergeTakesTheBaseOfTheReleaseTheProjectComesFromAtItsVersion(t *testing.T) {
	root := newProject(t, pinned, "a")
	commitFiles(t, root, map[string]string{"at-v003.yaml": "a: 2\n", "at-v004.yaml": "a: 3\n"})
	bases := map[string]string{pinned: "a: 2\n", "v0.0.3": "a: 3\n"}
	snapshots := update.Snapshots{
		"v0.0.3": {Steps: []update.Step{update.Merge{Path: "at-v003.yaml", Theirs: "a: 4\n", Bases: bases}}},
		"v0.0.4": {Steps: []update.Step{update.Merge{Path: "at-v004.yaml", Theirs: "a: 4\n", Bases: bases}}},
	}

	res, err := runUpdate(t, root, update.Options{Releases: releases(pinned, "v0.0.3", "v0.0.4"), Snapshots: snapshots, Apply: true})
	if err != nil {
		t.Fatalf("%v\n%s", err, res.out)
	}

	for _, f := range []string{"at-v003.yaml", "at-v004.yaml"} {
		if got := read(t, root, f); got != "a: 4\n" {
			t.Errorf("%s, equal to the base of the release before its version, is not theirs:\n%s", f, got)
		}
	}
}
