// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package cmd

import (
	"github.com/spf13/cobra"

	"github.com/a-h-i/autark8s/cli/autark8s/cmd/flags"
	"github.com/a-h-i/autark8s/cli/autark8s/cmd/interact"
	"github.com/a-h-i/autark8s/cli/internal/buildinfo"
	"github.com/a-h-i/autark8s/cli/internal/update"
)

// updateCommand is `autark8s update`: it runs update.Run, Continue or Abort on the project; build is the CLI's own release and verify checks releases.
func updateCommand(build buildinfo.Build, verify func(root string) update.Verifier) *cobra.Command {
	return updateCommandRunning(build, verify, update.Run)
}

// updateCommandRunning is updateCommand with the update it runs (run) given.
func updateCommandRunning(build buildinfo.Build, verify func(root string) update.Verifier, run func(update.Options) error) *cobra.Command {
	var to string
	var apply, yes, goOn, giveUp bool
	cmd := &cobra.Command{
		Use:   "update",
		Short: "Move the project to a newer release of autark8s",
		Long: "Moves the project from the release it pins to the newest full release GitHub lists, or to `--to`, one release at a time, " +
			"on a new branch `deps/autark8s` (`deps/autark8s-1`, … when the name is taken) made from HEAD, with one commit per release: " +
			"`chore(deps): update autark8s to vX.Y.Z`. It changes only files, never a cluster or a host, and pushes nothing.\n\n" +
			"Moving to a newer minor line, it skips a patch release of an older line made on that line's branch `release/vX.Y`: a fix lands on `main` first, so the newer line already holds it.\n\n" +
			"Each commit moves every pin of the release: `mise.toml`, `ansible/requirements.yml`, each cluster's OpenTofu modules and each cluster's OCIRepository. " +
			"It refuses a project with uncommitted changes to tracked files, with a pin on a folder, or whose pins name different releases.\n\n" +
			"Before it makes the branch, it verifies each release's Kubernetes artifact and OpenTofu modules on `ghcr.io` with `cosign`: signed by the release workflow of a-h-i/autark8s, run on the release's tag at a commit on `main`, or on `release/vX.Y` for the release's own minor line; a release on any other branch is refused. " +
			"It pins the digest it verified. For a cluster whose artifact is on a mirror, the digest the mirror's tag names must be the same, whether or not the cluster pins one; the cluster gets a warning: its Flux deploys the release unverified. " +
			"The modules on `ghcr.io` are pinned by `?digest=` alone, as OpenTofu takes no tag with a digest: a source by digest must name the modules of the release the project pins, verified the same way, or `update` refuses it. A cluster whose modules are on a mirror keeps its `?tag=`, checked like a mirror of the Kubernetes artifact, and gets a warning: OpenTofu fetches them unverified. " +
			"It verifies the build attestation of the `autark8s-tools` archive it moves to the same way. A check that fails stops the update before it changes anything; no flag skips one.\n\n" +
			"When this is not the CLI of the release it moves to, it downloads that release's CLI, verifies its build attestation with `cosign` against the same workflow, " +
			"and runs it from a temporary folder, removed once it exits, to do the update. A CLI that fails the check is not run.\n\n" +
			"A release whose notes say it must be deployed on its own ends the update: `update` commits it, stops, and says to merge the branch, deploy that release by its notes, and run `update` again for the rest. " +
			"`--to` names a newer release GitHub lists, a release candidate too; an older one is refused. A release candidate makes the changes of its release, " +
			"so from a candidate a later one, or the release, moves only the pins unless its changes differ.\n\n" +
			"A v0.0 project's CLI has no `update`: its first update is started by hand with v0.1's or a newer CLI, as https://autark8s.org/docs/latest/runbooks/update-a-project/ says.\n\n" +
			"A step of a release can stop the update, for a file it could not merge or something for you to do: the release is left uncommitted in the working tree, the releases before it committed on the branch, " +
			"and `update` exits with status 1, printing each file to fix and why, and the two commands that follow. " +
			"Fix the files, then `autark8s update --continue` refuses while a file the stop named still has conflict markers or, for a YAML file, does not parse; " +
			"otherwise it commits the release, with every other change to a tracked file, and goes on. `autark8s update --abort` refuses while a tracked file no step changed differs from HEAD; otherwise it checks out where the update started, discards the release's changes, " +
			"removes the files its steps created, and deletes the branch. Both run in the CLI of the release the update moves to, and print their commands naming the CLI you started it with. " +
			"Another `update` is refused while one is stopped.\n\n" +
			"At the end it asks to run `mise install` and `mise run ansible-deps`, and prints each release's notes: what to run on clusters and hosts is there.",
		Example: "  autark8s update\n  autark8s update --to v0.2.0 --apply\n  MISE_MINIMUM_RELEASE_AGE=0 mise exec autark8s@<release> -- autark8s update",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			root, err := flags.ProjectRoot(cmd)
			if err != nil {
				return err
			}
			opts := update.Defaults(root, build, cmd.InOrStdin(), cmd.OutOrStdout())
			opts.To, opts.Apply, opts.Verify = to, apply || yes, verify(root)
			opts.Terminal = interact.New(cmd).Terminal()
			switch {
			case goOn:
				return update.Continue(opts)
			case giveUp:
				return update.Abort(opts)
			}
			return run(opts)
		},
	}
	cmd.Flags().StringVar(&to, "to", "", "the release to move to, a release candidate too (default: the newest full release)")
	cmd.Flags().BoolVar(&apply, "apply", false, "run mise install and mise run ansible-deps without asking")
	cmd.Flags().BoolVar(&yes, "yes", false, "the flag --apply was called before; an older release passes it on")
	_ = cmd.Flags().MarkHidden("yes")
	cmd.Flags().BoolVar(&goOn, "continue", false, "commit the stopped release, once the files it named are fixed, and go on")
	cmd.Flags().BoolVar(&giveUp, "abort", false, "give up a stopped update: back to where it started, its branch deleted")
	cmd.MarkFlagsMutuallyExclusive("continue", "abort")
	cmd.MarkFlagsMutuallyExclusive("continue", "to")
	cmd.MarkFlagsMutuallyExclusive("abort", "to")
	return cmd
}
