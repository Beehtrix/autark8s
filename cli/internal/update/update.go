// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// update.go holds Run, the whole update, from reading the pins to printing the release notes.

package update

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/a-h-i/autark8s/cli/internal/buildinfo"
	"github.com/a-h-i/autark8s/cli/internal/release"
)

// Options is what Run works with.
type Options struct {
	// Root is the project's folder.
	Root string
	// To is the release to reach; empty is the newest full release.
	To string
	// Apply installs the dependencies without asking.
	Apply bool
	// Build is the running CLI's release; a dev build is never the target's.
	Build buildinfo.Build
	// StartedBy is the release of the CLI that handed this run off as the target's, or "dev"; empty when none did. A run handed off never starts another.
	StartedBy string
	// Handoff runs a command in dir with extra environment variables, passing its exit status on in its error.
	Handoff  Handoff
	Releases Releases
	// Digests reads a mirror's digests; Verify gives the platform's, verified.
	Digests   Digests
	Verify    Verifier
	Snapshots Snapshots
	Run       Runner
	In        io.Reader
	// Terminal says In is a terminal, which may be asked whether to install.
	Terminal bool
	Out      io.Writer
}

// TargetRunEnv is the environment variable that marks a run started as the target's CLI; its value is the
// release of the CLI that started it, or "dev".
const TargetRunEnv = "AUTARK8S_UPDATE_TARGET_RUN"

// Defaults returns the Options for build to update the project at root with GitHub, the OCI registry and mise, and StartedBy from TargetRunEnv; the caller sets Verify.
func Defaults(root string, build buildinfo.Build, in io.Reader, out io.Writer) Options {
	return Options{
		Root: root, Build: build, StartedBy: os.Getenv(TargetRunEnv), Handoff: ExecEnv,
		Releases: GitHub{}, Digests: Registry{},
		Snapshots: Registered(), Run: Exec, In: in, Out: out,
	}
}

// Handoff runs a command in dir with env added to the environment, showing its output.
type Handoff func(dir string, env []string, name string, args ...string) error

// Run updates the project: it refuses a project with a pin on a folder, pins on different releases or
// uncommitted changes to tracked files, verifies every version (verify), makes the branch from HEAD, commits
// each version, then offers to install the dependencies and prints the release-notes links. It changes files
// only. When the running CLI is not the target's, it verifies and runs the target's instead (handOff).
func Run(o Options) error {
	if tag, err := readTarget(o.Root); err != nil {
		return err
	} else if tag != "" {
		if err := o.inTargetsCLI(tag, o.targetArgs("--to", tag), o.refuseStopped); !errors.Is(err, errNoUpdate) {
			return err
		}
	}
	pins, err := readPins(o.Root)
	if err != nil {
		return err
	}
	changes, err := trackedChanges(o.Root)
	if err != nil {
		return err
	}
	current, err := preflight(pins, changes)
	if err != nil {
		return err
	}
	if err := pins.checkModuleDigests(current.tag, o.Verify); err != nil {
		return err
	}
	releases, err := o.Releases.List()
	if err != nil {
		return err
	}
	target, err := chooseTarget(o.To, current, releases)
	if err != nil {
		return err
	}
	if target.tag == current.tag {
		fmt.Fprintf(o.Out, "already on %s\n", current.tag)
		return nil
	}
	if !o.isCLIOf(target) {
		return o.handOff(target.tag, o.targetArgs("--to", target.tag))
	}
	steps, err := versionsBetween(current, target, releases, o.Snapshots.versions())
	if err != nil {
		return err
	}
	if steps, err = withoutOlderLinesPatches(steps, target, o.Releases); err != nil {
		return err
	}
	digests, mirrors, err := o.verify(o.last(steps, target.tag), steps, pins)
	if err != nil {
		return err
	}
	warnUnverified(o.Out, mirrorRefs(mirrors))
	start, detached, branch, err := startBranch(o.Root)
	if err != nil {
		return err
	}
	st := &state{Start: start, Detached: detached, Branch: branch, StartedBy: o.startedBy(), Target: target.tag, From: current.tag, Todo: steps,
		Digests: digests.Platform, ModuleDigests: digests.Modules, Mirrors: mirrorRefs(mirrors)}
	fmt.Fprintf(o.Out, "updating %s to %s on branch %s\n", current.tag, target.tag, branch)
	return o.proceed(st)
}

// preflight returns the release the project pins, or why it cannot be updated: a pin on a folder, pins on
// different releases, or uncommitted changes to tracked files.
func preflight(pins *pinSet, changes []string) (version, error) {
	if folders := pins.folders(); len(folders) > 0 {
		lines := make([]string, len(folders))
		for i, p := range folders {
			lines[i] = "  " + p.String()
		}
		return version{}, fmt.Errorf("the project pins a folder of the platform, not a release; it follows that checkout and cannot be updated:\n%s", strings.Join(lines, "\n"))
	}
	pinned, err := pins.release()
	if err != nil {
		return version{}, err
	}
	current, err := parseVersion(pinned)
	if err != nil {
		return version{}, fmt.Errorf("the project's pin: %w", err)
	}
	if len(changes) > 0 {
		return version{}, fmt.Errorf("commit or stash the uncommitted changes first:\n  %s", strings.Join(changes, "\n  "))
	}
	return current, nil
}

// targetArgs is the command line that has the target's CLI do what this run was asked: the command's flags, and
// --apply for every command that installs, which is all but --abort.
func (o Options) targetArgs(flags ...string) []string {
	args := append([]string{"update"}, flags...)
	if o.Apply && flags[0] != "--abort" {
		args = append(args, "--apply")
	}
	return args
}

// proceed commits each version still to take, until the target, a version deployed on its own or a stop.
func (o Options) proceed(st *state) error {
	for len(st.Todo) > 0 {
		v := st.Todo[0]
		if st.Pending == nil {
			before, err := gitFiles(o.Root, "ls-files", "--others", "--exclude-standard")
			if err != nil {
				return err
			}
			st.Pending = &pending{Version: v, UntrackedBefore: before}
		}
		changed, stopped, err := o.apply(st, v)
		changed = unionOf(st.Pending.Changed, changed)
		if err != nil {
			st.Pending.Changed = changed
			if serr := st.saveIfStored(o.Root); serr != nil {
				return errors.Join(fmt.Errorf("%s: %w", v, err), serr)
			}
			return fmt.Errorf("%s: %w", v, err)
		}
		if len(stopped) > 0 {
			st.Todo = st.Todo[1:]
			return o.stop(st, v, changed, stopped)
		}
		if err := commit(o.Root, commitMessage(v), changed); err != nil {
			return fmt.Errorf("%s: %w", v, err)
		}
		st.Todo = st.Todo[1:]
		end := o.committed(st, v)
		if err := st.saveIfStored(o.Root); err != nil {
			return err
		}
		if end {
			break
		}
	}
	return o.finish(st)
}

// committed records a version as taken and says whether it ends the update.
func (o Options) committed(st *state, v string) bool {
	fmt.Fprintf(o.Out, "committed %s\n", v)
	st.Pending = nil
	st.Taken = append(st.Taken, v)
	if v == st.Target || !o.Snapshots.For(v).DeployAlone {
		return false
	}
	fmt.Fprintf(o.Out, "%s must be deployed on its own, so the update ends here, short of %s: merge %s, deploy %s by its release notes, then run update again for the rest\n", v, st.Target, st.Branch, v)
	return true
}

// finish ends an update: the state goes, the dependencies are asked for, and the notes and the warnings are printed.
func (o Options) finish(st *state) error {
	if err := removeState(o.Root); err != nil {
		return err
	}
	if err := o.install(); err != nil {
		return err
	}
	fmt.Fprintln(o.Out, "release notes:")
	for _, v := range st.Taken {
		fmt.Fprintf(o.Out, "  %s: %s\n", v, release.PageURL(v))
	}
	warnUnverified(o.Out, st.Mirrors)
	return nil
}

// unionOf lists the files of a, then those of b that a lacks.
func unionOf(a, b []string) []string {
	out := slices.Clone(a)
	for _, f := range b {
		if !slices.Contains(out, f) {
			out = append(out, f)
		}
	}
	return out
}

func commitMessage(version string) string { return "chore(deps): update autark8s to " + version }

func mirrorRefs(mirrors []pin) []mirrorRef {
	out := make([]mirrorRef, len(mirrors))
	for i, p := range mirrors {
		out[i] = mirrorRef{p.file, p.artifact}
	}
	return out
}

// verify checks every version before a file changes: the autark8s-tools archive of the last version, which
// the branch's mise.toml ends on, by its build attestation, the platform's Kubernetes artifact and its modules by
// their signature, and the digest each mirror's tag names, whether or not the cluster pins one, against the
// verified digest. It returns the verified digests and the tag pin of each cluster on a mirror.
func (o Options) verify(last string, versions []string, pins *pinSet) (verified, []pin, error) {
	if err := o.Verify.Tools(last); err != nil {
		return verified{}, nil, fmt.Errorf("%s: autark8s-tools is not verified: %w", last, err)
	}
	digests := verified{Platform: map[string]string{}, Modules: map[string]string{}}
	for _, v := range versions {
		for _, a := range []struct {
			artifact, what string
			into           map[string]string
		}{{release.PlatformArtifact, "the platform's artifact", digests.Platform}, {release.ModuleArtifact, "the platform's OpenTofu modules", digests.Modules}} {
			d, err := o.Verify.Artifact(a.artifact, v)
			if err != nil {
				return verified{}, nil, fmt.Errorf("%s: %s is not verified: %w", v, a.what, err)
			}
			a.into[v] = d
		}
	}
	var mirrors []pin
	for _, p := range pins.mirrors() {
		if p.digest {
			continue
		}
		mirrors = append(mirrors, p)
		for _, v := range versions {
			want, _ := digests.Digest(p.upstream, v, false)
			d, err := o.Digests.Digest(p.artifact, v, p.insecure)
			if err != nil {
				return verified{}, nil, fmt.Errorf("%s: %s: cannot read the mirror's digest: %w", v, p.file, err)
			}
			if d != want {
				return verified{}, nil, fmt.Errorf("%s: %s: the mirror %s names %s, not %s, the digest verified on %s", v, p.file, p.artifact, d, want, p.upstream)
			}
		}
	}
	return digests, mirrors, nil
}

// last returns the version the update ends on: the first that must be deployed on its own, or the target.
func (o Options) last(versions []string, target string) string {
	for _, v := range versions {
		if o.Snapshots.For(v).DeployAlone {
			return v
		}
	}
	return target
}

// verified is each version's digest at release.PlatformArtifact and at ModuleArtifact, verified; a mirror's digest is written only when it is the same.
type verified struct{ Platform, Modules map[string]string }

// Digest returns the tag's verified digest at release.PlatformArtifact or ModuleArtifact.
func (v verified) Digest(artifact, tag string, _ bool) (string, error) {
	digests := v.Platform
	if artifact == release.ModuleArtifact {
		digests = v.Modules
	} else if artifact != release.PlatformArtifact {
		return "", fmt.Errorf("%s is not an artifact on ghcr.io that update verifies", artifact)
	}
	if d, ok := digests[tag]; ok {
		return d, nil
	}
	return "", fmt.Errorf("%s:%s was not verified", artifact, tag)
}

// warnUnverified names each cluster on a mirror and its artifact: its Flux deploys the release, or OpenTofu
// fetches its modules, without a check.
func warnUnverified(out io.Writer, mirrors []mirrorRef) {
	for _, m := range mirrors {
		parts := strings.Split(m.File, "/")
		if parts[0] == "tofu" {
			fmt.Fprintf(out, "warning: cluster %s takes the platform's OpenTofu modules from %s, a mirror, by tag; OpenTofu fetches each release unverified\n", parts[2], m.Artifact)
			continue
		}
		fmt.Fprintf(out, "warning: cluster %s takes the platform from %s, a mirror; its Flux deploys each release unverified\n", parts[1], m.Artifact)
	}
}

// chooseTarget returns the release to reach: --to when it is listed and not older than the pin, else the
// newest full release, which is the pin itself when the pin is newer.
func chooseTarget(to string, current version, releases []Release) (version, error) {
	if to == "" {
		newest, ok := newestFull(releases)
		if !ok {
			return version{}, errors.New("GitHub lists no full release of autark8s")
		}
		if newest.compare(current) < 0 {
			return current, nil
		}
		return newest, nil
	}
	target, err := parseVersion(to)
	if err != nil {
		return version{}, fmt.Errorf("--to: %w", err)
	}
	if !listed(releases, to) {
		return version{}, fmt.Errorf("--to: GitHub lists no release %s", to)
	}
	if target.compare(current) < 0 {
		return version{}, fmt.Errorf("--to: %s is older than the pinned %s; update only moves forward", to, current.tag)
	}
	return target, nil
}

// isCLIOf says whether the running CLI is the target's.
func (o Options) isCLIOf(target version) bool {
	running, err := parseVersion(o.Build.Tag())
	return err == nil && running.compare(target) == 0
}

// handOff verifies the target's CLI and runs it from the project with args and TargetRunEnv set to this CLI's
// release, and returns its result. A CLI that fails the check is not run. A run already marked as the target's
// fails instead, naming both versions.
func (o Options) handOff(target string, args []string) error {
	running := o.Build.String()
	if o.StartedBy != "" {
		return fmt.Errorf("started as the CLI of %s, but this is %s; a run does not start another", target, running)
	}
	ran := false
	err := o.Verify.CLI(target, func(cli string) error {
		ran = true
		fmt.Fprintf(o.Out, "running the CLI of %s, verified (this is %s)\n", target, running)
		return o.Handoff(o.Root, []string{TargetRunEnv + "=" + o.startedBy()}, cli, args...)
	})
	if err != nil && !ran {
		return fmt.Errorf("%s: the CLI is not verified, so it does not run: %w", target, err)
	}
	return err
}

// startedBy is the release of the CLI the operator ran: this one, or the one that handed off to it.
func (o Options) startedBy() string {
	if o.StartedBy != "" {
		return o.StartedBy
	}
	if tag := o.Build.Tag(); tag != "" {
		return tag
	}
	return buildinfo.Dev
}

// apply moves the pins and runs the version's snapshot with the verified digests. It returns the files the steps changed, and
// the files a step could not settle.
func (o Options) apply(st *state, v string) (changed []string, stopped []Unsettled, err error) {
	from := st.From
	if len(st.Taken) > 0 {
		from = st.Taken[len(st.Taken)-1]
	}
	env := Env{Root: o.Root, Version: v, From: from, Digests: verified{Platform: st.Digests, Modules: st.ModuleDigests}, Run: o.Run}
	for _, step := range append([]Step{pinStep{}}, o.Snapshots.For(v).Steps...) {
		files, err := step.Apply(env)
		changed = append(changed, files...)
		var stop *Stop
		if errors.As(err, &stop) {
			stopped = append(stopped, stop.Files...)
		} else if err != nil {
			return changed, nil, err
		}
	}
	return changed, stopped, nil
}

// install asks to run the commands that install what the new pins name, or prints them.
func (o Options) install() error {
	commands := [][]string{{"mise", "install"}, {"mise", "run", "ansible-deps"}}
	if !o.Apply {
		answer := ""
		if o.Terminal {
			fmt.Fprint(o.Out, "install the new versions now, with `mise install` and `mise run ansible-deps`? [y/N] ")
			answer, _ = bufio.NewReader(o.In).ReadString('\n')
		}
		if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
			fmt.Fprintln(o.Out, "\nnot installed; run them yourself:")
			for _, c := range commands {
				fmt.Fprintf(o.Out, "  %s\n", strings.Join(c, " "))
			}
			return nil
		}
	}
	for _, c := range commands {
		if err := o.Run(o.Root, c[0], c[1:]...); err != nil {
			return fmt.Errorf("%s: %w", strings.Join(c, " "), err)
		}
	}
	return nil
}
