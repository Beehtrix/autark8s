// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package cmd

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/a-h-i/autark8s/cli/autark8s/cmd/flags"
	"github.com/a-h-i/autark8s/cli/autark8s/cmd/report"
	"github.com/a-h-i/autark8s/cli/internal/buildinfo"
	"github.com/a-h-i/autark8s/cli/internal/project"
)

func generateCommand(version string) *cobra.Command {
	build := buildinfo.Parse(version)
	var yes bool
	cmd := &cobra.Command{
		Use:   "generate <file>...",
		Short: "Write one of init's starter files again",
		Long: "Writes each named starter file, by its path in the project, as `autark8s init` does: " +
			"`" + strings.Join(project.StarterFiles(), "`, `") + "`.\n\n" +
			"A file already there is replaced only once you answer yes, or with `--yes`; what it held is lost, so commit it first. " +
			"Without a terminal to ask on and without `--yes`, it is kept.",
		Example:   "  autark8s generate AGENTS.md .gitleaks.toml\n  autark8s generate mise.toml --yes",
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
			in := bufio.NewReader(cmd.InOrStdin())
			for _, name := range args {
				ask := func() (bool, error) {
					if yes {
						return true, nil
					}
					return confirm(cmd, in, name)
				}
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
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "replace a file already there without asking")
	flags.AddTools(cmd, build)
	return cmd
}

// confirm asks on the command's input whether to replace name; no terminal or no answer is a no.
func confirm(cmd *cobra.Command, in *bufio.Reader, name string) (bool, error) {
	if f, ok := cmd.InOrStdin().(*os.File); ok {
		if info, err := f.Stat(); err != nil || info.Mode()&os.ModeCharDevice == 0 {
			fmt.Fprintf(cmd.ErrOrStderr(), "%s exists; pass --yes to replace it\n", name)
			return false, nil
		}
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "replace %s? [y/N] ", name)
	answer, err := in.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	answer = strings.ToLower(strings.TrimSpace(answer))
	return answer == "y" || answer == "yes", nil
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
