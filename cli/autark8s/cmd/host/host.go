// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package host

import "github.com/spf13/cobra"

// Command returns the host command.
func Command() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "host",
		Short: "Describe, install and run the project's hosts",
	}
	cmd.AddCommand(addCommand(), pullCommand(), unlockCommand())
	for _, v := range playVerbs {
		cmd.AddCommand(playCommand(v))
	}
	return cmd
}
