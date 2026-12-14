// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package project

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"gopkg.in/yaml.v3"

	"github.com/a-h-i/autark8s/cli/internal/secrets"
	"github.com/a-h-i/autark8s/cli/internal/topology"
)

// file is one file a command writes: its path and its content.
type file struct {
	path    string
	content []byte
}

var talosContract = regexp.MustCompile(`^v[0-9]+\.[0-9]+`)

// NewCluster is what a new cluster is written from. Tofu.State left empty takes the project's default; the
// cluster's name is Topology.Name.
type NewCluster struct {
	Topology   Cluster
	Tofu       TofuRoot
	Kubernetes KubernetesFolder
}

// ClusterAdded is what AddCluster wrote.
type ClusterAdded struct {
	// Created lists every file written, in order.
	Created []string
	// DeployKey is the public half of Flux's deploy key, for the Git host.
	DeployKey string
	// Skeletons lists the secrets files written with empty values, for a person to fill in.
	Skeletons []string
	// StateDefault says the cluster's state backend became the project's default.
	StateDefault bool
}

// AddCluster writes every part of a new cluster into the project at root: its topology file, Talos patch folders,
// OpenTofu root and Kubernetes folder; its age key, Talos secrets, state passphrase and Flux deploy key, encrypted;
// and the skeletons of the credentials a person fills in. It sets the cluster's age key, and the default state
// backend when the project has none, in the project file, and rewrites .sops.yaml. It writes all of it or nothing.
func AddCluster(root string, c NewCluster) (ClusterAdded, error) {
	name := c.Topology.Name
	settings, err := ReadSettings(root)
	if err != nil {
		return ClusterAdded{}, err
	}
	if err := checkNewCluster(root, name, settings); err != nil {
		return ClusterAdded{}, err
	}
	added := ClusterAdded{StateDefault: settings.State.Default == nil}
	if c.Tofu.State.Empty() {
		if settings.State.Default == nil {
			return ClusterAdded{}, fmt.Errorf("no state backend: give the cluster's, or set state.default in %s", File)
		}
		c.Tofu.State = *settings.State.Default
	}
	plain, err := clusterFiles(root, &c)
	if err != nil {
		return ClusterAdded{}, err
	}
	encrypted, recipient, err := clusterSecrets(root, c, &added)
	if err != nil {
		return ClusterAdded{}, err
	}
	return added, writeCluster(root, name, append(plain, encrypted...), &added, func(file *yaml.Node) error {
		if err := setIn(file, []string{"clusters", name, "age_key"}, recipient); err != nil {
			return err
		}
		if added.StateDefault {
			return setStateDefault(file, *c.Tofu.State.S3)
		}
		return nil
	})
}

// CheckNewCluster refuses a cluster named name that the project at root has any part of already, and a project
// whose .sops.yaml is not what its autark8s.yaml says.
func CheckNewCluster(root, name string) error {
	settings, err := ReadSettings(root)
	if err != nil {
		return err
	}
	return checkNewCluster(root, name, settings)
}

// checkNewCluster refuses a cluster that has any part already, and a project whose .sops.yaml is not what its
// project file says: the cluster's secrets are encrypted by its rules.
func checkNewCluster(root, name string, settings Settings) error {
	if err := checkName(name); err != nil {
		return err
	}
	if _, ok := settings.Clusters[name]; ok {
		return fmt.Errorf("clusters.%s is in %s already: remove it to add the cluster again", name, File)
	}
	for _, path := range clusterRoots(root, name) {
		if _, err := os.Lstat(path); err == nil {
			return fmt.Errorf("%s: %w", path, ErrExists)
		}
	}
	current, err := SOPSIsCurrent(root)
	if err != nil {
		return err
	}
	if !current {
		return fmt.Errorf("%s is not what %s says: run `autark8s sops render` first", SOPSFile, File)
	}
	return nil
}

// clusterRoots are the file and folders a cluster's parts live in.
func clusterRoots(root, name string) []string {
	return []string{
		topology.ClusterFile(root, name),
		filepath.Join(root, "talos", name),
		filepath.Join(root, "tofu", "clusters", name),
		filepath.Join(root, "kubernetes", name),
	}
}

// clusterFiles stages the plain files of every part, and takes the cluster's ID.
func clusterFiles(root string, c *NewCluster) ([]file, error) {
	topo, err := c.Topology.topologyFile(root)
	if err != nil {
		return nil, err
	}
	parsed, err := topology.ParseCluster(topo.path, topo.content)
	if err != nil {
		return nil, err
	}
	c.Tofu.Cluster, c.Kubernetes.Cluster, c.Kubernetes.ID = parsed.Name, parsed.Name, parsed.ID
	tofu, err := c.Tofu.rootFiles(root)
	if err != nil {
		return nil, err
	}
	kubernetes, err := c.Kubernetes.folderFiles(root)
	if err != nil {
		return nil, err
	}
	files := append([]file{topo}, talosFiles(root, parsed)...)
	return append(append(files, tofu...), kubernetes...), nil
}

// clusterSecret is a secrets file of the cluster: its path in the project and its plain content.
type clusterSecret struct {
	rel   string
	plain any
}

// clusterSecrets makes the cluster's secrets and encrypts them, every one under talos/ or tofu/, where the admins'
// rule applies already. It returns them and the cluster's age recipient. Nothing decrypted leaves memory.
func clusterSecrets(root string, c NewCluster, added *ClusterAdded) ([]file, string, error) {
	name := c.Topology.Name
	identity, recipient, err := secrets.AgeKey()
	if err != nil {
		return nil, "", err
	}
	deployKey, deployKeyPub, err := secrets.DeployKey("flux-" + name)
	if err != nil {
		return nil, "", err
	}
	passphrase, err := secrets.Passphrase()
	if err != nil {
		return nil, "", err
	}
	contract := talosContract.FindString(c.Topology.TalosVersion)
	talos, err := secrets.TalosSecrets(root, contract)
	if err != nil {
		return nil, "", err
	}
	ca, err := kubernetesCA(talos)
	if err != nil {
		return nil, "", err
	}
	added.DeployKey = deployKeyPub
	tofu := filepath.Join("tofu", "clusters", name)
	all := []clusterSecret{
		{filepath.Join("talos", name, "bootstrap.sops.yaml"), mapping(
			"cluster_age_key", identity, "cluster_age_recipient", recipient,
			"flux_deploy_key", deployKey, "flux_deploy_key_pub_unencrypted", deployKeyPub)},
		{filepath.Join("talos", name, "secrets.sops.yaml"), talos},
		{filepath.Join(tofu, "state.sops.yaml"), mapping("passphrase", passphrase)},
	}
	skeletons := []clusterSecret{{filepath.Join(tofu, "backend.sops.yaml"), skeleton(backendCredentials["s3"])}}
	if c.Tofu.DNS != "" {
		skeletons = append(skeletons, clusterSecret{filepath.Join(tofu, "dns.sops.yaml"), skeleton(dnsCredentials[c.Tofu.DNS])})
	}
	var files []file
	for _, s := range append(all, skeletons...) {
		plain, ok := s.plain.([]byte)
		if !ok {
			if plain, err = yaml.Marshal(s.plain); err != nil {
				return nil, "", err
			}
		}
		out, err := secrets.Encrypt(root, s.rel, plain)
		if err != nil {
			return nil, "", err
		}
		files = append(files, file{filepath.Join(root, s.rel), out})
	}
	for _, s := range skeletons {
		added.Skeletons = append(added.Skeletons, filepath.Join(root, s.rel))
	}
	return append(files, file{filepath.Join(root, "talos", name, "kubernetes-ca.crt"), ca}), recipient, nil
}

// mapping is a YAML mapping of the keys and values in pairs, in order.
func mapping(pairs ...string) *yaml.Node {
	node := &yaml.Node{Kind: yaml.MappingNode}
	for _, s := range pairs {
		node.Content = append(node.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s})
	}
	return node
}

// skeleton is a mapping of keys with empty values.
func skeleton(keys []string) *yaml.Node {
	var pairs []string
	for _, k := range keys {
		pairs = append(pairs, k, "")
	}
	return mapping(pairs...)
}

// kubernetesCA returns the Kubernetes CA certificate of a Talos secrets bundle, in PEM.
func kubernetesCA(bundle []byte) ([]byte, error) {
	var b struct {
		Certs struct {
			K8s struct {
				Crt string `yaml:"crt"`
			} `yaml:"k8s"`
		} `yaml:"certs"`
	}
	if err := yaml.Unmarshal(bundle, &b); err != nil {
		return nil, errors.New("the Talos secrets bundle is not YAML")
	}
	ca, err := base64.StdEncoding.DecodeString(b.Certs.K8s.Crt)
	if err != nil || len(ca) == 0 {
		return nil, errors.New("the Talos secrets bundle has no Kubernetes CA certificate")
	}
	return ca, nil
}

// writeCluster writes files, then changes the project file with edit and rewrites .sops.yaml. On a failure it
// removes what it wrote and puts both files back as they were.
func writeCluster(root, name string, files []file, added *ClusterAdded, edit func(file *yaml.Node) error) (err error) {
	kept := map[string][]byte{}
	for _, f := range []string{File, SOPSFile} {
		if kept[f], err = os.ReadFile(filepath.Join(root, f)); err != nil {
			return err
		}
	}
	existed := existingFolders(root, files)
	defer func() {
		if err == nil {
			return
		}
		for _, path := range clusterRoots(root, name) {
			_ = os.RemoveAll(path)
			removeNewParents(root, filepath.Dir(path), existed)
		}
		for f, content := range kept {
			_ = os.WriteFile(filepath.Join(root, f), content, 0o644)
		}
		added.Created = nil
	}()
	for _, f := range files {
		if err = writeNew(f.path, f.content); err != nil {
			return err
		}
		added.Created = append(added.Created, f.path)
	}
	if err = editProject(root, edit); err != nil {
		return err
	}
	_, err = RenderSOPS(root)
	return err
}

// existingFolders returns the folders between root and each file that exist.
func existingFolders(root string, files []file) map[string]bool {
	existed := map[string]bool{root: true}
	for _, f := range files {
		for dir := filepath.Dir(f.path); !existed[dir] && len(dir) > len(root); dir = filepath.Dir(dir) {
			if info, err := os.Stat(dir); err == nil && info.IsDir() {
				existed[dir] = true
			}
		}
	}
	return existed
}

// removeNewParents removes dir and each folder above it while it is empty and was not in existed.
func removeNewParents(root, dir string, existed map[string]bool) {
	for len(dir) > len(root) && !existed[dir] && os.Remove(dir) == nil {
		dir = filepath.Dir(dir)
	}
}
