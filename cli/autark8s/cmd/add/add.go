// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Package add holds the add command and its subcommands, one per file.
package add

import "github.com/spf13/cobra"

// Command returns the add command with its subcommands.
func Command() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "add",
		Short: "Add a part to the project",
	}
	cmd.AddCommand(componentCommand())
	return cmd
}
