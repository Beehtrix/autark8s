// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.
package project

import (
	"bytes"
	"embed"
	"fmt"
	"path/filepath"
	"regexp"
	"text/template"

	"github.com/a-h-i/autark8s/cli/internal/release"
	"github.com/a-h-i/autark8s/cli/internal/topology"
)

//go:embed kubernetes/*.tmpl kubernetes/cilium/*.tmpl
var kubernetesStarter embed.FS

var kubernetesTemplates = template.Must(template.ParseFS(kubernetesStarter, "kubernetes/*.tmpl"))
var ciliumTemplates = template.Must(template.ParseFS(kubernetesStarter, "kubernetes/cilium/*.tmpl"))

var (
	artifactPattern = regexp.MustCompile(`^oci://[a-z0-9.:-]+(/[a-z0-9._-]+)+$`)
	tagPattern      = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,127}$`)
	digestPattern   = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

// Signer is the release workflow of <owner>/<repo> for oci://ghcr.io/<owner>/<repo>/kubernetes, else nil.
func (k KubernetesFolder) Signer() *release.Signer { return release.FluxSigner(k.Artifact) }

// KubernetesFolder is what a cluster's folder under kubernetes/ is written from.
type KubernetesFolder struct {
	Cluster string
	// ID is the cluster's ID, read from the topology.
	ID int
	// Artifact is the oci:// address of the platform's Kubernetes artifact; Tag and Digest name the release.
	Artifact string
	Tag      string
	Digest   string
	// Insecure lets Flux read the artifact from a registry without TLS.
	Insecure bool
}

func (k KubernetesFolder) validate() error {
	if err := checkName(k.Cluster); err != nil {
		return err
	}
	switch {
	case !artifactPattern.MatchString(k.Artifact):
		return fmt.Errorf("artifact %q is not an oci:// address", k.Artifact)
	case !tagPattern.MatchString(k.Tag):
		return fmt.Errorf("tag %q is not an artifact's tag", k.Tag)
	case k.Digest != "" && !digestPattern.MatchString(k.Digest):
		return fmt.Errorf("digest %q is not a sha256 digest", k.Digest)
	}
	return nil
}

// files maps each file of the folder, in the order written, to its template set and template.
func (k KubernetesFolder) files(root string) []struct {
	path string
	set  *template.Template
	name string
} {
	type f = struct {
		path string
		set  *template.Template
		name string
	}
	return []f{
		{"kustomization.yaml", kubernetesTemplates, "kustomization.yaml.tmpl"},
		{filepath.Base(topology.EntryFile(root, k.Cluster)), kubernetesTemplates, "autark8s.yaml.tmpl"},
		{"controllers/kustomization.yaml", kubernetesTemplates, "controllers.yaml.tmpl"},
		{"controllers/cilium/values.yaml", ciliumTemplates, "values.yaml.tmpl"},
		{"configs/kustomization.yaml", kubernetesTemplates, "configs.yaml.tmpl"},
		{"configs/platform-monitoring/kustomization.yaml", kubernetesTemplates, "platform-monitoring.yaml.tmpl"},
		{"apps/kustomization.yaml", kubernetesTemplates, "apps.yaml.tmpl"},
	}
}

// folderFiles are the cluster's folder under kubernetes/: its Flux entry, the platform's release, and the three
// layers with the parts every cluster runs.
func (k KubernetesFolder) folderFiles(root string) ([]file, error) {
	if err := k.validate(); err != nil {
		return nil, err
	}
	dir := filepath.Join(root, "kubernetes", k.Cluster)
	var files []file
	for _, f := range k.files(root) {
		var out bytes.Buffer
		if err := f.set.ExecuteTemplate(&out, f.name, k); err != nil {
			return nil, err
		}
		files = append(files, file{filepath.Join(dir, filepath.FromSlash(f.path)), out.Bytes()})
	}
	return files, nil
}
