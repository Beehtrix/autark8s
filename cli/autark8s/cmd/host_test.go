// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package cmd

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/a-h-i/autark8s/cli/autark8s/cmd/interact"
	"github.com/a-h-i/autark8s/cli/internal/update"
)

// hostProject is a project with the hosts' files, and on PATH an autark8s-tools tree whose ansible-playbook
// records each run's arguments, one run per line; it returns the root and the record.
func hostProject(t *testing.T, hosts ...string) (root, runs string) {
	t.Helper()
	root = t.TempDir()
	if _, err := run(t, "init", root); err != nil {
		t.Fatal(err)
	}
	for _, h := range hosts {
		writeFile(t, filepath.Join(root, "topology", "hosts", h+".yaml"), "name: "+h+"\naddress: 192.0.2.1\n")
	}
	tools := t.TempDir()
	runs = filepath.Join(t.TempDir(), "runs")
	writeFile(t, filepath.Join(tools, "lib", "inventory"), "#!/bin/sh\necho '{}'\n")
	writeFile(t, filepath.Join(tools, "bin", "ansible-playbook"), "#!/bin/sh\necho \"$*\" >>"+runs+"\necho ran\n")
	for _, f := range []string{"lib/inventory", "bin/ansible-playbook"} {
		if err := os.Chmod(filepath.Join(tools, f), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", filepath.Join(tools, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	stubTool(t, "sops", sopsStub)
	return root, runs
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// runIn executes the autark8s command with args on input, and returns what it printed.
func runIn(t *testing.T, in io.Reader, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd := NewWith("test", func(string) update.Verifier { return fakeVerifier{} })
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetIn(in)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

// playbookRuns are the runs of ansible-playbook recorded, each its arguments.
func playbookRuns(t *testing.T, runs string) []string {
	t.Helper()
	raw, err := os.ReadFile(runs)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
}

func noTerminal() io.Reader { return strings.NewReader("") }

func TestHostConfigureIsADryRunOfEveryHostWithoutApply(t *testing.T) {
	root, runs := hostProject(t, "a", "b")
	out, err := runIn(t, noTerminal(), "--project", root, "host", "configure", "a", "b")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"autark8s.host.host --limit a,b --check"}
	if got := playbookRuns(t, runs); !slices.Equal(got, want) {
		t.Errorf("runs %q, want %q", got, want)
	}
	if !strings.Contains(out, "dry run: nothing changed; pass --apply to make the change") {
		t.Errorf("output %q", out)
	}
}

func TestHostUpdateAppliesOnAYesInATerminalAndOnApplyOutsideOne(t *testing.T) {
	for _, c := range []struct {
		name string
		in   io.Reader
		args []string
		want []string
	}{
		{"yes", interact.AsTerminal(strings.NewReader("y\n")), nil, []string{"autark8s.host.update --limit a --check", "autark8s.host.update --limit a"}},
		{"no", interact.AsTerminal(strings.NewReader("n\n")), nil, []string{"autark8s.host.update --limit a --check"}},
		{"apply in a terminal", interact.AsTerminal(strings.NewReader("")), []string{"--apply"}, []string{"autark8s.host.update --limit a"}},
		{"apply outside one", noTerminal(), []string{"--apply"}, []string{"autark8s.host.update --limit a"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, runs := hostProject(t, "a")
			if _, err := runIn(t, c.in, append([]string{"--project", root, "host", "update", "a"}, c.args...)...); err != nil {
				t.Fatal(err)
			}
			if got := playbookRuns(t, runs); !slices.Equal(got, c.want) {
				t.Errorf("runs %q, want %q", got, c.want)
			}
		})
	}
}

func TestHostInstallMakesThePassphrasesOnlyWhenApplied(t *testing.T) {
	root, runs := hostProject(t, "a", "b")
	out, err := runIn(t, noTerminal(), "--project", root, "host", "install", "a", "b")
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{"a", "b"} {
		if !strings.Contains(out, "would create ansible/inventory/host_vars/"+h+".sops.yaml") {
			t.Errorf("the dry run does not name %s's passphrase: %q", h, out)
		}
		if _, err := os.Stat(filepath.Join(root, "ansible", "inventory", "host_vars", h+".sops.yaml")); err == nil {
			t.Errorf("the dry run wrote %s's passphrase", h)
		}
	}
	out, err = runIn(t, noTerminal(), "--project", root, "host", "install", "a", "b", "--apply", "--", "-e", "x=1")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{`autark8s.host.install --limit a,b --check -e {"install_passphrase_planned":["a","b"]}`, `autark8s.host.install --limit a,b -e {"autark8s_yes": true} -e x=1`}
	if got := playbookRuns(t, runs); !slices.Equal(got, want) {
		t.Errorf("runs %q, want %q", got, want)
	}
	for _, h := range []string{"a", "b"} {
		if !strings.Contains(out, "created ansible/inventory/host_vars/"+h+".sops.yaml\n") {
			t.Errorf("no passphrase made for %s: %q", h, out)
		}
	}
}

func TestHostInstallInATerminalAsksForAHostWhosePassphraseItWouldMake(t *testing.T) {
	root, runs := hostProject(t, "a")
	tools := t.TempDir()
	// The guard of an encrypted root: a dry run refuses a host with no passphrase unless one is planned for it.
	writeFile(t, filepath.Join(tools, "ansible-playbook"), "#!/bin/sh\necho \"$*\" >>"+runs+"\n"+
		`case "$*" in *--check*) case "$*" in *'"install_passphrase_planned":["a"]'*) ;; *) exit 2 ;; esac ;; esac`+"\n")
	if err := os.Chmod(filepath.Join(tools, "ansible-playbook"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", tools+string(os.PathListSeparator)+os.Getenv("PATH"))
	secret := filepath.Join(root, "ansible", "inventory", "host_vars", "a.sops.yaml")

	out, err := runIn(t, interact.AsTerminal(strings.NewReader("n\n")), "--project", root, "host", "install", "a")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "would create ansible/inventory/host_vars/a.sops.yaml") || !strings.Contains(out, "[y/N]") {
		t.Errorf("no dry run and question: %q", out)
	}
	if _, err := os.Stat(secret); err == nil {
		t.Error("the passphrase was written before the yes")
	}

	if _, err := runIn(t, interact.AsTerminal(strings.NewReader("y\n")), "--project", root, "host", "install", "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(secret); err != nil {
		t.Errorf("no passphrase after the yes: %v", err)
	}
	dry := `autark8s.host.install --limit a --check -e {"install_passphrase_planned":["a"]}`
	want := []string{dry, dry, `autark8s.host.install --limit a -e {"autark8s_yes": true}`}
	if got := playbookRuns(t, runs); !slices.Equal(got, want) {
		t.Errorf("runs %q, want %q", got, want)
	}
}

func TestAHostVerbRefusesAHostWithoutAFile(t *testing.T) {
	root, runs := hostProject(t, "a")
	_, err := runIn(t, noTerminal(), "--project", root, "host", "update", "a", "c")
	if err == nil || !strings.Contains(err.Error(), "topology/hosts/c.yaml") {
		t.Errorf("got %v", err)
	}
	if _, err := runIn(t, noTerminal(), "--project", root, "host", "update"); err == nil || !strings.Contains(err.Error(), "<host>") {
		t.Errorf("no host given: %v", err)
	}
	if got := playbookRuns(t, runs); got != nil {
		t.Errorf("ran %q", got)
	}
}

func TestAFailedDryRunStopsBeforeAsking(t *testing.T) {
	root, runs := hostProject(t, "a")
	tools := t.TempDir()
	writeFile(t, filepath.Join(tools, "ansible-playbook"), "#!/bin/sh\necho \"$*\" >>"+runs+"\nexit 2\n")
	if err := os.Chmod(filepath.Join(tools, "ansible-playbook"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", tools+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, err := runIn(t, interact.AsTerminal(strings.NewReader("y\n")), "--project", root, "host", "install", "a")
	if err == nil {
		t.Fatal("a failed dry run succeeded")
	}
	if got := playbookRuns(t, runs); len(got) != 1 {
		t.Errorf("runs %q", got)
	}
	if strings.Contains(out, "[y/N]") {
		t.Errorf("asked after a failed dry run: %q", out)
	}
}

// The real ansible-playbook, with the repository's inventory and host collection, against a project whose host file
// the inventory can't read.
func TestABrokenInventoryFailsTheCommand(t *testing.T) {
	for _, tool := range []string{"ansible-playbook", "yq"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " is not installed")
		}
	}
	repo, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if _, err := run(t, "init", root); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(root, "topology", "hosts", "a.yaml"), "name: a\naddress: [192.0.2.1\n")
	t.Setenv("PATH", filepath.Join(repo, "autark8s-tools", "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("ANSIBLE_COLLECTIONS_PATH", filepath.Join(repo, "ansible")+":"+filepath.Join(repo, "ansible", "collections"))
	t.Setenv("ANSIBLE_NOCOLOR", "1")
	out, err := runIn(t, noTerminal(), "--project", root, "host", "update", "a")
	if err == nil {
		t.Fatalf("the command succeeded:\n%s", out)
	}
	if !strings.Contains(out, "inventory") {
		t.Errorf("output does not name the inventory:\n%s", out)
	}
}
