// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package flags

import (
	"errors"

	"github.com/spf13/cobra"

	"github.com/a-h-i/autark8s/cli/internal/buildinfo"
	"github.com/a-h-i/autark8s/cli/internal/homepath"
	"github.com/a-h-i/autark8s/cli/internal/project"
)

// AddTools gives cmd the --tools flag, defaulting to this CLI's own release.
func AddTools(cmd *cobra.Command, build buildinfo.Build) {
	cmd.Flags().String("tools", build.String(), "the autark8s tools to pin: a release's tag, or a folder that holds the tree")
}

// Tools reads the --tools flag.
func Tools(cmd *cobra.Command) (project.Tools, error) {
	value, err := cmd.Flags().GetString("tools")
	if err != nil {
		return project.Tools{}, err
	}
	if value == buildinfo.Dev {
		return project.Tools{}, errors.New("this build of autark8s is not a release: pass --tools <release tag | folder>")
	}
	return project.ParseTools(homepath.Expand(value))
}
