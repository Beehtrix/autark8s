// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package host

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/a-h-i/autark8s/cli/autark8s/cmd/flags"
	"github.com/a-h-i/autark8s/cli/autark8s/cmd/report"
	"github.com/a-h-i/autark8s/cli/internal/project"
)

func pullCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "pull <name>",
		Short: "Replace a host file's hardware block with what its server has",
		Long: "Reads the memory, CPUs, uplink and drives of the server at the host file's `address` over SSH as `root`, with your `ssh` and its settings, and changes nothing on the server. " +
			"It replaces the `hardware` block of `topology/hosts/<name>.yaml`, comments in it included, and keeps every other line, and prints each line it took out (`-`) and put in (`+`). " +
			"It writes nothing when the block already matches.\n\n" +
			"It never edits the `storage` block: when a drive it names has gone or changed, edit it yourself. " +
			"Nor does it edit `cpus`: it compares the server's CPUs with `cpus.exclusive` and `cpus.shared`, names the CPUs a pool holds that the server lacks and the server's CPUs that no pool holds, and then exits non-zero.",
		Example: "  autark8s host pull epyc-7502",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			root, err := flags.ProjectRoot(cmd)
			if err != nil {
				return err
			}
			path, changes, err := project.PullHardware(cmd.Context(), root, args[0], cmd.ErrOrStderr())
			if err != nil && !errors.Is(err, project.ErrCPUPools) {
				return err
			}
			if len(changes) == 0 {
				fmt.Fprintf(cmd.OutOrStdout(), "the hardware block of %s matches the server\n", report.Path(root, path))
			} else {
				report.Changed(cmd.OutOrStdout(), root, path)
				for _, line := range changes {
					fmt.Fprintln(cmd.OutOrStdout(), line)
				}
			}
			return err
		},
	}
}
