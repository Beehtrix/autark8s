// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.
package cluster

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/a-h-i/autark8s/cli/autark8s/cmd/flags"
	"github.com/a-h-i/autark8s/cli/autark8s/cmd/report"
	"github.com/a-h-i/autark8s/cli/internal/project"
)

func addAgeCommand() *cobra.Command {
	return &cobra.Command{
		Use:     "add:age <cluster> <age recipient>",
		Short:   "Let a cluster decrypt its own secrets",
		Long:    "Sets `clusters.<cluster>.age_key` in `autark8s.yaml` to the cluster's age recipient, which `autark8s-cluster-key-init` prints, and rewrites `.sops.yaml` from it: secrets under `kubernetes/<cluster>/` are then encrypted to the admins and the cluster.\n\nCheck every age key in the project with `autark8s admin check --age`.",
		Example: "  autark8s cluster add:age production age1q6p36q69rash3ay9dm5gukxpzfdwwq9y7dwkl0e8eez2qq40kd5scwkn92",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			root, err := flags.ProjectRoot(cmd)
			if err != nil {
				return err
			}
			changed, sops, err := project.SetClusterAgeKey(root, args[0], args[1])
			if err != nil {
				return err
			}
			if changed {
				fmt.Fprintf(cmd.OutOrStdout(), "set clusters.%s.age_key in %s\n", args[0], project.File)
			} else {
				fmt.Fprintf(cmd.OutOrStdout(), "%s has this key\n", args[0])
			}
			report.SOPS(cmd.OutOrStdout(), sops)
			return nil
		},
	}
}
