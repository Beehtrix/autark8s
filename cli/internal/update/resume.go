// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// resume.go holds what happens to an update that stopped: the stop's message, --continue and --abort.

package update

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/a-h-i/autark8s/cli/internal/release"
)

// stop saves the state of an update that stopped at version v, with the files its steps changed uncommitted, and
// prints what the operator must do.
func (o Options) stop(st *state, v string, changed []string, stopped []Unsettled) error {
	st.Stopped, st.Changed, st.Named = v, changed, nil
	for _, u := range stopped {
		st.Named = append(st.Named, u.File)
	}
	if err := st.save(o.Root); err != nil {
		return err
	}
	committed := "none"
	if len(st.Taken) > 0 {
		committed = strings.Join(st.Taken, ", ")
	}
	fmt.Fprintf(o.Out, "stopped at %s on branch %s; committed: %s\n", v, st.Branch, committed)
	fmt.Fprintln(o.Out, "fix these files, then go on or give up:")
	for _, u := range stopped {
		fmt.Fprintf(o.Out, "  %s: %s\n", u.File, u.Why)
	}
	for _, u := range stopped {
		if u.Why == "conflict" {
			fmt.Fprintln(o.Out, "how to settle a conflict: "+runbookURL)
			break
		}
	}
	o.printCommands(st)
	return ErrStopped
}

// runbookURL is the procedure that says how to settle a stop.
var runbookURL = release.DocsURL("") + "/runbooks/update-a-project/"

// printCommands prints the commands that go on and give up, naming the CLI that started the update.
func (o Options) printCommands(st *state) {
	cli := "autark8s"
	if v, err := parseVersion(st.StartedBy); err == nil {
		cli = "mise exec autark8s@" + v.tag + " -- autark8s"
	}
	fmt.Fprintf(o.Out, "go on:   %s update --continue\ngive up: %s update --abort\n", cli, cli)
}

// refuseStopped is the answer to an update started while another is stopped.
func (o Options) refuseStopped(st *state) error {
	fmt.Fprintf(o.Out, "an update is stopped at %s on branch %s; go on or give up before starting another:\n", st.Stopped, st.Branch)
	o.printCommands(st)
	return ErrStopped
}

// errNoUpdate is the answer to --continue and --abort when no update is stopped.
var errNoUpdate = errors.New("no update is stopped")

// inTargetsCLI runs do on the stopped update's state in the target's CLI: when the running one is not it,
// it hands args to the target's instead, without reading the state.
func (o Options) inTargetsCLI(tag string, args []string, do func(*state) error) error {
	target, err := parseVersion(tag)
	if err != nil {
		return fmt.Errorf("the stopped update's target: %w", err)
	}
	if !o.isCLIOf(target) {
		return o.handOff(tag, args)
	}
	st, err := loadState(o.Root)
	if err != nil {
		return err
	}
	if st == nil {
		if err := removeState(o.Root); err != nil {
			return err
		}
		return errNoUpdate
	}
	return do(st)
}

// stoppedTarget returns the target of the update in progress, or an error when there is none.
func (o Options) stoppedTarget() (string, error) {
	tag, err := readTarget(o.Root)
	if err == nil && tag == "" {
		err = errNoUpdate
	}
	return tag, err
}

// resumeArgs is the command line that runs --continue or --abort in the target's CLI.
func (o Options) resumeArgs(flag string) []string {
	args := []string{"update", flag}
	if o.Yes && flag == "--continue" {
		args = append(args, "--yes")
	}
	return args
}

// Continue commits the stopped version once the files its stop named are fixed, and goes on; the target's CLI does it.
func Continue(o Options) error {
	tag, err := o.stoppedTarget()
	if err != nil {
		return err
	}
	return o.inTargetsCLI(tag, o.resumeArgs("--continue"), o.continueState)
}

func (o Options) continueState(st *state) error {
	if head, err := git(o.Root, "rev-parse", "--abbrev-ref", "HEAD"); err != nil {
		return err
	} else if head != st.Branch {
		return fmt.Errorf("HEAD is %s, not the update's branch %s; check it out first", head, st.Branch)
	}
	if head, err := git(o.Root, "rev-parse", "HEAD"); err != nil {
		return err
	} else if head != st.Head {
		return fmt.Errorf("HEAD is %s, not %s, where the update stopped; undo the commits made since with `git reset --soft %s`", head, st.Head, st.Head)
	}
	if bad := unfixed(o.Root, st.Named); len(bad) > 0 {
		lines := make([]string, len(bad))
		for i, u := range bad {
			lines[i] = fmt.Sprintf("  %s: %s", u.File, u.Why)
		}
		return fmt.Errorf("fix these files first:\n%s", strings.Join(lines, "\n"))
	}
	if st.Stopped != "" {
		stopped := st.Stopped
		if err := commitAll(o.Root, commitMessage(stopped), st.Changed); err != nil {
			return fmt.Errorf("%s: %w", stopped, err)
		}
		end := o.committed(st, stopped)
		if end {
			st.Todo = nil
		}
		if err := st.save(o.Root); err != nil {
			return err
		}
	}
	return o.proceed(st)
}

// Abort checks out where the update started, removes the files its steps added and the branch; the target's CLI does it.
func Abort(o Options) error {
	tag, err := o.stoppedTarget()
	if err != nil {
		return err
	}
	return o.inTargetsCLI(tag, o.resumeArgs("--abort"), o.abortState)
}

func (o Options) abortState(st *state) error {
	differing, err := gitFiles(o.Root, "diff", "--name-only", "HEAD")
	if err != nil {
		return err
	}
	var others []string
	for _, f := range differing {
		if !slices.Contains(st.Changed, f) && !slices.Contains(st.Named, f) {
			others = append(others, "  "+f)
		}
	}
	if len(others) > 0 {
		return fmt.Errorf("these tracked files differ from HEAD and no step of the stopped version changed them, so --abort would discard your changes; commit, stash or undo them first:\n%s", strings.Join(others, "\n"))
	}
	var created []string
	for _, f := range stageable(o.Root, st.Changed) {
		if _, err := git(o.Root, "ls-files", "--error-unmatch", f); err != nil && !slices.Contains(st.UntrackedBefore, f) {
			created = append(created, f)
		}
	}
	args := []string{"checkout", "--force", st.Start}
	if st.Detached {
		args = []string{"checkout", "--force", "--detach", st.Start}
	}
	if _, err := git(o.Root, args...); err != nil {
		return err
	}
	for _, f := range created {
		if err := os.Remove(filepath.Join(o.Root, filepath.FromSlash(f))); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	if _, err := git(o.Root, "show-ref", "--verify", "--quiet", "refs/heads/"+st.Branch); err == nil {
		if _, err := git(o.Root, "branch", "-D", st.Branch); err != nil {
			return err
		}
	}
	if err := removeState(o.Root); err != nil {
		return err
	}
	fmt.Fprintf(o.Out, "update aborted: back on %s, branch %s deleted\n", st.Start, st.Branch)
	return nil
}
