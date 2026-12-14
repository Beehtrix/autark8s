// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package host

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/a-h-i/autark8s/cli/autark8s/cmd/flags"
)

// unlockProject is a project with host-a, which has a passphrase file, and host-b, which has none, and on PATH an
// ssh whose prompt takes any passphrase and a sops that prints one.
func unlockProject(t *testing.T) (root, sshLog string) {
	t.Helper()
	root = t.TempDir()
	for path, text := range map[string]string{
		"autark8s.yaml":                                "{}\n",
		"topology/hosts/host-a.yaml":                   "name: host-a\naddress: 192.0.2.7\n",
		"topology/hosts/host-b.yaml":                   "name: host-b\naddress: 192.0.2.8\n",
		"ansible/inventory/host_vars/host-a.sops.yaml": "luks_passphrase: ENC[stub]\n",
	} {
		write(t, filepath.Join(root, path), text, 0o644)
	}
	bin := t.TempDir()
	write(t, filepath.Join(bin, "ssh"), "#!/usr/bin/env bash\necho \"$*\" >>"+filepath.Join(bin, "ssh.log")+"\n[[ \"$*\" == *ask-password-agent* ]] || exit 255\nprintf 'Please enter passphrase: '; read -rs line; echo\n", 0o755)
	write(t, filepath.Join(bin, "sops"), "#!/bin/sh\necho 'fake pass phrase-123'\n", 0o755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	waits := unlockWaits
	t.Cleanup(func() { unlockWaits = waits })
	unlockWaits.Settle, unlockWaits.Quiet, unlockWaits.AskWait = 0, 10*time.Millisecond, 0
	return root, filepath.Join(bin, "ssh.log")
}

func write(t *testing.T, path, text string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
}

func runHost(t *testing.T, args ...string) (string, error) {
	t.Helper()
	root := &cobra.Command{Use: "autark8s", SilenceUsage: true, SilenceErrors: true}
	flags.AddProject(root)
	root.AddCommand(Command())
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetIn(strings.NewReader(""))
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), err
}

func TestUnlockUnlocksEachHostAtItsAddress(t *testing.T) {
	root, _ := unlockProject(t)
	write(t, filepath.Join(root, "topology/hosts/host-c.yaml"), "name: host-c\naddress: 192.0.2.9\n", 0o644)
	write(t, filepath.Join(root, "ansible/inventory/host_vars/host-c.sops.yaml"), "luks_passphrase: ENC[stub]\n", 0o644)
	out, err := runHost(t, "--project", root, "host", "unlock", "host-a", "host-c")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"192.0.2.7: passphrase accepted\n", "192.0.2.9: passphrase accepted\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in %q", want, out)
		}
	}
	if strings.Contains(out, "phrase-123") {
		t.Error("the passphrase is in the output")
	}
}

func TestUnlockRefusesAHostWithoutAFileOrAPassphraseBeforeConnecting(t *testing.T) {
	root, sshLog := unlockProject(t)
	for host, want := range map[string]string{"host-z": "no host file for host-z", "host-b": "no passphrase for host-b"} {
		if _, err := runHost(t, "--project", root, "host", "unlock", "host-a", host); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v", host, err)
		}
	}
	if _, err := os.Stat(sshLog); err == nil {
		t.Error("ssh ran")
	}
}
