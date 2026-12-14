// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Package cmd holds the autark8s command and its commands, one per file. A command with subcommands
// has a folder of its own.
package cmd

import (
	"github.com/spf13/cobra"

	"github.com/a-h-i/autark8s/cli/autark8s/cmd/add"
	"github.com/a-h-i/autark8s/cli/autark8s/cmd/admin"
	"github.com/a-h-i/autark8s/cli/autark8s/cmd/cluster"
	"github.com/a-h-i/autark8s/cli/autark8s/cmd/flags"
	"github.com/a-h-i/autark8s/cli/autark8s/cmd/host"
	"github.com/a-h-i/autark8s/cli/autark8s/cmd/sops"
	"github.com/a-h-i/autark8s/cli/autark8s/cmd/state"
	"github.com/a-h-i/autark8s/cli/autark8s/cmd/vswitch"
	"github.com/a-h-i/autark8s/cli/internal/buildinfo"
	"github.com/a-h-i/autark8s/cli/internal/release"
	"github.com/a-h-i/autark8s/cli/internal/update"
)

// New returns the autark8s command, reporting version as its own.
func New(version string) *cobra.Command { return NewWith(version, sigstore) }

// NewWith returns the autark8s command with verify giving, for a project's folder, what verifies the platform's artifacts.
func NewWith(version string, verify func(root string) update.Verifier) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "autark8s",
		Short: "Create and maintain autark8s projects",
		Long: "Creates an autark8s project and adds its parts to it: hosts, clusters, vSwitches, components and admins. " +
			"Starter files pass their schemas, and a command never replaces a file that exists: it stops instead. `autark8s generate` is the one exception, and asks first. " +
			"The project's shared files, such as `autark8s.yaml`, `.sops.yaml` and a cluster's `kustomization.yaml` files, it edits in place.\n\n" +
			"A command works on the nearest folder, from the working folder upwards, that holds `autark8s.yaml`. " +
			"`--project` starts the search in another folder.\n\n" +
			"`autark8s init` pins this command and the autark8s tools in the project's `mise.toml`, " +
			"so `mise install` gives everyone on the project the same versions.",
		Example:       "  autark8s init infra\n  autark8s --project infra host add epyc-7502 --address 198.51.100.13 --region fsn1.hetzner --cpus 64 --memory-mib 262144",
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	build := buildinfo.Parse(version)
	flags.AddProject(cmd)
	cmd.AddCommand(initCommand(build), generateCommand(build), updateCommand(build, verify), add.Command(build, verify), admin.Command(), cluster.Command(), host.Command(), vswitch.Command(), state.Command(), sops.Command())
	return cmd
}

// sigstore verifies with cosign, at the version the CLI was built with.
func sigstore(root string) update.Verifier {
	return update.Sigstore{Root: root, Digests: update.Registry{}, Cosign: update.Cosign(release.CosignVersion)}
}
