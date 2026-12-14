# autark8s

Kubernetes on hosts you run yourself, with everything a host or a cluster runs described in one Git repository.

![One Git repository describes four hosts and three clusters. Each cluster is a set of Talos VMs: a cluster spans hosts, and a host carries several clusters.](design/assets/architecture-overview.svg)

The picture shows the examples the repo ships: three clusters on four hosts.

The name joins _autarkeia_, the Greek word for self-sufficiency, with k8s. Say it "autarkes" (aw-TAR-kess), like the Greek for "self-sufficient".

## What it is

autark8s creates and maintains Kubernetes clusters across different servers and providers, declaratively: from a server's disk layout to API gateways and Grafana dashboards. Run your clusters on rented or owned bare-metal servers, without a cloud provider's control plane.

**Start here:** the [quickstart](docs/quickstart.md); then, for one more person, host or cluster, [setting up a workstation](docs/runbooks/set-up-a-workstation.md), [describing](docs/procedures/describe-a-host.md) and [installing a host](docs/procedures/install-a-host.md), and [creating a cluster](docs/runbooks/create-a-cluster.md). The terms they use: [a project and the platform](docs/concepts/project-and-platform.md), [hosts, clusters and nodes](docs/concepts/hosts-clusters-and-nodes.md), and [secrets](docs/concepts/secrets.md).

![Four layers and their components. Host: AlmaLinux, libvirt and KVM, LVM and LUKS, nftables, Alloy, applied by Ansible. Node: Talos Linux and Kubernetes, applied by OpenTofu. Cluster services: Cilium, Envoy Gateway, cert-manager, external-dns, TopoLVM, CloudNativePG, Alloy, OpenBao, external-secrets, applied by Flux, with the supporting services listed beneath. Apps: your workloads, the LGTM stack, Forgejo, CI runners, Zot registry, BuildKit, Radar, Valkey, applied by Flux.](design/assets/architecture-layers.svg)

The project was born to cut costs and dependence on cloud providers while staying a reliable and maintainable platform. Maximum performance wasn't the primary goal; the improvement is a bonus.

## What you get

- **Flexible topology.** One host can carry VMs from several clusters, and a cluster can span hosts.
- **Cluster isolation.** Clusters don't depend on each other to function, nor do they see internals.
- **Open to extension.** Clusters share what they have in common, but can extend and override to fit their needs.
- **Observable on day one.** Hosts and clusters send their telemetry to the observability cluster, with sensible default alerts.
- **Adapts to your budget.** High-performance brand new servers? A patchwork of uneven second-hand servers? Either way, autark8s utilizes them to deliver production-grade clusters with deep observability and flexible layouts.
- **Automation first.** Reduced operational burden through playbooks and scripts that make daily operations and frequent tasks manageable and consistent.
- **Clear documentation.** Documented design, runbooks and procedures.
- **No steep learning curve.** Getting started guides, guided procedures for operations, no esoteric knowledge required.

## Principles

- **Self-sufficient.** Batteries included, without vendor lock-in or pay-gated features.
- **Security first.** Sensible defaults and practices such as encrypted drives, default-deny network policies, WireGuard.
- **Rigorous testing.** Everything tested, statically, on VMs, in CI and on real servers.
- **Updates you control.** New versions and migrations are tested, changes documented, you control when to update.
- **Not everything is flexible.** We test the core and base layers extensively, to have every component swappable is simply not maintainable at that level of rigor.
- **You state the facts; the rest follows.** Your hosts, clusters and settings are files you write, checked by a strict schema. What follows from them is derived, and what changes a live system shows its dry run first ([the project model](design/the-project-model.md)).
- **The way out stays open.** An autark8s project is plain files for standard tools: Ansible, OpenTofu, Talos, Flux and Kubernetes manifests. Nothing in it needs a service of ours to keep running, and no management cluster sits above your clusters.

## What autark8s decides, and what stays yours

autark8s is for people who want independence, so it must never become a tyrant.

| Kind of choice             | Examples                                                            | What autark8s does                                                                                  |
| -------------------------- | ------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------- |
| The platform's core        | Talos, Cilium, Flux, the repo's layout                              | Decides. There is one way, and it isn't made configurable.                                          |
| Defaults and good practice | Encrypted drives, network policies, alerts, dashboards              | Turns them on. Overridable, and `autark8s update` keeps your change when it brings a newer version. |
| Your autonomy              | Your identity provider, your object store, your servers, your names | Doesn't take away your choice. It speaks a standard, such as OpenID Connect or S3, not one vendor.  |

This is an early project, built in phases. Where the repo falls short of this today, [Current limitations](#current-limitations) says so.

## FAQ

### Why VMs instead of nodes directly on the hosts

A host is usually bigger than one cluster's node. VMs let one host carry nodes of several clusters, each with its own cores, memory and disks, and let a node be rebuilt or resized without reinstalling the host. The host stays a small, plain Linux system that runs no workloads.

### Is bare metal still faster when the nodes are VMs?

Yes. The gain comes from owning the hardware, not from skipping virtualization.

- **CPU:** no other tenant shares your cores. A VM is pinned to cores of its own, or floats over a shared pool with a weight. You decide how overcommitted a host is, if at all, how SMT siblings are used, and so what a vCPU really is for a node.
- **Storage:** a node's disks are volumes on the host's own NVMe or SSD drives, attached through virtio, with no network in the path. That is typically much faster than network-attached storage.

## Conventions

- **Design:** [design/README.md](design/README.md) lists the design pages, and says what in them is a rule, a choice of ours, or a sample to replace.
- **Research:** [design/research/](design/research/README.md) holds the vendor facts behind the design, each with its source.
- **Layout:** the map of this repo is in [docs/contributing/layout.md](docs/contributing/layout.md), and where a value is set in [design/settings-and-configuration.md](design/settings-and-configuration.md).
- **Secrets:** in the repo, encrypted with SOPS and age; a file's path decides who can decrypt it ([design/secrets.md](design/secrets.md)).
- **Labels:** Kubernetes' well-known keys first, our own only under `autark8s.org/` ([design/labelling-convention.md](design/labelling-convention.md)).

## Operating it

- **[Runbooks](docs/runbooks/README.md):** one per goal, such as a new cluster or one more host in a cluster.
- **[Procedures](docs/procedures/README.md):** steps several runbooks share, such as installing a host.
- **[Troubleshooting](docs/troubleshooting/README.md):** what healthy looks like, how to check it, and the causes seen.
- **[Image automation](docs/capabilities/image-automation.md):** how to have a cluster deploy your own images as they are built.
- **[Writing them](docs/contributing/runbook-writing-guide.md):** what makes a runbook, a procedure and a troubleshooting page. Dashboards and tests have guides too: [dashboards](docs/contributing/dashboard-writing-guide.md), [tests](docs/contributing/test-writing-guide.md).
- **[AGENTS.md](AGENTS.md):** instructions for coding agents working in the repo.

## Current limitations

autark8s is a young project, with limited maintainers. As we grow this list will shrink.

- **AlmaLinux hosts.** The Ansible roles that set a host up assume AlmaLinux 10.
- **GitHub only.** Flux fetches the repository from GitHub over SSH with a read-only deploy key, and `autark8s-tools/share/known_hosts.github` holds GitHub's host keys. The CI runners are GitHub Actions runners. Another Git host needs its own host keys and URL, and another CI system its own runners.
- **Route 53 and Azure DNS for DNS.** They are the providers of the external-dns and certificate issuer components ([DNS and certificates](docs/capabilities/dns-and-certificates.md)). Another DNS provider needs a component of its own.
- **A cluster spans hosts only on a vSwitch.** Without one, a cluster's node bridge, `br-local-<id>`, doesn't reach across hosts, so its VMs sit on one host; and a cluster's public addresses come from a vSwitch's subnets ([topology.md](docs/project/topology.md#the-node-network)). The procedure for a vSwitch is Hetzner's ([put-a-cluster-on-a-vswitch.md](docs/procedures/put-a-cluster-on-a-vswitch.md)).
- **Nodes are always VMs.** Running a node directly on a host isn't supported yet.
- **The API server doesn't see the client's address.** A cluster's API is reached through a proxy on its control-plane hosts ([api-proxy.md](design/networking/api-proxy.md)), so the Kubernetes audit log names the host. The proxy's log, in Loki, has the client's address and the time.
- **Nothing reconciles the hosts.** Ansible sets a host up when someone runs it; there is no counterpart to Flux for hosts, and no settled design for one.

## Contributing

- **[CONTRIBUTING.md](CONTRIBUTING.md):** how to work on autark8s.
- **[Code of Conduct](CODE_OF_CONDUCT.md):** what everyone who takes part agrees to, and how to report a problem.
- **[SECURITY.md](SECURITY.md):** how to report a vulnerability.

## Licence

Copyright (c) 2026 the autark8s authors, listed in [AUTHORS](AUTHORS).

This Source Code Form is subject to the terms of the Mozilla Public License, v. 2.0. If a copy of the MPL was not distributed with this file, You can obtain one at <https://mozilla.org/MPL/2.0/>. The full text is in [LICENSE](LICENSE).

The logos under [design/assets/](design/assets/README.md) are trademarks of their owners and are not covered by this licence: each keeps its own terms, listed there.
