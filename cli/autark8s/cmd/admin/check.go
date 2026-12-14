// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package admin

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/a-h-i/autark8s/cli/autark8s/cmd/flags"
	"github.com/a-h-i/autark8s/cli/internal/project"
)

func checkCommand() *cobra.Command {
	var ssh, age bool
	cmd := &cobra.Command{
		Use:   "check",
		Short: "Check the admins' and the clusters' keys in the project",
		Long: "Reads the keys in `autark8s.yaml` and prints each admin or cluster whose key is not one `admin add` would write: a key that does not parse, has a comment (SSH), or another admin or cluster has. " +
			"`--ssh` checks the admins' SSH keys, `--age` the admins' and clusters' age keys; with neither it checks both. It changes nothing, and fails when a key is wrong.",
		Example: "  autark8s admin check\n  autark8s admin check --age",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			root, err := flags.ProjectRoot(cmd)
			if err != nil {
				return err
			}
			if !ssh && !age {
				ssh, age = true, true
			}
			var problems []string
			if ssh {
				found, err := project.CheckAdminSSHKeys(root)
				if err != nil {
					return err
				}
				problems = append(problems, found...)
			}
			if age {
				found, err := project.CheckAgeKeys(root)
				if err != nil {
					return err
				}
				problems = append(problems, found...)
			}
			for _, p := range problems {
				fmt.Fprintln(cmd.OutOrStdout(), p)
			}
			if len(problems) > 0 {
				return fmt.Errorf("%d keys in %s are wrong", len(problems), project.File)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "every key checked in %s is valid\n", project.File)
			return nil
		},
	}
	cmd.Flags().BoolVar(&ssh, "ssh", false, "check the admins' SSH keys")
	cmd.Flags().BoolVar(&age, "age", false, "check the admins' and clusters' age keys")
	return cmd
}
