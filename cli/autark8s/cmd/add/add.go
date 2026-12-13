// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Package add holds the add command and its subcommands, one per file.
package add

import (
	"github.com/spf13/cobra"

	"github.com/a-h-i/autark8s/cli/internal/buildinfo"
	"github.com/a-h-i/autark8s/cli/internal/update"
)

// Command returns the add command with its subcommands; build is the running CLI's; verify gives, for a project's folder, what verifies the platform's artifacts.
func Command(build buildinfo.Build, verify func(root string) update.Verifier) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "add",
		Short: "Add a part to the project",
	}
	cmd.AddCommand(hostCommand(), clusterTopologyCommand(), clusterTofuCommand(build, verify), clusterTalosCommand(), clusterKubernetesCommand(build), componentCommand(), vswitchCommand())
	return cmd
}
