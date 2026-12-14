// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package cmd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/a-h-i/autark8s/cli/autark8s/cmd/flags"
	"github.com/a-h-i/autark8s/cli/autark8s/cmd/interact"
	"github.com/a-h-i/autark8s/cli/autark8s/cmd/report"
	"github.com/a-h-i/autark8s/cli/internal/buildinfo"
	"github.com/a-h-i/autark8s/cli/internal/project"
)

func generateCommand(build buildinfo.Build) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "generate <file>...",
		Short: "Write one of init's starter files again",
		Long: "Writes each named starter file, by its path in the project, as `autark8s init` does: " +
			"`" + strings.Join(project.StarterFiles(), "`, `") + "`.\n\n" +
			"A file already there is replaced only once you answer yes, or with `--apply`; what it held is lost, so commit it first. " +
			"Without a terminal to ask on and without `--apply`, it is kept.",
		Example:   "  autark8s generate AGENTS.md .gitleaks.toml\n  autark8s generate mise.toml --apply",
		Args:      cobra.MinimumNArgs(1),
		ValidArgs: project.StarterFiles(),
		RunE: func(cmd *cobra.Command, args []string) error {
			root, err := flags.ProjectRoot(cmd)
			if err != nil {
				return err
			}
			tools, err := flags.Tools(cmd)
			if err != nil {
				return err
			}
			session := interact.New(cmd)
			for _, name := range args {
				ask := func() (bool, error) { return confirm(cmd, session, name) }
				existed := exists(filepath.Join(root, name))
				wrote, err := project.Generate(root, name, tools, ask)
				if err != nil {
					return err
				}
				path := filepath.Join(root, name)
				switch {
				case !wrote:
					fmt.Fprintf(cmd.OutOrStdout(), "kept %s\n", report.Path(root, path))
				case existed:
					report.Changed(cmd.OutOrStdout(), root, path)
				default:
					report.Created(cmd.OutOrStdout(), root, path)
				}
			}
			return nil
		},
	}
	interact.AddApply(cmd)
	flags.AddTools(cmd, build)
	return cmd
}

// confirm asks whether to replace name; no terminal or an answer of no keeps it.
func confirm(cmd *cobra.Command, session *interact.Session, name string) (bool, error) {
	switch err := session.Apply("replace " + name + "?"); {
	case err == nil:
		return true, nil
	case errors.Is(err, interact.ErrNotApplied):
		if !session.Terminal() {
			fmt.Fprintf(cmd.ErrOrStderr(), "%s exists; pass --apply to replace it\n", name)
		}
		return false, nil
	default:
		return false, err
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
