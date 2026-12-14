// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.
// Package admin holds the admin command and its subcommands, one per file.
package admin

import "github.com/spf13/cobra"

// Command returns the admin command.
func Command() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "admin",
		Short: "Manage the project's admins",
	}
	cmd.AddCommand(addCommand(), checkCommand(), removeCommand())
	return cmd
}
