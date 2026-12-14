// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.
package admin

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/a-h-i/autark8s/cli/autark8s/cmd/flags"
	"github.com/a-h-i/autark8s/cli/autark8s/cmd/interact"
	"github.com/a-h-i/autark8s/cli/autark8s/cmd/report"
	"github.com/a-h-i/autark8s/cli/internal/project"
)

func removeCommand() *cobra.Command {
	return &cobra.Command{
		Use:     "remove <name>",
		Short:   "Remove an admin from the project",
		Long:    "Removes `admins.<name>` from `autark8s.yaml`, with the admin's SSH key and age key, and rewrites `.sops.yaml` when the admin had an age key. The last admin with an age key is not removed.",
		Example: "  autark8s admin remove bob",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			root, err := flags.ProjectRoot(cmd)
			if err != nil {
				return err
			}
			var name string
			if len(args) > 0 {
				name = args[0]
			}
			if err := interact.New(cmd).Fill([]interact.Value{interact.Arg("name", "the admin to remove", &name)}, nil); err != nil {
				return err
			}
			hadAgeKey, sops, err := project.RemoveAdmin(root, name)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "removed admins.%s from %s\n", name, project.File)
			fmt.Fprintln(out, "next: run the host playbook, which takes the admin's SSH key off each host")
			if !hadAgeKey {
				return nil
			}
			report.SOPS(out, sops)
			fmt.Fprintln(out, "then: replace every secret's value. The admin could read them all, and git keeps the old files.")
			return nil
		},
	}
}
