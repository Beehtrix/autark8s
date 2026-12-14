# Design

How the platform in this repo is designed, and why. This is reference: to do a task, follow its [runbook](../docs/runbooks/README.md). Come here to learn how a part works, or to change the design itself.

The networking pages are split by layer, lowest first. Each builds on the one before it.

## Three kinds of statement

Every page sorts what it says into three kinds, so you know what you may change:

- **A rule** is enforced: by a check in `autark8s-check`, or by the platform itself, such as a network policy that drops what breaks it. The page names what enforces it. Break one and something fails.
- **A choice** is ours, with its reason: Talos, Cilium, default deny. You can replace one, but the rest of the repo assumes it.
- **A sample** is expected to change in your copy: the DNS provider, the identity provider, the object store, the example hosts and clusters. The page says where it is set.

## The pages

| Page                                                                         | What it covers                                                                                                                        |
| ---------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------- |
| [the-project-model.md](the-project-model.md)                                 | What you state, what follows from it, and what acts on hosts and clusters: the model every command and check is built to              |
| [security/README.md](security/README.md)                                     | What autark8s protects, layer by layer, and what it leaves to you                                                                     |
| [settings-and-configuration.md](settings-and-configuration.md)               | Where a value is set, which tool makes one cluster differ from another, and the gotchas                                               |
| [bootstrap.md](bootstrap.md)                                                 | What a new cluster needs before Flux can run, in which order, and how Flux takes it over                                              |
| [secrets.md](secrets.md)                                                     | Who can decrypt what, where a secret lives, and how to add one                                                                        |
| [openbao.md](openbao.md)                                                     | The optional secret store: its unseal, first start, one path per namespace, and snapshots                                             |
| [networking/cni.md](networking/cni.md)                                       | The cluster network: addresses, routing, encryption between nodes, public addresses, Hubble                                           |
| [networking/direct-server-return.md](networking/direct-server-return.md)     | An option for a Gateway on several nodes: every proxy serves, and still sees the client's address                                     |
| [networking/api-proxy.md](networking/api-proxy.md)                           | How a cluster's APIs are reached from outside: a proxy on every control-plane host, by TLS server name                                |
| [networking/firewalls.md](networking/firewalls.md)                           | What guards the hosts and the nodes themselves, and clusters that share a vSwitch                                                     |
| [networking/network-policies.md](networking/network-policies.md)             | What may talk to what: default deny, where an allow lives, what pods may reach outside                                                |
| [storage/topolvm.md](storage/topolvm.md)                                     | How pods get disk from their own node, and what that can't do                                                                         |
| [storage/storage-classes.md](storage/storage-classes.md)                     | The classes a cluster offers on mixed drives: one per type of storage, and `any-disk`                                                 |
| [storage/ceph.md](storage/ceph.md)                                           | A suggested shape for replicated storage, for a cluster that needs it; the repo ships none                                            |
| [observability/observability.md](observability/observability.md)             | One observability cluster that every cluster and host writes to: the stack, tenants, writers and retention                            |
| [observability/alerting.md](observability/alerting.md)                       | Who is notified of what, where alerts are defined, and how fast one can be                                                            |
| [observability/libvirt-exporter.md](observability/libvirt-exporter.md)       | What the libvirt exporter's metrics mean, where that isn't obvious                                                                    |
| [ingress.md](ingress.md)                                                     | How outside traffic reaches an app: the Gateway, listeners, certificates and names                                                    |
| [requirements/requirements.md](requirements/requirements.md)                 | What a cluster states it needs from its hosts, and how a check holds them to it; [data.md](requirements/data.md) is the one dimension |
| [hosts.md](hosts.md)                                                         | What a host is for, what runs on it, and how to divide its memory and cores between itself and its VMs                                |
| [networking/clusters-and-locations.md](networking/clusters-and-locations.md) | What a cluster should span, how clusters reach each other, and what is kept ready for joining them                                    |
| [control-plane.md](control-plane.md)                                         | What runs on a control-plane node, what its memory goes to, and how big to make it                                                    |
| [ci.md](ci.md)                                                               | A suggested shape for running GitHub Actions jobs on your own hardware, with the `ci` cluster as the worked case                      |
| [opentofu.md](opentofu.md)                                                   | Why OpenTofu and not Terraform, what the repo uses of it, and what that costs                                                         |
| [mise.md](mise.md)                                                           | How the tools are pinned and verified, and why with mise                                                                              |
| [research/](research/README.md)                                              | The vendor facts behind the design, one file per tool, each fact with its source                                                      |
| [sign-in-and-roles.md](sign-in-and-roles.md)                                 | How people sign in to the clusters, Grafana, Radar and OpenBao, and what each role may do                                             |
| [labelling-convention.md](labelling-convention.md)                           | The labels the repo sets, and what selects on each                                                                                    |

## Words

- **Server:** a machine as you rent, buy or order it, and as its provider knows it: a dedicated server, the provider's API and its auction. A server is not yet a host. Also a machine that runs no VMs here, such as a storage server.
- **Host:** a server once this repo describes it: it has a file in `topology/hosts/`, Ansible sets it up, and it runs the VMs. Installing a server is what makes it a host.
  - Write _host_ for anything about a machine in the topology: its drives, its firewall, its VMs, a cluster's hosts.
  - Write _server_ where the sentence is about getting one or about the provider's view of it, and when in doubt.
  - _Server_ keeps its usual meaning for software: the API server, a DNS server.
- **Node:** a Talos VM on a host, and the Kubernetes node it is. A pod with `hostNetwork` runs in its node's network namespace, not the host's.
- **Base and overlay:** what every cluster shares is in the platform's `kubernetes/{cluster,controllers,configs,apps}/`; a cluster's own folder, `kubernetes/<cluster>/{controllers,configs,apps}`, lists what it takes from the platform and patches it.
- **Layer:** one of the three Flux applies in order: `controllers`, `configs`, then `apps`.
