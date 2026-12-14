// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package project

import (
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// clusterProject is a project with host-1 and the admin ada, whose age key is a throwaway one; it skips without the
// tools a cluster's secrets need.
func clusterProject(t *testing.T) string {
	t.Helper()
	for _, tool := range []string{"sops", "talosctl"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " is not installed")
		}
	}
	root := projectWithHost(t)
	if _, err := Init(root, Tools{Release: "v0.1.0"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "mise.toml")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := addAge(root, "ada", testAge("ada")); err != nil {
		t.Fatal(err)
	}
	return root
}

func newCluster(name string, state *S3State) NewCluster {
	c := goodCluster()
	c.Name = name
	n := NewCluster{Topology: c, Tofu: TofuRoot{Modules: "../modules", DNS: "route53"}, Kubernetes: KubernetesFolder{Artifact: "oci://ghcr.io/a-h-i/autark8s/kubernetes", Tag: "v0.1.0"}}
	n.Tofu.State.S3 = state
	return n
}

var bucketA = &S3State{Bucket: "bucket-a", Endpoint: "https://s3.example.com", Region: "region-1"}

// tree lists every file under root but .git, with its content.
func tree(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			files[path] = "folder"
			return nil
		}
		raw, err := os.ReadFile(path)
		files[path] = string(raw)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// sopsRecipientsOf returns the age recipients the encrypted file is encrypted to, failing when it is not encrypted.
func sopsRecipientsOf(t *testing.T, path string) []string {
	t.Helper()
	var file struct {
		SOPS struct {
			MAC string `yaml:"mac"`
			Age []struct {
				Recipient string `yaml:"recipient"`
			} `yaml:"age"`
		} `yaml:"sops"`
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(raw, &file); err != nil || file.SOPS.MAC == "" {
		t.Fatalf("%s is not encrypted: %v", path, err)
	}
	var all []string
	for _, a := range file.SOPS.Age {
		all = append(all, a.Recipient)
	}
	return all
}

func TestAddClusterWritesEveryPartAndItsSecretsEncryptedToTheAdmins(t *testing.T) {
	root := clusterProject(t)
	added, err := AddCluster(root, newCluster("ci", bucketA))
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{
		"topology/clusters/ci.yaml", "talos/ci/patches/all/.gitkeep", "talos/ci/patches/pools/controlplane/.gitkeep",
		"tofu/clusters/ci/versions.tf", "tofu/clusters/ci/dns.tf", "kubernetes/ci/kustomization.yaml", "talos/ci/kubernetes-ca.crt",
	} {
		if !slices.Contains(added.Created, filepath.Join(root, rel)) {
			t.Errorf("%s is not created", rel)
		}
	}
	for _, rel := range []string{"talos/ci/bootstrap.sops.yaml", "talos/ci/secrets.sops.yaml", "tofu/clusters/ci/state.sops.yaml", "tofu/clusters/ci/backend.sops.yaml", "tofu/clusters/ci/dns.sops.yaml"} {
		if got := sopsRecipientsOf(t, filepath.Join(root, rel)); !slices.Equal(got, []string{testAge("ada")}) {
			t.Errorf("%s is encrypted to %v, want the admin's key alone", rel, got)
		}
	}
	if want := []string{filepath.Join(root, "tofu/clusters/ci/backend.sops.yaml"), filepath.Join(root, "tofu/clusters/ci/dns.sops.yaml")}; !slices.Equal(added.Skeletons, want) {
		t.Errorf("skeletons %v, want %v", added.Skeletons, want)
	}
	if !strings.HasPrefix(added.DeployKey, "ssh-ed25519 ") || !strings.HasSuffix(added.DeployKey, " flux-ci") {
		t.Errorf("deploy key %q", added.DeployKey)
	}
	raw, _ := os.ReadFile(filepath.Join(root, "talos/ci/kubernetes-ca.crt"))
	if block, _ := pem.Decode(raw); block == nil {
		t.Error("kubernetes-ca.crt is not PEM")
	} else if _, err := x509.ParseCertificate(block.Bytes); err != nil {
		t.Errorf("kubernetes-ca.crt: %v", err)
	}
	settings, err := ReadSettings(root)
	if err != nil {
		t.Fatal(err)
	}
	recipient := settings.Clusters["ci"].AgeKey
	if ageRecipient(recipient) != nil || !added.StateDefault || settings.State.Default == nil || *settings.State.Default.S3 != *bucketA {
		t.Errorf("project file: cluster key %q, state %+v (set: %v)", recipient, settings.State, added.StateDefault)
	}
	if current, err := SOPSIsCurrent(root); err != nil || !current {
		t.Errorf(".sops.yaml is not current: %v", err)
	}
	if config, _ := os.ReadFile(filepath.Join(root, SOPSFile)); !strings.Contains(string(config), recipient) {
		t.Error(".sops.yaml does not name the cluster's key")
	}
	for path := range tree(t, root) {
		if strings.Contains(filepath.Base(path), ".sops.yaml.") {
			t.Errorf("a temporary file is left: %s", path)
		}
	}
}

func TestASecondClusterTakesTheProjectDefaultAndOneWithItsOwnLeavesIt(t *testing.T) {
	root := clusterProject(t)
	if _, err := AddCluster(root, newCluster("ci", bucketA)); err != nil {
		t.Fatal(err)
	}
	second, err := AddCluster(root, newCluster("second", nil))
	if err != nil {
		t.Fatal(err)
	}
	own := &S3State{Bucket: "bucket-b", Endpoint: "https://s3.example.org", Region: "region-2"}
	if _, err := AddCluster(root, newCluster("third", own)); err != nil {
		t.Fatal(err)
	}
	versions := func(c string) string {
		raw, _ := os.ReadFile(filepath.Join(root, "tofu/clusters", c, "versions.tf"))
		return string(raw)
	}
	if second.StateDefault || !strings.Contains(versions("second"), `"bucket-a"`) || !strings.Contains(versions("third"), `"bucket-b"`) {
		t.Errorf("second: default set %v, versions.tf:\n%s", second.StateDefault, versions("second"))
	}
	if s, _ := ReadSettings(root); *s.State.Default.S3 != *bucketA {
		t.Errorf("the default became %+v", *s.State.Default.S3)
	}
}

func TestAddClusterRefusesAClusterWithAnyPartAndWritesNothing(t *testing.T) {
	for name, c := range map[string]struct {
		prepare func(root string)
		says    string
	}{
		"its topology file": {func(root string) {
			_ = writeNew(filepath.Join(root, "topology/clusters/ci.yaml"), []byte("name: ci\n"))
		}, "already exists"},
		"its Talos folder": {func(root string) { _ = os.MkdirAll(filepath.Join(root, "talos/ci"), 0o755) }, "already exists"},
		"its key in the project file": {func(root string) {
			_ = setValue(root, []string{"clusters", "ci", "age_key"}, testAge("old ci"))
		}, "clusters.ci"},
		"a .sops.yaml behind the project file": {func(root string) {
			_ = os.WriteFile(filepath.Join(root, SOPSFile), []byte("creation_rules: []\n"), 0o644)
		}, "sops render"},
		"no state": {nil, "no state backend"},
	} {
		root := clusterProject(t)
		if c.prepare != nil {
			c.prepare(root)
		}
		before := tree(t, root)
		state := bucketA
		if c.prepare == nil {
			state = nil
		}
		_, err := AddCluster(root, newCluster("ci", state))
		if err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v, want an error saying %q", name, err, c.says)
		}
		if after := tree(t, root); !maps.Equal(before, after) {
			t.Errorf("%s: a refused run changed the project", name)
		}
	}
}

func TestAddClusterThatFailsAfterItsFirstWriteLeavesTheProjectAsItWasWithItsEmptyFolders(t *testing.T) {
	root := clusterProject(t)
	clusters := filepath.Join(root, "tofu", "clusters")
	if err := os.MkdirAll(clusters, 0o755); err != nil {
		t.Fatal(err)
	}
	before := tree(t, root)
	if err := os.Chmod(clusters, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(clusters, 0o755) })
	_, err := AddCluster(root, newCluster("ci", bucketA))
	if !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("got %v, want a permission error", err)
	}
	if after := tree(t, root); !maps.Equal(before, after) {
		t.Errorf("the project changed: %d files before, %d after", len(before), len(after))
	}
	if _, err := os.Stat(filepath.Join(root, "talos", "ci")); !errors.Is(err, fs.ErrNotExist) {
		t.Error("talos/ci/ is left behind")
	}
}

func TestAddClusterThatFailsOnItsLastStepPutsBothProjectFilesBack(t *testing.T) {
	root := clusterProject(t)
	before := tree(t, root)
	sops := filepath.Join(root, SOPSFile)
	if err := os.Chmod(sops, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(sops, 0o644) })
	_, err := AddCluster(root, newCluster("ci", bucketA))
	if !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("got %v, want a permission error", err)
	}
	after := tree(t, root)
	for path, content := range before {
		if after[path] != content {
			t.Errorf("%s changed or is gone", path)
		}
	}
	if len(after) != len(before) {
		t.Errorf("%d files and folders before, %d after", len(before), len(after))
	}
}
