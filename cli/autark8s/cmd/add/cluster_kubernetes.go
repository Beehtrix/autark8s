// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package add

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/a-h-i/autark8s/cli/autark8s/cmd/flags"
	"github.com/a-h-i/autark8s/cli/autark8s/cmd/report"
	"github.com/a-h-i/autark8s/cli/internal/buildinfo"
	"github.com/a-h-i/autark8s/cli/internal/project"
	"github.com/a-h-i/autark8s/cli/internal/release"
)

func clusterKubernetesCommand(build buildinfo.Build) *cobra.Command {
	var k project.KubernetesFolder
	cmd := &cobra.Command{
		Use:     "cluster:kubernetes <name>",
		Short:   "Add a cluster's folder under kubernetes/",
		Long:    "Writes `kubernetes/<name>/`: the cluster's Flux entry, `<name>.autark8s.yaml` with the platform's release, and `controllers/`, `configs/` and `apps/` with the parts every cluster runs. The cluster must be in the topology.\n\n`cluster-vars.yaml` and `lb-pools.yaml` are not written: `autark8s-render-cluster-vars` makes them.",
		Example: "  autark8s add cluster:kubernetes production\n  autark8s add cluster:kubernetes production --tag " + build.String(),
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			root, err := flags.ProjectRoot(cmd)
			if err != nil {
				return err
			}
			k.Cluster = args[0]
			if err := defaultRelease(build, &k); err != nil {
				return err
			}
			paths, err := project.AddClusterKubernetes(root, k)
			report.Created(cmd.OutOrStdout(), root, paths...)
			if err == nil && k.Signer() == nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s is not oci://ghcr.io/<owner>/<repo>/kubernetes: neither Flux nor the autark8s tools verify its signature\n", k.Artifact)
			}
			return err
		},
	}
	cmd.Flags().StringVar(&k.Artifact, "artifact", "", "the oci:// address of the platform's Kubernetes artifact; by default this CLI's release, on ghcr.io")
	cmd.Flags().StringVar(&k.Tag, "tag", "", "the release's tag; by default this CLI's")
	cmd.Flags().StringVar(&k.Digest, "digest", "", "the release's digest (sha256:...), to pin it")
	cmd.Flags().BoolVar(&k.Insecure, "insecure", false, "the registry has no TLS")
	return cmd
}

// defaultRelease fills the artifact and the tag the flags left out from the build's release.
func defaultRelease(build buildinfo.Build, k *project.KubernetesFolder) error {
	if k.Artifact == "" {
		k.Artifact = release.PlatformArtifact
	}
	if k.Tag == "" {
		k.Tag = build.Tag()
	}
	if k.Tag == "" {
		return errors.New("this build of autark8s is not a release: pass --tag <release tag>")
	}
	return nil
}
