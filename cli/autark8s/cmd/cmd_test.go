// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package cmd

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"filippo.io/age"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/a-h-i/autark8s/cli/autark8s/cmd/interact"
	"github.com/a-h-i/autark8s/cli/internal/buildinfo"
	"github.com/a-h-i/autark8s/cli/internal/secrets"
	"github.com/a-h-i/autark8s/cli/internal/update"
)

// fakeVerifier verifies every artifact as sha256:<version as hex>, but the versions in refuse.
type fakeVerifier struct{ refuse map[string]string }

func (f fakeVerifier) Artifact(_, version string) (string, error) {
	if said, ok := f.refuse[version]; ok {
		return "", errors.New(said)
	}
	return fmt.Sprintf("sha256:%x", version), nil
}

func (fakeVerifier) CLI(string, func(string) error) error { return errors.New("no CLI in tests") }

func (fakeVerifier) Tools(string) error { return nil }

// run executes the autark8s command with args, with fakeVerifier, and returns what it printed.
func run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	return runVerified(t, fakeVerifier{}, args...)
}

// runVerified executes the autark8s command with args and verify, and returns what it printed.
func runVerified(t *testing.T, verify update.Verifier, args ...string) (string, error) {
	t.Helper()
	return runBuild(t, "test", verify, args...)
}

// runBuild executes the autark8s command stamped as version, with verify, and returns what it printed.
func runBuild(t *testing.T, version string, verify update.Verifier, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd := NewWith(version, func(string) update.Verifier { return verify })
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

// sopsStub stands in for sops where a test's subject is not encryption: it writes a stand-in for an encrypted file.
const sopsStub = "#!/bin/sh\ncat >/dev/null\n[ \"$3\" = encrypt ] && printf 'luks_passphrase: ENC[stub]\\n'\nexit 0\n"

// stubTool puts first on PATH a tool name that runs script.
func stubTool(t *testing.T, name, script string) {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestACommandFindsTheProjectFromAFolderInsideIt(t *testing.T) {
	stubTool(t, "sops", sopsStub)
	root := t.TempDir()
	if _, err := run(t, "init", root); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(root, "topology")
	if err := os.MkdirAll(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := run(t, "--project", inside, "host", "add", "host-1",
		"--address", "198.51.100.10", "--region", "fsn1.hetzner", "--cpus", "4", "--memory-mib", "65536")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "created topology/hosts/host-1.yaml\n") {
		t.Errorf("output %q does not name topology/hosts/host-1.yaml", out)
	}
	if _, err := os.Stat(filepath.Join(root, "topology", "hosts", "host-1.yaml")); err != nil {
		t.Error(err)
	}
}

// pathsUnderRoot fails for each path after "created " or "changed " that is not relative to root or not there.
func pathsUnderRoot(t *testing.T, root, out string) {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		var path string
		switch {
		case strings.HasPrefix(line, "created "), strings.HasPrefix(line, "changed "):
			path = strings.TrimSuffix(strings.Fields(line)[1], ":")
		default:
			continue
		}
		path = strings.TrimSuffix(path, "/")
		if filepath.IsAbs(path) {
			t.Errorf("%q names an absolute path", line)
			continue
		}
		if _, err := os.Stat(filepath.Join(root, path)); err != nil {
			t.Errorf("%q names a path that is not under the project's root: %v", line, err)
		}
	}
}

func TestEveryCommandNamesFilesRelativeToTheProjectRoot(t *testing.T) {
	needTools(t)
	root := t.TempDir()
	out, err := run(t, "init", root)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "created autark8s.yaml\n") {
		t.Errorf("init's output %q does not name autark8s.yaml", out)
	}
	pathsUnderRoot(t, root, out)
	if err := os.Remove(filepath.Join(root, "mise.toml")); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, "--project", root, "admin", "add", "ada", "--age", testAgeRecipient(t)); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(root, "kubernetes")
	if _, err := run(t, "--project", inside, "host", "add", "host-1",
		"--address", "198.51.100.10", "--region", "fsn1.hetzner", "--cpus", "4", "--memory-mib", "65536"); err != nil {
		t.Fatal(err)
	}
	host := filepath.Join(root, "topology", "hosts", "host-1.yaml")
	if err := os.WriteFile(host, []byte("name: host-1\nstorage:\n  volume_groups:\n    vms: { on: a }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"host", "add", "host-2", "--address", "198.51.100.11", "--region", "fsn1.hetzner", "--cpus", "4", "--memory-mib", "65536"},
		clusterArgs("ci", "--modules", "oci://ghcr.io/a-h-i/autark8s/tofu?tag=v0.0.1", "--tag", "v0.0.1"),
		{"vswitch", "add", "ingress", "--cluster", "ci"},
		{"add", "component", "ci", "app:zot"},
	} {
		out, err := run(t, append([]string{"--project", inside}, args...)...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if !strings.Contains(out, "created ") && !strings.Contains(out, "changed ") {
			t.Errorf("%v: output %q names no file", args, out)
		}
		pathsUnderRoot(t, root, out)
		if args[0] == "cluster" && !strings.Contains(out, "\n    sops edit tofu/clusters/ci/backend.sops.yaml\n") {
			t.Errorf("%v: output %q does not name the skeleton from the project's root", args, out)
		}
		if args[1] == "component" && !strings.Contains(out, "\n  add     kubernetes/ci/apps/zot/zot-sync-credentials.sops.yaml: the Secret ") {
			t.Errorf("%v: output %q does not name the secret's file once, from the project's root", args, out)
		}
	}
}

// needTools skips a test that makes a cluster's secrets when sops or talosctl is missing.
func needTools(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"sops", "talosctl"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " is not installed")
		}
	}
}

// testAgeRecipient is the recipient of a throwaway age key.
func testAgeRecipient(t *testing.T) string {
	t.Helper()
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	return id.Recipient().String()
}

// clusterArgs are cluster add's arguments for the cluster name on host-1 with a state bucket, then extra.
func clusterArgs(name string, extra ...string) []string {
	return append([]string{"cluster", "add", name, "--host", "host-1", "--api-hostname", "k8s." + name + ".example.com",
		"--state-s3-bucket", "state", "--state-s3-endpoint", "https://s3.example.com", "--state-s3-region", "region-1"}, extra...)
}

// clusterProject makes a project with host-1 and an admin's throwaway age key, ready for a cluster.
func clusterProject(t *testing.T) string {
	t.Helper()
	needTools(t)
	root := t.TempDir()
	if _, err := run(t, "init", root); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "mise.toml")); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, "--project", root, "admin", "add", "ada", "--age", testAgeRecipient(t)); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, "--project", root, "host", "add", "host-1", "--address", "198.51.100.10", "--region", "fsn1.hetzner", "--cpus", "4", "--memory-mib", "65536"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "topology", "hosts", "host-1.yaml"), []byte("name: host-1\nstorage:\n  volume_groups:\n    vms: { on: a }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestClusterAddWarnsOnlyWhenItCannotVerifyTheArtifact(t *testing.T) {
	root := clusterProject(t)
	for cluster, c := range map[string]struct {
		artifact string
		warns    bool
	}{
		"ci":   {"oci://ghcr.io/a-h-i/autark8s/kubernetes", false},
		"prod": {"oci://registry.example.com/autark8s/kubernetes", true},
	} {
		out, err := run(t, append([]string{"--project", root}, clusterArgs(cluster, "--modules", "../m", "--artifact", c.artifact, "--tag", "v0.0.1")...)...)
		if err != nil {
			t.Fatal(err)
		}
		if warns := strings.Contains(out, "warning:"); warns != c.warns {
			t.Errorf("%s: warns %v, want %v:\n%s", c.artifact, warns, c.warns, out)
		}
	}
}

func TestClusterAddPinsTheModulesOnGhcrByTheirVerifiedDigest(t *testing.T) {
	root := clusterProject(t)
	for cluster, c := range map[string]struct{ modules, at, pin string }{
		"ghcr":   {"oci://ghcr.io/a-h-i/autark8s/tofu?tag=v0.1.0", "oci://ghcr.io/a-h-i/autark8s/tofu//", fmt.Sprintf("?digest=sha256:%x", "v0.1.0")},
		"digest": {"oci://ghcr.io/a-h-i/autark8s/tofu?digest=sha256:abc", "oci://ghcr.io/a-h-i/autark8s/tofu//", "?digest=sha256:abc"},
		"mirror": {"oci://registry.example.com/autark8s/tofu?tag=v0.1.0", "oci://registry.example.com/autark8s/tofu//", "?tag=v0.1.0"},
		"folder": {"../../../platform/tofu/modules", "../../../platform/tofu/modules/", ""},
	} {
		if _, err := run(t, append([]string{"--project", root}, clusterArgs(cluster, "--modules", c.modules, "--tag", "v0.0.1")...)...); err != nil {
			t.Fatalf("%s: %v", cluster, err)
		}
		main, err := os.ReadFile(filepath.Join(root, "tofu", "clusters", cluster, "main.tf"))
		if err != nil {
			t.Fatal(err)
		}
		for _, module := range []string{"cluster", "cluster-host"} {
			if want := `"` + c.at + module + c.pin + `"`; !strings.Contains(string(main), want) {
				t.Errorf("%s: main.tf has no source %s:\n%s", cluster, want, main)
			}
		}
	}
}

func TestClusterAddWritesNothingWhenTheModulesAreNotVerified(t *testing.T) {
	root := clusterProject(t)
	_, err := runVerified(t, fakeVerifier{refuse: map[string]string{"v0.1.0": "no matching signatures"}},
		append([]string{"--project", root}, clusterArgs("ci", "--modules", "oci://ghcr.io/a-h-i/autark8s/tofu?tag=v0.1.0", "--tag", "v0.0.1")...)...)
	if err == nil || !strings.Contains(err.Error(), "no matching signatures") {
		t.Errorf("error %v, want what cosign said", err)
	}
	if _, err := os.Stat(filepath.Join(root, "topology", "clusters", "ci.yaml")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("wrote the cluster: %v", err)
	}
}

func TestClusterAddPrintsTheDeployKeysPublicHalfAndNoPrivateKey(t *testing.T) {
	root := clusterProject(t)
	out, err := runVerified(t, fakeVerifier{}, append([]string{"--project", root}, clusterArgs("ci", "--modules", "../modules", "--tag", "v0.0.1")...)...)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "\n    ssh-ed25519 ") {
		t.Errorf("no deploy key's public half:\n%s", out)
	}
	for _, private := range []string{"PRIVATE KEY", "AGE-SECRET-KEY"} {
		if strings.Contains(out, private) {
			t.Errorf("the output holds a %s", private)
		}
	}
}

func TestClusterAddRefusesAClusterThatExistsBeforeItVerifiesTheModules(t *testing.T) {
	root := clusterProject(t)
	if _, err := runVerified(t, fakeVerifier{}, append([]string{"--project", root}, clusterArgs("ci", "--modules", "../modules", "--tag", "v0.0.1")...)...); err != nil {
		t.Fatal(err)
	}
	_, err := runVerified(t, fakeVerifier{refuse: map[string]string{"v0.1.0": "no matching signatures"}},
		append([]string{"--project", root}, clusterArgs("ci", "--modules", "oci://ghcr.io/a-h-i/autark8s/tofu?tag=v0.1.0", "--tag", "v0.0.1")...)...)
	if err == nil || !strings.Contains(err.Error(), "clusters.ci is in autark8s.yaml already") {
		t.Errorf("error %v, want the refusal of a cluster that exists", err)
	}
}

func TestClusterAddTakesTheCLIsReleaseUnlessTheModulesAreGiven(t *testing.T) {
	root := clusterProject(t)
	for cluster, c := range map[string]struct{ version, modules, want string }{
		"own":   {"0.2.0", "", fmt.Sprintf("oci://ghcr.io/a-h-i/autark8s/tofu//cluster?digest=sha256:%x", "v0.2.0")},
		"given": {"0.2.0", "oci://ghcr.io/a-h-i/autark8s/tofu?tag=v0.1.0", fmt.Sprintf("oci://ghcr.io/a-h-i/autark8s/tofu//cluster?digest=sha256:%x", "v0.1.0")},
		"dev":   {"dev", "../modules", "../modules/cluster"},
	} {
		args := append([]string{"--project", root}, clusterArgs(cluster, "--tag", "v0.0.1")...)
		if c.modules != "" {
			args = append(args, "--modules", c.modules)
		}
		if _, err := runBuild(t, c.version, fakeVerifier{}, args...); err != nil {
			t.Fatalf("%s: %v", cluster, err)
		}
		main, err := os.ReadFile(filepath.Join(root, "tofu", "clusters", cluster, "main.tf"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(main), `"`+c.want+`"`) {
			t.Errorf("%s: main.tf has no source %s:\n%s", cluster, c.want, main)
		}
	}
}

func TestClusterAddWithoutModulesFailsOnABuildThatIsNotARelease(t *testing.T) {
	root := clusterProject(t)
	_, err := runBuild(t, "dev", fakeVerifier{}, append([]string{"--project", root}, clusterArgs("ci", "--tag", "v0.0.1")...)...)
	if err == nil || !strings.Contains(err.Error(), "not a release: pass --modules") {
		t.Errorf("error %v, want the build is not a release", err)
	}
	if _, err := os.Stat(filepath.Join(root, "topology", "clusters", "ci.yaml")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("wrote the cluster: %v", err)
	}
}

func TestClusterAddTakesTheCLIsReleaseOfThePlatformUnlessTheFlagsGiveAnother(t *testing.T) {
	root := clusterProject(t)
	for name, c := range map[string]struct {
		version string
		flags   []string
		want    string
		fails   string
	}{
		"own":        {"0.2.0", nil, "oci://ghcr.io/a-h-i/autark8s/kubernetes\n  ref:\n    tag: v0.2.0", ""},
		"other-tag":  {"0.2.0", []string{"--tag", "v0.1.0"}, "oci://ghcr.io/a-h-i/autark8s/kubernetes\n  ref:\n    tag: v0.1.0", ""},
		"mirror":     {"0.2.0", []string{"--artifact", "oci://registry.example.com/k", "--tag", "v0.1.0"}, "oci://registry.example.com/k\n  ref:\n    tag: v0.1.0", ""},
		"mirror-own": {"0.2.0", []string{"--artifact", "oci://registry.example.com/k"}, "oci://registry.example.com/k\n  ref:\n    tag: v0.2.0", ""},
		"dev":        {"dev", nil, "", "not a release: pass --tag"},
		"dev-tag":    {"dev", []string{"--tag", "v0.1.0"}, "oci://ghcr.io/a-h-i/autark8s/kubernetes\n  ref:\n    tag: v0.1.0", ""},
	} {
		_, err := runBuild(t, c.version, fakeVerifier{}, append(append([]string{"--project", root}, clusterArgs(name, "--modules", "../m")...), c.flags...)...)
		if c.fails != "" {
			if err == nil || !strings.Contains(err.Error(), c.fails) {
				t.Errorf("%s: error %v, want %q", name, err, c.fails)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		sync, err := os.ReadFile(filepath.Join(root, "kubernetes", name, name+".autark8s.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(sync), c.want) {
			t.Errorf("%s: %s.autark8s.yaml lacks %q:\n%s", name, name, c.want, sync)
		}
	}
}

func TestClusterAddOutsideATerminalNamesEveryMissingValueAndTheStateOnlyWithoutADefault(t *testing.T) {
	root := clusterProject(t)
	_, err := run(t, "--project", root, "cluster", "add", "--tag", "v0.0.1", "--modules", "../m")
	if err == nil || err.Error() != "missing <name>, --host, --api-hostname, --state-s3-bucket, --state-s3-endpoint, --state-s3-region" {
		t.Fatalf("got %v", err)
	}
	if _, err := run(t, append([]string{"--project", root}, clusterArgs("ci", "--tag", "v0.0.1", "--modules", "../m")...)...); err != nil {
		t.Fatal(err)
	}
	_, err = run(t, "--project", root, "cluster", "add", "second", "--tag", "v0.0.1", "--modules", "../m")
	if err == nil || err.Error() != "missing --host, --api-hostname" {
		t.Errorf("with a default: got %v", err)
	}
	_, err = run(t, "--project", root, "cluster", "add", "second", "--host", "host-1", "--api-hostname", "k8s.second.example.com", "--state-s3-bucket", "other", "--tag", "v0.0.1", "--modules", "../m")
	if err == nil || err.Error() != "missing --state-s3-endpoint, --state-s3-region" {
		t.Errorf("one state flag: got %v", err)
	}
}

func TestClusterAddAsksForTheSameValuesInATerminal(t *testing.T) {
	root := clusterProject(t)
	cmd := NewWith("test", func(string) update.Verifier { return fakeVerifier{} })
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetIn(interact.AsTerminal(strings.NewReader("ci\nhost-1\nk8s.ci.example.com\nstate\nhttps://s3.example.com\nregion-1\n")))
	cmd.SetArgs([]string{"--project", root, "cluster", "add", "--tag", "v0.0.1", "--modules", "../m"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	raw, err := os.ReadFile(filepath.Join(root, "tofu", "clusters", "ci", "versions.tf"))
	if err != nil || !strings.Contains(string(raw), `"state"`) || !strings.Contains(out.String(), "set state.default in autark8s.yaml") {
		t.Errorf("versions.tf %s, %v; output:\n%s", raw, err, out.String())
	}
}

func TestAddHostNeedsItsFourFacts(t *testing.T) {
	root := t.TempDir()
	if _, err := run(t, "init", root); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, "--project", root, "host", "add", "host-1", "--address", "198.51.100.10"); err == nil {
		t.Error("accepted a host with no region, CPUs or memory")
	}
}

func TestAddHostRefusesFlagsThatDoNotFitTogether(t *testing.T) {
	root := t.TempDir()
	if _, err := run(t, "init", root); err != nil {
		t.Fatal(err)
	}
	const address, region = "198.51.100.10", "fsn1.hetzner"
	for name, args := range map[string][]string{
		"no address":                     {"--region", region, "--cpus", "4", "--memory-mib", "65536"},
		"no region":                      {"--address", address, "--cpus", "4", "--memory-mib", "65536"},
		"no CPUs and no memory":          {"--address", address, "--region", region},
		"CPUs without memory":            {"--address", address, "--region", region, "--cpus", "4"},
		"memory without CPUs":            {"--address", address, "--region", region, "--memory-mib", "65536"},
		"--read-hardware with --cpus":    {"--address", address, "--region", region, "--read-hardware", "--cpus", "4"},
		"--read-hardware with memory":    {"--address", address, "--region", region, "--read-hardware", "--memory-mib", "65536"},
		"--read-hardware with no addr":   {"--region", region, "--read-hardware"},
		"--read-hardware with a name":    {"--address", "host.example.com", "--region", region, "--read-hardware"},
		"--from, which no longer exists": {"--from", address, "--region", region},
	} {
		if _, err := run(t, append([]string{"--project", root, "host", "add", "host-1"}, args...)...); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if entries, _ := os.ReadDir(filepath.Join(root, "topology", "hosts")); len(entries) != 0 {
		t.Errorf("wrote %d host files", len(entries))
	}
}

func TestAddHostReadsTheHardwareOverSSHOnlyWithReadHardware(t *testing.T) {
	stubTool(t, "sops", sopsStub)
	server, err := os.ReadFile(filepath.Join("..", "..", "internal", "project", "testdata", "hardware-dedicated.txt"))
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "server.txt"), server, 0o644); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\ntouch " + filepath.Join(bin, "called") + "\ncat >/dev/null\ncat " + filepath.Join(bin, "server.txt") + "\n"
	if err := os.WriteFile(filepath.Join(bin, "ssh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	root := t.TempDir()
	if _, err := run(t, "init", root); err != nil {
		t.Fatal(err)
	}

	if _, err := run(t, "--project", root, "host", "add", "host-1", "--address", "198.51.100.10", "--region", "fsn1.hetzner", "--cpus", "4", "--memory-mib", "65536"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(bin, "called")); err == nil {
		t.Error("ran ssh without --read-hardware")
	}
	given, err := os.ReadFile(filepath.Join(root, "topology", "hosts", "host-1.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(given), "address: 198.51.100.10") || !strings.Contains(string(given), "memory_mib: 65536") {
		t.Errorf("the flags are not in the file:\n%s", given)
	}

	if _, err := run(t, "--project", root, "host", "add", "host-2", "--address", "198.51.100.10", "--region", "fsn1.hetzner", "--read-hardware"); err != nil {
		t.Fatal(err)
	}
	read, err := os.ReadFile(filepath.Join(root, "topology", "hosts", "host-2.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"address: 198.51.100.10", "memory_mib: 64081", "nvme-EXAMPLE_NVME_512GB_S0000001"} {
		if !strings.Contains(string(read), want) {
			t.Errorf("the file lacks %q:\n%s", want, read)
		}
	}
}

func TestAdminCheckSSHFailsOnAWrongKeyAndPassesOnceItIsGone(t *testing.T) {
	root := t.TempDir()
	if _, err := run(t, "init", root); err != nil {
		t.Fatal(err)
	}
	key := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"
	if _, err := run(t, "--project", root, "admin", "add", "ada", "--ssh", key); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "autark8s.yaml")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(raw), key, key+" ada@laptop", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := run(t, "--project", root, "admin", "check", "--ssh"); err == nil || !strings.Contains(out, "ada:") {
		t.Errorf("a key with a comment passed: %q, %v", out, err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := run(t, "--project", root, "admin", "check", "--ssh"); err != nil {
		t.Errorf("a valid key failed: %q, %v", out, err)
	}
}

func TestAdminCheckAgeFailsOnAWrongKeyAndPassesOnceItIsGone(t *testing.T) {
	root := t.TempDir()
	if _, err := run(t, "init", root); err != nil {
		t.Fatal(err)
	}
	key := "age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p"
	if _, err := run(t, "--project", root, "admin", "add", "ada", "--age", key); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "autark8s.yaml")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	typo := strings.Replace(key, "ql3z", "ql3x", 1)
	if err := os.WriteFile(path, []byte(strings.Replace(string(raw), key, typo, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := run(t, "--project", root, "admin", "check", "--age"); err == nil || !strings.Contains(out, "ada:") {
		t.Errorf("a key with a typo passed: %q, %v", out, err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := run(t, "--project", root, "admin", "check", "--age"); err != nil {
		t.Errorf("a valid key failed: %q, %v", out, err)
	}
}

func TestAdminCheckAgeFailsOnClustersSharingAKeyAndChangesNothing(t *testing.T) {
	root := t.TempDir()
	if _, err := run(t, "init", root); err != nil {
		t.Fatal(err)
	}
	key := "age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p"
	path := filepath.Join(root, "autark8s.yaml")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	shared := string(raw) + "\nclusters:\n  a:\n    age_key: " + key + "\n  b:\n    age_key: " + key + "\n"
	if err := os.WriteFile(path, []byte(shared), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := run(t, "--project", root, "admin", "check", "--age")
	if err == nil || !strings.Contains(out, "the b cluster: the key is the a cluster's too") || strings.Contains(out, "the a cluster:") {
		t.Errorf("clusters sharing a key: %q, %v", out, err)
	}
	if after, _ := os.ReadFile(path); string(after) != shared {
		t.Errorf("the check changed %s:\n%s", path, after)
	}
}

// recipientsOf returns the age recipients the encrypted file at path is encrypted to, sorted.
func recipientsOf(t *testing.T, path string) []string {
	t.Helper()
	var file struct {
		SOPS struct {
			Age []struct {
				Recipient string `yaml:"recipient"`
			} `yaml:"age"`
		} `yaml:"sops"`
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	var all []string
	for _, a := range file.SOPS.Age {
		all = append(all, a.Recipient)
	}
	slices.Sort(all)
	return all
}

func TestAChangeOfTheRecipientsReEncryptsEverySecretAndNamesTheOnesItCannot(t *testing.T) {
	needTools(t)
	root := t.TempDir()
	if _, err := run(t, "init", root); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "mise.toml")); err != nil {
		t.Fatal(err)
	}
	ada, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	keys := filepath.Join(t.TempDir(), "keys.txt")
	if err := os.WriteFile(keys, []byte(ada.String()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SOPS_AGE_KEY_FILE", keys)
	if _, err := run(t, "--project", root, "admin", "add", "ada", "--age", ada.Recipient().String()); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(root, "talos", "x.sops.yaml")
	encrypted, err := secrets.Encrypt(root, "talos/x.sops.yaml", []byte("key: value\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(secret), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secret, encrypted, 0o644); err != nil {
		t.Fatal(err)
	}
	encryptedValue := func() string {
		var file map[string]any
		raw, err := os.ReadFile(secret)
		if err != nil {
			t.Fatal(err)
		}
		if err := yaml.Unmarshal(raw, &file); err != nil {
			t.Fatal(err)
		}
		v, _ := file["key"].(string)
		return v
	}
	first := encryptedValue()
	bob := testAgeRecipient(t)
	out, err := run(t, "--project", root, "admin", "add", "bob", "--age", bob)
	both := []string{ada.Recipient().String(), bob}
	slices.Sort(both)
	if err != nil || !strings.Contains(out, "re-encrypted talos/x.sops.yaml\n") || !slices.Equal(recipientsOf(t, secret), both) {
		t.Errorf("admin add: %v, recipients %v:\n%s", err, recipientsOf(t, secret), out)
	}
	out, err = run(t, "--project", root, "sops", "render")
	if err != nil || strings.Contains(out, "re-encrypted") || !strings.Contains(out, "is current") {
		t.Errorf("render with nothing changed: %v:\n%s", err, out)
	}
	if encryptedValue() != first {
		t.Error("admin add gave the file a new data key")
	}
	if out, err = run(t, "--project", root, "admin", "remove", "bob"); err != nil || !slices.Equal(recipientsOf(t, secret), []string{ada.Recipient().String()}) {
		t.Errorf("admin remove: %v, recipients %v:\n%s", err, recipientsOf(t, secret), out)
	}
	if encryptedValue() == first {
		t.Error("admin remove kept the file's data key")
	}
	if err := os.WriteFile(keys, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err = run(t, "--project", root, "admin", "add", "carol", "--age", testAgeRecipient(t))
	if err == nil || !strings.Contains(out, "could not re-encrypt talos/x.sops.yaml") || !strings.Contains(out, "\n  sops updatekeys -y talos/x.sops.yaml\n") {
		t.Errorf("without the key: %v:\n%s", err, out)
	}
}

func TestAdminRemoveRewritesTheSOPSConfigWithoutTheAdmin(t *testing.T) {
	root := t.TempDir()
	if _, err := run(t, "init", root); err != nil {
		t.Fatal(err)
	}
	keep, gone := "age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p", "age1q6p36q69rash3ay9dm5gukxpzfdwwq9y7dwkl0e8eez2qq40kd5scwkn92"
	for name, key := range map[string]string{"ada": keep, "bob": gone} {
		if _, err := run(t, "--project", root, "admin", "add", name, "--age", key); err != nil {
			t.Fatal(err)
		}
	}
	out, err := run(t, "--project", root, "admin", "remove", "bob")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "then: change every value the admin could read where it comes from") {
		t.Errorf("no word about changing the values at their source: %q", out)
	}
	if raw, _ := os.ReadFile(filepath.Join(root, ".sops.yaml")); strings.Contains(string(raw), gone) || !strings.Contains(string(raw), keep) {
		t.Errorf("the SOPS config:\n%s", raw)
	}
}

// generate runs autark8s generate on the project at root with in as its input.
func generate(t *testing.T, root string, in io.Reader, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd := New("0.1.0")
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetIn(in)
	cmd.SetArgs(append([]string{"--project", root, "generate"}, args...))
	err := cmd.Execute()
	return out.String(), err
}

func TestGenerateReplacesAFileOnlyOnAYesOrApply(t *testing.T) {
	root := t.TempDir()
	if _, err := run(t, "init", root); err != nil {
		t.Fatal(err)
	}
	pipe := func() io.Reader {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintln(w, "y")
		w.Close()
		t.Cleanup(func() { r.Close() })
		return r
	}
	agents := filepath.Join(root, "AGENTS.md")
	for _, c := range []struct {
		name    string
		in      io.Reader
		args    []string
		replace bool
	}{
		{"no", interact.AsTerminal(strings.NewReader("n\n")), nil, false},
		{"no answer", interact.AsTerminal(strings.NewReader("")), nil, false},
		{"yes", interact.AsTerminal(strings.NewReader("y\n")), nil, true},
		{"--apply", strings.NewReader(""), []string{"--apply"}, true},
		{"no terminal", pipe(), nil, false},
	} {
		if err := os.WriteFile(agents, []byte("mine\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := generate(t, root, c.in, append([]string{"AGENTS.md"}, c.args...)...); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got, _ := os.ReadFile(agents); (string(got) != "mine\n") != c.replace {
			t.Errorf("%s: replaced is %v, want %v", c.name, !c.replace, c.replace)
		}
	}
}

func TestAdminAddOutsideATerminalNamesEveryMissingValueAndWithThemWritesTheKeys(t *testing.T) {
	root := t.TempDir()
	if _, err := run(t, "init", root); err != nil {
		t.Fatal(err)
	}
	_, err := run(t, "--project", root, "admin", "add")
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{"<name>", "at least one of --ssh, --age"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %s", err, want)
		}
	}
	age := "age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p"
	ssh := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"
	if _, err := run(t, "--project", root, "admin", "add", "ada", "--age", age, "--ssh", ssh); err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string]string{"autark8s.yaml": ssh, ".sops.yaml": age} {
		raw, err := os.ReadFile(filepath.Join(root, file))
		if err != nil || !strings.Contains(string(raw), want) {
			t.Errorf("%s does not hold the key: %v", file, err)
		}
	}
}

func TestAdminAddAsksForWhatIsMissingInATerminal(t *testing.T) {
	root := t.TempDir()
	if _, err := run(t, "init", root); err != nil {
		t.Fatal(err)
	}
	age := "age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p"
	var out bytes.Buffer
	cmd := NewWith("test", func(string) update.Verifier { return fakeVerifier{} })
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetIn(interact.AsTerminal(strings.NewReader("ada\n\n" + age + "\n")))
	cmd.SetArgs([]string{"--project", root, "admin", "add"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("%v: %s", err, out.String())
	}
	raw, err := os.ReadFile(filepath.Join(root, "autark8s.yaml"))
	if err != nil || !strings.Contains(string(raw), age) {
		t.Errorf("the age key was not written: %v\n%s", err, raw)
	}
}

func TestAdminCheckWithNeitherFlagChecksBothKinds(t *testing.T) {
	root := t.TempDir()
	if _, err := run(t, "init", root); err != nil {
		t.Fatal(err)
	}
	age := "age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p"
	ssh := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"
	if _, err := run(t, "--project", root, "admin", "add", "ada", "--age", age, "--ssh", ssh); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "autark8s.yaml")
	raw, _ := os.ReadFile(path)
	broken := strings.Replace(strings.Replace(string(raw), ssh, ssh+" ada@laptop", 1), age, age[:len(age)-1]+"x", 1)
	if err := os.WriteFile(path, []byte(broken), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := run(t, "--project", root, "admin", "check")
	if err == nil || !strings.Contains(out, "comment") || !strings.Contains(out, "age recipient") {
		t.Errorf("both kinds should be reported: %q, %v", out, err)
	}
}

func TestEveryCommandTheV020SnapshotWritesIntoAProjectExists(t *testing.T) {
	root := t.TempDir()
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("mise.toml", "[tasks.a]\nrun = \"autark8s admin check:ssh\"\n[tasks.b]\nrun = \"autark8s admin check:age\"\n")
	write("autark8s.yaml", "# `autark8s admin add:ssh` sets it; `autark8s admin add:age` sets it.\n# state: the S3-compatible bucket that holds every cluster's OpenTofu state; `autark8s state set` sets it.\n# `autark8s cluster add:age` sets it.\n")
	for _, step := range update.Registered()["v0.2.0"].Steps {
		if _, err := step.Apply(update.Env{Root: root}); err != nil {
			t.Fatal(err)
		}
	}
	var commands []string
	for _, name := range []string{"mise.toml", "autark8s.yaml"} {
		raw, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range regexp.MustCompile("autark8s ((?:admin|cluster|state) [a-z]+(?: --[a-z]+)?)").FindAllStringSubmatch(string(raw), -1) {
			commands = append(commands, m[1])
		}
	}
	if len(commands) != 6 {
		t.Fatalf("found %v, want six commands", commands)
	}
	for _, c := range commands {
		args := strings.Fields(c)
		cmd, rest, err := NewWith("test", func(string) update.Verifier { return fakeVerifier{} }).Find(args)
		if err != nil || !cmd.Runnable() || len(rest) > 1 || (len(rest) == 1 && cmd.Flags().Lookup(strings.TrimPrefix(rest[0], "--")) == nil) {
			t.Errorf("%q is not a command: %v", c, err)
		}
	}
}

func TestUpdateYesOutsideATerminalBehavesAsApply(t *testing.T) {
	root := t.TempDir()
	if _, err := run(t, "init", root); err != nil {
		t.Fatal(err)
	}
	for _, flag := range []string{"--apply", "--yes"} {
		var got update.Options
		cmd := NewWith("test", func(string) update.Verifier { return fakeVerifier{} })
		cmd.RemoveCommand(findSub(cmd, "update"))
		cmd.AddCommand(updateCommandRunning(buildinfo.Build{}, func(string) update.Verifier { return fakeVerifier{} },
			func(o update.Options) error { got = o; return nil }))
		cmd.SetArgs([]string{"update", flag, "--project", root})
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("update %s: %v", flag, err)
		}
		if !got.Apply {
			t.Errorf("update %s did not apply", flag)
		}
	}
}

func TestUpdateYesIsHiddenFromHelp(t *testing.T) {
	out, err := run(t, "update", "--help")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "--yes") {
		t.Errorf("help shows --yes:\n%s", out)
	}
}

func findSub(parent *cobra.Command, name string) *cobra.Command {
	for _, c := range parent.Commands() {
		if c.Name() == name {
			return c
		}
	}
	return nil
}

func TestAdminAddAsksAgainForAKeyItRefusesAndOutsideATerminalTheFlagFailsTheSame(t *testing.T) {
	root := t.TempDir()
	if _, err := run(t, "init", root); err != nil {
		t.Fatal(err)
	}
	age := "age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p"
	var out bytes.Buffer
	cmd := NewWith("test", func(string) update.Verifier { return fakeVerifier{} })
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetIn(interact.AsTerminal(strings.NewReader("ada\n\nnot-a-key\n" + age + "\n")))
	cmd.SetArgs([]string{"--project", root, "admin", "add"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("%v: %s", err, out.String())
	}
	refusal := "not an age recipient"
	if strings.Count(out.String(), refusal) != 1 {
		t.Errorf("the refusal was not shown once at the prompt:\n%s", out.String())
	}
	raw, _ := os.ReadFile(filepath.Join(root, "autark8s.yaml"))
	if !strings.Contains(string(raw), age) {
		t.Errorf("the second answer was not written:\n%s", raw)
	}
	flagOut, err := run(t, "--project", root, "admin", "add", "bob", "--age", "not-a-key")
	if err == nil || !strings.Contains(err.Error()+flagOut, refusal) {
		t.Errorf("--age with a bad key: %v %q", err, flagOut)
	}
}

func TestAPathWithATildeNamesTheHomeFolderWhetherPromptedOrGivenOnAFlag(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	key := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"
	if err := os.MkdirAll(filepath.Join(home, ".ssh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".ssh", "id.pub"), []byte(key+" ada@laptop\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(home, "infra")
	if _, err := run(t, "init", "~/infra"); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, "--project=~/infra", "admin", "add", "ada", "--ssh=~/.ssh/id.pub"); err != nil {
		t.Fatalf("flags: %v", err)
	}
	raw, _ := os.ReadFile(filepath.Join(root, "autark8s.yaml"))
	if !strings.Contains(string(raw), key) {
		t.Errorf("the key behind --ssh=~/... was not written:\n%s", raw)
	}

	other := filepath.Join(home, "other")
	if _, err := run(t, "init", other); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	cmd := NewWith("test", func(string) update.Verifier { return fakeVerifier{} })
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetIn(interact.AsTerminal(strings.NewReader("bob\n~/.ssh/id.pub\n\n")))
	cmd.SetArgs([]string{"--project", other, "admin", "add"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("prompt: %v\n%s", err, out.String())
	}
	raw, _ = os.ReadFile(filepath.Join(other, "autark8s.yaml"))
	if !strings.Contains(string(raw), key) {
		t.Errorf("the key behind the prompted ~/... was not written:\n%s\n%s", raw, out.String())
	}
}
