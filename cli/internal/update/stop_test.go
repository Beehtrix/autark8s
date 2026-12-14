// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package update_test

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/a-h-i/autark8s/cli/internal/buildinfo"
	"github.com/a-h-i/autark8s/cli/internal/update"
)

const (
	conflicted = "<<<<<<< ours\na: 1\n=======\na: 2\n>>>>>>> theirs\n"
	stopFile   = "stopped.yaml"
)

// stepStops is a step that writes a file with conflict markers and stops on it.
type stepStops struct{}

func (stepStops) Apply(env update.Env) ([]string, error) {
	if err := os.WriteFile(filepath.Join(env.Root, stopFile), []byte(conflicted), 0o644); err != nil {
		return nil, err
	}
	return []string{stopFile}, &update.Stop{Files: []update.Unsettled{{File: stopFile, Kind: update.Conflict}}}
}

// stopsAt is the snapshots of a version whose step stops, after the pins and before a step that still runs.
func stopsAt(version string, deployAlone bool) update.Snapshots {
	return update.Snapshots{version: {Steps: []update.Step{stepStops{}, stepWrites{"after.txt"}}, DeployAlone: deployAlone}}
}

func stateDir(root string) string { return filepath.Join(root, ".git", "autark8s-update") }

func subjects(t *testing.T, root, since string) string {
	return git(t, root, "log", "--format=%s", since+"..HEAD")
}

func TestAStepThatStopsLeavesTheVersionUncommittedAndPrintsTheFilesAndBothCommands(t *testing.T) {
	root := newProject(t, pinned, "a")
	start := git(t, root, "rev-parse", "HEAD")

	res, err := runUpdate(t, root, update.Options{Releases: releases(pinned, "v0.0.3", "v0.0.4", "v0.0.5"), Snapshots: stopsAt("v0.0.4", false)})
	if !errors.Is(err, update.ErrStopped) {
		t.Fatalf("error %v, want the stop", err)
	}

	if got := subjects(t, root, start); got != "chore(deps): update autark8s to v0.0.3" {
		t.Errorf("commits:\n%s", got)
	}
	if git(t, root, "rev-parse", "--abbrev-ref", "HEAD") != "deps/autark8s" {
		t.Error("not on the update's branch")
	}
	status := git(t, root, "status", "--porcelain")
	for _, want := range []string{" M mise.toml", "?? " + stopFile, "?? after.txt"} {
		if !strings.Contains(status, want) {
			t.Errorf("the stopped version's changes are not in the working tree (%q):\n%s", want, status)
		}
	}
	for _, want := range []string{
		"stopped at v0.0.4 on branch deps/autark8s; committed: v0.0.3\n",
		"  " + stopFile + ": conflict\n",
		"go on:   mise exec autark8s@v0.0.5 -- autark8s update --continue\n",
		"give up: mise exec autark8s@v0.0.5 -- autark8s update --abort\n",
	} {
		if !strings.Contains(res.out, want) {
			t.Errorf("the output does not say %q:\n%s", want, res.out)
		}
	}
	if strings.Contains(res.out, "release notes") || strings.Contains(res.out, "install the new versions") {
		t.Errorf("a stop printed the end of an update:\n%s", res.out)
	}
	if strings.Contains(strings.Join(res.calls.list, "\n"), "mise install") {
		t.Errorf("a stop installed the dependencies: %v", res.calls.list)
	}
}

// stepAsks is a step that stops on a file for the operator to act on, in its own words.
type stepAsks struct{}

func (stepAsks) Apply(env update.Env) ([]string, error) {
	return nil, &update.Stop{Files: []update.Unsettled{{File: "AGENTS.md", Why: "move your notes by hand"}}}
}

func TestAStopInAStepsOwnWordsPrintsThemAndNoConflictRunbook(t *testing.T) {
	root := newProject(t, pinned, "a")
	res, err := runUpdate(t, root, update.Options{
		Releases: releases(pinned, "v0.0.3"), Snapshots: update.Snapshots{"v0.0.3": {Steps: []update.Step{stepAsks{}}}},
	})
	if !errors.Is(err, update.ErrStopped) {
		t.Fatalf("error %v, want the stop", err)
	}
	if !strings.Contains(res.out, "  AGENTS.md: move your notes by hand\n") {
		t.Errorf("the stop does not give the step's words:\n%s", res.out)
	}
	if strings.Contains(res.out, "how to settle a conflict") {
		t.Errorf("a stop with no conflict points at the conflict runbook:\n%s", res.out)
	}
}

func TestASecondUpdateWhileOneIsStoppedIsRefusedBeforeAnythingElse(t *testing.T) {
	root := newProject(t, pinned, "a")
	list := releases(pinned, "v0.0.3", "v0.0.4")
	if _, err := runUpdate(t, root, update.Options{Releases: list, Snapshots: stopsAt("v0.0.4", false)}); !errors.Is(err, update.ErrStopped) {
		t.Fatal(err)
	}
	head := git(t, root, "rev-parse", "HEAD")
	branches := git(t, root, "branch", "--list")

	// Run on the branch, with tracked changes: the refusal comes before the check of the tree.
	res, err := runUpdate(t, root, update.Options{Releases: list, Snapshots: update.Snapshots{}})
	if !errors.Is(err, update.ErrStopped) {
		t.Fatalf("error %v, want a refusal", err)
	}
	for _, want := range []string{"stopped at v0.0.4", "deps/autark8s", "update --continue", "update --abort"} {
		if !strings.Contains(res.out, want) {
			t.Errorf("the refusal does not say %q:\n%s", want, res.out)
		}
	}
	if git(t, root, "rev-parse", "HEAD") != head || git(t, root, "branch", "--list") != branches {
		t.Error("the refused update changed the repository")
	}
}

func TestContinueAndAbortWithNoUpdateStoppedAreRefused(t *testing.T) {
	for name, entry := range map[string]func(update.Options) error{"continue": update.Continue, "abort": update.Abort} {
		root := newProject(t, pinned, "a")
		_, err := runWith(t, root, update.Options{Releases: releases(pinned, "v0.0.3")}, entry)
		if err == nil || !strings.Contains(err.Error(), "no update is stopped") {
			t.Errorf("%s: error %v", name, err)
		}
	}
}

func TestContinueRefusesWhatTheOperatorHasNotFixedThenCommitsAndGoesOn(t *testing.T) {
	root := newProject(t, pinned, "a")
	start := git(t, root, "rev-parse", "HEAD")
	o := update.Options{Releases: releases(pinned, "v0.0.3", "v0.0.4", "v0.0.5"), Snapshots: stopsAt("v0.0.4", false), Apply: true}
	if _, err := runUpdate(t, root, o); !errors.Is(err, update.ErrStopped) {
		t.Fatal(err)
	}
	write(t, root, "mise.toml", read(t, root, "mise.toml")+"# fixed by hand\n")

	_, err := runWith(t, root, o, update.Continue)
	if err == nil || !strings.Contains(err.Error(), stopFile+": still has conflict markers") {
		t.Errorf("markers: error %v", err)
	}
	write(t, root, stopFile, "a: [1\n")
	if _, err = runWith(t, root, o, update.Continue); err == nil || !strings.Contains(err.Error(), stopFile+": is not valid YAML") {
		t.Errorf("YAML that does not parse: error %v", err)
	}
	write(t, root, stopFile, "a: 2\na: 3\n")
	if _, err = runWith(t, root, o, update.Continue); err == nil || !strings.Contains(err.Error(), stopFile+`: is not valid YAML: yaml: unmarshal errors:`) || !strings.Contains(err.Error(), `mapping key "a" already defined`) {
		t.Errorf("a duplicate key: error %v", err)
	}
	write(t, root, stopFile, "l:\n  - name: x\n  - name: x\n")
	git(t, root, "checkout", "-q", "--detach")
	if _, err = runWith(t, root, o, update.Continue); err == nil || !strings.Contains(err.Error(), "not the update's branch deps/autark8s") {
		t.Errorf("off the branch: error %v", err)
	}
	git(t, root, "checkout", "-q", "deps/autark8s")
	if got := subjects(t, root, start); got != "chore(deps): update autark8s to v0.0.3" {
		t.Fatalf("a refused --continue committed:\n%s", got)
	}

	res, err := runWith(t, root, o, update.Continue)
	if err != nil {
		t.Fatalf("%v\n%s", err, res.out)
	}
	want := "chore(deps): update autark8s to v0.0.5\nchore(deps): update autark8s to v0.0.4\nchore(deps): update autark8s to v0.0.3"
	if got := subjects(t, root, start); got != want {
		t.Errorf("commits:\n%s\nwant:\n%s", got, want)
	}
	files := git(t, root, "show", "--name-only", "--format=", "HEAD~1")
	for _, f := range []string{stopFile, "after.txt", "mise.toml"} {
		if !strings.Contains(files, f) {
			t.Errorf("v0.0.4's commit lacks %s:\n%s", f, files)
		}
	}
	if git(t, root, "status", "--porcelain") != "" {
		t.Error("the tree is not clean after --continue")
	}
	if _, err := os.Stat(stateDir(root)); !os.IsNotExist(err) {
		t.Error("the state is still there after the update ended")
	}
	for _, v := range []string{"v0.0.3", "v0.0.4", "v0.0.5"} {
		if !strings.Contains(res.out, "releases/tag/"+v) {
			t.Errorf("no release notes link for %s, one taken before the stop included:\n%s", v, res.out)
		}
	}
	if got := res.calls.list[len(res.calls.list)-2:]; got[0] != "mise install" || got[1] != "mise run ansible-deps" {
		t.Errorf("the dependencies were not installed at the end: %v", res.calls.list)
	}
}

func TestContinueAtAVersionDeployedOnItsOwnEndsThereAndTheNextUpdateTakesTheRest(t *testing.T) {
	root := newProject(t, pinned, "a")
	base := git(t, root, "rev-parse", "--abbrev-ref", "HEAD")
	start := git(t, root, "rev-parse", "HEAD")
	snapshots := stopsAt("v0.0.4", true)
	o := update.Options{Releases: releases(pinned, "v0.0.3", "v0.0.4", "v0.1.0"), Snapshots: snapshots, Apply: true}
	if _, err := runUpdate(t, root, o); !errors.Is(err, update.ErrStopped) {
		t.Fatal(err)
	}
	write(t, root, stopFile, "a: 2\n")

	res, err := runWith(t, root, o, update.Continue)
	if err != nil {
		t.Fatalf("%v\n%s", err, res.out)
	}
	if got := subjects(t, root, start); got != "chore(deps): update autark8s to v0.0.4\nchore(deps): update autark8s to v0.0.3" {
		t.Errorf("commits:\n%s", got)
	}
	for _, want := range []string{"v0.0.4 must be deployed on its own", "short of v0.1.0", "releases/tag/v0.0.4"} {
		if !strings.Contains(res.out, want) {
			t.Errorf("the output does not say %q:\n%s", want, res.out)
		}
	}
	git(t, root, "checkout", "-q", base)
	git(t, root, "merge", "-q", "--ff-only", "deps/autark8s")
	if _, err := runUpdate(t, root, o); err != nil {
		t.Fatal(err)
	}
	if got := git(t, root, "log", "--format=%s", "-1"); got != "chore(deps): update autark8s to v0.1.0" {
		t.Errorf("the next update ended with %q", got)
	}
}

func TestAbortAfterOneCommittedVersionLeavesTheProjectAsItWasBeforeTheUpdate(t *testing.T) {
	root := newProject(t, pinned, "a")
	start := git(t, root, "rev-parse", "HEAD")
	branches := git(t, root, "branch", "--list")
	tree := git(t, root, "rev-parse", "HEAD^{tree}")
	o := update.Options{Releases: releases(pinned, "v0.0.3", "v0.0.4"), Snapshots: stopsAt("v0.0.4", false)}
	if _, err := runUpdate(t, root, o); !errors.Is(err, update.ErrStopped) {
		t.Fatal(err)
	}
	write(t, root, "mine.txt", "the operator's own file\n")

	if res, err := runWith(t, root, o, update.Abort); err != nil {
		t.Fatalf("%v\n%s", err, res.out)
	}

	if git(t, root, "rev-parse", "HEAD") != start || git(t, root, "rev-parse", "HEAD^{tree}") != tree {
		t.Error("HEAD or its tree is not what it was")
	}
	if git(t, root, "branch", "--list") != branches {
		t.Errorf("branches:\n%s\nwere:\n%s", git(t, root, "branch", "--list"), branches)
	}
	if status := git(t, root, "status", "--porcelain"); status != "?? mine.txt" {
		t.Errorf("the tree after --abort:\n%s", status)
	}
	if _, err := os.Stat(stateDir(root)); !os.IsNotExist(err) {
		t.Error("the state is still there")
	}
	if _, err := runUpdate(t, root, update.Options{Releases: o.Releases, Snapshots: update.Snapshots{}, Apply: true}); err != nil {
		t.Errorf("an update after --abort: %v", err)
	}
}

func TestAbortReturnsToTheCommitAnUpdateStartedFromWhenHeadWasDetached(t *testing.T) {
	root := newProject(t, pinned, "a")
	start := git(t, root, "rev-parse", "HEAD")
	git(t, root, "checkout", "-q", "--detach")
	o := update.Options{Releases: releases(pinned, "v0.0.3"), Snapshots: stopsAt("v0.0.3", false)}
	if _, err := runUpdate(t, root, o); !errors.Is(err, update.ErrStopped) {
		t.Fatal(err)
	}
	if _, err := runWith(t, root, o, update.Abort); err != nil {
		t.Fatal(err)
	}
	if git(t, root, "rev-parse", "HEAD") != start || git(t, root, "rev-parse", "--abbrev-ref", "HEAD") != "HEAD" {
		t.Error("not back on the commit the update started from")
	}
	if git(t, root, "status", "--porcelain") != "" || git(t, root, "branch", "--list", "deps/*") != "" {
		t.Error("the update left its changes or its branch")
	}
}

func TestTheStopNamesTheCLIThatStartedTheUpdate(t *testing.T) {
	cases := []struct {
		name, startedBy, want string
	}{
		{"an older release", "v0.0.4", "mise exec autark8s@v0.0.4 -- autark8s update --continue"},
		{"a dev build", "dev", "go on:   autark8s update --continue"},
	}
	for _, c := range cases {
		root := newProject(t, pinned, "a")
		res, err := runUpdate(t, root, update.Options{
			Releases: releases(pinned, "v0.0.3"), Snapshots: stopsAt("v0.0.3", false), StartedBy: c.startedBy,
		})
		if !errors.Is(err, update.ErrStopped) || !strings.Contains(res.out, c.want) {
			t.Errorf("%s: error %v, output:\n%s\nwant %q", c.name, err, res.out, c.want)
		}
	}
}

func TestContinueAndAbortStartedByAnOlderCLIAreDoneByTheTargetsWithItsReleaseMarked(t *testing.T) {
	for _, c := range []struct {
		flag string
		yes  bool
		args string
	}{
		{"continue", true, "update --continue --apply"},
		{"continue", false, "update --continue"},
		{"abort", true, "update --abort"},
	} {
		root := newProject(t, pinned, "a")
		o := update.Options{Releases: releases(pinned, "v0.0.3", "v0.0.4"), Snapshots: stopsAt("v0.0.4", false)}
		if _, err := runUpdate(t, root, o); !errors.Is(err, update.ErrStopped) {
			t.Fatal(err)
		}
		head, status := git(t, root, "rev-parse", "HEAD"), git(t, root, "status", "--porcelain")
		h := &handoff{exit: errors.New("exit status 1")}
		entry := update.Continue
		if c.flag == "abort" {
			entry = update.Abort
		}
		o.Build, o.Handoff, o.Apply = buildinfo.Parse("0.0.3"), h.run, c.yes
		if _, err := runWith(t, root, o, entry); err != h.exit {
			t.Errorf("%s: error %v, want the target's exit", c.flag, err)
		}
		if h.cmd != cliOf("v0.0.4") || strings.Join(h.args, " ") != c.args || h.dir != root {
			t.Errorf("%s: ran %s %v in %s", c.flag, h.cmd, h.args, h.dir)
		}
		if !strings.Contains(strings.Join(h.env, " "), update.TargetRunEnv+"=v0.0.3") {
			t.Errorf("%s: the run is not marked with the starting release: %v", c.flag, h.env)
		}
		if git(t, root, "rev-parse", "HEAD") != head || git(t, root, "status", "--porcelain") != status {
			t.Errorf("%s: the older CLI changed the repository", c.flag)
		}
	}
}

func TestContinueByAMarkedCLIThatIsNotTheTargetsFailsInsteadOfStartingAnother(t *testing.T) {
	root := newProject(t, pinned, "a")
	o := update.Options{Releases: releases(pinned, "v0.0.4"), Snapshots: stopsAt("v0.0.4", false)}
	if _, err := runUpdate(t, root, o); !errors.Is(err, update.ErrStopped) {
		t.Fatal(err)
	}
	h := &handoff{}
	o.Build, o.StartedBy, o.Handoff = buildinfo.Parse("0.0.3"), "v0.0.3", h.run
	if _, err := runWith(t, root, o, update.Continue); err == nil || !strings.Contains(err.Error(), "v0.0.4") || h.cmd != "" {
		t.Errorf("error %v, ran %q", err, h.cmd)
	}
}

// stepFailsOnce is a step that fails the first time it runs.
type stepFailsOnce struct{ failed *bool }

func (s stepFailsOnce) Apply(update.Env) ([]string, error) {
	if !*s.failed {
		*s.failed = true
		return nil, errors.New("network down")
	}
	return nil, nil
}

func stoppedAtV004(t *testing.T, root string, o update.Options) {
	t.Helper()
	if _, err := runUpdate(t, root, o); !errors.Is(err, update.ErrStopped) {
		t.Fatal(err)
	}
	write(t, root, stopFile, "a: 2\n")
}

func TestAStepThatFailsAfterContinueCanBeContinuedAgainWithOneCommitPerVersion(t *testing.T) {
	root := newProject(t, pinned, "a")
	start := git(t, root, "rev-parse", "HEAD")
	failed := false
	snapshots := stopsAt("v0.0.4", false)
	snapshots["v0.0.5"] = update.Snapshot{Steps: []update.Step{stepFailsOnce{&failed}}}
	o := update.Options{Releases: releases(pinned, "v0.0.3", "v0.0.4", "v0.0.5"), Snapshots: snapshots, Apply: true}
	stoppedAtV004(t, root, o)

	if _, err := runWith(t, root, o, update.Continue); err == nil || !strings.Contains(err.Error(), "network down") {
		t.Fatalf("error %v, want the step's", err)
	}
	if res, err := runWith(t, root, o, update.Continue); err != nil {
		t.Fatalf("%v\n%s", err, res.out)
	}
	want := "chore(deps): update autark8s to v0.0.5\nchore(deps): update autark8s to v0.0.4\nchore(deps): update autark8s to v0.0.3"
	if got := subjects(t, root, start); got != want {
		t.Errorf("commits:\n%s\nwant:\n%s", got, want)
	}
	if _, err := os.Stat(stateDir(root)); !os.IsNotExist(err) {
		t.Error("the state is still there after the update ended")
	}
}

// stepLocksState is a step that makes the state's folder unreadable, then fails.
type stepLocksState struct{}

func (stepLocksState) Apply(env update.Env) ([]string, error) {
	if err := os.Chmod(stateDir(env.Root), 0); err != nil {
		return nil, err
	}
	return nil, errors.New("network down")
}

func TestAStepThatFailsWhenTheStateCannotBeCheckedReportsBoth(t *testing.T) {
	root := newProject(t, pinned, "a")
	snapshots := stopsAt("v0.0.4", false)
	snapshots["v0.0.5"] = update.Snapshot{Steps: []update.Step{stepLocksState{}}}
	o := update.Options{Releases: releases(pinned, "v0.0.3", "v0.0.4", "v0.0.5"), Snapshots: snapshots, Apply: true}
	stoppedAtV004(t, root, o)
	t.Cleanup(func() { _ = os.Chmod(stateDir(root), 0o755) })

	_, err := runWith(t, root, o, update.Continue)
	if err == nil || !strings.Contains(err.Error(), "network down") || !errors.Is(err, fs.ErrPermission) {
		t.Errorf("error %v, want the step's and the state's", err)
	}
}

func TestAnUpdateWhileAStepThatFailedAfterContinueIsInHandNamesThatVersion(t *testing.T) {
	root := newProject(t, pinned, "a")
	failed := false
	snapshots := stopsAt("v0.0.4", false)
	snapshots["v0.0.5"] = update.Snapshot{Steps: []update.Step{stepFailsOnce{&failed}}}
	o := update.Options{Releases: releases(pinned, "v0.0.3", "v0.0.4", "v0.0.5"), Snapshots: snapshots, Apply: true}
	stoppedAtV004(t, root, o)
	if _, err := runWith(t, root, o, update.Continue); err == nil {
		t.Fatal("the step did not fail")
	}

	res, err := runUpdate(t, root, o)
	if !errors.Is(err, update.ErrStopped) || !strings.Contains(res.out, "an update is stopped at v0.0.5 on branch deps/autark8s") {
		t.Errorf("error %v, output:\n%s", err, res.out)
	}
}

func TestContinueRefusesWhenTheOperatorCommittedTheFixAndSaysHowToUndoIt(t *testing.T) {
	root := newProject(t, pinned, "a")
	start := git(t, root, "rev-parse", "HEAD")
	o := update.Options{Releases: releases(pinned, "v0.0.3", "v0.0.4"), Snapshots: stopsAt("v0.0.4", false), Apply: true}
	stoppedAtV004(t, root, o)
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "fix")

	_, err := runWith(t, root, o, update.Continue)
	if err == nil || !strings.Contains(err.Error(), "git reset --soft") {
		t.Fatalf("error %v, want a refusal saying to reset --soft", err)
	}
	git(t, root, "reset", "-q", "--soft", "HEAD~1")
	if res, err := runWith(t, root, o, update.Continue); err != nil {
		t.Fatalf("%v\n%s", err, res.out)
	}
	if got := subjects(t, root, start); got != "chore(deps): update autark8s to v0.0.4\nchore(deps): update autark8s to v0.0.3" {
		t.Errorf("commits:\n%s", got)
	}
}

func TestContinueCommitsEveryOtherChangeToATrackedFileInTheVersion(t *testing.T) {
	root := newProject(t, pinned, "a")
	o := update.Options{Releases: releases(pinned, "v0.0.3", "v0.0.4"), Snapshots: stopsAt("v0.0.4", false), Apply: true}
	stoppedAtV004(t, root, o)
	write(t, root, "AGENTS.md", read(t, root, "AGENTS.md")+"\nedited by hand\n")

	if res, err := runWith(t, root, o, update.Continue); err != nil {
		t.Fatalf("%v\n%s", err, res.out)
	}
	if files := git(t, root, "show", "--name-only", "--format=", "HEAD"); !strings.Contains(files, "AGENTS.md") {
		t.Errorf("v0.0.4's commit lacks the hand edit:\n%s", files)
	}
	if git(t, root, "status", "--porcelain") != "" {
		t.Error("the tree is not clean")
	}
}

func TestAbortAfterTheBranchIsAlreadyGoneStillFinishes(t *testing.T) {
	root := newProject(t, pinned, "a")
	start := git(t, root, "rev-parse", "HEAD")
	o := update.Options{Releases: releases(pinned, "v0.0.3", "v0.0.4"), Snapshots: stopsAt("v0.0.4", false)}
	if _, err := runUpdate(t, root, o); !errors.Is(err, update.ErrStopped) {
		t.Fatal(err)
	}
	git(t, root, "checkout", "-q", "--force", start)
	git(t, root, "branch", "-q", "-D", "deps/autark8s")

	if res, err := runWith(t, root, o, update.Abort); err != nil {
		t.Fatalf("%v\n%s", err, res.out)
	}
	if _, err := os.Stat(stateDir(root)); !os.IsNotExist(err) {
		t.Error("the state is still there")
	}
}

func TestTheTargetFileHoldsOnlyTheTagAndAnyCLIHandsEveryCommandToTheTargetsEvenWhenTheStateIsUnreadable(t *testing.T) {
	root := newProject(t, pinned, "a")
	o := update.Options{Releases: releases(pinned, "v0.0.3", "v0.0.4"), Snapshots: stopsAt("v0.0.4", false)}
	if _, err := runUpdate(t, root, o); !errors.Is(err, update.ErrStopped) {
		t.Fatal(err)
	}
	if got := read(t, root, ".git/autark8s-update/target"); got != "v0.0.4" {
		t.Fatalf("the target file holds %q, want only the tag", got)
	}
	write(t, root, ".git/autark8s-update/state.json", `{"Branch": ["a format from another release"]}`)

	cases := map[string]struct {
		entry func(update.Options) error
		args  string
	}{
		"update":     {update.Run, "update --to v0.0.4"},
		"--continue": {update.Continue, "update --continue"},
		"--abort":    {update.Abort, "update --abort"},
	}
	for name, c := range cases {
		h := &handoff{}
		old := o
		old.Build, old.Handoff = buildinfo.Parse("0.0.3"), h.run
		if _, err := runWith(t, root, old, c.entry); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if h.cmd != cliOf("v0.0.4") || strings.Join(h.args, " ") != c.args {
			t.Errorf("%s: ran %s %v, want the target's CLI with %q", name, h.cmd, h.args, c.args)
		}
	}
}

// stepEdits is a step that appends to an existing file, returns it and stops on it when stops is set.
type stepEdits struct {
	file  string
	stops bool
}

func (s stepEdits) Apply(env update.Env) ([]string, error) {
	f, err := os.OpenFile(filepath.Join(env.Root, s.file), os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if _, err := f.WriteString(conflicted); err != nil {
		return nil, err
	}
	if s.stops {
		return []string{s.file}, &update.Stop{Files: []update.Unsettled{{File: s.file, Kind: update.Conflict}}}
	}
	return []string{s.file}, nil
}

func TestAbortRefusesWhileATrackedFileNoStepChangedDiffersAndNamesIt(t *testing.T) {
	root := newProject(t, pinned, "a")
	o := update.Options{Releases: releases(pinned, "v0.0.3", "v0.0.4"), Snapshots: stopsAt("v0.0.4", false)}
	stoppedAtV004(t, root, o)
	write(t, root, "AGENTS.md", read(t, root, "AGENTS.md")+"\nmine\n")

	_, err := runWith(t, root, o, update.Abort)
	if err == nil || !strings.Contains(err.Error(), "AGENTS.md") {
		t.Fatalf("error %v, want a refusal naming AGENTS.md", err)
	}
	if !strings.Contains(read(t, root, "AGENTS.md"), "mine") || git(t, root, "rev-parse", "--abbrev-ref", "HEAD") != "deps/autark8s" {
		t.Error("a refused --abort changed the project")
	}
	if _, err := os.Stat(stateDir(root)); err != nil {
		t.Error("a refused --abort removed the state")
	}

	git(t, root, "checkout", "--", "AGENTS.md")
	if _, err := runWith(t, root, o, update.Abort); err != nil {
		t.Errorf("after the edit was undone: %v", err)
	}
}

func TestAbortDiscardsFixesToTheFilesTheVersionChangedIncludingNamedOnes(t *testing.T) {
	root := newProject(t, pinned, "a")
	before := read(t, root, "AGENTS.md")
	snapshots := update.Snapshots{"v0.0.3": {Steps: []update.Step{stepEdits{"AGENTS.md", true}}}}
	o := update.Options{Releases: releases(pinned, "v0.0.3"), Snapshots: snapshots}
	if _, err := runUpdate(t, root, o); !errors.Is(err, update.ErrStopped) {
		t.Fatal(err)
	}
	write(t, root, "AGENTS.md", "fixed by hand\n")

	if res, err := runWith(t, root, o, update.Abort); err != nil {
		t.Fatalf("%v\n%s", err, res.out)
	}
	if read(t, root, "AGENTS.md") != before || git(t, root, "status", "--porcelain") != "" {
		t.Error("the version's changes, the fix included, were not discarded")
	}
}

func TestAbortLeavesAnUntrackedFileThatExistedBeforeAStepEditedIt(t *testing.T) {
	root := newProject(t, pinned, "a")
	write(t, root, "mine.txt", "the operator's own, untracked\n")
	snapshots := update.Snapshots{"v0.0.3": {Steps: []update.Step{stepEdits{"mine.txt", true}, stepStops{}}}}
	o := update.Options{Releases: releases(pinned, "v0.0.3"), Snapshots: snapshots}
	if _, err := runUpdate(t, root, o); !errors.Is(err, update.ErrStopped) {
		t.Fatal(err)
	}

	if _, err := runWith(t, root, o, update.Abort); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "mine.txt")); err != nil {
		t.Error("--abort deleted a file no step created")
	}
	if _, err := os.Stat(filepath.Join(root, stopFile)); !os.IsNotExist(err) {
		t.Error("--abort left a file a step created")
	}
}

func TestAbortLeavesUntrackedFilesWithASpaceOrNonASCIINameThatAStepEdited(t *testing.T) {
	root := newProject(t, pinned, "a")
	files := []string{"my notes.yaml", "café.txt"}
	var steps []update.Step
	for _, f := range files {
		write(t, root, f, "the operator's own\n")
		steps = append(steps, stepEdits{f, false})
	}
	steps = append(steps, stepStops{})
	o := update.Options{Releases: releases(pinned, "v0.0.3"), Snapshots: update.Snapshots{"v0.0.3": {Steps: steps}}}
	if _, err := runUpdate(t, root, o); !errors.Is(err, update.ErrStopped) {
		t.Fatal(err)
	}
	if _, err := runWith(t, root, o, update.Abort); err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if _, err := os.Stat(filepath.Join(root, f)); err != nil {
			t.Errorf("--abort deleted %q, which no step created", f)
		}
	}
}

func TestAbortAcceptsAChangeToATrackedFileWithANonASCIINameThatAStepMade(t *testing.T) {
	root := newProject(t, pinned, "a")
	write(t, root, "café.md", "tracked\n")
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "café")
	snapshots := update.Snapshots{"v0.0.3": {Steps: []update.Step{stepEdits{"café.md", true}}}}
	o := update.Options{Releases: releases(pinned, "v0.0.3"), Snapshots: snapshots}
	if _, err := runUpdate(t, root, o); !errors.Is(err, update.ErrStopped) {
		t.Fatal(err)
	}
	if res, err := runWith(t, root, o, update.Abort); err != nil {
		t.Fatalf("%v\n%s", err, res.out)
	}
	if read(t, root, "café.md") != "tracked\n" {
		t.Error("the step's change was not discarded")
	}
}

func TestAbortAfterAStepFailedDuringContinueRemovesTheFilesThatVersionCreated(t *testing.T) {
	root := newProject(t, pinned, "a")
	failed := false
	snapshots := stopsAt("v0.0.4", false)
	snapshots["v0.0.5"] = update.Snapshot{Steps: []update.Step{stepWrites{"created.txt"}, stepFailsOnce{&failed}}}
	o := update.Options{Releases: releases(pinned, "v0.0.3", "v0.0.4", "v0.0.5"), Snapshots: snapshots}
	stoppedAtV004(t, root, o)
	if _, err := runWith(t, root, o, update.Continue); err == nil || !strings.Contains(err.Error(), "network down") {
		t.Fatalf("error %v", err)
	}
	if _, err := runWith(t, root, o, update.Abort); err != nil {
		t.Fatal(err)
	}
	if git(t, root, "status", "--porcelain") != "" {
		t.Errorf("--abort left files:\n%s", git(t, root, "status", "--porcelain"))
	}
}

func TestAStateInAShapeThisCLICannotReadWholeIsRefusedByContinueAndAbort(t *testing.T) {
	root := newProject(t, pinned, "a")
	o := update.Options{Releases: releases(pinned, "v0.0.3", "v0.0.4"), Snapshots: stopsAt("v0.0.4", false)}
	if _, err := runUpdate(t, root, o); !errors.Is(err, update.ErrStopped) {
		t.Fatal(err)
	}
	var saved map[string]any
	if err := json.Unmarshal([]byte(read(t, root, ".git/autark8s-update/state.json")), &saved); err != nil {
		t.Fatal(err)
	}
	delete(saved, "Pending")
	saved["Stopped"], saved["Named"], saved["Changed"] = "v0.0.4", []string{stopFile}, []string{"mise.toml", stopFile}
	saved["UntrackedBefore"], saved["HaveBefore"], saved["Added"] = []string{}, true, nil
	old, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	write(t, root, ".git/autark8s-update/state.json", string(old))
	head, status, branches := git(t, root, "rev-parse", "HEAD"), git(t, root, "status", "--porcelain"), git(t, root, "branch", "--list")

	for name, entry := range map[string]func(update.Options) error{"continue": update.Continue, "abort": update.Abort} {
		_, err := runWith(t, root, o, entry)
		if err == nil || !strings.Contains(err.Error(), "saved by another build of autark8s") ||
			!strings.Contains(err.Error(), "mise exec autark8s@v0.0.4 -- autark8s update --continue") ||
			!strings.Contains(err.Error(), "check deps/autark8s by hand") {
			t.Errorf("%s: error %v, want a refusal that says how to go on", name, err)
		}
		if git(t, root, "rev-parse", "HEAD") != head || git(t, root, "status", "--porcelain") != status || git(t, root, "branch", "--list") != branches {
			t.Errorf("%s: the refused command changed the repository", name)
		}
		if read(t, root, ".git/autark8s-update/state.json") != string(old) {
			t.Errorf("%s: the refused command changed the state", name)
		}
	}
}

func TestATargetFileWithoutAStateBlocksNothing(t *testing.T) {
	for _, name := range []string{"update", "--continue", "--abort"} {
		root := newProject(t, pinned, "a")
		if err := os.MkdirAll(stateDir(root), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, root, ".git/autark8s-update/target", "v0.0.3")
		o := update.Options{Releases: releases(pinned, "v0.0.3"), Apply: true}
		entry := map[string]func(update.Options) error{"update": update.Run, "--continue": update.Continue, "--abort": update.Abort}[name]
		_, err := runWith(t, root, o, entry)
		switch name {
		case "update":
			if err != nil || git(t, root, "log", "-1", "--format=%s") != "chore(deps): update autark8s to v0.0.3" {
				t.Errorf("update: error %v, or it did not run", err)
			}
		default:
			if err == nil || !strings.Contains(err.Error(), "no update is stopped") {
				t.Errorf("%s: error %v", name, err)
			}
		}
		if _, err := os.Stat(stateDir(root)); !os.IsNotExist(err) {
			t.Errorf("%s: the leftover state folder is still there", name)
		}
	}
}

func TestAbortRemovesAFileCreatedWithGlobCharactersThatWouldMatchATrackedFile(t *testing.T) {
	root := newProject(t, pinned, "a")
	write(t, root, "a.txt", "tracked\n")
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "a")
	snapshots := update.Snapshots{"v0.0.3": {Steps: []update.Step{stepWrites{"[a].txt"}, stepStops{}}}}
	o := update.Options{Releases: releases(pinned, "v0.0.3"), Snapshots: snapshots}
	if _, err := runUpdate(t, root, o); !errors.Is(err, update.ErrStopped) {
		t.Fatal(err)
	}
	if _, err := runWith(t, root, o, update.Abort); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "[a].txt")); !os.IsNotExist(err) {
		t.Error("--abort left a file a step created")
	}
}
