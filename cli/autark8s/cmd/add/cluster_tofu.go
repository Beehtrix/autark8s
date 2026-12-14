// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package add

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/a-h-i/autark8s/cli/autark8s/cmd/flags"
	"github.com/a-h-i/autark8s/cli/autark8s/cmd/report"
	"github.com/a-h-i/autark8s/cli/internal/buildinfo"
	"github.com/a-h-i/autark8s/cli/internal/homepath"
	"github.com/a-h-i/autark8s/cli/internal/project"
	"github.com/a-h-i/autark8s/cli/internal/release"
	"github.com/a-h-i/autark8s/cli/internal/update"
)

func clusterTofuCommand(build buildinfo.Build, verify func(root string) update.Verifier) *cobra.Command {
	var tofu project.TofuRoot
	var defaultModules string
	if build.Tag() != "" {
		defaultModules = release.ModuleArtifact + "?tag=" + build.Tag()
	}
	cmd := &cobra.Command{
		Use:   "cluster:tofu <name>",
		Short: "Add a cluster's OpenTofu root",
		Long: "Writes `tofu/clusters/<name>/`: the state's backend, a libvirt provider per host of the cluster, and the autark8s modules. The cluster must be in the topology.\n\n" +
			"Without `--modules` it takes this CLI's release. Given the modules on `ghcr.io` by `?tag=`, it reads the digest the tag names, verifies its signature with `cosign` as `autark8s update` does, and writes the sources by `?digest=`: OpenTofu then fetches only what was verified. A folder, a mirror or a `?digest=` is written as given.\n\n" +
			"With `--dns` it also writes `dns.tf`, which creates the cluster's records at that provider from the credentials in the root's `dns.sops.yaml`; without it the root only outputs the records.",
		Example: "  autark8s add cluster:tofu production\n  autark8s add cluster:tofu ci --modules \"" + release.ModuleArtifact + "?tag=" + build.String() + "\" --dns route53 --dns-zone-id Z0123456789ABCDEFGHIJ",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			root, err := flags.ProjectRoot(cmd)
			if err != nil {
				return err
			}
			tofu.Cluster = args[0]
			if tofu.Modules == "" {
				return errors.New("this build of autark8s is not a release: pass --modules <oci:// address | folder>")
			}
			if tofu.Modules, err = byDigest(homepath.Expand(tofu.Modules), verify(root)); err != nil {
				return err
			}
			paths, err := project.AddClusterTofu(root, tofu)
			report.Created(cmd.OutOrStdout(), root, paths...)
			return err
		},
	}
	cmd.Flags().StringVar(&tofu.Modules, "modules", defaultModules, "where the autark8s modules are: an oci:// address of the module package, with ?tag=<release> for one release, or a folder; by default this CLI's release, on ghcr.io")
	cmd.Flags().StringVar(&tofu.StateBucket, "state-bucket", "", "the S3-compatible bucket that holds the state (default: state.bucket in autark8s.yaml)")
	cmd.Flags().StringVar(&tofu.StateRegion, "state-region", "", "the bucket's region (default: state.region)")
	cmd.Flags().StringVar(&tofu.StateEndpoint, "state-endpoint", "", "the https URL of the bucket's S3 endpoint (default: state.endpoint)")
	cmd.Flags().StringVar(&tofu.DNS, "dns", "", "the DNS provider that holds the cluster's records: "+strings.Join(project.DNSProviders, " or ")+"; without it the root only outputs the records")
	cmd.Flags().StringVar(&tofu.DNSZoneID, "dns-zone-id", "", "with --dns route53: the hosted zone's ID, written as the default of dns_zone_id")
	cmd.Flags().StringVar(&tofu.DNSZone, "dns-zone", "", "with --dns azure-dns: the zone's name, written as the default of dns_zone_name")
	cmd.Flags().StringVar(&tofu.DNSResourceGroup, "dns-resource-group", "", "with --dns azure-dns: the zone's resource group, written as the default of dns_resource_group")
	return cmd
}

// byDigest returns modules by the verified digest of its release when it is release.ModuleArtifact by ?tag=, else as given.
func byDigest(modules string, verify update.Verifier) (string, error) {
	tag, ok := release.ModuleTag(modules)
	if !ok {
		return modules, nil
	}
	digest, err := verify.Artifact(release.ModuleArtifact, tag)
	if err != nil {
		return "", fmt.Errorf("the modules of %s are not verified: %w", tag, err)
	}
	return release.ModuleByDigest(digest), nil
}
