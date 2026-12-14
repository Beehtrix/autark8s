// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package cmd

import (
	"fmt"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/a-h-i/autark8s/cli/autark8s/cmd/flags"
	"github.com/a-h-i/autark8s/cli/autark8s/cmd/report"
	"github.com/a-h-i/autark8s/cli/internal/buildinfo"
	"github.com/a-h-i/autark8s/cli/internal/homepath"
	"github.com/a-h-i/autark8s/cli/internal/project"
)

func initCommand(build buildinfo.Build) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "init [directory]",
		Short: "Make a folder an autark8s project",
		Long: "Makes the folder a git repository if it is not in one, and writes:\n\n" +
			"- `" + project.File + "`, which marks it as a project's root;\n" +
			"- `mise.toml`, with the autark8s tools;\n" +
			"- `AGENTS.md`, the rules for coding agents working in the project;\n" +
			"- `.gitignore`, `.editorconfig`, `.gitleaks.toml` and Prettier's two files;\n" +
			"- `talos/oidc.yaml`, `ansible/requirements.yml` and `kubernetes/settings/`, with placeholder values.\n\n" +
			"The folder is created if it does not exist. A file already there is kept; a project file already there stops it. `autark8s generate` writes a starter file again.",
		Example: "  autark8s init infra\n  autark8s init --tools " + build.String(),
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir := "."
			if len(args) == 1 {
				dir = homepath.Expand(args[0])
			}
			from, err := flags.Tools(cmd)
			if err != nil {
				return err
			}
			created, err := project.Init(dir, from)
			if len(created) > 0 {
				fmt.Fprintf(cmd.OutOrStdout(), "made %s an autark8s project\n", dir)
			}
			for _, name := range created {
				report.Created(cmd.OutOrStdout(), dir, filepath.Join(dir, name))
			}
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			fmt.Fprintln(out, "the settings are placeholders; before a cluster is made, change:")
			fmt.Fprintln(out, "  autark8s.yaml: the bucket that holds the OpenTofu state, with `autark8s state set`")
			fmt.Fprintln(out, "  kubernetes/settings/repo-vars.yaml: this repository's two URLs")
			fmt.Fprintln(out, "  kubernetes/settings/dns-vars.yaml: your domain and the certificates' contact address")
			fmt.Fprintln(out, "  kubernetes/settings/operator-oidc-vars.yaml and talos/oidc.yaml: your OpenID Connect provider")
			fmt.Fprintln(out, "  kubernetes/settings/azure-dns-vars.yaml: only when a cluster's DNS is at Azure")
			fmt.Fprintln(out, "next: run `mise trust && mise install && mise lock` in the project")
			return nil
		},
	}
	flags.AddTools(cmd, build)
	return cmd
}
