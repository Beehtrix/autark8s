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

func addCommand() *cobra.Command {
	var keys project.AdminKeys
	cmd := &cobra.Command{
		Use:   "add <name>",
		Short: "Add an admin's keys to the project",
		Long: "Sets `admins.<name>.ssh_key` and `admins.<name>.age_key` in `autark8s.yaml`, as many as are given, and rewrites `.sops.yaml` when an age key is given. " +
			"Give at least one of `--ssh` and `--age`; both keys are checked before either is written.\n\n" +
			"`--ssh` takes the key itself, as a `.pub` file holds it, or the path of that file: a path that does not end in `.pub` gets it, so the private key is never read. " +
			"The key's comment is dropped; the name says whose it is. An admin has one key of each kind: a second key of the same person gets a name of its own.\n\n" +
			"`--age` takes the admin's age recipient, the public key `age-keygen -y` prints. The secrets that exist are re-encrypted to it, with the age key of the admin who runs the command; a file that admin cannot decrypt is named, with the command to re-encrypt it.\n\n" +
			"In a terminal, what is missing is asked for. Elsewhere the command fails and names everything that is missing.",
		Example: "  autark8s admin add ada --ssh ~/.ssh/id_ed25519 --age age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p\n  autark8s admin add bob --ssh \"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl\"",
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
			ssh, age := interact.Flag(cmd, "ssh", "SSH public key, or the path of its file"), interact.Flag(cmd, "age", "age recipient")
			ssh.Check, age.Check = project.CheckAdminSSH, project.CheckAdminAge
			err = interact.New(cmd).Fill([]interact.Value{interact.Arg("name", "the admin's name", &name)}, []interact.Value{ssh, age})
			if err != nil {
				return err
			}
			added, err := project.AddAdmin(root, name, keys)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			for _, key := range []struct {
				given, changed bool
				field          string
			}{{keys.SSH != "", added.SSHChanged, "ssh_key"}, {keys.Age != "", added.AgeChanged, "age_key"}} {
				switch {
				case !key.given:
				case key.changed:
					fmt.Fprintf(out, "set admins.%s.%s in %s\n", name, key.field, project.File)
				default:
					fmt.Fprintf(out, "%s has this %s\n", name, key.field)
				}
			}
			if keys.Age != "" {
				return report.SOPS(out, root, added.SOPS, false)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&keys.SSH, "ssh", "", "the admin's SSH public key, or the path of its file")
	cmd.Flags().StringVar(&keys.Age, "age", "", "the admin's age recipient")
	return cmd
}
