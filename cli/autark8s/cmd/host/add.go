// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package host

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/a-h-i/autark8s/cli/autark8s/cmd/flags"
	"github.com/a-h-i/autark8s/cli/autark8s/cmd/interact"
	"github.com/a-h-i/autark8s/cli/autark8s/cmd/report"
	"github.com/a-h-i/autark8s/cli/internal/project"
)

func addCommand() *cobra.Command {
	var host project.Host
	var readHardware bool
	var cpus int
	cmd := &cobra.Command{
		Use:   "add <name>",
		Short: "Add a host's starter file to the topology",
		Long: "Writes `topology/hosts/<name>.yaml` with every CPU shared and no storage. Edit it to say which CPUs are exclusive and how the drives are used.\n\n" +
			"It gives the host a random LUKS passphrase in `ansible/inventory/host_vars/<name>.sops.yaml`, encrypted to the admins' age keys by `.sops.yaml`, unless that file holds one; it never prints it.\n\n" +
			"With `--read-hardware` it reads the server's memory, CPUs, uplink and drives over SSH as `root@<address>`, with your `ssh` and its settings, and changes nothing on the server. " +
			"The first time `ssh` meets the server it asks you to accept its host key and keeps it in `~/.ssh/known_hosts`, where the install checks it. " +
			"Without it, give `--cpus` and `--memory-mib`, and add the uplink and the drives by hand.",
		Example: "  autark8s host add epyc-7502 --address 198.51.100.13 --region fsn1.hetzner --read-hardware\n" +
			"  autark8s host add epyc-7502 --address 198.51.100.13 --region fsn1.hetzner --cpus 64 --memory-mib 262144",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			root, err := flags.ProjectRoot(cmd)
			if err != nil {
				return err
			}
			var name string
			if len(args) > 0 {
				name = args[0]
			}
			session := interact.New(cmd)
			required := []interact.Value{
				interact.Arg("name", "the host's name", &name),
				interact.Flag(cmd, "address", "the host's public IPv4 address"),
				interact.Flag(cmd, "region", "where the host is, such as fsn1.hetzner"),
			}
			if !readHardware {
				required = append(required, interact.Flag(cmd, "cpus", "how many CPUs the host has, counting threads"), interact.Flag(cmd, "memory-mib", "the host's memory in MiB"))
			}
			if err := session.Fill(required, nil); err != nil {
				return err
			}
			host.Name = name
			if readHardware {
				if host.Hardware, host.CPUs, err = project.ReadHardware(cmd.Context(), host.Address, cmd.ErrOrStderr()); err != nil {
					return err
				}
			} else {
				host.CPUs = project.CPUsUpTo(cpus)
			}
			path, passphrase, err := project.AddHost(root, host)
			report.Passphrase(cmd.OutOrStdout(), root, passphrase)
			if err != nil {
				return err
			}
			report.Created(cmd.OutOrStdout(), root, path)
			fmt.Fprintln(cmd.OutOrStdout(), "next, once the file describes the host:\n  add ansible/inventory/group_vars/hosts.sops.yaml once, for every host: alloy_ingest_password\n  autark8s host install "+name+": shows what the install would erase, then installs")
			return nil
		},
	}
	cmd.Flags().StringVar(&host.Address, "address", "", "the host's public IPv4 address")
	cmd.Flags().StringVar(&host.Region, "region", "", "where the host is, such as fsn1.hetzner")
	cmd.Flags().IntVar(&cpus, "cpus", 0, "how many CPUs the host has, counting threads")
	cmd.Flags().IntVar(&host.Hardware.MemoryMiB, "memory-mib", 0, "the host's memory in MiB")
	cmd.Flags().BoolVar(&readHardware, "read-hardware", false, "read the CPUs, memory, uplink and drives over SSH as root, instead of taking --cpus and --memory-mib")
	for _, flag := range []string{"cpus", "memory-mib"} {
		cmd.MarkFlagsMutuallyExclusive("read-hardware", flag)
	}
	return cmd
}
