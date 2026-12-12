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

func checkAgeCommand() *cobra.Command {
	return &cobra.Command{
		Use:     "check:age",
		Short:   "Check the admins' and the clusters' age keys in the project",
		Long:    "Reads every `admins.<name>.age_key` and `clusters.<name>.age_key` in `autark8s.yaml` and prints each admin or cluster whose key is not one `add:age` would write: a key that does not parse as an age recipient, or another admin or cluster has. It changes nothing, and fails when a key is wrong.",
		Example: "  autark8s admin check:age",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			root, err := flags.ProjectRoot(cmd)
			if err != nil {
				return err
			}
			problems, err := project.CheckAgeKeys(root)
			if err != nil {
				return err
			}
			for _, p := range problems {
				fmt.Fprintln(cmd.OutOrStdout(), p)
			}
			if len(problems) > 0 {
				return fmt.Errorf("%d age keys in %s are wrong", len(problems), project.File)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "every admin's and cluster's age key in %s is valid\n", project.File)
			return nil
		},
	}
}
