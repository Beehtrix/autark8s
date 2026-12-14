// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package host

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/a-h-i/autark8s/cli/autark8s/cmd/flags"
	"github.com/a-h-i/autark8s/cli/autark8s/cmd/interact"
	"github.com/a-h-i/autark8s/cli/internal/project"
	"github.com/a-h-i/autark8s/cli/internal/secrets"
	"github.com/a-h-i/autark8s/cli/internal/topology"
	"github.com/a-h-i/autark8s/cli/internal/unlock"
)

// unlockWaits are the waits of host unlock.
var unlockWaits = unlock.Defaults

func unlockCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "unlock <host>... [-- <ssh options>]",
		Short: "Unlock the encrypted root of rebooted hosts",
		Long: "Answers the passphrase prompt of each host's initramfs over SSH with `luks_passphrase` from `ansible/inventory/host_vars/<host>.sops.yaml`, one host after another. " +
			"The passphrase is held in memory only, and is typed after the prompt appears: an initramfs that answers before it asks is waited for, up to a minute. " +
			"It fails when the initramfs still asks for a passphrase afterwards.\n\n" +
			"The host must answer with a key in `known_hosts`: a host with an unknown key gets no passphrase. Options after `--` go to `ssh` as they are.",
		Example: "  autark8s host unlock host-1\n  autark8s host unlock host-1 host-2",
		RunE: func(cmd *cobra.Command, args []string) error {
			root, err := flags.ProjectRoot(cmd)
			if err != nil {
				return err
			}
			hosts, options := args, []string(nil)
			if dash := cmd.ArgsLenAtDash(); dash >= 0 {
				hosts, options = args[:dash], args[dash:]
			}
			if len(hosts) == 0 {
				var answer string
				if err := interact.New(cmd).Fill([]interact.Value{interact.Arg("host", "the hosts, separated by spaces", &answer)}, nil); err != nil {
					return err
				}
				hosts = strings.Fields(answer)
			}
			if err := checkHosts(root, hosts); err != nil {
				return err
			}
			addresses := map[string]string{}
			for _, h := range hosts {
				if addresses[h], err = hostAddress(root, h); err != nil {
					return err
				}
				vars := project.HostVarsSecrets(h)
				if _, err := os.Stat(filepath.Join(root, vars)); err != nil {
					return fmt.Errorf("no passphrase for %s: %s", h, vars)
				}
			}
			u := unlockWaits
			u.Env, u.SSHOptions, u.Err = secrets.ToolEnv(root), options, cmd.ErrOrStderr()
			for _, h := range hosts {
				if err := u.Host(cmd.Context(), addresses[h], filepath.Join(root, project.HostVarsSecrets(h))); err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s: passphrase accepted\n", addresses[h])
			}
			return nil
		},
	}
}

// hostAddress is the address in the host's file.
func hostAddress(root, host string) (string, error) {
	raw, err := os.ReadFile(topology.HostFile(root, host))
	if err != nil {
		return "", err
	}
	var file struct{ Address string }
	if err := yaml.Unmarshal(raw, &file); err != nil {
		return "", fmt.Errorf("topology/hosts/%s.yaml: %w", host, err)
	}
	if file.Address == "" {
		return "", fmt.Errorf("topology/hosts/%s.yaml has no address", host)
	}
	return file.Address, nil
}
