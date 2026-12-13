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
	"path/filepath"
	"strings"
	"testing"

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

func TestACommandFindsTheProjectFromAFolderInsideIt(t *testing.T) {
	root := t.TempDir()
	if _, err := run(t, "init", root); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(root, "topology")
	if err := os.MkdirAll(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := run(t, "--project", inside, "add", "host", "host-1",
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
	root := t.TempDir()
	out, err := run(t, "init", root)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "created autark8s.yaml\n") {
		t.Errorf("init's output %q does not name autark8s.yaml", out)
	}
	pathsUnderRoot(t, root, out)
	inside := filepath.Join(root, "kubernetes")
	if _, err := run(t, "--project", inside, "add", "host", "host-1",
		"--address", "198.51.100.10", "--region", "fsn1.hetzner", "--cpus", "4", "--memory-mib", "65536"); err != nil {
		t.Fatal(err)
	}
	host := filepath.Join(root, "topology", "hosts", "host-1.yaml")
	if err := os.WriteFile(host, []byte("name: host-1\nstorage:\n  volume_groups:\n    vms: { on: a }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"add", "host", "host-2", "--address", "198.51.100.11", "--region", "fsn1.hetzner", "--cpus", "4", "--memory-mib", "65536"},
		{"add", "cluster:topology", "ci", "--host", "host-1", "--api-hostname", "k8s.ci.infra.example.com"},
		{"add", "vswitch", "ingress", "--cluster", "ci"},
		{"add", "cluster:talos", "ci"},
		{"state", "set", "--bucket", "state", "--region", "region-1", "--endpoint", "https://s3.example.com"},
		{"add", "cluster:tofu", "ci", "--modules", "oci://ghcr.io/a-h-i/autark8s/tofu?tag=v0.0.1"},
		{"add", "cluster:kubernetes", "ci", "--artifact", "oci://ghcr.io/a-h-i/autark8s/kubernetes", "--tag", "v0.0.1"},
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
		if args[1] == "component" && !strings.Contains(out, "\n  add     kubernetes/ci/apps/zot/zot-sync-credentials.sops.yaml: the Secret ") {
			t.Errorf("%v: output %q does not name the secret's file once, from the project's root", args, out)
		}
	}
}

func TestAddClusterKubernetesWarnsOnlyWhenItCannotVerifyTheArtifact(t *testing.T) {
	root := t.TempDir()
	if _, err := run(t, "init", root); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, "--project", root, "add", "host", "host-1",
		"--address", "198.51.100.10", "--region", "fsn1.hetzner", "--cpus", "4", "--memory-mib", "65536"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "topology", "hosts", "host-1.yaml"), []byte("name: host-1\nstorage:\n  volume_groups:\n    vms: { on: a }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for cluster, c := range map[string]struct {
		artifact string
		warns    bool
	}{
		"ci":   {"oci://ghcr.io/a-h-i/autark8s/kubernetes", false},
		"prod": {"oci://registry.example.com/autark8s/kubernetes", true},
	} {
		if _, err := run(t, "--project", root, "add", "cluster:topology", cluster, "--host", "host-1", "--api-hostname", "k8s."+cluster+".example.com"); err != nil {
			t.Fatal(err)
		}
		out, err := run(t, "--project", root, "add", "cluster:kubernetes", cluster, "--artifact", c.artifact, "--tag", "v0.0.1")
		if err != nil {
			t.Fatal(err)
		}
		if warns := strings.Contains(out, "warning:"); warns != c.warns {
			t.Errorf("%s: warns %v, want %v:\n%s", c.artifact, warns, c.warns, out)
		}
	}
}

// tofuProject makes a project with one host and the state's bucket, ready for a cluster's OpenTofu root.
func tofuProject(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if _, err := run(t, "init", root); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, "--project", root, "add", "host", "host-1", "--address", "198.51.100.10", "--region", "fsn1.hetzner", "--cpus", "4", "--memory-mib", "65536"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "topology", "hosts", "host-1.yaml"), []byte("name: host-1\nstorage:\n  volume_groups:\n    vms: { on: a }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, "--project", root, "state", "set", "--bucket", "state", "--region", "region-1", "--endpoint", "https://s3.example.com"); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestAddClusterTofuPinsTheModulesOnGhcrByTheirVerifiedDigest(t *testing.T) {
	root := tofuProject(t)
	for cluster, c := range map[string]struct{ modules, at, pin string }{
		"ghcr":   {"oci://ghcr.io/a-h-i/autark8s/tofu?tag=v0.1.0", "oci://ghcr.io/a-h-i/autark8s/tofu//", fmt.Sprintf("?digest=sha256:%x", "v0.1.0")},
		"digest": {"oci://ghcr.io/a-h-i/autark8s/tofu?digest=sha256:abc", "oci://ghcr.io/a-h-i/autark8s/tofu//", "?digest=sha256:abc"},
		"mirror": {"oci://registry.example.com/autark8s/tofu?tag=v0.1.0", "oci://registry.example.com/autark8s/tofu//", "?tag=v0.1.0"},
		"folder": {"../../../platform/tofu/modules", "../../../platform/tofu/modules/", ""},
	} {
		if _, err := run(t, "--project", root, "add", "cluster:topology", cluster, "--host", "host-1", "--api-hostname", "k8s."+cluster+".example.com"); err != nil {
			t.Fatal(err)
		}
		if _, err := run(t, "--project", root, "add", "cluster:tofu", cluster, "--modules", c.modules); err != nil {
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

func TestAddClusterTofuWritesNothingWhenTheModulesAreNotVerified(t *testing.T) {
	root := tofuProject(t)
	if _, err := run(t, "--project", root, "add", "cluster:topology", "ci", "--host", "host-1", "--api-hostname", "k8s.ci.example.com"); err != nil {
		t.Fatal(err)
	}
	_, err := runVerified(t, fakeVerifier{refuse: map[string]string{"v0.1.0": "no matching signatures"}},
		"--project", root, "add", "cluster:tofu", "ci", "--modules", "oci://ghcr.io/a-h-i/autark8s/tofu?tag=v0.1.0")
	if err == nil || !strings.Contains(err.Error(), "no matching signatures") {
		t.Errorf("error %v, want what cosign said", err)
	}
	if _, err := os.Stat(filepath.Join(root, "tofu", "clusters", "ci")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("wrote the root: %v", err)
	}
}

func TestAddClusterTofuTakesTheCLIsReleaseUnlessTheModulesAreGiven(t *testing.T) {
	root := tofuProject(t)
	for cluster, c := range map[string]struct{ version, modules, want string }{
		"own":   {"0.2.0", "", fmt.Sprintf("oci://ghcr.io/a-h-i/autark8s/tofu//cluster?digest=sha256:%x", "v0.2.0")},
		"given": {"0.2.0", "oci://ghcr.io/a-h-i/autark8s/tofu?tag=v0.1.0", fmt.Sprintf("oci://ghcr.io/a-h-i/autark8s/tofu//cluster?digest=sha256:%x", "v0.1.0")},
		"dev":   {"dev", "../modules", "../modules/cluster"},
	} {
		if _, err := run(t, "--project", root, "add", "cluster:topology", cluster, "--host", "host-1", "--api-hostname", "k8s."+cluster+".example.com"); err != nil {
			t.Fatal(err)
		}
		args := []string{"--project", root, "add", "cluster:tofu", cluster}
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

func TestAddClusterTofuWithoutModulesFailsOnABuildThatIsNotARelease(t *testing.T) {
	root := tofuProject(t)
	if _, err := run(t, "--project", root, "add", "cluster:topology", "ci", "--host", "host-1", "--api-hostname", "k8s.ci.example.com"); err != nil {
		t.Fatal(err)
	}
	_, err := runBuild(t, "dev", fakeVerifier{}, "--project", root, "add", "cluster:tofu", "ci")
	if err == nil || !strings.Contains(err.Error(), "not a release: pass --modules") {
		t.Errorf("error %v, want the build is not a release", err)
	}
	if _, err := os.Stat(filepath.Join(root, "tofu", "clusters", "ci")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("wrote the root: %v", err)
	}
}

func TestAddClusterKubernetesTakesTheCLIsReleaseUnlessTheFlagsGiveAnother(t *testing.T) {
	for name, c := range map[string]struct {
		version string
		flags   []string
		want    string
		fails   string
	}{
		"own":         {"0.2.0", nil, "oci://ghcr.io/a-h-i/autark8s/kubernetes\n  ref:\n    tag: v0.2.0", ""},
		"other tag":   {"0.2.0", []string{"--tag", "v0.1.0"}, "oci://ghcr.io/a-h-i/autark8s/kubernetes\n  ref:\n    tag: v0.1.0", ""},
		"mirror":      {"0.2.0", []string{"--artifact", "oci://registry.example.com/k", "--tag", "v0.1.0"}, "oci://registry.example.com/k\n  ref:\n    tag: v0.1.0", ""},
		"mirror only": {"0.2.0", []string{"--artifact", "oci://registry.example.com/k"}, "oci://registry.example.com/k\n  ref:\n    tag: v0.2.0", ""},
		"dev":         {"dev", nil, "", "not a release: pass --tag"},
		"dev, tag":    {"dev", []string{"--tag", "v0.1.0"}, "oci://ghcr.io/a-h-i/autark8s/kubernetes\n  ref:\n    tag: v0.1.0", ""},
	} {
		root := tofuProject(t)
		if _, err := run(t, "--project", root, "add", "cluster:topology", "ci", "--host", "host-1", "--api-hostname", "k8s.ci.example.com"); err != nil {
			t.Fatal(err)
		}
		_, err := runBuild(t, c.version, fakeVerifier{}, append([]string{"--project", root, "add", "cluster:kubernetes", "ci"}, c.flags...)...)
		if c.fails != "" {
			if err == nil || !strings.Contains(err.Error(), c.fails) {
				t.Errorf("%s: error %v, want %q", name, err, c.fails)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		sync, err := os.ReadFile(filepath.Join(root, "kubernetes", "ci", "ci.autark8s.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(sync), c.want) {
			t.Errorf("%s: ci.autark8s.yaml lacks %q:\n%s", name, c.want, sync)
		}
	}
}

func TestAddHostNeedsItsFourFacts(t *testing.T) {
	root := t.TempDir()
	if _, err := run(t, "init", root); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, "--project", root, "add", "host", "host-1", "--address", "198.51.100.10"); err == nil {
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
		if _, err := run(t, append([]string{"--project", root, "add", "host", "host-1"}, args...)...); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if entries, _ := os.ReadDir(filepath.Join(root, "topology", "hosts")); len(entries) != 0 {
		t.Errorf("wrote %d host files", len(entries))
	}
}

func TestAddHostReadsTheHardwareOverSSHOnlyWithReadHardware(t *testing.T) {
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

	if _, err := run(t, "--project", root, "add", "host", "host-1", "--address", "198.51.100.10", "--region", "fsn1.hetzner", "--cpus", "4", "--memory-mib", "65536"); err != nil {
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

	if _, err := run(t, "--project", root, "add", "host", "host-2", "--address", "198.51.100.10", "--region", "fsn1.hetzner", "--read-hardware"); err != nil {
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

func TestAddClusterTopologyTakesSeveralHosts(t *testing.T) {
	root := t.TempDir()
	if _, err := run(t, "init", root); err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"host-1", "host-2"} {
		path := filepath.Join(root, "topology", "hosts", host+".yaml")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("storage:\n  volume_groups:\n    vms: {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := run(t, "--project", root, "add", "cluster:topology", "ci",
		"--host", "host-1", "--host", "host-2", "--api-hostname", "k8s.ci.example.com"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(root, "topology", "clusters", "ci.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "hosts: [host-1, host-2]\n") {
		t.Errorf("both hosts are not listed:\n%s", raw)
	}
}

func TestAdminCheckSSHFailsOnAWrongKeyAndPassesOnceItIsGone(t *testing.T) {
	root := t.TempDir()
	if _, err := run(t, "init", root); err != nil {
		t.Fatal(err)
	}
	key := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"
	if _, err := run(t, "--project", root, "admin", "add:ssh", "ada", key); err != nil {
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
	if out, err := run(t, "--project", root, "admin", "check:ssh"); err == nil || !strings.Contains(out, "ada:") {
		t.Errorf("a key with a comment passed: %q, %v", out, err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := run(t, "--project", root, "admin", "check:ssh"); err != nil {
		t.Errorf("a valid key failed: %q, %v", out, err)
	}
}

func TestAdminCheckAgeFailsOnAWrongKeyAndPassesOnceItIsGone(t *testing.T) {
	root := t.TempDir()
	if _, err := run(t, "init", root); err != nil {
		t.Fatal(err)
	}
	key := "age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p"
	if _, err := run(t, "--project", root, "admin", "add:age", "ada", key); err != nil {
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
	if out, err := run(t, "--project", root, "admin", "check:age"); err == nil || !strings.Contains(out, "ada:") {
		t.Errorf("a key with a typo passed: %q, %v", out, err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := run(t, "--project", root, "admin", "check:age"); err != nil {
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
	out, err := run(t, "--project", root, "admin", "check:age")
	if err == nil || !strings.Contains(out, "the b cluster: the key is the a cluster's too") || strings.Contains(out, "the a cluster:") {
		t.Errorf("clusters sharing a key: %q, %v", out, err)
	}
	if after, _ := os.ReadFile(path); string(after) != shared {
		t.Errorf("the check changed %s:\n%s", path, after)
	}
}

func TestSOPSRenderTellsToReEncryptOnlyWhenRecipientsChange(t *testing.T) {
	root := t.TempDir()
	if _, err := run(t, "init", root); err != nil {
		t.Fatal(err)
	}
	key := "age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p"
	out, err := run(t, "--project", root, "admin", "add:age", "ada", key)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "sops updatekeys") {
		t.Errorf("a new recipient, and no word about re-encrypting: %q", out)
	}
	byHand := "creation_rules:\n  - path_regex: (talos|tofu|ansible|accounts)/.*\\.sops\\.ya?ml$\n    age: " + key + "\n"
	if err := os.WriteFile(filepath.Join(root, ".sops.yaml"), []byte(byHand), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err = run(t, "--project", root, "sops", "render")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "sops updatekeys") || !strings.Contains(out, "every path keeps its recipients") {
		t.Errorf("the same recipients written by hand: %q", out)
	}
}

func TestAdminRemoveRewritesTheSOPSConfigWithoutTheAdmin(t *testing.T) {
	root := t.TempDir()
	if _, err := run(t, "init", root); err != nil {
		t.Fatal(err)
	}
	keep, gone := "age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p", "age1q6p36q69rash3ay9dm5gukxpzfdwwq9y7dwkl0e8eez2qq40kd5scwkn92"
	for name, key := range map[string]string{"ada": keep, "bob": gone} {
		if _, err := run(t, "--project", root, "admin", "add:age", name, key); err != nil {
			t.Fatal(err)
		}
	}
	out, err := run(t, "--project", root, "admin", "remove", "bob")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "sops updatekeys") || !strings.Contains(out, "then: replace every secret's value") {
		t.Errorf("no word about re-encrypting and replacing: %q", out)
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

func TestGenerateReplacesAFileOnlyOnAYes(t *testing.T) {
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
		{"no", strings.NewReader("n\n"), nil, false},
		{"no answer", strings.NewReader(""), nil, false},
		{"yes", strings.NewReader("y\n"), nil, true},
		{"--yes", strings.NewReader(""), []string{"-y"}, true},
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
