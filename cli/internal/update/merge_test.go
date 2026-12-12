// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package update

import (
	_ "embed"
	"strings"
	"testing"
)

// mergeBase is an untyped HelmRelease whose values hold lists of maps keyed by name.
//
//go:embed testdata/merge-base.yaml
var mergeBase string

// edit returns content with each pair of old and new text replaced, failing when an old text is not there.
func edit(t *testing.T, content string, pairs ...string) string {
	t.Helper()
	for i := 0; i < len(pairs); i += 2 {
		if !strings.Contains(content, pairs[i]) {
			t.Fatalf("no %q to replace", pairs[i])
		}
		content = strings.Replace(content, pairs[i], pairs[i+1], 1)
	}
	return content
}

func TestMergeFileTakesTheFirstRuleThatSettlesTheFile(t *testing.T) {
	theirsImage := []string{"busybox:1.36", "busybox:1.37"}
	cases := []struct {
		name         string
		ours, theirs []string
		by           mergedBy
		want         []string
	}{
		{
			name:   "ours equal to theirs is left as it is",
			ours:   theirsImage,
			theirs: theirsImage,
			by:     mergedNothing,
			want:   theirsImage,
		},
		{
			name:   "ours equal to the base becomes theirs",
			theirs: theirsImage,
			by:     mergedTheirs,
			want:   theirsImage,
		},
		{
			name:   "an edit apart from the change merges through git with its comments",
			ours:   []string{"  interval: 1h\n", "  # Checked every half hour.\n  interval: 30m\n"},
			theirs: theirsImage,
			by:     mergedByGit,
			want:   []string{"  interval: 1h\n", "  # Checked every half hour.\n  interval: 30m\n", "busybox:1.36", "busybox:1.37"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ours := edit(t, mergeBase, c.ours...)
			got, by, err := mergeFile("values.yaml", ours, mergeBase, edit(t, mergeBase, c.theirs...), "v0.0.2", "v0.1.0")
			if err != nil {
				t.Fatal(err)
			}
			if by != c.by {
				t.Errorf("merged by rule %d, want %d", by, c.by)
			}
			if want := edit(t, mergeBase, c.want...); got != want {
				t.Errorf("merged:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}

func TestMergeFileLeavesGitsConflictMarkersWhereNoRuleSettlesTheFile(t *testing.T) {
	cases := []struct {
		name         string
		ours, theirs []string
	}{
		{
			name:   "a key both sides changed to different values",
			ours:   []string{"replicas: 1", "replicas: 2"},
			theirs: []string{"replicas: 1", "replicas: 3"},
		},
		{
			name:   "an entry the adopter removed and theirs changed",
			ours:   []string{"        - name: renderer\n          image: busybox:1.36\n", ""},
			theirs: []string{"busybox:1.36", "busybox:1.37"},
		},
		{
			name:   "an entry theirs removed and the adopter changed",
			ours:   []string{"busybox:1.36", "busybox:1.36-ours"},
			theirs: []string{"        - name: renderer\n          image: busybox:1.36\n", ""},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, by, err := mergeFile("values.yaml", edit(t, mergeBase, c.ours...), mergeBase, edit(t, mergeBase, c.theirs...), "v0.0.2", "v0.1.0")
			if err != nil {
				t.Fatal(err)
			}
			if by != mergedConflict {
				t.Errorf("merged by rule %d, want the conflict:\n%s", by, got)
			}
			for _, marker := range []string{"\n<<<<<<< ours\n", "\n||||||| v0.0.2\n", "\n=======\n", "\n>>>>>>> v0.1.0\n"} {
				if !strings.Contains(got, marker) {
					t.Errorf("no %q in:\n%s", marker, got)
				}
			}
		})
	}
}

func TestAMergeThatHoldsADuplicateKeyIsAConflict(t *testing.T) {
	cases := []struct {
		name               string
		ours, base, theirs string
	}{
		{
			name:   "git merges a key each side added to a map with another value",
			ours:   edit(t, mergeBase, "      replicas: 1\n", "      replicas: 1\n      port: 1\n"),
			base:   mergeBase,
			theirs: edit(t, mergeBase, "            name: alertmanager-configs\n", "            name: alertmanager-configs\n      port: 2\n"),
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, by, err := mergeFile("values.yaml", c.ours, c.base, c.theirs, "v0.0.2", "v0.1.0")
			if err != nil {
				t.Fatal(err)
			}
			if by != mergedConflict {
				t.Errorf("merged by rule %d, want the conflict:\n%s", by, got)
			}
			for _, marker := range []string{"<<<<<<< ours\n", "\n||||||| v0.0.2\n", "\n=======\n", "\n>>>>>>> v0.1.0\n"} {
				if !strings.Contains(got, marker) {
					t.Errorf("no %q in:\n%s", marker, got)
				}
			}
		})
	}
}

func TestAListWithANameRepeatedOnEachSideMerges(t *testing.T) {
	base := "volumeMounts:\n  - name: data\n    mountPath: /a\n  - name: data\n    mountPath: /b\nreplicas: 1\nport: 80\nimage: x:1\n"
	ours := strings.Replace(base, "replicas: 1", "replicas: 2", 1)
	theirs := strings.Replace(base, "image: x:1", "image: x:2", 1)

	got, by, err := mergeFile("values.yaml", ours, base, theirs, "v0.0.2", "v0.1.0")

	if want := strings.Replace(ours, "image: x:1", "image: x:2", 1); err != nil || by != mergedByGit || got != want {
		t.Errorf("merged by rule %d (%v):\n%s\nwant:\n%s", by, err, got, want)
	}
}

func TestOnlyAYAMLFileIsCheckedForDuplicates(t *testing.T) {
	ours, base, theirs := "a\nk: 1\nb\nc\nd\n", "a\nb\nc\nd\n", "a\nb\nc\nd\nk: 2\n"

	got, by, err := mergeFile("notes.txt", ours, base, theirs, "v0.0.2", "v0.1.0")

	if err != nil || by != mergedByGit || got != "a\nk: 1\nb\nc\nd\nk: 2\n" {
		t.Errorf("merged by rule %d (%v):\n%s", by, err, got)
	}
}

func TestTheBaseIsTheNewestAtOrBeforeTheReleaseTheProjectComesFrom(t *testing.T) {
	m := Merge{Path: "f.yaml", Bases: map[string]string{"v0.0.2": "two", "v0.0.4": "four", "v0.1.0-rc.1": "rc"}}
	for from, want := range map[string]string{"v0.0.2": "two", "v0.0.3": "two", "v0.0.4": "four", "v0.0.5": "four", "v0.1.0": "rc"} {
		if _, got, err := m.base(from, "v0.2.0"); err != nil || got != want {
			t.Errorf("from %s: base %q (%v), want %q", from, got, err, want)
		}
	}
	if _, _, err := m.base("v0.0.1", "v0.2.0"); err == nil || !strings.Contains(err.Error(), "no base for a project that comes from v0.0.1") {
		t.Errorf("from before every base: error %v", err)
	}
}

func TestFromACandidateOfTheTargetTheBaseIsTheFileTheCandidateMergedIn(t *testing.T) {
	m := Merge{Path: "f.yaml", Theirs: "theirs", Bases: map[string]string{"v0.0.4": "four"}}
	for _, to := range []string{"v0.1.0-rc.2", "v0.1.0"} {
		if tag, got, err := m.base("v0.1.0-rc.1", to); err != nil || got != "theirs" || tag != "v0.1.0-rc.1" {
			t.Errorf("from v0.1.0-rc.1 to %s: base %q of %s (%v), want theirs of v0.1.0-rc.1", to, got, tag, err)
		}
	}
	if _, got, _ := m.base("v0.1.0-rc.1", "v0.2.0"); got != "four" {
		t.Errorf("from a candidate of another release: base %q, want four", got)
	}
	m.Bases["v0.1.0-rc.1"] = "rc.1"
	if _, got, _ := m.base("v0.1.0-rc.2", "v0.1.0"); got != "rc.1" {
		t.Errorf("from a later candidate when an earlier one shipped the file otherwise: base %q, want rc.1", got)
	}
}
