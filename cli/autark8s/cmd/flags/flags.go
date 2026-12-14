// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

// Package flags holds the flags every command shares.
package flags

import (
	"github.com/spf13/cobra"

	"github.com/a-h-i/autark8s/cli/internal/homepath"
	"github.com/a-h-i/autark8s/cli/internal/project"
)

// AddProject gives cmd and its subcommands the --project flag.
func AddProject(cmd *cobra.Command) {
	cmd.PersistentFlags().String("project", ".", "a folder inside the project to work on")
}

// ProjectRoot finds the project the --project folder is in.
func ProjectRoot(cmd *cobra.Command) (string, error) {
	start, err := cmd.Flags().GetString("project")
	if err != nil {
		return "", err
	}
	return project.Root(homepath.Expand(start))
}
