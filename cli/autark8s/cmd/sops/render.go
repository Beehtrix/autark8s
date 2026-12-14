// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.
package sops

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/a-h-i/autark8s/cli/autark8s/cmd/flags"
	"github.com/a-h-i/autark8s/cli/autark8s/cmd/report"
	"github.com/a-h-i/autark8s/cli/internal/project"
)

func renderCommand() *cobra.Command {
	var check bool
	cmd := &cobra.Command{
		Use:     "render",
		Short:   "Write .sops.yaml from autark8s.yaml",
		Long:    "Writes `.sops.yaml` from the admins' and the clusters' age keys in `autark8s.yaml`: a rule per cluster that has a key, and one for what only admins read. When a rule's recipients change, it re-encrypts every secret to them, with the age key of the admin who runs it; it names each file it could not re-encrypt.\n\nWith `--check` it writes nothing and fails when the file is not what it would write.",
		Example: "  autark8s sops render\n  autark8s sops render --check",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			root, err := flags.ProjectRoot(cmd)
			if err != nil {
				return err
			}
			if !check {
				change, err := project.RenderSOPS(root)
				if err != nil {
					return err
				}
				return report.SOPS(cmd.OutOrStdout(), root, change, false)
			}
			current, err := project.SOPSIsCurrent(root)
			if err != nil {
				return err
			}
			if !current {
				return fmt.Errorf("%s is not what %s gives: run `autark8s sops render`", project.SOPSFile, project.File)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s is current\n", project.SOPSFile)
			return nil
		},
	}
	cmd.Flags().BoolVar(&check, "check", false, "write nothing; fail when .sops.yaml is not current")
	return cmd
}
