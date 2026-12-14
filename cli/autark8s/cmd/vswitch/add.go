// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package vswitch

import (
	"github.com/spf13/cobra"

	"github.com/a-h-i/autark8s/cli/autark8s/cmd/flags"
	"github.com/a-h-i/autark8s/cli/autark8s/cmd/interact"
	"github.com/a-h-i/autark8s/cli/autark8s/cmd/report"
	"github.com/a-h-i/autark8s/cli/internal/project"
)

func addCommand() *cobra.Command {
	var vswitch project.VSwitch
	cmd := &cobra.Command{
		Use:     "add <name>",
		Short:   "Add a vSwitch's starter file to the topology",
		Long:    "Writes `topology/vswitches/<name>.yaml` with the clusters on it and no public addresses. Edit it to add the subnets and each cluster's addresses.",
		Example: "  autark8s vswitch add ingress --cluster ci",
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
			if err := interact.New(cmd).Fill([]interact.Value{interact.Arg("name", "the vSwitch's name", &name)}, nil); err != nil {
				return err
			}
			vswitch.Name = name
			path, err := project.AddVSwitch(root, vswitch)
			if err != nil {
				return err
			}
			report.Created(cmd.OutOrStdout(), root, path)
			return nil
		},
	}
	cmd.Flags().StringSliceVar(&vswitch.Clusters, "cluster", nil, "a cluster whose nodes are on the vSwitch; repeat it")
	cmd.Flags().IntVar(&vswitch.VLAN, "vlan", 0, "the vSwitch's VLAN ID, 4000 to 4091 (default: the lowest no vSwitch has)")
	return cmd
}
