// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package cluster

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/a-h-i/autark8s/cli/autark8s/cmd/flags"
	"github.com/a-h-i/autark8s/cli/autark8s/cmd/interact"
	"github.com/a-h-i/autark8s/cli/autark8s/cmd/report"
	"github.com/a-h-i/autark8s/cli/internal/buildinfo"
	"github.com/a-h-i/autark8s/cli/internal/homepath"
	"github.com/a-h-i/autark8s/cli/internal/project"
	"github.com/a-h-i/autark8s/cli/internal/release"
	"github.com/a-h-i/autark8s/cli/internal/update"
)

// stateFlags are the flags of the S3 state backend, with their prompts.
var stateFlags = []struct{ name, prompt string }{
	{"state-s3-bucket", "the S3-compatible bucket that holds the state"},
	{"state-s3-endpoint", "the https URL of the bucket's S3 endpoint"},
	{"state-s3-region", "the bucket's region"},
}

func addCommand(build buildinfo.Build, verify func(root string) update.Verifier) *cobra.Command {
	var c project.NewCluster
	var s3 project.S3State
	var defaultModules string
	if build.Tag() != "" {
		defaultModules = release.ModuleArtifact + "?tag=" + build.Tag()
	}
	cmd := &cobra.Command{
		Use:   "add <name>",
		Short: "Add a cluster: its files, its keys and its secrets",
		Long: "Writes every part of a new cluster: `topology/clusters/<name>.yaml` with one control plane node on the first host; `talos/<name>/` with its patch folders, its Talos secrets and the Kubernetes CA certificate; " +
			"`tofu/clusters/<name>/`, the OpenTofu root, with its state passphrase; and `kubernetes/<name>/`, the cluster's Flux entry pinned to the platform's release. " +
			"It makes the cluster's age key and Flux deploy key into `talos/<name>/bootstrap.sops.yaml`, sets `clusters.<name>.age_key` in `autark8s.yaml` and rewrites `.sops.yaml`, so the cluster can decrypt its own secrets under `kubernetes/<name>/`.\n\n" +
			"Every secret is made in memory and encrypted to the admins; none is printed. A cluster that has any part already is refused, and a run that fails leaves nothing behind.\n\n" +
			"The OpenTofu state is kept where the `--state-s3-*` flags say, all three together, or else where `state.default` in `autark8s.yaml` says. The first cluster's state becomes the default when the project has none.\n\n" +
			"The credentials a person fills in are written with empty values: the state bucket's in `backend.sops.yaml`, and with `--dns` the DNS provider's in `dns.sops.yaml`. The command prints how to fill them in.\n\n" +
			"Without `--modules` and `--tag` it takes this CLI's release. Given the modules on `ghcr.io` by `?tag=`, it verifies their signature with `cosign` and writes the sources by `?digest=`. " +
			"With `--dns` the root's `dns.tf` creates the cluster's records at that provider; without it the root only outputs them.\n\n" +
			"In a terminal, what is missing is asked for. Elsewhere the command fails and names everything that is missing.",
		Example: "  autark8s cluster add production --host xeon-w2145 --host ryzen-8700 --api-hostname k8s.production.infra.example.com\n" +
			"  autark8s cluster add ci --host xeon-w2145 --api-hostname k8s.ci.infra.example.com --dns route53 --dns-zone-id Z0123456789ABCDEFGHIJ \\\n" +
			"    --state-s3-bucket example-tofu-state --state-s3-endpoint https://s3.region-1.example.com --state-s3-region region-1",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			root, err := flags.ProjectRoot(cmd)
			if err != nil {
				return err
			}
			if len(args) > 0 {
				c.Topology.Name = args[0]
			}
			settings, err := project.ReadSettings(root)
			if err != nil {
				return err
			}
			required := []interact.Value{
				interact.Arg("name", "the cluster's name", &c.Topology.Name),
				interact.Flag(cmd, "host", "the hosts the cluster may run VMs on, comma-separated; the first gets the control plane node"),
				interact.Flag(cmd, "api-hostname", "the DNS name of the cluster's API"),
			}
			if settings.State.Default == nil || stateGiven(cmd) {
				for _, f := range stateFlags {
					required = append(required, interact.Flag(cmd, f.name, f.prompt))
				}
			}
			if err := interact.New(cmd).Fill(required, nil); err != nil {
				return err
			}
			if stateGiven(cmd) {
				c.Tofu.State.S3 = &s3
			}
			if err := project.CheckNewCluster(root, c.Topology.Name); err != nil {
				return err
			}
			if c.Tofu.Modules == "" {
				return errors.New("this build of autark8s is not a release: pass --modules <oci:// address | folder>")
			}
			if c.Tofu.Modules, err = byDigest(homepath.Expand(c.Tofu.Modules), verify(root)); err != nil {
				return err
			}
			if err := defaultRelease(build, &c.Kubernetes); err != nil {
				return err
			}
			added, err := project.AddCluster(root, c)
			if err != nil {
				return err
			}
			return printAdded(cmd, root, c, added)
		},
	}
	f := cmd.Flags()
	f.StringSliceVar(&c.Topology.Hosts, "host", nil, "a host the cluster may run VMs on; repeat it, the first gets the control plane node")
	f.StringVar(&c.Topology.APIHostname, "api-hostname", "", "the DNS name of the cluster's API")
	f.IntVar(&c.Topology.ID, "id", 0, "the cluster's ID, 1 to 127 (default: the lowest no cluster has)")
	f.StringVar(&c.Topology.Data, "data", "internal", "the data the cluster may hold: internal or customer")
	f.StringVar(&c.Topology.StoragePool, "storage-pool", "vms", "the first host's volume group for the node's disk")
	f.StringVar(&c.Topology.TalosVersion, "talos-version", project.DefaultTalosVersion, "the Talos version")
	f.StringVar(&c.Topology.KubernetesVersion, "kubernetes-version", project.DefaultKubernetesVersion, "the Kubernetes version")
	f.StringVar(&s3.Bucket, "state-s3-bucket", "", "the S3-compatible bucket that holds the cluster's OpenTofu state (default: state.default.s3 in autark8s.yaml)")
	f.StringVar(&s3.Endpoint, "state-s3-endpoint", "", "the https URL of the bucket's S3 endpoint")
	f.StringVar(&s3.Region, "state-s3-region", "", "the bucket's region")
	f.StringVar(&c.Tofu.Modules, "modules", defaultModules, "where the autark8s modules are: an oci:// address of the module package, with ?tag=<release> for one release, or a folder; by default this CLI's release, on ghcr.io")
	f.StringVar(&c.Tofu.DNS, "dns", "", "the DNS provider that holds the cluster's records: "+strings.Join(project.DNSProviders, " or ")+"; without it the root only outputs the records")
	f.StringVar(&c.Tofu.DNSZoneID, "dns-zone-id", "", "with --dns route53: the hosted zone's ID, written as the default of dns_zone_id")
	f.StringVar(&c.Tofu.DNSZone, "dns-zone", "", "with --dns azure-dns: the zone's name, written as the default of dns_zone_name")
	f.StringVar(&c.Tofu.DNSResourceGroup, "dns-resource-group", "", "with --dns azure-dns: the zone's resource group, written as the default of dns_resource_group")
	f.StringVar(&c.Kubernetes.Artifact, "artifact", "", "the oci:// address of the platform's Kubernetes artifact; by default this CLI's release, on ghcr.io")
	f.StringVar(&c.Kubernetes.Tag, "tag", "", "the platform release's tag; by default this CLI's")
	f.StringVar(&c.Kubernetes.Digest, "digest", "", "the platform release's digest (sha256:...), to pin it")
	f.BoolVar(&c.Kubernetes.Insecure, "insecure", false, "the platform's registry has no TLS")
	return cmd
}

// stateGiven says whether any state flag is given.
func stateGiven(cmd *cobra.Command) bool {
	for _, f := range stateFlags {
		if cmd.Flags().Changed(f.name) {
			return true
		}
	}
	return false
}

// printAdded prints what was written, then what a person does next.
func printAdded(cmd *cobra.Command, root string, c project.NewCluster, added project.ClusterAdded) error {
	out, name := cmd.OutOrStdout(), c.Topology.Name
	report.Created(out, root, added.Created...)
	fmt.Fprintf(out, "set clusters.%s.age_key in %s\n", name, project.File)
	if added.StateDefault {
		fmt.Fprintf(out, "set state.default in %s: the next cluster keeps its state there too\n", project.File)
	}
	fmt.Fprintf(out, "wrote %s\n", project.SOPSFile)
	if c.Kubernetes.Signer() == nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s is not oci://ghcr.io/<owner>/<repo>/kubernetes: neither Flux nor the autark8s tools verify its signature\n", c.Kubernetes.Artifact)
	}
	fmt.Fprintln(out, "next:")
	fmt.Fprintf(out, "  fill in the credentials, as an admin:\n")
	for _, path := range added.Skeletons {
		fmt.Fprintf(out, "    sops edit %s\n", report.Path(root, path))
	}
	fmt.Fprintf(out, "  add this public key to the project's Git repository as a read-only deploy key named flux-%s:\n    %s\n", name, added.DeployKey)
	fmt.Fprintf(out, "  render the cluster's variables: autark8s-render-cluster-vars %s\n", name)
	fmt.Fprintf(out, "  set up each of its hosts again, which makes the cluster's bridge: autark8s host configure %s --apply\n", strings.Join(c.Topology.Hosts, " "))
	return nil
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
