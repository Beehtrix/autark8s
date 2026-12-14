// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package host

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/spf13/cobra"

	"github.com/a-h-i/autark8s/cli/autark8s/cmd/flags"
	"github.com/a-h-i/autark8s/cli/autark8s/cmd/interact"
	"github.com/a-h-i/autark8s/cli/autark8s/cmd/report"
	"github.com/a-h-i/autark8s/cli/internal/ansible"
	"github.com/a-h-i/autark8s/cli/internal/project"
	"github.com/a-h-i/autark8s/cli/internal/topology"
)

// playVerb is a host verb that runs a playbook of the host collection.
type playVerb struct {
	name, playbook, short, long, example string
	// install makes each host's missing passphrase before the real run, and answers the install's warnings with the yes.
	install bool
}

var hostNamePattern = regexp.MustCompile(`^[a-z0-9-]+$`)

var playVerbs = []playVerb{
	{
		name: "install", playbook: "install", install: true,
		short: "Install hosts from scratch, erasing every drive",
		long: "Installs AlmaLinux on each host from whatever Linux it runs, its installed system or a provider's rescue system, as its host file describes it. **It erases every drive of the server.**\n\n" +
			"The dry run prints, per host, the kickstart, the drives it would erase and what they hold, the VMs that run there, and what it found as refusals, warnings and information, and says which host gets its LUKS passphrase made, in `ansible/inventory/host_vars/<host>.sops.yaml`. " +
			"In a terminal it then asks; outside one it installs only with `--apply`, which makes the missing passphrases and installs over running VMs. A host that is refused, or fails, leaves the others to finish.",
		example: "  autark8s host install host-1\n  autark8s host install host-1 host-2 --apply",
	},
	{
		name: "configure", playbook: "host",
		short: "Set up hosts as their files describe them, their drives included",
		long: "Installs each host's packages, makes its drives match its `storage` block, and sets up SSH, libvirt, the bridges and VLANs of its clusters, the firewall, the API proxy and the exporters. " +
			"The dry run shows the storage plan first, what it would erase, resize and create, then what each role would change.\n\n" +
			"Read the storage plan before applying: making the drives match can erase them. In a terminal it then asks; outside one it changes the hosts only with `--apply`.",
		example: "  autark8s host configure host-1 host-2\n  autark8s host configure host-1 -- --diff\n  autark8s host configure host-1 --apply",
	},
	{
		name: "update", playbook: "update",
		short:   "Update every package of hosts",
		long:    "Updates every package on each host to the newest its repositories have. The dry run lists what would change; in a terminal it then asks, outside one it updates only with `--apply`.",
		example: "  autark8s host update host-1\n  autark8s host update host-1 host-2 --apply",
	},
	{
		name: "reboot", playbook: "reboot",
		short: "Reboot hosts one after another, unlocking each",
		long: "Reboots each host, unlocks it with `autark8s host unlock` when its system is encrypted, and waits until it answers, before the next goes down. Every VM on a host stops while it reboots.\n\n" +
			"The dry run lists, per host, the VMs that will stop. In a terminal it then asks; outside one it reboots only with `--apply`.",
		example: "  autark8s host reboot host-1\n  autark8s host reboot host-1 host-2 --apply",
	},
}

func playCommand(v playVerb) *cobra.Command {
	cmd := &cobra.Command{
		Use:     v.name + " <host>... [-- <ansible-playbook args>]",
		Short:   v.short,
		Long:    v.long + "\n\nEach host is named by its file in `topology/hosts/`. Arguments after `--` go to `ansible-playbook` as they are.",
		Example: v.example,
		RunE: func(cmd *cobra.Command, args []string) error {
			root, err := flags.ProjectRoot(cmd)
			if err != nil {
				return err
			}
			hosts, extra := args, []string(nil)
			if dash := cmd.ArgsLenAtDash(); dash >= 0 {
				hosts, extra = args[:dash], args[dash:]
			}
			session := interact.New(cmd)
			if len(hosts) == 0 {
				var answer string
				if err := session.Fill([]interact.Value{interact.Arg("host", "the hosts, separated by spaces", &answer)}, nil); err != nil {
					return err
				}
				hosts = strings.Fields(answer)
			}
			if err := checkHosts(root, hosts); err != nil {
				return err
			}
			return runPlay(cmd, session, v, root, hosts, extra)
		},
	}
	interact.AddApply(cmd)
	return cmd
}

func checkHosts(root string, hosts []string) error {
	for _, h := range hosts {
		if !hostNamePattern.MatchString(h) {
			return fmt.Errorf("no host %q: a host is named by its file in topology/hosts/", h)
		}
		if _, err := os.Stat(topology.HostFile(root, h)); err != nil {
			return fmt.Errorf("no host file for %s: topology/hosts/%s.yaml", h, h)
		}
	}
	return nil
}

// runPlay shows the dry run and makes the change on the person's yes, or on --apply.
func runPlay(cmd *cobra.Command, session *interact.Session, v playVerb, root string, hosts, extra []string) error {
	out := cmd.OutOrStdout()
	play := func(check bool, args []string) error {
		if v.install && !check {
			if err := makePassphrases(out, root, hosts); err != nil {
				return err
			}
		}
		p := ansible.Play{Root: root, Playbook: v.playbook, Hosts: hosts, Check: check, Yes: v.install && !check, Args: args}
		return ansible.Run(cmd.Context(), p, out, cmd.ErrOrStderr())
	}
	if apply, _ := cmd.Flags().GetBool("apply"); apply {
		return play(false, extra)
	}
	dryArgs := extra
	if v.install {
		planned, err := planPassphrases(out, root, hosts)
		if err != nil {
			return err
		}
		if len(planned) > 0 {
			vars, _ := json.Marshal(map[string][]string{"install_passphrase_planned": planned})
			dryArgs = append([]string{"-e", string(vars)}, extra...)
		}
	}
	if err := play(true, dryArgs); err != nil {
		return err
	}
	if !session.Terminal() {
		fmt.Fprintln(cmd.ErrOrStderr(), "dry run: nothing changed; pass --apply to make the change")
		return nil
	}
	err := session.Apply(v.name + " " + strings.Join(hosts, ", ") + "?")
	if errors.Is(err, interact.ErrNotApplied) {
		fmt.Fprintln(cmd.ErrOrStderr(), "nothing changed")
		return nil
	}
	if err != nil {
		return err
	}
	return play(false, extra)
}

// planPassphrases says which passphrases the install would make, and returns their hosts.
func planPassphrases(w io.Writer, root string, hosts []string) ([]string, error) {
	var made []string
	for _, h := range hosts {
		planned, err := project.PlanPassphrase(root, h)
		if err != nil {
			return nil, err
		}
		switch planned.Status {
		case project.PassphraseCreated:
			fmt.Fprintf(w, "would create %s: %s's LUKS passphrase\n", report.Path(root, planned.Path), h)
		case project.PassphraseAdded:
			fmt.Fprintf(w, "would change %s: %s's LUKS passphrase\n", report.Path(root, planned.Path), h)
		default:
			continue
		}
		made = append(made, h)
	}
	return made, nil
}

func makePassphrases(w io.Writer, root string, hosts []string) error {
	for _, h := range hosts {
		made, err := project.HostPassphrase(root, h)
		report.Passphrase(w, root, made)
		if err != nil {
			return err
		}
	}
	return nil
}
